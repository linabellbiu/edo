import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const png = () => new Blob([Uint8Array.of(137, 80, 78, 71, 13, 10, 26, 10)], { type: 'image/png' })
function fixture(t, overrides = {}) {
  const model = vue.ref(''), props = vue.reactive({ disabled: false })
  const events = [], draws = [], sizes = [1024 * 1024 + 1, 148]
  let closed = 0, stopped = 0, dispose
  const video = { videoWidth: 3840, videoHeight: 2160, play: async () => {} }
  const track = { stop() { stopped++ }, getSettings: () => ({ displaySurface: 'browser' }) }
  const stream = { getTracks: () => [track, { stop() { stopped++ } }], getVideoTracks: () => [track] }
  const canvas = {
    getContext: () => ({ fillRect() {}, drawImage(...args) { draws.push(args.slice(-2)) } }),
    toDataURL: mime => 'data:' + mime + ';base64,' + 'a'.repeat(sizes.shift() ?? 148),
  }
  const browser = {
    window: { clearTimeout, setTimeout },
    document: { createElement: tag => tag === 'video' ? video : canvas },
    navigator: { mediaDevices: { getDisplayMedia: async () => stream } },
    createImageBitmap: async () => ({ width: 1440, height: 2880, close() { closed++ } }),
    ...overrides,
  }
  const component = loadFrontend('../src/components/companion/KitAttachment.vue', {
    vue: { ...vue, useModel: () => model, onBeforeUnmount: fn => { dispose = fn } },
    'vue-i18n': { useI18n: () => ({ t: key => key }) },
  }, browser).default
  const scope = vue.effectScope()
  const state = scope.run(() => component.setup(props, { expose() {}, emit: (...args) => events.push(args) }))
  t.after(() => { dispose(); scope.stop() })
  return { state, props, model, events, draws, video, stream, track, dispose, closed: () => closed, stopped: () => stopped }
}

test('Kit preserves text paste and only consumes images when the composer is enabled', async t => {
  const f = fixture(t)
  let prevented = 0
  const paste = (...files) => f.state.paste({ clipboardData: { files, items: [] }, preventDefault() { prevented++ } })
  paste()
  f.props.disabled = true
  paste(png())
  assert.equal(prevented, 0)
  f.props.disabled = false
  paste(png())
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(prevented, 1)
  assert.equal(f.model.value, 'a'.repeat(148))
  assert.deepEqual(f.draws, [[960, 1920], [960, 1920]])
  assert.equal(f.closed(), 1)
  assert.deepEqual(f.events, [['attached']])
})

test('Kit rejects unsupported, mislabeled or oversized attachments before decode', async t => {
  const f = fixture(t)
  await f.state.attach(new Blob(['GIF89a'], { type: 'image/gif' }))
  await f.state.attach(new Blob(['GIF89a'], { type: 'image/jpeg' }))
  await f.state.attach({ type: 'image/webp', size: 12 * 1024 * 1024 + 1 })
  assert.deepEqual(f.events, Array(3).fill(['error', 'kit.imageError']))
  assert.equal(f.closed(), 0)
  assert.equal(f.model.value, '')
})

test('Kit releases late bitmaps without restoring an attachment after the panel is hidden', async t => {
  let resolveBitmap, closed = false
  const f = fixture(t, { createImageBitmap: () => new Promise(resolve => { resolveBitmap = resolve }) })
  const pending = f.state.attach(png())
  await new Promise(resolve => setImmediate(resolve))
  f.props.disabled = true
  resolveBitmap({ width: 800, height: 400, close() { closed = true } })
  await pending
  assert.equal(closed, true)
  assert.equal(f.model.value, '')
  assert.deepEqual(f.events, [])
})

test('Kit captures a single tab frame, closes all tracks, and rejects other surfaces', async t => {
  const f = fixture(t)
  await f.state.attach()
  assert.deepEqual(f.draws[0], [1920, 1080])
  assert.equal(f.video.srcObject, null)
  assert.equal(f.stopped(), 2)
  f.track.getSettings = () => ({ displaySurface: 'monitor' })
  await f.state.attach()
  assert.equal(f.stopped(), 4)
  assert.deepEqual(f.events, [['attached'], ['error', 'kit.captureError']])
})

test('Kit discards a late picker response after unmount and releases an interrupted stream', async t => {
  const late = fixture(t)
  const pending = late.state.attach()
  late.dispose()
  await pending
  assert.equal(late.stopped(), 2)
  assert.deepEqual(late.events, [])

  const active = fixture(t)
  active.video.play = () => new Promise(() => {})
  const inProgress = active.state.attach()
  await Promise.resolve()
  active.props.disabled = true
  await inProgress
  assert.equal(active.stopped(), 2)
  assert.equal(active.video.srcObject, null)
  assert.deepEqual(active.events, [])
})
