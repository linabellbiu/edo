import { Color, DirectionalLight, HemisphereLight, Scene, Vector3, WebGLRenderer } from 'three'
import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js'
import { MeshoptDecoder } from 'three/addons/libs/meshopt_decoder.module.js'
import foxUrl from './kit/kit.glb?url'
import { createKitFox } from './kitFoxModel'
import { createFoxCamera, releaseFox } from './kitFoxRig'
import { createFoxPointer } from './kitFoxIdle'
import type { Pose } from './useKitMotion'

export interface FoxOptions {
  pose: Pose
  facing: 'left' | 'right'
  swing?: number
  upright?: number
  perched?: boolean
  seasonal: boolean
  reduced: boolean
  follow?: boolean
  playful?: boolean
}

export async function mountKitFox(canvas: HTMLCanvasElement, options: FoxOptions, signal: AbortSignal,
  show: (visible: boolean) => void) {
  const context = canvas.getContext('webgl2', { alpha: true, antialias: true, powerPreference: 'low-power' })
  if (!context) return
  const response = await fetch(foxUrl, { signal })
  if (!response.ok) throw new Error(`Kit GLB HTTP ${response.status}`)
  const loader = new GLTFLoader().setMeshoptDecoder(MeshoptDecoder)
  const asset = await loader.parseAsync(await response.arrayBuffer(), '')
  try {
    signal.throwIfAborted()
    return start(canvas, context, options, createKitFox(asset), show)
  } catch (error) {
    releaseFox(asset.scene)
    throw error
  }
}

function start(canvas: HTMLCanvasElement, context: WebGL2RenderingContext, options: FoxOptions,
  model: ReturnType<typeof createKitFox>, show: (visible: boolean) => void) {
  const renderer = new WebGLRenderer({ canvas, context, alpha: true, antialias: true })
  const scene = new Scene()
  const camera = createFoxCamera()
  const sun = new DirectionalLight(0xfff7ee, 2.32), rim = new DirectionalLight(0xffe0bc, 2.75)
  sun.position.set(-3, 4, 4)
  rim.position.set(3, 4, -5)
  scene.add(model.root, sun, rim, new HemisphereLight(new Color('#fffaff'), new Color('#ffdfd3'), 1.86))
  const pointer = createFoxPointer(), face = new Vector3()
  let frame = 0, lastTime = 0, sleepingSince = 0, lost = false, shown = false
  const resize = new ResizeObserver(() => {
    const width = Math.min(336, Math.round(canvas.clientWidth * Math.max(2, devicePixelRatio)))
    if (!width || canvas.width === width) return
    renderer.setSize(width, Math.round(width * 1.1), false)
    request()
  })
  function request() {
    if (!frame && !document.hidden && !lost) frame = requestAnimationFrame(render)
  }
  function render(now: number) {
    frame = 0
    if (document.hidden || lost) return
    const { pose, facing, seasonal, reduced, follow, playful } = options
    const dt = now - lastTime
    sleepingSince = pose === 'sleep' ? sleepingSince || now : 0
    // 哈欠和趴下要连贯，睡稳后再降低帧率。
    const asleep = sleepingSince && now - sleepingSince > 2300
    const fps = asleep ? 12 : pose === 'idle' || pose === 'rest' || pose === 'sleep' ? 30 : 60
    if (!reduced && dt < 1000 / fps - 1) { request(); return }
    lastTime = now
    const { x, y, near, pet } = pointer.sample(now, !!follow && !reduced, !!playful && !reduced)
    model.update(pose, facing, seasonal, reduced, x, y, dt / 1000, near, pet, options.perched, options)
    renderer.render(scene, camera)
    if (!shown) { shown = true; show(true) }
    // 直接取这一帧头部投影。俯身、转向、趴下时，抚摸区域也跟着移动。
    face.setFromMatrixPosition(model.head.matrixWorld).project(camera)
    if (!reduced) request()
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
  function pause() { cancelAnimationFrame(frame); frame = 0; reset() }
  function visibility() { if (document.hidden) pause(); else request() }
  function onLost() { lost = true; shown = false; show(false); pause() }
  function onRestored() { lost = false; request() }
  document.addEventListener('pointermove', look, { passive: true })
  document.addEventListener('pointerleave', reset)
  window.addEventListener('blur', reset)
  document.addEventListener('visibilitychange', visibility)
  canvas.addEventListener('webglcontextlost', onLost)
  canvas.addEventListener('webglcontextrestored', onRestored)
  resize.observe(canvas)
  request()
  return { request, dispose() {
    pause()
    resize.disconnect()
    document.removeEventListener('pointermove', look)
    document.removeEventListener('pointerleave', reset)
    window.removeEventListener('blur', reset)
    document.removeEventListener('visibilitychange', visibility)
    canvas.removeEventListener('webglcontextlost', onLost)
    canvas.removeEventListener('webglcontextrestored', onRestored)
    model.dispose()
    renderer.dispose()
    renderer.forceContextLoss()
  } }
}
