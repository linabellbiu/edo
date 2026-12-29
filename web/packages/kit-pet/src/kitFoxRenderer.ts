import { Color, DirectionalLight, HemisphereLight, Scene, Vector3, WebGLRenderer } from 'three'
import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js'
import { MeshoptDecoder } from 'three/addons/libs/meshopt_decoder.module.js'
import foxUrl from './assets/kit.glb?url'
import { createKitFox } from './kitFoxModel'
import { createFoxPass } from './kitFoxPass'
import { createFoxCamera, releaseFox } from './kitFoxRig'
import { createFoxPointer } from './kitFoxIdle'
import type { FoxFlight, Pose } from './types'
export type { FoxFlight, Pose } from './types'

export interface FoxOptions {
  pose: Pose
  facing: 'left' | 'right'
  swing?: number
  flight?: FoxFlight
  perched?: boolean
  seasonal: boolean
  reduced: boolean
  follow?: boolean
  playful?: boolean
}

export async function mountKitFox(canvas: HTMLCanvasElement, options: FoxOptions, signal = new AbortController().signal,
  show: (visible: boolean) => void = () => {}) {
  signal.throwIfAborted()
  const context = canvas.getContext('webgl2', { alpha: true, antialias: false, powerPreference: 'low-power' })
  if (!context) return
  const response = await fetch(foxUrl, { signal })
  if (!response.ok) throw new Error(`Kit GLB HTTP ${response.status}`)
  const loader = new GLTFLoader().setMeshoptDecoder(MeshoptDecoder)
  const asset = await loader.parseAsync(await response.arrayBuffer(), '')
  try {
    signal.throwIfAborted()
    return start(canvas, context, options, createKitFox(asset), signal, show)
  } catch (error) {
    releaseFox(asset.scene)
    throw error
  }
}

function start(canvas: HTMLCanvasElement, context: WebGL2RenderingContext, options: FoxOptions,
  model: ReturnType<typeof createKitFox>, signal: AbortSignal, show: (visible: boolean) => void) {
  const renderer = new WebGLRenderer({ canvas, context, alpha: true })
  const pass = createFoxPass(renderer)
  const scene = new Scene()
  const camera = createFoxCamera()
  const sun = new DirectionalLight(0xfff7ee, 2.32), rim = new DirectionalLight(0xffe0bc, 2.75)
  sun.position.set(-3, 4, 4)
  rim.position.set(3, 4, -5)
  scene.add(model.root, sun, rim, new HemisphereLight(new Color('#fffaff'), new Color('#ffdfd3'), 1.86))
  const pointer = createFoxPointer(), face = new Vector3()
  let frame = 0, timer = 0, lastTime = 0, nextTime = 0, lost = false, shown = false
  let width = canvas.clientWidth, height = canvas.clientHeight, disposed = false
  function fit() {
    if (pass.resize(width, height, window.devicePixelRatio || 1)) request()
  }
  const resize = new ResizeObserver(([entry]) => {
    width = entry.contentRect.width
    height = entry.contentRect.height
    fit()
  })
  function request() {
    if (timer) { clearTimeout(timer); timer = 0 }
    nextTime = 0
    schedule()
  }
  function schedule() {
    if (!disposed && !frame && !document.hidden && !lost) frame = requestAnimationFrame(render)
  }
  function render(now: number) {
    frame = timer = 0
    if (disposed || document.hidden || lost) return
    if (now + 3 < nextTime) { schedule(); return }
    const { pose, facing, seasonal, reduced, follow, playful } = options
    const dt = lastTime ? now - lastTime : 0
    lastTime = now
    const { x, y, near, pet } = pointer.sample(now, !!follow && !reduced, !!playful && !reduced)
    const fps = model.update(pose, facing, seasonal, reduced, x, y, dt / 1000, near, pet, options.perched, options)
    pass.render(scene, camera, pose === 'jump' || pose === 'drag' ? undefined : model.contacts)
    if (!shown) { shown = true; show(true) }
    if (disposed) return
    // 直接取这一帧头部投影。俯身、转向、趴下时，抚摸区域也跟着移动。
    face.setFromMatrixPosition(model.head.matrixWorld).project(camera)
    if (reduced) return
    // 沿用计划时刻，避免高刷屏逐帧丢掉余量。错过整帧时跳过积压，按真实时间更新姿势。
    const interval = 1000 / fps
    nextTime = (nextTime && now - nextTime < interval ? nextTime : now) + interval
    // 慢摆也跟随屏幕刷新，避免定时器合并引起长停顿。仅熟睡时用定时器减少唤醒。
    if (fps === 10) timer = window.setTimeout(schedule, Math.max(0, nextTime - now - 20))
    else schedule()
  }
  function look(event: PointerEvent) {
    if ((!options.follow && !options.playful) || options.reduced || document.hidden || event.pointerType === 'touch') return
    const bounds = canvas.getBoundingClientRect()
    if (!bounds.width) return
    const dx = event.clientX - bounds.left - bounds.width * (1 + face.x) / 2
    const dy = event.clientY - bounds.top - bounds.height * (1 - face.y) / 2
    const width = bounds.width / 1.5
    const playful = !!options.playful && !event.buttons && (options.pose === 'idle' || options.pose === 'rest')
    pointer.move(dx / width, dy / width, performance.now(), playful)
  }
  function reset() { pointer.reset() }
  function pause() {
    clearTimeout(timer)
    cancelAnimationFrame(frame)
    timer = frame = 0
    lastTime = nextTime = 0
    reset()
  }
  function visibility() { if (document.hidden) pause(); else request() }
  function onLost() { lost = true; shown = false; show(false); pause() }
  function onRestored() { lost = false; request() }
  document.addEventListener('pointermove', look, { passive: true })
  document.addEventListener('pointerleave', reset)
  window.addEventListener('blur', reset)
  window.addEventListener('resize', fit)
  document.addEventListener('visibilitychange', visibility)
  canvas.addEventListener('webglcontextlost', onLost)
  canvas.addEventListener('webglcontextrestored', onRestored)
  signal.addEventListener('abort', dispose, { once: true })
  resize.observe(canvas)
  fit()
  request()
  function dispose() {
    if (disposed) return
    disposed = true
    signal.removeEventListener('abort', dispose)
    pause()
    resize.disconnect()
    document.removeEventListener('pointermove', look)
    document.removeEventListener('pointerleave', reset)
    window.removeEventListener('blur', reset)
    window.removeEventListener('resize', fit)
    document.removeEventListener('visibilitychange', visibility)
    canvas.removeEventListener('webglcontextlost', onLost)
    canvas.removeEventListener('webglcontextrestored', onRestored)
    model.dispose()
    pass.dispose()
    renderer.dispose()
    renderer.forceContextLoss()
  }
  return { request, dispose }
}
