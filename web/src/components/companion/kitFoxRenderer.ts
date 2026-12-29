import { Color, DirectionalLight, HemisphereLight, OrthographicCamera, Scene, WebGLRenderer } from 'three'
import { createKitFox } from './kitFoxModel'
import type { Pose } from './useKitMotion'

export interface FoxOptions {
  pose: Pose
  facing: 'left' | 'right'
  seasonal: boolean
  reduced: boolean
  follow?: boolean
}

export function mountKitFox(canvas: HTMLCanvasElement, ghosts: HTMLCanvasElement[], options: FoxOptions) {
  const context = canvas.getContext('webgl2', { alpha: true, antialias: true, powerPreference: 'low-power' })
  if (!context) return
  const renderer = new WebGLRenderer({ canvas, context, alpha: true, antialias: true })
  const scene = new Scene()
  // 画布为实际点击区的 1.5 倍，给侧身飞扑和尾巴留出空间。
  const camera = new OrthographicCamera(-3, 3, 4.5, -.9, .1, 30)
  camera.position.set(0, .85, 9)
  camera.rotation.x = -.096
  const model = createKitFox()
  const sun = new DirectionalLight(0xfff7ee, 2.05), rim = new DirectionalLight(0xffdfad, 2.5)
  sun.position.set(-3, 6, 5)
  rim.position.set(3, 4, -5)
  scene.add(model.root, sun, rim, new HemisphereLight(new Color('#fffaff'), new Color('#ffdfd3'), 2.03))
  const copies = ghosts.map(item => item.getContext('2d'))
  let x = 0, y = 0, frame = 0, lastTime = 0, lost = false
  const resize = new ResizeObserver(() => {
    const width = Math.min(336, Math.round(canvas.clientWidth * Math.max(2, devicePixelRatio)))
    if (!width || canvas.width === width) return
    renderer.setSize(width, Math.round(width * .9), false)
    for (const item of ghosts) { item.width = width; item.height = canvas.height }
    request()
  })
  function request() {
    if (!frame && !document.hidden && !lost) frame = requestAnimationFrame(render)
  }
  function render(now: number) {
    frame = 0
    if (document.hidden || lost) return
    const { pose, facing, seasonal, reduced, follow } = options
    const dt = now - lastTime
    const fps = pose === 'sleep' ? 12 : pose === 'idle' || pose === 'rest' ? 30 : 60
    if (!reduced && dt < 1000 / fps - 1) { request(); return }
    lastTime = now
    model.update(pose, facing, seasonal, reduced, follow && !reduced ? x : 0, follow && !reduced ? y : 0, dt / 1000)
    renderer.render(scene, camera)
    // 共享一次渲染，直接在合成前复制透明帧。无需额外 WebGL 上下文或像素回读。
    if (!reduced && pose === 'jump') {
      for (const copy of copies) {
        if (!copy) continue
        copy.globalCompositeOperation = 'copy'
        copy.drawImage(canvas, 0, 0)
      }
    }
    if (!reduced) request()
  }
  function look(event: PointerEvent) {
    if (!options.follow || options.reduced || document.hidden || event.pointerType === 'touch') return
    const bounds = canvas.getBoundingClientRect()
    const dx = event.clientX - bounds.left - bounds.width / 2, dy = event.clientY - bounds.top - bounds.height * .42
    const length = Math.max(130, Math.hypot(dx, dy))
    x = dx / length; y = dy / length
  }
  function reset() { x = y = 0 }
  function pause() { cancelAnimationFrame(frame); frame = 0; reset() }
  function visibility() { if (document.hidden) pause(); else request() }
  function onLost() { lost = true; pause() }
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
