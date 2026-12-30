import { computed, ref, shallowRef, watch, type CSSProperties, type Ref } from 'vue'
import { captureKitPointer } from './kitPointer'
import { carryKit } from './kitCarry'
import type { FoxFlight, Point, Pose, Reaction, TrailPoint } from './types'

type Input<T> = Readonly<Ref<T>>
interface Options {
  pet: Input<HTMLElement | null | undefined>
  home: Input<HTMLElement | null | undefined>
  enabled: Input<boolean>
  pinned: Input<boolean>
  endInset?: Input<number | undefined>
  reduced: Input<boolean>
  sleep?: Input<boolean>
  dodge?: Input<boolean>
  flying?: Input<boolean>
  resetKey?: Input<string | number | undefined>
  getPerches?: Input<(() => Iterable<HTMLElement>) | undefined>
  onClick: (event: MouseEvent) => void
}

// 从近到远的四段流星光痕，尺寸以 100 × 90 的小狐狸画框为基准。
const streaks = [
  { thickness: 9, opacity: .2 }, { thickness: 7, opacity: .17 },
  { thickness: 5.5, opacity: .09 }, { thickness: 4, opacity: .06 },
]
type Perch = { kind: 'home' } | { kind: 'floor'; x: number } |
  { kind: 'edge'; element: HTMLElement; ratio: number; guide?: boolean }
type Journey = { fallSeconds?: number; dropped?: boolean; returningHome?: 'jump' | 'unpin' | 'redirect' }
const home: Perch = { kind: 'home' }
const gravity = 2800
const sleepDelay = 75_000
const controls = 'a,button,input,select,textarea,[role="button"],[role="menuitem"],[contenteditable="true"]'
const clamp = (n: number, lo: number, hi: number) => Math.max(lo, Math.min(n, hi))

function jumpPath(from: Point, to: Point, height: number, distance: number, { fallSeconds, returningHome }: Journey) {
  if (fallSeconds !== undefined) return { duration: 1000 * fallSeconds, lift: gravity * fallSeconds ** 2 / 8 }
  const dy = to.y - from.y
  // 用距顶点的两段高度反求抛物线系数，避免落差大时没有蹬起，或在屏幕上沿被截平。
  const arc = (up: number, down: number) => (Math.sqrt(up) + Math.sqrt(down)) ** 2 / 4
  if (returningHome === 'unpin') {
    const headroom = Math.max(0, Math.min(from.y, to.y) - 6)
    const rise = Math.min(height * .56, distance * .24, headroom)
    return { duration: clamp(390 + 18 * Math.sqrt(distance), 440, 860), lift: arc(rise, rise + Math.abs(dy)) }
  }
  const ceiling = arc(from.y, to.y)
  if (returningHome === 'jump') {
    return { duration: clamp(480 + distance * .44, 540, 850), lift: Math.min(ceiling, Math.max(90, -dy * .46), 34 + distance * .4) }
  }
  const lift = returningHome === 'redirect' ? Math.abs(dy) * .12 : Math.min(ceiling, 145, 34 + distance * .18)
  return { duration: clamp(210 + distance * .37, 240, 780), lift }
}

// 和光痕使用同一条抛物线的切线。速度单位为 px/ms，接近顶点时平滑换向。
export function flightPose(dx: number, dy: number, lift: number, duration: number, t: number, elapsed = t): FoxFlight {
  const vy = (dy - 4 * lift * (1 - 2 * t)) / duration
  const slope = vy / Math.hypot(dx / duration, vy, .24)
  const reach = clamp(1 - (1 - elapsed) * duration / Math.min(132, duration * .32), 0, 1)
  return { upright: Math.max(0, -slope), dive: Math.max(0, slope), brace: reach * reach * (3 - 2 * reach) }
}

