import { computed, ref, shallowRef, watch, type CSSProperties, type Ref } from 'vue'
import { captureKitPointer } from './kitPointer'
import { carryKit } from './kitCarry'

type Input<T> = Readonly<Ref<T>>
type Reaction = 'wave' | 'think' | 'celebrate' | 'hide' | 'rest' | 'sleep'
export type Pose = Reaction | 'idle' | 'jump' | 'run' | 'walk' | 'drag' | 'land' | 'lookUp' | 'crouch'
interface Options {
  pet: Input<HTMLElement | null | undefined>
  home: Input<HTMLElement | null | undefined>
  enabled: Input<boolean>
  expanded: Input<boolean>
  reduced: Input<boolean>
  roam: Input<boolean>
  sleep?: Input<boolean>
  dodge?: Input<boolean>
  flying?: Input<boolean>
  routeKey?: Input<string>
  onClick: (event: MouseEvent) => void
}

interface Point { x: number; y: number }
export interface TrailPoint extends Point { angle: number; length: number; thickness: number; opacity: number }
// 从近到远的四段流星光痕，尺寸以 100 × 90 的小狐狸画框为基准。
const streaks = [
  { thickness: 9, opacity: .2 }, { thickness: 7, opacity: .17 },
  { thickness: 5.5, opacity: .09 }, { thickness: 4, opacity: .06 },
]
type Perch = { kind: 'home' } | { kind: 'floor'; x: number } |
  { kind: 'edge'; element: HTMLElement; ratio: number; guide?: boolean }
const home: Perch = { kind: 'home' }
const gravity = 2800
const sleepDelay = 75_000
const edges = [
  '.vben-card', '.page-toolbar', '.ant-table-wrapper', '.ant-list', '.ant-card',
  '.ant-menu', '.ant-menu-item', '.ant-menu-submenu-title', '.ant-dropdown-menu',
  '.ant-modal-content', '.ant-drawer-content', '.ant-select-dropdown', '.resource-panel',
  '.ant-tabs-nav', '[role="listbox"]', '[data-kit-perch]',
].join(',')
const controls = 'a,button,input,select,textarea,[role="button"],[role="menuitem"],[contenteditable="true"]'
const clamp = (n: number, lo: number, hi: number) => Math.max(lo, Math.min(n, hi))

