import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as three from 'three'
import { FullScreenQuad } from 'three/addons/postprocessing/Pass.js'
import { loadFrontend } from './acceptanceHarness.mjs'

const { createFoxPass, foxResolution } = loadFrontend('../packages/kit-pet/src/kitFoxPass.ts', {
  three, 'three/addons/postprocessing/Pass.js': { FullScreenQuad },
})

test('短绒按画布像素采样，限制高倍缩放占用，重复绘制复用离屏缓冲', () => {
  assert.deepEqual(foxResolution(137, 150, 1), { width: 137, height: 150, grid: 3 })
  assert.deepEqual(foxResolution(400, 440, 3), { width: 640, height: 704, grid: 2 })
  const targets = [], draws = []
  const renderer = {
    domElement: {}, setSize(width, height) { Object.assign(this.domElement, { width, height }) },
    setRenderTarget(target) { targets.push(target) }, render(object) { draws.push(object) },
  }
  const view = createFoxPass(renderer)
  assert.equal(view.resize(0, 0, 1), false)
  assert.equal(view.resize(137, 150.5, 2), true)
  assert.equal(view.resize(137, 150.5, 2), false)
  assert.deepEqual(renderer.domElement, { width: 274, height: 301 })
  const scene = new three.Scene(), camera = new three.OrthographicCamera()
  view.render(scene, camera)
  view.render(scene, camera)
  const target = targets[0]
  assert.equal(target.width, 548)
  assert.equal(target.height, 602)
  assert.deepEqual(targets, [target, null, target, null])
  assert.equal(draws[0], scene)
  assert.equal(draws[1].material.uniforms.coat.value, target.texture)
  let released = 0
  for (const resource of [target, draws[1].material]) resource.addEventListener('dispose', () => ++released)
  view.dispose()
  assert.equal(released, 2)
})

test('接触影跟随前爪和尾部高度，抬爪单独淡出，不增加绘制次数', () => {
  const camera = new three.OrthographicCamera(-3, 3, 5.1, -1.5, .1, 30)
  const scene = new three.Scene()
  const bone = (x, y) => {
    const b = new three.Bone()
    b.position.set(x, y, 0)
    scene.add(b)
    return b
  }
  const contacts = {
    front: [bone(-.5, 0), bone(.3, .15)], rear: [bone(-.8, .16), bone(.7, .16)], tail: bone(1.3, 1.5),
  }
  const draws = []
  const pass = createFoxPass({ setRenderTarget() {}, render(o) { o.updateMatrixWorld(); draws.push(o) } })
  pass.render(scene, camera, contacts)
  const { grounded, front, rear, tail } = draws[1].material.uniforms
  assert.ok(grounded.value && front.value[0].y < front.value[1].y)
  assert.equal(front.value[0].z, 1)
  assert.equal(tail.value.z, 0)
  contacts.front[0].position.y = .34
  pass.render(scene, camera, contacts)
  assert.ok(front.value[0].z > 0 && front.value[0].z < 1)
  contacts.front[0].position.y = 1
  contacts.tail.position.y = .58
  pass.render(scene, camera, contacts)
  assert.equal(front.value[0].z, 0)
  assert.equal(front.value[1].z, 1)
  assert.equal(rear.value[0].z, 1)
  assert.equal(tail.value.z, 1)
  pass.render(scene, camera)
  assert.equal(grounded.value, false)
  assert.equal(draws.length, 8)
  pass.dispose()
})