// 用元素上的相对位置记录落点，滚动、重排或移除元素时都能找到新的脚下位置。
export function useKitMotion(options: Options) {
  const position = ref<Point>(), pose = ref<Pose>('idle'), facing = ref<'left' | 'right'>('left')
  const trail = shallowRef<TrailPoint[]>([])
  const dragging = ref(false), atHome = ref(true), scale = ref(1)
  const swing = ref(0), flight = shallowRef<FoxFlight>(), returning = ref(false)
  const passingThrough = ref(false)
  const style = computed<CSSProperties>(() => ({
    position: 'fixed', top: 0, left: 0, touchAction: 'none', userSelect: 'none',
    visibility: position.value ? undefined : 'hidden',
    pointerEvents: returning.value || passingThrough.value ? 'none' : undefined,
    opacity: passingThrough.value ? .12 : undefined,
    transformOrigin: swing.value ? '50% 29%' : 'bottom center',
    transform: position.value && `translate3d(${position.value.x}px,${position.value.y}px,0) rotate(${swing.value}rad) scale(${scale.value})`,
  }))
  let width = 80, height = 72
  const boundedX = (x: number) => clamp(x, 0, window.innerWidth - width)
  const floorY = () => Math.max(0, window.innerHeight - height - 6)
  let perch: Perch = home, active = false, ignoreClick = false, sleepy = false
  let motion = 0, layout = 0, reaction = 0, dodge = 0, sleep = 0, petActiveUntil = 0
  let checkLanding = false
  let returnTimer = 0, hoverX = 0, hoverY = 0
  let resize: ResizeObserver | undefined, changes: MutationObserver | undefined
  let cancelPress: (() => void) | undefined

  function place({ x, y }: Point) {
    x = boundedX(x)
    y = clamp(y, 0, window.innerHeight - height)
    if (position.value?.x !== x || position.value?.y !== y) position.value = { x, y }
  }

  function underneath(x: number, y: number) {
    return document.elementsFromPoint(x, y).find(node => !options.pet.value?.contains(node))
  }

  function point(target: Perch): Point | undefined {
    if (target.kind === 'floor') return { x: boundedX(target.x), y: floorY() }
    const element = target.kind === 'home' ? options.home.value : target.element
    if (!element && target.kind === 'home') return { x: boundedX(window.innerWidth - width - 18), y: floorY() }
    if (!element?.isConnected) return
    const r = element.getBoundingClientRect()
    if (r.width <= 0 || r.height <= 0 || r.top >= window.innerHeight || r.right <= 0 || r.left >= window.innerWidth) return
    if (target.kind === 'home') {
      const inset = options.endInset?.value
      const center = inset == null || r.width < width ? r.left + r.width / 2
        : clamp(r.right - inset, r.left + width / 2, r.right - width / 2)
      return { x: boundedX(center - width / 2), y: Math.max(0, r.top - height) }
    }
    const center = clamp(r.left + r.width * target.ratio, 1, window.innerWidth - 1)
    if (target.guide) {
      // 引导已指定控件，按其几何位置停靠。表单刚加载时过渡层可能仍在拦截指针。
      if (r.bottom <= 0 || center < r.left || center > r.right) return
      return { x: boundedX(center - width / 2), y: r.top < height ? Math.min(r.bottom, floorY()) : r.top - height }
    }
    if (r.top < height || center < r.left || center > r.right ||
        !element.contains(underneath(center, r.top + 1) ?? null)) return
    return { x: boundedX(center - width / 2), y: r.top - height }
  }

  function observe() {
    resize?.disconnect()
    changes?.disconnect()
    if (options.pet.value) resize?.observe(options.pet.value)
    if (perch.kind === 'floor') return
    if (perch.kind === 'home') {
      if (options.home.value) resize?.observe(options.home.value)
      return
    }
    // 只观察落点和祖先的直接子节点，不订阅实时日志等整棵子树。
    for (let node: HTMLElement | null = perch.element; node; node = node.parentElement) {
      resize?.observe(node)
      changes?.observe(node, { childList: true })
    }
  }

  function syncPosition() {
    if (!active || cancelPress) return
    if (motion) {
      checkLanding = returning.value && pose.value === 'jump'
      return
    }
    width = options.pet.value?.offsetWidth || width
    height = options.pet.value?.offsetHeight || height
    const p = point(perch)
    if (p) place(p)
    else if (perch.kind !== 'home') goHome()
    else position.value = undefined
  }

  function queueSync() {
    if (!layout && active) layout = requestAnimationFrame(() => { layout = 0; syncPosition() })
  }

  function rest() {
    if (atHome.value && position.value) facing.value = position.value.x > window.innerWidth / 2 ? 'left' : 'right'
    if (sleepy) return react('sleep', Infinity)
    pose.value = perch.kind === 'edge' ? 'rest' : 'idle'
  }

  function react(next: Reaction, durationMs = next === 'sleep' ? Infinity : 1600) {
    if (!active || cancelPress || motion) return
    clearTimeout(reaction)
    pose.value = next
    if (Number.isFinite(durationMs)) reaction = window.setTimeout(rest, durationMs)
  }

  function wake() {
    clearTimeout(sleep)
    sleepy = false
    petActiveUntil = 0
    if (pose.value === 'sleep') react('wave', 750)
    if (active && options.sleep?.value) sleep = window.setTimeout(doze, sleepDelay)
  }

  function doze() {
    // 抚摸时只更新期限，避免每个指针事件都重建定时器。
    const remaining = petActiveUntil - performance.now()
    if (remaining > 0) {
      sleep = window.setTimeout(doze, remaining)
      return
    }
    // 到点时还在移动就等落稳再睡，不重新等一整个空闲周期。
    sleepy = true
    if (!motion && !cancelPress && ['idle', 'rest'].includes(pose.value)) react('sleep', Infinity)
  }

  function onPetMove(event: PointerEvent) {
    if (dodge) { hoverX = event.clientX; hoverY = event.clientY }
    if (!active || !options.sleep?.value || motion || cancelPress) return
    if (!event.isPrimary || event.buttons || event.pointerType === 'touch') return
    if (sleepy) wake()
    else petActiveUntil = performance.now() + sleepDelay
  }

  function stopMotion() {
    cancelAnimationFrame(motion)
    motion = 0
    checkLanding = false
    trail.value = []
    scale.value = 1
    swing.value = 0
    flight.value = undefined
    returning.value = false
    clearTimeout(reaction)
    restorePointer()
    clearTimeout(returnTimer)
  }

  function travel(target: Perch, journey: Journey = {}, destination?: Point) {
    if (!active || cancelPress) return
    const { dropped, returningHome } = journey
    const from = position.value, to = destination ?? point(target)
    if (!to) return
    stopMotion()
    perch = target
    atHome.value = target.kind === 'home'
    observe()
    const distance = from ? Math.hypot(to.x - from.x, to.y - from.y) : 0
    function settle() {
      rest()
      if (dropped) returnTimer = window.setTimeout(() => prepareJump('return'), 360)
    }
    if (!from || options.reduced.value || distance < 3) { place(to); settle(); return }
    returning.value = !!returningHome
    const dx = to.x - from.x, dy = to.y - from.y
    if (Math.abs(dx) > 2) facing.value = dx < 0 ? 'left' : 'right'
    const hide = options.flying?.value === false
    pose.value = hide ? 'hide' : 'jump'
    const { duration, lift } = hide ? { duration: 280, lift: 0 } : jumpPath(from, to, height, distance, journey)
    if (!hide) flight.value = flightPose(dx, dy, lift, duration, 0)
    const at = (t: number) => ({
      x: from.x + dx * t,
      y: from.y + dy * t - 4 * lift * t * (1 - t),
    })
    // 沿飞行轨迹回采。用飞行距离和弧高控制间隔，让光痕之间始终留白。
    const stride = Math.min(80 / duration, width * 1.55 / Math.hypot(distance, 2 * lift))
    function sampleTrail(t: number, current: Point) {
      const samples: TrailPoint[] = []
      const unitsPerPixel = 100 / width
      for (const [i, streak] of streaks.entries()) {
        const time = t - (i + .85) * stride
        if (time <= 0) break
        const past = at(time)
        const x = (past.x - current.x) * unitsPerPixel, y = (past.y - current.y) * unitsPerPixel
        // 光痕朝向采样点的切线。慢速和短跳时缩短光痕，避开狐狸本体。
        const tangentY = dy - 4 * lift * (1 - 2 * time)
        const length = Math.min(94, Math.hypot(dx, tangentY) * stride * unitsPerPixel * .6, (Math.hypot(x, y) - 40) * 2)
        if (length < 1) continue
        const fade = Math.min(1, time / (stride * .35), (1 - t) * duration / 90, length / 40)
        samples.push({
          x, y, angle: Math.atan2(tangentY, dx) * 180 / Math.PI, length,
          thickness: Math.min(streak.thickness, length / 9), opacity: streak.opacity * fade,
        })
      }
      trail.value = samples
    }
    const start = performance.now()
    const frame = (now: number) => {
      const t = clamp((now - start) / duration, 0, 1)
      // 只在布局或落点发生变化时重测。先沿原轨迹走完本帧，持续拖动也不会悬停。
      const next = checkLanding ? point(home) : undefined
      checkLanding = false
      const redirect = next && Math.hypot(next.x - to.x, next.y - to.y) > 1
      if (t < 1 || redirect) {
        if (hide) {
          place(t < .5 ? from : to)
          scale.value = Math.abs(Math.cos(t * Math.PI))
        } else {
          // 收脚前逐渐减速，骨骼和光痕沿同一轨迹，探爪仍按离落地的实际时间。
          const progress = returningHome === 'unpin' || returningHome === 'redirect' ? t + .85 * t * t * (1 - t) : t
          const current = at(progress)
          place(current)
          if (redirect) return travel(home, { returningHome: 'redirect' }, next)
          flight.value = flightPose(dx, dy, lift, duration, progress, t)
          sampleTrail(progress, current)
        }
        motion = requestAnimationFrame(frame)
        return
      }
      motion = 0
      returning.value = false
      flight.value = undefined
      trail.value = []
      scale.value = 1
      syncPosition()
      if (motion) return
      pose.value = 'land'
      reaction = window.setTimeout(settle, 320)
    }
    motion = requestAnimationFrame(frame)
  }

  function jumpToElement(element: HTMLElement) {
    travel({ kind: 'edge', element, ratio: .5, guide: true })
  }

  function goHome() { travel(home) }

  // 原地抬头、屈膝，起跳时再读一次实际落点。等待和归位期间不拦截宿主操作。
  function prepareJump(reason: 'release' | 'return' | 'unpin') {
    if (!active || cancelPress) return
    const dest = point(home), from = position.value
    if (!dest || !from || options.reduced.value || options.flying?.value === false ||
        Math.hypot(dest.x - from.x, dest.y - from.y) < 3) return goHome()
    // 连续开合时从空中转向，不能在半空重复屈膝或等候上一段动作。
    if (pose.value === 'jump') return travel(home, { returningHome: 'redirect' }, dest)
    const angle = swing.value, unpin = reason === 'unpin'
    stopMotion()
    perch = home
    observe()
    returning.value = true
    atHome.value = unpin
    facing.value = dest.x < from.x ? 'left' : 'right'
    const start = performance.now(), settle = reason === 'release' ? 265 : 0
    // 离开上沿时直接压低重心。跃上高处前先抬头，拖放仍按原节奏落稳、归位。
    const crouchAt = unpin ? 0 : settle + (reason === 'return' && options.pinned.value ? 430 : 350)
    function prepare(now: number) {
      const elapsed = Math.max(0, now - start)
      swing.value = elapsed < settle ? angle * (1 - elapsed / settle) ** 3 : 0
      if (elapsed >= crouchAt + 220) {
        motion = 0
        return travel(home, { returningHome: unpin ? 'unpin' : 'jump' })
      }
      pose.value = elapsed < settle ? 'land' : elapsed < crouchAt ? 'lookUp' : 'crouch'
      motion = requestAnimationFrame(prepare)
    }
    prepare(start)
  }

  function drop(p: Point, vx: number, vy: number) {
    // 按 y = vy*t + g*t²/2 计算穿过每条上沿的时间。松手时测量一次，
    // 按指针选择吸附点，按仍有惯性的身体实际高度起算，让初速度和姿态连续。
    const releaseY = position.value?.y ?? p.y
    vy = Math.max(vy, -Math.sqrt(2 * gravity * releaseY))
    const time = (y: number) => (Math.sqrt(vy * vy + 2 * gravity * Math.max(0, y - releaseY)) - vy) / gravity
    const left = (seconds: number) => boundedX(p.x + vx * seconds / (1 + seconds))
    const reach = Math.max(38, height / 2 + 4)
    const nest = options.home.value?.getBoundingClientRect()
    // 拖到锚点上时归位，避免遮住宿主控件。
    if (nest?.width && p.x + width >= nest.left && p.x <= nest.right &&
        p.y + height >= nest.top - reach && p.y <= nest.bottom) return prepareJump('release')
    let seconds = time(floorY()), nearest = Infinity
    let target: Perch = { kind: 'floor', x: left(seconds) }
    const perches = options.getPerches?.value?.() ?? document.querySelectorAll<HTMLElement>('[data-kit-perch]')
    for (const element of perches) {
      const r = element.getBoundingClientRect(), dy = r.top - height - p.y
      if (r.width < 36 || dy < -reach || r.top < height || r.top >= window.innerHeight) continue
      const snap = Math.abs(dy) <= reach
      const score = snap ? Math.abs(dy) : 50 + dy
      if (score >= nearest) continue
      const t = snap ? 0 : time(r.top - height)
      const x = left(t) + width / 2
      if (x < r.left - 10 || x > r.right + 10) continue
      const inset = Math.min(.5, 22 / r.width)
      const candidate: Perch = { kind: 'edge', element, ratio: clamp((x - r.left) / r.width, inset, 1 - inset) }
      if (!point(candidate)) continue
      target = candidate
      nearest = score
      seconds = t
    }
    if (target.kind === 'floor' && nest?.width && target.x + width > nest.left && target.x < nest.right &&
        floorY() < nest.bottom) return prepareJump('release')
    travel(target, { fallSeconds: seconds || undefined, dropped: true })
  }

  function onPointerDown(event: PointerEvent) {
    const pet = options.pet.value, origin = position.value
    if (!active || !pet || !origin || cancelPress || event.button !== 0 || !event.isPrimary) return
    stopMotion()
    ignoreClick = false
    let last = event, vx = 0, vy = 0
    const carry = carryKit(origin.x, origin.y, height)
    let goal = origin
    function follow(now: number) {
      const next = carry.sample(now)
      place(next)
      swing.value = next.swing
      motion = next.moving ? requestAnimationFrame(follow) : 0
    }
    cancelPress = captureKitPointer(pet, event, (e, dx, dy) => {
      dragging.value = true
      ignoreClick = true
      atHome.value = false
      pose.value = 'drag'
      const dt = Math.max(12, e.timeStamp - last.timeStamp)
      vx = clamp((e.clientX - last.clientX) * 550 / dt, -1600, 1600)
      vy = clamp((e.clientY - last.clientY) * 550 / dt, -1050, 1600)
      if (Math.abs(vx) > 40) facing.value = vx < 0 ? 'left' : 'right'
      last = e
      goal = { x: boundedX(origin.x + dx), y: clamp(origin.y + dy, 0, window.innerHeight - height) }
      if (options.reduced.value) return place(goal)
      const now = performance.now()
      carry.move(goal.x, goal.y, now)
      if (!motion) follow(now)
    }, e => {
      cancelAnimationFrame(motion)
      motion = 0
      cancelPress = undefined
      dragging.value = false
      if (ignoreClick && e && position.value) {
        if (options.pinned.value || options.reduced.value) return prepareJump('release')
        const toss = e.timeStamp - last.timeStamp < 85
        drop(goal, toss ? vx : 0, toss ? vy : 0)
      } else if (options.pinned.value) goHome()
      else travel(perch, { dropped: temporaryPerch() })
    })
  }

  function onClick(event: MouseEvent) {
    if (ignoreClick && event.detail !== 0) { event.preventDefault(); return }
    options.onClick(event)
  }

  function temporaryPerch() {
    return perch.kind === 'floor' || (perch.kind === 'edge' && !perch.guide)
  }

  function leave() { clearTimeout(dodge); dodge = 0 }

  function restorePointer() {
    leave()
    if (!passingThrough.value) return
    passingThrough.value = false
    document.removeEventListener('pointermove', checkPointer, true)
    document.removeEventListener('mouseleave', restorePointer)
  }

  function checkPointer(e: PointerEvent) {
    const p = position.value
    if (!p || e.clientX < p.x || e.clientX >= p.x + width ||
        e.clientY < p.y || e.clientY >= p.y + height) restorePointer()
  }

  function mouseEnter(e: MouseEvent) {
    if (motion || cancelPress || passingThrough.value) return
    wake()
    if (!atHome.value || options.pinned.value || !options.dodge?.value) return
    // 挡住操作时原地淡出。穿透会触发狐狸自己的 mouseleave，需等指针移出原区域再恢复。
    hoverX = e.clientX
    hoverY = e.clientY
    dodge = window.setTimeout(() => {
      dodge = 0
      if (!position.value || cancelPress || !options.dodge?.value || !atHome.value || options.pinned.value) return
      if (!underneath(hoverX, hoverY)?.closest(controls)) return
      passingThrough.value = true
      document.addEventListener('pointermove', checkPointer, true)
      document.addEventListener('mouseleave', restorePointer)
    }, 950)
  }

  watch([options.enabled, options.pet], ([enabled, pet], _, cleanup) => {
    if (!enabled || !pet) return
    resize = new ResizeObserver(queueSync)
    changes = new MutationObserver(queueSync)
    function pause() {
      active = false
      sleepy = false
      cancelPress?.()
      stopMotion()
      clearTimeout(sleep)
      cancelAnimationFrame(layout)
      layout = 0
      resize?.disconnect()
      changes?.disconnect()
    }
    function visibility() {
      if (document.hidden) return pause()
      active = true
      // 切到后台会取消归位计时器。恢复时只保留用户主动开始的引导落点。
      if (temporaryPerch()) perch = home
      atHome.value = perch.kind === 'home'
      observe()
      syncPosition()
      rest()
      wake()
    }
    visibility()
    pet.addEventListener('mouseenter', mouseEnter)
    pet.addEventListener('pointermove', onPetMove, { passive: true })
    pet.addEventListener('mouseleave', leave)
    window.addEventListener('resize', queueSync)
    window.addEventListener('scroll', queueSync, true)
    document.addEventListener('visibilitychange', visibility)
    document.addEventListener('keydown', wake, true)
    document.addEventListener('pointerdown', wake, true)
    cleanup(() => {
      pause()
      perch = home
      atHome.value = true
      position.value = undefined
      pet.removeEventListener('mouseenter', mouseEnter)
      pet.removeEventListener('pointermove', onPetMove)
      pet.removeEventListener('mouseleave', leave)
      window.removeEventListener('resize', queueSync)
      window.removeEventListener('scroll', queueSync, true)
      document.removeEventListener('visibilitychange', visibility)
      document.removeEventListener('keydown', wake, true)
      document.removeEventListener('pointerdown', wake, true)
    })
  }, { immediate: true, flush: 'post' })

  watch([options.home, options.pinned, () => options.endInset?.value], ([, pinned], [, wasPinned]) => {
    if (pinned) prepareJump('return')
    else if (wasPinned) prepareJump('unpin')
    else goHome()
  }, { flush: 'post' })
  if (options.resetKey) watch(options.resetKey, goHome, { flush: 'post' })
  if (options.sleep) watch(options.sleep, wake)
  if (options.dodge) watch(options.dodge, enabled => { if (!enabled) restorePointer() })
  watch(options.reduced, reduced => {
    if (!reduced) return
    if (dragging.value) stopMotion()
    else if (temporaryPerch()) goHome()
    else if (motion) travel(perch)
  })

  return { style, pose, facing, trail, swing, flight, dragging, atHome, onPointerDown, onClick, jumpToElement, goHome, react, syncPosition }
}
