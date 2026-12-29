import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { parse } from '@vue/compiler-sfc'
import * as vue from 'vue'
import { renderToString } from 'vue/server-renderer'
import { loadFrontend } from './acceptanceHarness.mjs'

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
    setTimeout(fn, delay) { timers.set(++id, { fn, delay }); return id },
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
  const modules = { vue, './kitPointer': loadFrontend('../src/components/companion/kitPointer.ts', {}, globals) }
  const { useKitMotion } = loadFrontend('../src/components/companion/useKitMotion.ts', modules, globals)
  const scope = vue.effectScope()
  const options = { pet: vue.shallowRef(pet), home: vue.shallowRef(launcher), enabled: vue.ref(true),
    reduced: vue.ref(false), roam: vue.ref(false), sleep: vue.ref(false), flying: vue.ref(true),
    dodge: vue.ref(false), routeKey: vue.ref('/hosts'), onClick: e => clicks.push(e) }
  const state = scope.run(() => useKitMotion(options))
  t.after(() => scope.stop())
  function frame(ms = 16) {
    now += ms
    for (const [key, fn] of [...frames]) if (frames.delete(key)) fn(now)
  }
  function fire(delay) {
    const [key, value] = [...timers].find(([, t]) => t.delay === delay) ?? []
    assert.ok(value, `missing timer ${delay}`)
    timers.delete(key)
    value.fn()
  }
  function pointer(type, x, y, time, pointerId = 1) {
    const e = Object.assign(new Event(type), { pointerId, isPrimary: true, button: 0, clientX: x, clientY: y })
    Object.defineProperty(e, 'timeStamp', { value: time })
    if (type === 'pointerdown') state.onPointerDown(e)
    else window.dispatchEvent(e)
  }
  function xy() {
    return state.style.value.transform.match(/translate3d\(([-\d.]+)px,([-\d.]+)px/).slice(1).map(Number)
  }
  function dock() {
    const { useKitDock } = loadFrontend('../src/components/companion/useKitDock.ts', modules, globals)
    const data = { launcher: options.home, dialog: vue.shallowRef(), open: vue.ref(false), height: vue.ref(72),
      side: vue.ref('right'), syncPosition: state.syncPosition, onClick: () => clicks.push('launcher') }
    return { ...data, ...scope.run(() => useKitDock(data)) }
  }
  return { ...state, options, launcher, pet, frame, fire, pointer, xy, frames, timers, observers, window, document, shelves, clicks, dock }
}

test('胶囊和对话框上沿随尺寸、位置和路由变化，顶部引导不遮住控件', async t => {
  const h = harness(t)
  assert.deepEqual(h.xy(), [860, 628])
  h.options.reduced.value = true
  h.pet.offsetHeight = 90
  h.pet.offsetWidth = 100
  h.observers[0].fire()
  h.frame()
  assert.deepEqual(h.xy(), [850, 610])
  h.options.home.value = element(500, 150, 400, 600)
  await vue.nextTick()
  assert.deepEqual(h.xy(), [786, 60])
  h.options.home.value.left -= 100
  h.syncPosition()
  assert.deepEqual(h.xy(), [686, 60])
  h.jumpToElement(element(60, 5, 150, 40))
  assert.deepEqual(h.xy(), [85, 45])
  assert.equal(h.atHome.value, false)
  h.options.routeKey.value = '/projects'
  await vue.nextTick()
  assert.equal(h.atHome.value, true)
  assert.deepEqual(h.xy(), [686, 60])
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
  h.pointer('pointerdown', 900, 664, 0)
  assert.equal(h.pet.captured, 1)
  h.pointer('pointermove', 100, 250, 30, 2)
  assert.equal(h.dragging.value, false)
  h.pointer('pointermove', 410, 266, 300)
  assert.equal(h.pose.value, 'drag')
  h.pointer('pointerup', 410, 266, 500)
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
  h.pointer('pointerup', 520, 420, 330)
  assert.equal(h.pose.value, 'jump')
  h.frame(120)
  const [x, y] = h.xy()
  assert.ok(x < 480 && y < 384)
  h.frame(1600)
  assert.deepEqual(h.xy(), [0, 722])
  h.pointer('pointerdown', 40, 748, 2000)
  h.pointer('pointermove', -800, -500, 2100)
  assert.deepEqual(h.xy(), [0, 0])
  h.pointer('pointercancel', -800, -500, 2120)
  h.frame(900)
  assert.deepEqual(h.xy(), [0, 722])
  assert.equal(h.dragging.value, false)
  assert.equal(h.clicks.length, 0)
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
  const template = name => {
    const file = new URL(`../src/components/companion/${name}.vue`, import.meta.url)
    return vue.compile(parse(readFileSync(file, 'utf8')).descriptor.template.content)
  }
  const render = template('KitFox')
  const fox = loadFrontend('../src/components/companion/KitFoxFallback.vue', { vue }).default
  const fallbackModel = { ...fox, render: template('KitFoxFallback'), setup: (props, ctx) => ({ ...fox.setup(props, ctx) }) }
  function draw(fallback, reduced = false) {
    const app = vue.createSSRApp({ render, setup: () => ({
      pose: h.pose, facing: h.facing, trail: h.trail, perched: h.atHome, seasonal: false, follow: true, playful: true, reduced,
      streak: 'meteor', fallback, ready: !fallback,
    }) })
    app.component('KitFoxFallback', fallbackModel)
    return renderToString(app)
  }
  for (const fallback of [false, true]) {
    const html = await draw(fallback)
    assert.equal(html.match(/<canvas\b/g)?.length ?? 0, fallback ? 0 : 1)
    assert.equal(html.match(/<g class="body"/g)?.length ?? 0, fallback ? 1 : 0)
    assert.doesNotMatch(html, /<use\b|<image\b/)
    assert.equal(html.match(/fill="url\(#meteor\)"/g)?.length, 4)
    assert.match(html, /<stop offset="1"[^>]*stop-opacity="0"/)
    assert.doesNotMatch(await draw(fallback, true), /jump-trail/)
  }
})

