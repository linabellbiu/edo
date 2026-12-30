import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { parse } from '@vue/compiler-sfc'
import { spring } from 'popmotion'
import * as vue from 'vue'
import { renderToString } from 'vue/server-renderer'
import { loadFrontend } from './acceptanceHarness.mjs'

const kitCarry = loadFrontend('../packages/kit-pet/src/kitCarry.ts', { popmotion: { spring } })
const timing = loadFrontend('../packages/kit-pet/src/kitFoxIdle.ts')
const foxTemplate = parse(readFileSync(new URL('../packages/kit-pet/src/KitFox.vue', import.meta.url), 'utf8'))
const renderFox = vue.compile(foxTemplate.descriptor.template.content)

function element(left, top, width = 100, height = 36) {
  return Object.assign(new EventTarget(), {
    left, top, offsetWidth: width, offsetHeight: height, isConnected: true,
    contains(node) { return this === node },
    matches() { return false },
    closest() { return this.control ? this : undefined },
    setPointerCapture(id) { this.captured = id },
    hasPointerCapture(id) { return this.captured === id },
    releasePointerCapture() { delete this.captured },
    getBoundingClientRect() {
      return { left: this.left, top: this.top, width: this.offsetWidth, height: this.offsetHeight,
        right: this.left + this.offsetWidth, bottom: this.top + this.offsetHeight }
    },
  })
}