test('静坐和熟睡降频，高刷屏连续摆尾，起跳立即唤醒，隐藏、丢失上下文和卸载后停绘', async () => {
  let now = 0, id = 0, draws = 0, releases = 0
  let fps = 20, shadow
  const contacts = {}
  const frames = new Map(), timers = new Map(), visible = []
  const document = Object.assign(new EventTarget(), { hidden: false })
  const window = Object.assign(new EventTarget(), {
    setTimeout(fn, delay) { timers.set(++id, { fn, due: now + delay }); return id },
  })
  const canvas = Object.assign(new EventTarget(), { getContext: () => ({}), clientWidth: 137, clientHeight: 150 })
  const globals = {
    window, document, clearTimeout: key => timers.delete(key),
    requestAnimationFrame(fn) { frames.set(++id, fn); return id }, cancelAnimationFrame: key => frames.delete(key),
    ResizeObserver: class { observe() {} disconnect() { ++releases } },
    fetch: async () => ({ ok: true, arrayBuffer: async () => new ArrayBuffer(0) }),
  }
  const { mountKitFox } = loadFrontend('../packages/kit-pet/src/kitFoxRenderer.ts', {
    three: { ...three, WebGLRenderer: class { dispose() { ++releases } forceContextLoss() { ++releases } } },
    'three/addons/loaders/GLTFLoader.js': { GLTFLoader: class {
      setMeshoptDecoder() { return this }
      async parseAsync() { return {} }
    } },
    './kitFoxModel': { createKitFox: () => ({
      root: new three.Group(), head: new three.Group(), contacts, update: () => fps, dispose() { ++releases },
    }) },
    './kitFoxPass': { createFoxPass: () => ({
      resize() {}, render(scene, camera, support) { shadow = support; ++draws }, dispose() { ++releases },
    }) },
    './kitFoxRig': { createFoxCamera: () => new three.OrthographicCamera() },
    './kitFoxIdle': loadFrontend('../packages/kit-pet/src/kitFoxIdle.ts'),
  }, globals)
  const options = { pose: 'idle', reduced: false }
  const controller = new AbortController()
  const view = await mountKitFox(canvas, options, controller.signal, v => visible.push(v))
  function tick(count, hz = 60) {
    const before = draws
    for (let i = 0; i < count; ++i) {
      now += 1000 / hz
      for (const [key, timer] of timers) if (timer.due <= now && timers.delete(key)) timer.fn()
      for (const [key, fn] of [...frames]) if (frames.delete(key)) fn(now)
    }
    return draws - before
  }
  assert.equal(tick(60), 20)
  assert.deepEqual(visible, [true])
  assert.equal(shadow, contacts)
  fps = 60
  assert.equal(tick(60), 60)
  assert.equal(tick(90, 90), 60)
  assert.equal(tick(120, 120), 60)
  assert.equal(tick(144, 144), 60)
  now += 450
  assert.equal(tick(2, 120), 1, '长帧后不追绘错过的动作')
  options.pose = 'drag'
  view.request()
  assert.equal(tick(1), 1)
  assert.equal(shadow, undefined)
  options.pose = 'jump'
  view.request()
  assert.equal(tick(60), 60)
  assert.equal(shadow, undefined)
  options.pose = 'sleep'
  fps = 10
  view.request()
  tick(180)
  assert.equal(tick(60), 10)
  assert.equal(shadow, contacts)
  assert.equal(tick(1), 1)
  assert.equal(timers.size, 1)
  assert.equal(frames.size, 0)
  options.pose = 'jump'
  fps = 60
  view.request()
  assert.equal(timers.size, 0)
  assert.equal(tick(1), 1)
  assert.equal(shadow, undefined)
  document.hidden = true
  document.dispatchEvent(new Event('visibilitychange'))
  view.request()
  assert.equal(frames.size + timers.size, 0)
  assert.equal(tick(60), 0)
  document.hidden = false
  document.dispatchEvent(new Event('visibilitychange'))
  assert.equal(tick(1), 1)
  canvas.dispatchEvent(new Event('webglcontextlost'))
  assert.equal(tick(60), 0)
  options.reduced = true
  canvas.dispatchEvent(new Event('webglcontextrestored'))
  assert.equal(tick(60), 1)
  assert.deepEqual(visible, [true, false, true])
  controller.abort()
  assert.equal(releases, 5)
  view.dispose()
  view.request()
  document.dispatchEvent(new Event('visibilitychange'))
  assert.equal(tick(60), 0)
  assert.equal(releases, 5)
})
