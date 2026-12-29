import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as three from 'three'
import { FullScreenQuad } from 'three/addons/postprocessing/Pass.js'
import { loadFrontend } from './acceptanceHarness.mjs'

const { createFoxPass, foxResolution } = loadFrontend('../src/components/companion/kitFoxPass.ts', {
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

test('静坐和熟睡降频，起跳立即唤醒，隐藏页面、丢失上下文和卸载后都停绘', async () => {
  let now = 0, id = 0, draws = 0, releases = 0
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
  const { mountKitFox } = loadFrontend('../src/components/companion/kitFoxRenderer.ts', {
    three: { ...three, WebGLRenderer: class { dispose() { ++releases } forceContextLoss() { ++releases } } },
    'three/addons/loaders/GLTFLoader.js': { GLTFLoader: class {
      setMeshoptDecoder() { return this }
      async parseAsync() { return {} }
    } },
    './kitFoxModel': { createKitFox: () => ({
      root: new three.Group(), head: new three.Group(), update: () => false, dispose() { ++releases },
    }) },
    './kitFoxPass': { createFoxPass: () => ({ resize() {}, render() { ++draws }, dispose() { ++releases } }) },
    './kitFoxRig': { createFoxCamera: () => new three.OrthographicCamera() },
    './kitFoxIdle': loadFrontend('../src/components/companion/kitFoxIdle.ts'),
  }, globals)
  const options = { pose: 'idle', reduced: false }
  const view = await mountKitFox(canvas, options, new AbortController().signal, v => visible.push(v))
  function tick(count) {
    const before = draws
    for (let i = 0; i < count; ++i) {
      now += 1000 / 60
      for (const [key, timer] of timers) if (timer.due <= now && timers.delete(key)) timer.fn()
      for (const [key, fn] of [...frames]) if (frames.delete(key)) fn(now)
    }
    return draws - before
  }
  assert.equal(tick(60), 20)
  assert.deepEqual(visible, [true])
  options.pose = 'jump'
  view.request()
  assert.equal(tick(60), 60)
  options.pose = 'sleep'
  view.request()
  tick(180)
  assert.equal(tick(60), 10)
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
  view.dispose()
  document.dispatchEvent(new Event('visibilitychange'))
  assert.equal(tick(60), 0)
  assert.equal(releases, 5)
})