function harness(t) {
  const frames = new Map(), timers = new Map(), observers = [], shelves = [], clicks = []
  const pet = element(0, 0, 80, 72), launcher = element(850, 700)
  const window = Object.assign(new EventTarget(), { innerWidth: 1000, innerHeight: 800,
    setTimeout(fn, delay) { timers.set(++id, { fn, delay, due: now + delay }); return id },
  })
  const document = Object.assign(new EventTarget(), {
    hidden: false, querySelectorAll: () => shelves,
    elementsFromPoint: (x,y) => [pet, ...shelves.filter(s => s.isConnected && x >= s.left &&
      x <= s.left + s.offsetWidth && y >= s.top && y <= s.top + s.offsetHeight)],
  })
  class Observer {
    constructor(callback) { this.fire = callback; this.nodes = new Set(); observers.push(this) }
    observe(node) { this.nodes.add(node) }
    disconnect() { this.nodes.clear() }
  }
  let now = 0, id = 0
  const globals = {
    window, document, performance: { now: () => now }, ResizeObserver: Observer, MutationObserver: Observer,
    clearTimeout: id => timers.delete(id), requestAnimationFrame(fn) { frames.set(++id, fn); return id },
    cancelAnimationFrame: id => frames.delete(id),
  }
  const modules = { vue, './kitCarry': kitCarry, './kitPointer': loadFrontend('../packages/kit-pet/src/kitPointer.ts', {}, globals) }
  const { useKitMotion } = loadFrontend('../packages/kit-pet/src/useKitMotion.ts', modules, globals)
  const scope = vue.effectScope()
  const options = { pet: vue.shallowRef(pet), home: vue.shallowRef(launcher), enabled: vue.ref(true),
    pinned: vue.ref(false), endInset: vue.ref(), reduced: vue.ref(false), sleep: vue.ref(false), flying: vue.ref(true),
    dodge: vue.ref(false), getPerches: vue.shallowRef(), resetKey: vue.ref('/hosts'), onClick: e => clicks.push(e) }
  const state = scope.run(() => useKitMotion(options))
  t.after(() => scope.stop())
  function frame(ms = 16) {
    now += ms
    for (const [key, fn] of [...frames]) if (frames.delete(key)) fn(now)
  }
  // 分帧推进多段动作，指针时间戳、定时器与动画使用同一时钟。
  function advance(ms) {
    const end = now + ms
    while (now < end) {
      const next = Math.min(now + 16, end)
      for (const [key, timer] of [...timers]) {
        if (timer.due <= next && timers.delete(key)) {
          now = Math.max(now, timer.due)
          timer.fn()
        }
      }
      frame(next - now)
    }
  }
  function fire(delay) {
    const [key, value] = [...timers].find(([, t]) => t.delay === delay) ?? []
    assert.ok(value, `missing timer ${delay}`)
    timers.delete(key)
    value.fn()
  }
  function pointer(type, x, y, time = now, pointerId = 1) {
    const e = Object.assign(new Event(type), { pointerId, isPrimary: true, button: 0, clientX: x, clientY: y })
    Object.defineProperty(e, 'timeStamp', { value: time })
    if (type === 'pointerdown') state.onPointerDown(e)
    else window.dispatchEvent(e)
  }
  function xy() {
    return state.style.value.transform.match(/translate3d\(([-\d.]+)px,([-\d.]+)px/).slice(1).map(Number)
  }
  function dock(userId = 'one') {
    const { useKitDock } = loadFrontend('../src/components/companion/useKitDock.ts', {
      vue, '../../../packages/kit-pet/index': modules['./kitPointer'],
    }, globals)
    const data = { userId, launcher: vue.shallowRef(launcher), dialog: vue.shallowRef(), open: vue.ref(false), height: vue.ref(72),
      side: vue.ref('right'), syncPosition: state.syncPosition, onClick: () => clicks.push('launcher') }
    return { ...data, ...scope.run(() => useKitDock(data)) }
  }
  async function panel(open) {
    options.pinned.value = open; options.endInset.value = open ? 64 : undefined
    options.home.value = open ? element(500, 150, 400, 600) : launcher
    await vue.nextTick()
  }
  return { ...state, options, launcher, pet, frame, advance, fire, pointer, xy, frames, timers, observers, window, document, shelves, clicks, dock, panel }
}

test('独立宠物无需按钮或宿主选择器，接入和移除停靠按钮后仍能定位', async t => {
  const h = harness(t)
  h.options.reduced.value = true
  h.options.home.value = undefined
  await vue.nextTick()
  assert.deepEqual(h.xy(), [902, 722])
  h.window.innerWidth -= 100
  h.window.dispatchEvent(new Event('resize'))
  h.frame()
  assert.deepEqual(h.xy(), [802, 722])
  h.options.home.value = element(80, 450)
  await vue.nextTick()
  assert.deepEqual(h.xy(), [90, 378])
  h.options.home.value = null
  await vue.nextTick()
  assert.deepEqual(h.xy(), [802, 722])
})

test('胶囊和对话框上沿随尺寸、位置和路由变化，顶部引导不遮住控件', async t => {
  const h = harness(t)
  assert.deepEqual(h.xy(), [860, 628])
  h.options.reduced.value = true
  h.pet.offsetHeight = 90
  h.pet.offsetWidth = 100
  h.observers[0].fire()
  h.frame()
  assert.deepEqual(h.xy(), [850, 610])
  await h.panel(true)
  assert.deepEqual(h.xy(), [786, 60])
  h.options.home.value.left -= 100
  h.syncPosition()
  assert.deepEqual(h.xy(), [686, 60])
  h.jumpToElement(element(60, 5, 150, 40))
  assert.deepEqual(h.xy(), [85, 45])
  assert.equal(h.atHome.value, false)
  h.options.resetKey.value = '/projects'
  await vue.nextTick()
  assert.equal(h.atHome.value, true)
  assert.deepEqual(h.xy(), [686, 60])
})

test('打开面板先原地抬头、屈膝，再跃上最新的右上沿，全程不挡面板操作', async t => {
  const h = harness(t)
  const start = h.xy()
  await h.panel(true)
  h.advance(240)
  assert.equal(h.pose.value, 'lookUp')
  assert.deepEqual(h.xy(), start)
  assert.equal(h.style.value.pointerEvents, 'none')
  // 异步内容撑开面板时，起跳前不应被尺寸同步直接挪到终点。
  h.options.home.value.top = 132
  h.observers[0].fire()
  h.advance(200)
  assert.equal(h.pose.value, 'crouch')
  assert.deepEqual(h.xy(), start)
  h.advance(320)
  assert.equal(h.pose.value, 'jump')
  assert.ok(h.xy()[1] < start[1] && h.trail.value.length)
  assert.equal(h.style.value.pointerEvents, 'none')
  h.advance(640)
  assert.equal(h.pose.value, 'land')
  assert.deepEqual(h.xy(), [796, 60])
  assert.equal(h.atHome.value, true)
  assert.equal(h.style.value.pointerEvents, undefined)
  h.advance(400)
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('收起时留在上沿压低重心，蹬起后俯身回到按钮，先探爪再落稳', async t => {
  const h = harness(t), button = h.xy()
  await h.panel(true)
  h.advance(1900)
  const start = h.xy()
  await h.panel(false)
  h.syncPosition()
  h.advance(190)
  assert.deepEqual(h.xy(), start)
  assert.equal(h.pose.value, 'crouch')
  assert.equal(h.style.value.pointerEvents, 'none')
  h.advance(120)
  assert.equal(h.pose.value, 'jump')
  assert.ok(h.xy()[1] < start[1] - 16 && h.flight.value.upright > 0)
  h.advance(470)
  assert.ok(h.xy()[1] > start[1] && h.xy()[1] < button[1])
  assert.ok(h.flight.value.dive > .8 && !h.flight.value.brace)
  assert.ok(h.trail.value.length)
  assert.equal(h.style.value.pointerEvents, 'none')
  h.advance(225)
  assert.ok(h.flight.value.brace > .5)
  h.advance(120)
  assert.deepEqual(h.xy(), button)
  assert.equal(h.pose.value, 'land')
  assert.equal(h.style.value.pointerEvents, undefined)
  assert.equal(h.trail.value.length, 0)
  h.advance(350)
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('收起时靠近屏幕顶部也能起跳，入口移动后在空中转向，不在落地帧跳位', async t => {
  const h = harness(t)
  await h.panel(true)
  h.options.home.value.top = 84
  h.advance(1900)
  assert.equal(h.xy()[1], 12)
  await h.panel(false)
  h.launcher.left = 720
  h.advance(290)
  assert.ok(h.xy()[0] < 796 && h.xy()[1] >= 6 && h.xy()[1] < 12)
  const turning = h.xy()
  for (let i = 1; i <= 8; i++) {
    h.launcher.left -= 75
    h.launcher.top -= 30
    h.syncPosition()
    h.frame()
    assert.equal(h.pose.value, 'jump')
  }
  assert.ok(h.xy()[0] < turning[0] - 35)
  let previous = h.xy()
  for (let i = 0; i < 60 && h.pose.value === 'jump'; i++) {
    h.advance(16)
    const [x, y] = h.xy()
    assert.ok(Math.hypot(x - previous[0], y - previous[1]) < 45)
    previous = [x, y]
  }
  assert.deepEqual(h.xy(), [130, 388])
  assert.equal(h.pose.value, 'land')
  h.advance(350)
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('回跳中重新展开直接转向面板，减少动态会立即结束当前归位', async t => {
  const h = harness(t)
  await h.panel(true)
  h.advance(1900)
  const panel = h.xy()
  await h.panel(false)
  h.advance(850)
  const airborne = h.xy()
  await h.panel(true)
  assert.equal(h.pose.value, 'jump')
  assert.deepEqual(h.xy(), airborne)
  h.advance(80)
  assert.ok(h.xy()[1] < airborne[1])
  h.advance(1200)
  assert.deepEqual(h.xy(), panel)
  assert.equal(h.frames.size + h.timers.size, 0)
  await h.panel(false)
  h.advance(400)
  h.options.reduced.value = true
  await vue.nextTick()
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.style.value.pointerEvents, undefined)
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('手持左右换向有惯性，停手后回摆衰减，抓取偏移不变且静止后停止绘制', t => {
  const h = harness(t)
  h.pointer('pointerdown', 900, 664)
  h.pointer('pointermove', 640, 476)
  h.advance(64)
  assert.ok(h.swing.value < -.2 && h.swing.value > -Math.PI / 2)
  assert.ok(h.xy()[0] > 600 && h.xy()[0] < 640)
  assert.ok(h.style.value.transform.includes(`rotate(${h.swing.value}rad)`))
  h.pointer('pointermove', 880, 476)
  h.advance(16)
  assert.ok(h.swing.value < 0)
  h.advance(96)
  const right = h.swing.value
  assert.ok(right > .2 && right < Math.PI / 2)
  h.advance(224)
  assert.ok(h.swing.value < 0 && Math.abs(h.swing.value) < right)
  h.advance(320)
  assert.ok(h.swing.value > 0 && h.swing.value < right / 2)
  h.advance(2400)
  assert.deepEqual(h.xy(), [840, 440])
  assert.equal(h.swing.value, 0)
  assert.equal(h.pose.value, 'drag')
  assert.equal(h.frames.size, 0)
})

test('在面板内松手先落稳收摆，再抬头蹲下跳回右上沿，松手不触发点击', async t => {
  const h = harness(t)
  await h.panel(true)
  h.advance(1900)
  h.pointer('pointerdown', 836, 114)
  h.pointer('pointermove', 640, 611)
  h.advance(64)
  const released = h.xy(), angle = Math.abs(h.swing.value)
  assert.ok(angle > .2)
  h.pointer('pointerup', 640, 611)
  h.onClick({ detail: 1, preventDefault() {} })
  assert.equal(h.clicks.length, 0)
  assert.equal(h.pet.captured, undefined)
  assert.equal(h.style.value.pointerEvents, 'none')
  h.advance(112)
  assert.equal(h.pose.value, 'land')
  assert.ok(Math.abs(h.swing.value) > 0 && Math.abs(h.swing.value) < angle)
  h.advance(240)
  assert.equal(h.swing.value, 0)
  assert.equal(h.pose.value, 'lookUp')
  h.advance(352)
  assert.equal(h.pose.value, 'crouch')
  assert.deepEqual(h.xy(), released)
  h.advance(320)
  assert.equal(h.pose.value, 'jump')
  assert.equal(h.style.value.pointerEvents, 'none')
  assert.ok(h.xy()[1] < released[1])
  h.advance(960)
  assert.deepEqual(h.xy(), [796, 78])
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.style.value.pointerEvents, undefined)
})

test('起跳前关闭面板取消旧动作，拖动取消后回到当前面板且不触发点击', async t => {
  const h = harness(t)
  await h.panel(true)
  h.advance(432)
  await h.panel(false)
  h.advance(2000)
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.frames.size + h.timers.size, 0)
  await h.panel(true)
  h.advance(1900)
  h.pointer('pointerdown', 836, 114)
  h.pointer('pointermove', 500, 440)
  h.advance(64)
  h.pointer('pointercancel', 500, 440)
  h.advance(1200)
  assert.deepEqual(h.xy(), [796, 78])
  assert.equal(h.swing.value, 0)
  assert.equal(h.pet.captured, undefined)
  assert.equal(h.clicks.length, 0)
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('拖动途中减少动态效果立即停摆，后续移动紧跟指针，松手和收起直接归位', async t => {
  const h = harness(t)
  await h.panel(true)
  h.advance(1900)
  h.pointer('pointerdown', 836, 114)
  h.pointer('pointermove', 620, 510)
  h.advance(64)
  assert.ok(Math.abs(h.swing.value) > .2)
  h.options.reduced.value = true
  await vue.nextTick()
  assert.equal(h.swing.value, 0)
  assert.equal(h.frames.size, 0)
  h.pointer('pointermove', 440, 516)
  assert.deepEqual(h.xy(), [400, 480])
  h.pointer('pointerup', 440, 516)
  assert.deepEqual(h.xy(), [796, 78])
  await h.panel(false)
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.style.value.pointerEvents, undefined)
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('切换设置页时即使加载层仍拦截指针，狐狸也停靠在第一项引导控件上方', t => {
  const h = harness(t)
  const control = element(120, 340, 560, 80)
  h.shelves.push(element(30, 150, 880, 540), control)
  h.goHome()
  h.jumpToElement(control)
  h.frame(800)
  assert.equal(h.atHome.value, false)
  assert.deepEqual(h.xy(), [360, 268])
  control.isConnected = false
  h.syncPosition()
  h.frame(800)
  assert.equal(h.atHome.value, true)
  assert.deepEqual(h.xy(), [860, 628])
})

test('拖拽捕获主指针，吸附可见列表，跟随滚动，目标移除后回巢', t => {
  const h = harness(t)
  const menu = element(20, 290, 200), shelf = element(230, 300, 550)
  h.shelves.push(menu, shelf)
  let queries = 0
  h.options.getPerches.value = () => { queries++; return h.shelves }
  h.document.querySelectorAll = () => assert.fail('宿主传入落点后不扫描页面')
  h.pointer('pointerdown', 900, 664, 0)
  assert.equal(h.pet.captured, 1)
  h.pointer('pointermove', 100, 250, 30, 2)
  assert.equal(h.dragging.value, false)
  h.pointer('pointermove', 410, 266, 300)
  assert.equal(h.pose.value, 'drag')
  h.advance(200)
  assert.equal(queries, 0)
  h.pointer('pointerup', 410, 266, 500)
  assert.equal(queries, 1)
  assert.equal(h.pet.captured, undefined)
  h.frame(500)
  assert.deepEqual(h.xy(), [370, 228])
  assert.equal(h.pose.value, 'rest')
  const dragClick = new Event('click', { cancelable: true })
  h.onClick(Object.assign(dragClick, { detail: 1 }))
  assert.equal(dragClick.defaultPrevented, true)
  assert.equal(h.clicks.length, 0)
  h.onClick({ detail: 0, shiftKey: true })
  assert.equal(h.clicks[0].shiftKey, true)
  shelf.top += 40
  h.window.dispatchEvent(new Event('scroll'))
  h.frame()
  assert.deepEqual(h.xy(), [370, 268])
  shelf.isConnected = false
  h.observers[1].fire()
  h.frame()
  h.frame(900)
  assert.equal(h.atHome.value, true)
  assert.deepEqual(h.xy(), [860, 628])
})

test('甩出后继续向上并落回视口，取消拖动不会打开面板', t => {
  const h = harness(t)
  h.pointer('pointerdown', 900, 664, 200)
  h.pointer('pointermove', 520, 420, 320)
  const releaseY = h.xy()[1]
  h.pointer('pointerup', 520, 420, 330)
  assert.equal(h.pose.value, 'jump')
  h.frame(120)
  const [x, y] = h.xy()
  assert.ok(x < 480 && y < 384)
  assert.ok(Math.abs(y - (releaseY - 1050 * .12 + 1400 * .12 ** 2)) < .1)
  assert.ok(h.flight.value.upright > 0 && !h.flight.value.dive)
  h.frame(380)
  assert.ok(h.flight.value.dive > 0 && !h.flight.value.upright)
  h.frame(1600)
  assert.deepEqual(h.xy(), [0, 722])
  h.pointer('pointerdown', 40, 748, 2000)
  h.pointer('pointermove', -800, -500, 2100)
  h.advance(208)
  assert.deepEqual(h.xy(), [0, 0])
  h.pointer('pointercancel', -800, -500, 2308)
  h.frame(900)
  assert.deepEqual(h.xy(), [0, 722])
  assert.equal(h.dragging.value, false)
  assert.equal(h.clicks.length, 0)
})

test('从高处放手逐步俯冲，接近地面才探爪，着地清除飞行状态', t => {
  const h = harness(t)
  h.pointer('pointerdown', 900, 664)
  h.pointer('pointermove', 480, 200)
  h.advance(1300)
  h.pointer('pointerup', 480, 200)
  h.frame(80)
  const early = h.flight.value
  assert.ok(early.dive > .45 && early.dive < .85 && !early.brace && !early.upright)
  h.frame(290)
  assert.ok(h.flight.value.dive > early.dive && !h.flight.value.brace)
  assert.ok(Math.abs(h.xy()[1] - (164 + 1400 * .37 ** 2)) < .2)
  h.frame(220)
  assert.ok(h.flight.value.brace > .5 && h.flight.value.brace < 1)
  h.frame(50)
  assert.equal(h.pose.value, 'land')
  assert.equal(h.flight.value, undefined)
})

test('面板收起时拖放仍能吸附或落地，短暂停留后自动回到入口', t => {
  for (const shelf of [true, false]) {
    const h = harness(t)
    if (shelf) h.shelves.push(element(230, 300, 550))
    h.pointer('pointerdown', 900, 664)
    h.pointer('pointermove', 410, 264)
    h.advance(480)
    h.pointer('pointerup', 410, 264)
    // 吸附点紧邻脚下，地面需要先经历一段自由落体。
    h.advance(shelf ? 160 : 752)
    assert.deepEqual(h.xy(), [370, shelf ? 228 : 722])
    assert.equal(h.atHome.value, false)
    if (!shelf) {
      assert.equal(h.pose.value, 'land')
      h.advance(320)
    }
    assert.equal(h.pose.value, shelf ? 'rest' : 'idle')
    h.advance(320)
    assert.equal(h.pose.value, 'lookUp')
    h.advance(320)
    assert.equal(h.pose.value, 'crouch')
    h.advance(256)
    assert.equal(h.pose.value, 'jump')
    h.advance(1200)
    assert.deepEqual(h.xy(), [860, 628])
    assert.equal(h.atHome.value, true)
    assert.equal(h.pose.value, 'idle')
    assert.equal(h.frames.size + h.timers.size, 0)
  }
})

test('四段流星光痕沿抛物线回采，间隔留白、远端变细变淡，帧率不影响落点', t => {
  const h = harness(t)
  const target = element(100, 400)
  h.shelves.push(target)
  const [startX] = h.xy()
  h.jumpToElement(target)
  const distance = Math.hypot(750, 300), duration = 210 + distance * .37
  h.frame(340)
  const [x, y] = h.xy()
  const trail = h.trail.value
  assert.equal(trail.length, 4)
  const replay = harness(t)
  replay.jumpToElement(target)
  let elapsed = 0
  for (const [i, point] of trail.entries()) {
    assert.ok(point.x > 0 && point.length > 8 * point.thickness && point.thickness > 0)
    assert.ok(point.opacity > 0 && point.opacity <= .2)
    if (!i) continue
    const prev = trail[i - 1]
    assert.ok(point.x > prev.x && point.opacity < prev.opacity && point.thickness < prev.thickness)
    assert.ok(Math.hypot(point.x - prev.x, point.y - prev.y) > (prev.length + point.length) / 2)
    assert.notEqual(point.angle, prev.angle)
  }
  // 按横向位置反推四个时刻，逐个对照实际狐狸的位置。
  for (const point of trail.toReversed()) {
    const time = (startX - (x + point.x * .8)) / 750 * duration
    replay.frame(time - elapsed)
    elapsed = time
    const [px, py] = replay.xy()
    assert.ok(Math.abs(x + point.x * .8 - px) < .001)
    assert.ok(Math.abs(y + point.y * .8 - py) < .001)
  }
  replay.frame(340 - elapsed)
  assert.deepEqual(replay.trail.value, trail)
  assert.equal(h.frames.size, 1)
  h.frame(duration - 340 - 12)
  assert.ok(h.trail.value[0].opacity < .03)
  h.frame(16)
  assert.equal(h.pose.value, 'land')
  assert.equal(h.trail.value.length, 0)
  assert.equal(h.frames.size, 0)
})

test('三维与兼容显示共用渐隐光痕，飞行中只绘制一只狐狸', async t => {
  const h = harness(t)
  h.jumpToElement(element(100, 400))
  h.frame(340)
  function draw(fallback, reduced = false) {
    const app = vue.createSSRApp({ render: renderFox, setup: () => ({
      pose: h.pose, facing: h.facing, trail: h.trail, perched: h.atHome, seasonal: false, follow: true, playful: true, reduced,
      streak: 'meteor', fallback, ready: !fallback, poster: 'kit-jump.webp',
    }) })
    return renderToString(app)
  }
  for (const fallback of [false, true]) {
    const html = await draw(fallback)
    assert.equal(html.match(/<canvas\b/g)?.length ?? 0, fallback ? 0 : 1)
    assert.equal(html.match(/<img\b/g)?.length ?? 0, fallback ? 1 : 0)
    if (fallback) assert.match(html, /src="kit-jump.webp"/)
    assert.doesNotMatch(html, /<use\b|<image\b/)
    assert.equal(html.match(/fill="url\(#meteor\)"/g)?.length, 4)
    assert.match(html, /<stop offset="1"[^>]*stop-opacity="0"/)
    assert.doesNotMatch(await draw(fallback, true), /jump-trail/)
  }
})

test('呼噜符号只在睡眠显示，复用胸腹呼气时刻，减少动态或唤醒立即收起', async t => {
  const h = harness(t)
  async function draw(reduced = false) {
    return renderToString(vue.createSSRApp({ render: renderFox, setup: () => ({
      ...timing, pose: h.pose, facing: h.facing, trail: h.trail, ready: true, fallback: false, reduced,
    }) }))
  }
  h.react('rest')
  assert.doesNotMatch(await draw(), /fox-snore/)
  h.react('sleep')
  h.advance(5000)
  const html = await draw()
  assert.equal(html.match(/>Z<\/span>/g)?.length, 3)
  assert.ok(html.includes('--exhale:' + timing.firstExhale + 's'))
  assert.ok(html.includes('--cycle:' + timing.sleepCycle + 's'))
  assert.doesNotMatch(await draw(true), /fox-snore/)
  h.document.dispatchEvent(new Event('keydown'))
  assert.equal(h.pose.value, 'wave')
  assert.doesNotMatch(await draw(), /fox-snore/)
})

test('拖动打断飞行或中途启用减少动态效果时清除光痕', async t => {
  const h = harness(t)
  h.jumpToElement(element(100, 5))
  h.frame(160)
  assert.ok(h.trail.value.length)
  h.pointer('pointerdown', 600, 450, 170)
  h.pointer('pointermove', 300, 130, 200)
  assert.equal(h.pose.value, 'drag')
  assert.equal(h.flight.value, undefined)
  assert.equal(h.trail.value.length, 0)
  h.pointer('pointerup', 300, 130, 310)
  h.frame(220)
  assert.ok(h.trail.value.length)
  h.options.reduced.value = true
  await vue.nextTick()
  assert.equal(h.flight.value, undefined)
  assert.equal(h.trail.value.length, 0)
  assert.equal(h.frames.size, 0)
})

test('短距离跳跃只显示放得下的光痕，不覆盖身体', t => {
  const h = harness(t)
  h.jumpToElement(element(736, 700))
  h.frame(175)
  assert.ok(h.trail.value.length > 0 && h.trail.value.length < 4)
  for (const point of h.trail.value) {
    assert.ok(Math.hypot(point.x, point.y) - point.length / 2 >= 40)
  }
})

test('关闭飞行后缩放换位，减少动态效果时立即吸附，不自动闲逛', async t => {
  const h = harness(t)
  h.options.flying.value = false
  const target = element(100, 400)
  h.shelves.push(target)
  h.jumpToElement(target)
  h.frame(100)
  assert.equal(h.pose.value, 'hide')
  assert.equal(h.trail.value.length, 0)
  assert.deepEqual(h.xy(), [860, 628])
  h.frame(110)
  assert.deepEqual(h.xy(), [110, 328])
  h.options.reduced.value = true
  await vue.nextTick()
  h.goHome()
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.frames.size, 0)
  assert.equal(h.timers.size, 0)
})

test('遮挡控件时原地让出点击，移开后可拖动，后台和停用时释放定时器及观察器', async t => {
  const h = harness(t)
  h.options.sleep.value = h.options.dodge.value = true
  await vue.nextTick()
  h.fire(75_000)
  assert.equal(h.pose.value, 'sleep')
  h.document.dispatchEvent(new Event('keydown'))
  assert.equal(h.pose.value, 'wave')
  h.shelves.push(Object.assign(element(810, 630, 150, 60), { control: true }))
  h.pet.dispatchEvent(Object.assign(new Event('mouseenter'), { clientX: 880, clientY: 666 }))
  h.fire(950)
  h.pet.dispatchEvent(new Event('mouseleave'))
  assert.equal(h.atHome.value, true)
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.style.value.pointerEvents, 'none')
  h.document.dispatchEvent(Object.assign(new Event('pointermove'), { clientX: 899, clientY: 671 }))
  assert.equal(h.style.value.pointerEvents, 'none')
  h.document.dispatchEvent(Object.assign(new Event('pointermove'), { clientX: 720, clientY: 671 }))
  assert.equal(h.style.value.pointerEvents, undefined)
  assert.equal(h.frames.size, 0)
  h.document.hidden = true
  h.document.dispatchEvent(new Event('visibilitychange'))
  assert.equal(h.frames.size + h.timers.size, 0)
  h.document.hidden = false
  h.document.dispatchEvent(new Event('visibilitychange'))
  h.pointer('pointerdown', 765, 758, 100)
  h.options.enabled.value = false
  await vue.nextTick()
  assert.equal(h.pet.captured, undefined)
  assert.equal(h.frames.size + h.timers.size, 0)
  assert.ok(h.observers.every(observer => !observer.nodes.size))
  assert.equal(h.style.value.visibility, 'hidden')
})

test('指针留在头顶时，持续抚摸推迟入睡，睡着后原地轻抚也能唤醒', async t => {
  const h = harness(t)
  h.options.sleep.value = true
  await vue.nextTick()
  h.pet.dispatchEvent(new Event('mouseenter'))
  const stroke = () => h.pet.dispatchEvent(Object.assign(new Event('pointermove'), {
    isPrimary: true, pointerType: 'mouse', buttons: 0,
  }))
  h.frame(74_900)
  stroke()
  h.frame(100)
  h.fire(75_000)
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.timers.size, 1)
  h.frame(74_900)
  h.fire(74_900)
  assert.equal(h.pose.value, 'sleep')
  stroke()
  assert.equal(h.pose.value, 'wave')
  h.fire(750)
  assert.equal(h.pose.value, 'idle')
  h.options.enabled.value = false
  await vue.nextTick()
  stroke()
  assert.equal(h.timers.size, 0)
})

test('长时间空闲、打盹和唤醒只在 Ask Kit 上沿活动，不扫描页面或跳到其他落点', async t => {
  const h = harness(t)
  h.document.querySelectorAll = () => assert.fail('空闲时不查找落点')
  h.advance(300_000)
  assert.equal(h.pose.value, 'idle')
  assert.equal(h.frames.size + h.timers.size, 0)
  h.options.sleep.value = true
  await vue.nextTick()
  h.advance(90_000)
  assert.equal(h.pose.value, 'sleep')
  assert.ok(h.atHome.value)
  assert.deepEqual(h.xy(), [860, 628])
  h.document.dispatchEvent(new Event('keydown'))
  assert.equal(h.pose.value, 'wave')
  h.advance(65_000)
  assert.equal(h.pose.value, 'idle')
  assert.ok(h.atHome.value)
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.frames.size, 0)
})

test('拖放归位前切到后台，回来后直接停在按钮上，不滞留页面', t => {
  const h = harness(t)
  h.shelves.push(element(230, 300, 550))
  h.pointer('pointerdown', 900, 664)
  h.pointer('pointermove', 410, 264)
  h.advance(480)
  h.pointer('pointerup', 410, 264)
  assert.equal(h.atHome.value, false)
  h.document.hidden = true
  h.document.dispatchEvent(new Event('visibilitychange'))
  h.document.hidden = false
  h.document.dispatchEvent(new Event('visibilitychange'))
  h.advance(60_000)
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.atHome.value, true)
  assert.equal(h.frames.size + h.timers.size, 0)
})

test('轻抚延后休眠，空闲计时到点还在引导飞跃时，等落稳再打盹', async t => {
  const h = harness(t)
  h.options.sleep.value = true
  await vue.nextTick()
  const previous = [...h.timers.keys()]
  h.pet.dispatchEvent(new Event('mouseenter'))
  assert.equal(h.timers.size, 1)
  assert.ok(previous.every(id => !h.timers.has(id)))
  h.jumpToElement(element(45, 220))
  h.fire(75_000)
  assert.equal(h.pose.value, 'jump')
  // 飞行经过静止指针时触发的进入事件不算用户唤醒。
  h.pet.dispatchEvent(new Event('mouseenter'))
  h.frame(900)
  assert.equal(h.pose.value, 'land')
  h.fire(320)
  assert.equal(h.pose.value, 'sleep')
  assert.equal(h.timers.size, 0)
  h.document.dispatchEvent(new Event('pointerdown'))
  assert.equal(h.pose.value, 'wave')
  h.fire(750)
  assert.equal(h.pose.value, 'rest')
})

test('首次展开和再次展开时，宿主重排不能抢在宠物蓄力前把它移到面板上沿', async t => {
  const h = harness(t), dock = h.dock(), start = h.xy()
  const dialog = element(562, 672, 388, 64)
  async function expand() {
    // 宿主先展开，再把新的停靠点传给宠物，两个组件在同一轮更新后同步位置。
    dock.open.value = true
    dock.dialog.value = dialog
    h.options.home.value = dialog
    h.options.pinned.value = true
    h.options.endInset.value = 64
    await vue.nextTick()
    await vue.nextTick()
    assert.deepEqual(h.xy(), start)
    assert.equal(h.pose.value, 'lookUp')
    assert.equal(h.style.value.pointerEvents, 'none')
  }
  await expand()
  h.advance(80)
  dialog.top = 280
  dialog.offsetHeight = 456
  h.observers.forEach(observer => { if (observer.nodes.has(dialog)) observer.fire() })
  await vue.nextTick()
  h.advance(400)
  assert.deepEqual(h.xy(), start)
  assert.equal(h.pose.value, 'crouch')
  h.advance(370)
  assert.equal(h.pose.value, 'jump')
  assert.ok(h.xy()[1] < start[1] && h.xy()[1] > 208)
  h.advance(1050)
  assert.deepEqual(h.xy(), [846, 208])
  assert.equal(h.pose.value, 'idle')
  dock.open.value = false
  await h.panel(false)
  h.advance(1000)
  assert.deepEqual(h.xy(), start)
  await expand()
  h.advance(1900)
  assert.deepEqual(h.xy(), [846, 208])
  assert.equal(h.style.value.pointerEvents, undefined)
})

test('拖动 Ask Kit 保持抓取偏移，不误开窗口，切换停靠边或重置时返回角落', async t => {
  const h = harness(t), dock = h.dock()
  const xy = () => [dock.launcherStyle.value.left, dock.launcherStyle.value.top]
  assert.deepEqual(xy(), ['882px', '746px'])
  dock.onLauncherDown({ pointerId: 1, button: 0, isPrimary: true, clientX: 912, clientY: 760 })
  h.pointer('pointermove', 280, 294, 60)
  h.pointer('pointerup', 280, 294, 100)
  assert.deepEqual(xy(), ['250px', '280px'])
  dock.onLauncherClick({ detail: 1, preventDefault() {} })
  assert.equal(h.clicks.length, 0)
  dock.onLauncherClick({ detail: 0 })
  assert.deepEqual(h.clicks, ['launcher'])
  dock.resetPosition()
  assert.deepEqual(xy(), ['882px', '746px'])
  dock.side.value = 'left'
  await vue.nextTick()
  assert.deepEqual(xy(), ['18px', '746px'])
})

test('拖动入口中断后保留最后的可见位置，迟到的松手和点击不回弹也不打开面板', t => {
  const h = harness(t), dock = h.dock()
  const xy = () => [dock.launcherStyle.value.left, dock.launcherStyle.value.top]
  const down = (clientX, clientY) => dock.onLauncherDown({ pointerId: 1, button: 0, isPrimary: true, clientX, clientY })
  down(912, 760)
  h.pointer('pointermove', 280, 294)
  h.launcher.dispatchEvent(Object.assign(new Event('lostpointercapture'), { pointerId: 1 }))
  h.pointer('pointerup', 912, 760)
  dock.onLauncherClick({ detail: 1, preventDefault() {} })
  assert.deepEqual(xy(), ['250px', '280px'])
  assert.equal(h.clicks.length, 0)
  assert.equal(h.launcher.captured, undefined)

  down(280, 294)
  h.pointer('pointermove', 430, 364)
  h.window.dispatchEvent(new Event('blur'))
  h.pointer('pointermove', 880, 700)
  assert.deepEqual(xy(), ['400px', '350px'])

  down(430, 364)
  h.pointer('pointermove', 1200, -100)
  h.pointer('pointercancel', 0, 0)
  h.window.innerWidth = 1400
  h.window.dispatchEvent(new Event('resize'))
  assert.deepEqual(xy(), ['892px', '80px'])
  down(922, 94)
  h.pointer('pointerup', 922, 94)
  dock.onLauncherClick({ detail: 1 })
  assert.deepEqual(h.clicks, ['launcher'])
})

test('入口轻触中断仍随停靠边定位，拖动中展开再收起面板则沿用新落点', async t => {
  const h = harness(t), dock = h.dock()
  const down = clientX => dock.onLauncherDown({ pointerId: 1, button: 0, isPrimary: true, clientX, clientY: 760 })
  down(912)
  h.pointer('pointermove', 914, 761)
  h.pointer('pointercancel', 0, 0)
  h.window.innerWidth += 100
  h.window.dispatchEvent(new Event('resize'))
  assert.equal(dock.launcherStyle.value.left, '982px')

  down(1012)
  h.pointer('pointermove', 280, 294)
  dock.dialog.value = element(0, 0, 388, 280)
  dock.open.value = true
  await vue.nextTick()
  assert.equal(h.launcher.captured, undefined)
  h.pointer('pointerup', 1012, 760)
  dock.open.value = false
  await vue.nextTick()
  assert.equal(dock.launcherStyle.value.left, '250px')
  assert.equal(dock.launcherStyle.value.top, '280px')
})

test('重新加载入口时按当前账号恢复落点，只在拖动结束时记录，切换停靠边或重置后清除', async t => {
  const h = harness(t), saved = new Map()
  h.window.sessionStorage = {
    getItem: key => saved.get(key), setItem: (key, value) => saved.set(key, value), removeItem: key => saved.delete(key),
  }
  const dock = h.dock()
  const drag = () => {
    dock.onLauncherDown({ pointerId: 1, button: 0, isPrimary: true, clientX: 912, clientY: 760 })
    h.pointer('pointermove', 550, 374)
    assert.equal(saved.size, 0)
    h.window.dispatchEvent(new Event('blur'))
  }
  drag()
  assert.equal(h.dock('two').launcherStyle.value.left, '882px')
  const restored = h.dock()
  assert.equal(restored.launcherStyle.value.left, '520px')
  assert.equal(restored.launcherStyle.value.top, '360px')
  h.window.innerWidth = 400
  h.window.dispatchEvent(new Event('resize'))
  assert.equal(h.dock().launcherStyle.value.left, '292px')
  restored.side.value = 'left'
  await vue.nextTick()
  assert.equal(saved.size, 0)
  assert.equal(restored.launcherStyle.value.left, '18px')
  h.window.innerWidth = 1000
  h.window.dispatchEvent(new Event('resize'))
  dock.resetPosition()
  drag()
  assert.equal(saved.size, 1)
  dock.resetPosition()
  assert.equal(h.dock().launcherStyle.value.left, '882px')
  assert.equal(saved.size, 0)
})

test('胶囊与窗口在手机、键盘弹出和内容高度变化时为狐狸保留空间', async t => {
  const h = harness(t)
  const viewport = h.window.visualViewport = Object.assign(new EventTarget(), { width: 375, height: 760 })
  const dock = h.dock()
  dock.onLauncherDown({ pointerId: 1, button: 0, isPrimary: true, clientX: 300, clientY: 720 })
  h.pointer('pointermove', -400, -200, 60)
  h.pointer('pointerup', -400, -200, 100)
  assert.equal(dock.launcherStyle.value.left, '8px')
  assert.equal(dock.launcherStyle.value.top, '80px')
  dock.dialog.value = element(0, 0, 351, 280)
  dock.open.value = true
  await vue.nextTick()
  const style = () => dock.dialogStyle.value
  assert.equal(style().left, '12px')
  assert.equal(style().bottom, '436px')
  // 按钮中心在 (58, 98)，相对面板左上角始终是 (46, 14)。
  assert.equal(style()['--kit-origin'], '46px calc(100% - 266px)')
  assert.ok(parseFloat(style()['--kit-exit-y']) < 0)
  assert.equal(dock.launcherStyle.value.visibility, 'hidden')
  dock.dialog.value.offsetHeight = 420
  h.observers.at(-1).fire()
  assert.equal(style().bottom, '296px')
  assert.equal(style()['--kit-origin'], '46px calc(100% - 406px)')
  viewport.height = 450
  viewport.dispatchEvent(new Event('resize'))
  assert.equal(style().bottom, '362px')
  assert.equal(style().maxHeight, '354px')
})