// 用元素上的相对位置记录落点，滚动、重排或移除元素时都能找到新的脚下位置。
export function useKitMotion(options: Options) {
  const position = ref<Point>(), pose = ref<Pose>('idle'), facing = ref<'left' | 'right'>('left')
  const trail = shallowRef<TrailPoint[]>([])
  const dragging = ref(false), atHome = ref(true), scale = ref(1)
  const swing = ref(0), upright = ref(0), returning = ref(false)
  const style = computed<CSSProperties>(() => ({
    position: 'fixed', top: 0, left: 0, touchAction: 'none', userSelect: 'none',
    visibility: position.value ? undefined : 'hidden',
    pointerEvents: returning.value ? 'none' : undefined,
    transformOrigin: swing.value ? '50% 29%' : 'bottom center',
    transform: position.value && `translate3d(${position.value.x}px,${position.value.y}px,0) rotate(${swing.value}rad) scale(${scale.value})`,
  }))
  let width = 80, height = 72
  const boundedX = (x: number) => clamp(x, 0, window.innerWidth - width)
  const floorY = () => Math.max(0, window.innerHeight - height - 6)
  let perch: Perch = home, active = false, ignoreClick = false, sleepy = false
  let motion = 0, layout = 0, idle = 0, reaction = 0, dodge = 0, sleep = 0, petActiveUntil = 0
  let returnTimer = 0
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
    if (!element?.isConnected) return
    const r = element.getBoundingClientRect()
    if (r.width <= 0 || r.height <= 0 || r.top >= window.innerHeight || r.right <= 0 || r.left >= window.innerWidth) return
    if (target.kind === 'home') {
      const center = options.expanded.value ? Math.max(r.left + width / 2, r.right - 64) : r.left + r.width / 2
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
    if (!active || cancelPress || motion) return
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

  // 在入口多坐一会儿，给理毛和俯身休息留出时间；离开后仍按原节奏返回。
  function scheduleIdle(delay = atHome.value ? 22_000 + Math.random() * 10_000 : 8500 + Math.random() * 7500) {
    clearTimeout(idle)
    if (!active || !options.roam.value || options.reduced.value || !['idle', 'rest'].includes(pose.value) ||
        options.expanded.value) return
    idle = window.setTimeout(() => {
      const p = position.value
      if (!p || cancelPress || motion || options.pet.value?.matches(':hover,:focus-visible')) return scheduleIdle()
      if (perch.kind === 'edge' || (perch.kind === 'floor' && Math.random() < .45)) return goHome()
      if (perch.kind === 'floor') {
        const shelves = Array.from(document.querySelectorAll<HTMLElement>(edges))
        // 自由活动时避开操作控件，手动拖放时以用户选择为准。
        for (let i = 0; i < Math.min(8, shelves.length); i++) {
          const element = shelves[Math.floor(Math.random() * shelves.length)]
          const target: Perch = { kind: 'edge', element, ratio: .2 + Math.random() * .6 }
          const dest = point(target)
          if (dest && !underneath(dest.x + width / 2, dest.y + 42)?.closest(controls)) return travel(target)
        }
      }
      const sign = p.x > window.innerWidth / 2 - width / 2 ? -1 : 1
      const x = boundedX(p.x + sign * (100 + Math.random() * window.innerWidth * .42))
      const stride = Math.abs(x - p.x) > 330 ? 'run' : 'walk'
      travel({ kind: 'floor', x }, perch.kind === 'floor' ? stride : 'jump')
    }, delay)
  }

  function rest() {
    if (atHome.value && position.value) facing.value = position.value.x > window.innerWidth / 2 ? 'left' : 'right'
    if (sleepy) return react('sleep', Infinity)
    pose.value = perch.kind === 'edge' ? 'rest' : 'idle'
    scheduleIdle()
  }

  function react(next: Reaction, durationMs = 1600) {
    if (!active || cancelPress || motion) return
    clearTimeout(reaction)
    clearTimeout(idle)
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
    // 到点时还在走动就等落稳再睡，不重新等一整个空闲周期。
    sleepy = true
    if (!motion && !cancelPress && ['idle', 'rest'].includes(pose.value)) react('sleep', Infinity)
  }

  function onPetMove(event: PointerEvent) {
    if (!active || !options.sleep?.value || motion || cancelPress) return
    if (!event.isPrimary || event.buttons || event.pointerType === 'touch') return
    if (sleepy) wake()
    else petActiveUntil = performance.now() + sleepDelay
  }

  function stopMotion() {
    cancelAnimationFrame(motion)
    motion = 0
    trail.value = []
    scale.value = 1
    swing.value = 0
    upright.value = 0
    returning.value = false
    clearTimeout(reaction)
    clearTimeout(idle)
    clearTimeout(dodge)
    clearTimeout(returnTimer)
  }

  function travel(target: Perch, mode: 'jump' | 'walk' | 'run' = 'jump',
    flight: { fallSeconds?: number; dropped?: boolean; returningHome?: boolean } = {}) {
    if (!active || cancelPress) return
    const { fallSeconds, dropped, returningHome = false } = flight
    const from = position.value, to = point(target)
    if (!to) return
    stopMotion()
    perch = target
    atHome.value = target.kind === 'home'
    observe()
    const distance = from ? Math.hypot(to.x - from.x, to.y - from.y) : 0
    function settle() {
      rest()
      if (dropped) returnTimer = window.setTimeout(() => prepareJump(false), 360)
    }
    if (!from || options.reduced.value || distance < 3) { place(to); settle(); return }
    returning.value = returningHome
    const dx = to.x - from.x, dy = to.y - from.y
    if (Math.abs(dx) > 2) facing.value = dx < 0 ? 'left' : 'right'
    const hide = mode === 'jump' && options.flying?.value === false
    pose.value = hide ? 'hide' : mode
    const duration = hide ? 280 : returningHome ? clamp(480 + distance * .44, 540, 850) :
      fallSeconds !== undefined ? 1000 * fallSeconds :
      mode === 'jump' ? clamp(210 + distance * .37, 240, 780) : clamp(distance * (mode === 'walk' ? 5 : 2), 180, 2800)
    // 限制抛物线的最高点，避免在顶栏附近跳跃时沿屏幕上边缘滑行。
    const ceiling = (Math.sqrt(from.y) + Math.sqrt(to.y)) ** 2 / 4
    const arc = returningHome ? Math.min(Math.max(90, -dy * .46), 34 + distance * .4) : Math.min(145, 34 + distance * .18)
    const lift = fallSeconds !== undefined ? gravity * fallSeconds ** 2 / 8 :
      mode === 'jump' ? Math.min(ceiling, arc) : 0
    // 陡跳时收腿向上，横跳时向前扑。落地前先把脚收回身体下方。
    const rise = Math.max(0, -dy) / distance
    if (returningHome) upright.value = rise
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
      if (t < 1) {
        if (hide) {
          place(t < .5 ? from : to)
          scale.value = Math.abs(Math.cos(t * Math.PI))
        } else {
          const current = at(t)
          place(current)
          if (returningHome) upright.value = Math.max(rise, clamp((t - .64) / .32, 0, 1))
          if (mode === 'jump') sampleTrail(t, current)
        }
        motion = requestAnimationFrame(frame)
        return
      }
      motion = 0
      returning.value = false
      upright.value = 0
      trail.value = []
      scale.value = 1
      syncPosition()
      if (motion) return
      if (mode !== 'jump') return rest()
      pose.value = 'land'
      reaction = window.setTimeout(settle, 320)
    }
    motion = requestAnimationFrame(frame)
  }

  function jumpToElement(element: HTMLElement) {
    travel({ kind: 'edge', element, ratio: .5, guide: true })
  }

  function goHome() { travel(home) }

  // 面板立即接收输入，狐狸原地抬头、屈膝，起跳时再读一次实际落点。
  // 拖放后先收住余摆，等待期间不能拦截面板上的按钮和输入框。
  function prepareJump(released: boolean) {
    if (!active || cancelPress) return
    const dest = point(home), from = position.value
    if (!dest || !from || options.reduced.value || options.flying?.value === false ||
        Math.hypot(dest.x - from.x, dest.y - from.y) < 3) return goHome()
    const angle = swing.value
    stopMotion()
    perch = home
    observe()
    returning.value = true
    atHome.value = false
    facing.value = dest.x < from.x ? 'left' : 'right'
    const start = performance.now(), settle = released ? 265 : 0
    function prepare(now: number) {
      const elapsed = Math.max(0, now - start)
      swing.value = elapsed < settle ? angle * (1 - elapsed / settle) ** 3 : 0
      if (elapsed >= settle + 570) {
        motion = 0
        return travel(home, 'jump', { returningHome: true })
      }
      pose.value = elapsed < settle ? 'land' : elapsed < settle + 350 ? 'lookUp' : 'crouch'
      motion = requestAnimationFrame(prepare)
    }
    prepare(start)
  }

  function drop(p: Point, vx: number, vy: number) {
    // 按 y = vy*t + g*t²/2 计算穿过每条上沿的时间。松手时测量一次，
    // 飞行中直接插值，避免每帧读取列表布局。
    vy = Math.max(vy, -Math.sqrt(2 * gravity * p.y))
    const time = (dy: number) => (Math.sqrt(vy * vy + 2 * gravity * Math.max(0, dy)) - vy) / gravity
    const left = (seconds: number) => boundedX(p.x + vx * seconds / (1 + seconds))
    const reach = Math.max(38, height / 2 + 4)
    const nest = options.home.value?.getBoundingClientRect()
    // 拖到胶囊或聊天框上时回巢，避免松手后遮住入口。
    if (nest?.width && p.x + width >= nest.left && p.x <= nest.right &&
        p.y + height >= nest.top - reach && p.y <= nest.bottom) return prepareJump(true)
    let seconds = time(floorY() - p.y), nearest = Infinity
    let target: Perch = { kind: 'floor', x: left(seconds) }
    for (const element of document.querySelectorAll<HTMLElement>(edges)) {
      const r = element.getBoundingClientRect(), dy = r.top - height - p.y
      if (r.width < 36 || dy < -reach || r.top < height || r.top >= window.innerHeight) continue
      const snap = Math.abs(dy) <= reach
      const score = snap ? Math.abs(dy) : 50 + dy
      if (score >= nearest) continue
      const t = snap ? 0 : time(dy)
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
        floorY() < nest.bottom) return prepareJump(true)
    travel(target, 'jump', { fallSeconds: seconds || undefined, dropped: true })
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
        if (options.expanded.value || options.reduced.value) return prepareJump(true)
        const toss = e.timeStamp - last.timeStamp < 85
        drop(goal, toss ? vx : 0, toss ? vy : 0)
      } else if (options.expanded.value) goHome()
      else travel(perch)
    })
  }

  function onClick(event: MouseEvent) {
    if (ignoreClick && event.detail !== 0) { event.preventDefault(); return }
    options.onClick(event)
  }

  function mouseEnter(e: MouseEvent) {
    if (motion || cancelPress) return
    wake()
    // 靠近或轻抚时给小狐狸留出回应时间。遮挡控件时仍按原规则让开。
    scheduleIdle()
    if (options.expanded.value || !options.dodge?.value || options.reduced.value) return
    dodge = window.setTimeout(() => {
      if (!position.value || cancelPress || !options.dodge?.value || options.reduced.value) return
      if (!underneath(e.clientX, e.clientY)?.closest(controls)) return
      const from = position.value, sign = from.x > window.innerWidth / 2 - width / 2 ? -1 : 1
      const x = boundedX(from.x + sign * 135)
      travel({ kind: 'floor', x }, perch.kind === 'floor' ? 'run' : 'jump')
    }, 950)
  }

  function leave() { clearTimeout(dodge) }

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

  watch(options.home, () => options.expanded.value ? prepareJump(false) : goHome(), { flush: 'post' })
  if (options.routeKey) watch(options.routeKey, goHome, { flush: 'post' })
  if (options.sleep) watch(options.sleep, wake)
  watch([options.reduced, options.roam], () => {
    if (options.reduced.value && dragging.value) stopMotion()
    else if (options.reduced.value && motion) travel(perch)
    else scheduleIdle()
  })

  return { style, pose, facing, trail, swing, upright, dragging, atHome, onPointerDown, onClick, jumpToElement, goHome, react, syncPosition }
}