test('拖动打断飞行或中途启用减少动态效果时清除光痕', async t => {
  const h = harness(t)
  h.jumpToElement(element(100, 5))
  h.frame(160)
  assert.ok(h.trail.value.length)
  h.pointer('pointerdown', 600, 450, 170)
  h.pointer('pointermove', 300, 130, 200)
  assert.equal(h.pose.value, 'drag')
  assert.equal(h.trail.value.length, 0)
  h.pointer('pointerup', 300, 130, 310)
  h.frame(220)
  assert.ok(h.trail.value.length)
  h.options.reduced.value = true
  await vue.nextTick()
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
  h.options.roam.value = true
  await vue.nextTick()
  h.goHome()
  assert.deepEqual(h.xy(), [860, 628])
  assert.equal(h.frames.size, 0)
  assert.equal(h.timers.size, 0)
})

test('遮挡控件时延迟让开，空闲后休眠，恢复输入唤醒；后台和停用时释放定时器及观察器', async t => {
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
  assert.equal(h.atHome.value, false)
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

test('回到入口后留出坐姿互动时间，离开时按落点选择支撑面', async t => {
  const h = harness(t)
  h.options.roam.value = true
  await vue.nextTick()
  const next = () => [...h.timers.values()][0].delay
  assert.ok(h.atHome.value && next() >= 22_000)
  h.fire(next())
  assert.equal(h.pose.value, 'jump')
  assert.equal(h.atHome.value, false)
  h.frame(950)
  h.fire(320)
  assert.equal(h.pose.value, 'idle')
  assert.ok(next() <= 16_000)
  h.goHome()
  h.frame(950)
  h.fire(320)
  assert.ok(h.atHome.value && next() >= 22_000)
})

test('轻抚后暂停闲逛，空闲计时到点还在飞跃时，等落稳再打盹', async t => {
  const h = harness(t)
  h.options.roam.value = h.options.sleep.value = true
  await vue.nextTick()
  const previous = [...h.timers.keys()]
  h.pet.dispatchEvent(new Event('mouseenter'))
  assert.equal(h.timers.size, 2)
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
  assert.equal(dock.launcherStyle.value.visibility, 'hidden')
  dock.dialog.value.offsetHeight = 420
  h.observers.at(-1).fire()
  assert.equal(style().bottom, '296px')
  viewport.height = 450
  viewport.dispatchEvent(new Event('resize'))
  assert.equal(style().bottom, '362px')
  assert.equal(style().maxHeight, '354px')
})
