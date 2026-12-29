import { ShaderMaterial, Vector2, WebGLRenderTarget, type Camera, type Scene, type WebGLRenderer } from 'three'
import { FullScreenQuad } from 'three/addons/postprocessing/Pass.js'

// 画布对齐屏幕像素。小尺寸多采样，高倍缩放时限制离屏缓冲的尺寸。
export function foxResolution(cssWidth: number, cssHeight: number, pixelRatio: number) {
  const scale = Math.min(Math.max(1, pixelRatio), 640 / cssWidth, 704 / cssHeight)
  const width = Math.max(1, Math.round(cssWidth * scale))
  const height = Math.max(1, Math.round(cssHeight * scale))
  const grid = width <= 180 ? 3 : 2
  return { width, height, grid }
}

// 不累积历史帧。用同一帧的完整着色结果合成细毛，避免毛尖忽明忽暗或拖出重影。
export function createFoxPass(renderer: WebGLRenderer) {
  const target = new WebGLRenderTarget(1, 1)
  const step = new Vector2()
  const material = new ShaderMaterial({
    uniforms: { coat: { value: target.texture }, offset: { value: step } },
    depthTest: false, depthWrite: false, premultipliedAlpha: true,
    vertexShader: `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = vec4(position.xy, 0.0, 1.0);
      }`,
    fragmentShader: `
      varying vec2 vUv;
      uniform sampler2D coat;
      uniform vec2 offset;
      void main() {
        vec2 crossOffset = vec2(offset.x, -offset.y);
        vec4 c = 0.25 * (texture2D(coat, vUv + offset) + texture2D(coat, vUv - offset)
                       + texture2D(coat, vUv + crossOffset) + texture2D(coat, vUv - crossOffset));
        // 透明背景上的颜色已经乘过覆盖率。转到屏幕色域前先还原，避免浅色毛尖发黑或泛白。
        gl_FragColor = vec4(c.rgb / max(c.a, 0.00001), c.a);
        #include <colorspace_fragment>
        #include <premultiplied_alpha_fragment>
      }`,
  })
  const output = new FullScreenQuad(material)
  function resize(cssWidth: number, cssHeight: number, pixelRatio: number) {
    if (cssWidth <= 0 || cssHeight <= 0) return false
    const { width, height, grid } = foxResolution(cssWidth, cssHeight, pixelRatio)
    if (renderer.domElement.width === width && renderer.domElement.height === height && target.width === width * grid) return false
    renderer.setSize(width, height, false)
    target.setSize(width * grid, height * grid)
    // 四次双线性取样，中心权重大，外圈只覆盖毛尖。小画布用三倍网格保留眼睛高光。
    const radius = grid === 3 ? .78 : .72
    step.set(radius / target.width, radius / target.height)
    return true
  }
  function render(scene: Scene, camera: Camera) {
    renderer.setRenderTarget(target)
    renderer.render(scene, camera)
    renderer.setRenderTarget(null)
    output.render(renderer)
  }
  return { render, resize, dispose() { output.dispose(); material.dispose(); target.dispose() } }
}
