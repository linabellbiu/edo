import { MathUtils, ShaderMaterial, Vector2, Vector3, WebGLRenderTarget, type Bone, type Camera, type Scene, type WebGLRenderer } from 'three'
import { FullScreenQuad } from 'three/addons/postprocessing/Pass.js'
import type { createKitFox } from './kitFoxModel'

// 画布对齐屏幕像素。小尺寸多采样，高倍缩放时限制离屏缓冲的尺寸。
export function foxResolution(cssWidth: number, cssHeight: number, pixelRatio: number) {
  const scale = Math.min(Math.max(1, pixelRatio), 640 / cssWidth, 704 / cssHeight)
  const width = Math.max(1, Math.round(cssWidth * scale))
  const height = Math.max(1, Math.round(cssHeight * scale))
  const grid = width <= 180 ? 3 : 2
  return { width, height, grid }
}

// 使用本帧已更新的骨骼矩阵。趾尖垂过按钮时允许影子下移，抬起后留在落点并逐渐消散。
function projectContact(point: Vector3, bone: Bone, camera: Camera, radius: number) {
  point.setFromMatrixPosition(bone.matrixWorld)
  const strength = 1 - MathUtils.smoothstep(point.y, radius, radius + .38)
  point.y = Math.min(0, point.y - radius)
  point.project(camera)
  point.z = strength
}

// 不累积历史帧。用同一帧的完整着色结果合成细毛，避免毛尖忽明忽暗或拖出重影。
export function createFoxPass(renderer: WebGLRenderer) {
  const target = new WebGLRenderTarget(1, 1)
  const step = new Vector2()
  const front = [new Vector3(), new Vector3()], rear = [new Vector3(), new Vector3()], tail = new Vector3()
  const material = new ShaderMaterial({
    uniforms: {
      coat: { value: target.texture }, offset: { value: step },
      front: { value: front }, rear: { value: rear }, tail: { value: tail }, grounded: { value: false },
    },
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
      uniform vec3 front[2], rear[2], tail;
      uniform bool grounded;
      float shadow(vec3 point, vec2 radius) {
        vec2 d = (vUv * 2.0 - 1.0 - point.xy) / radius;
        float falloff = max(0.0, 1.0 - dot(d, d));
        return point.z * falloff * falloff;
      }
      void main() {
        vec2 crossOffset = vec2(offset.x, -offset.y);
        vec4 c = 0.25 * (texture2D(coat, vUv + offset) + texture2D(coat, vUv - offset)
                       + texture2D(coat, vUv + crossOffset) + texture2D(coat, vUv - crossOffset));
        // 腹下的柔影与爪底、尾巴的接触影合并到已有的降采样，避免额外的阴影贴图和绘制。
        if (grounded && vUv.y < .35 && vUv.y > .10) {
          float shade = .24 * shadow((rear[0] + rear[1]) * .5, vec2(.61, .105))
                      + .28 * shadow(tail, vec2(.315, .065));
          for (int i = 0; i < 2; i++) {
            shade += .31 * shadow(rear[i], vec2(.205, .046))
                   + .43 * shadow(front[i], vec2(.157, .043));
          }
          c += vec4(.008, .003, .002, 1.0) * ((1.0 - c.a) * min(.66, shade));
        }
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
  function render(scene: Scene, camera: Camera, contacts?: ReturnType<typeof createKitFox>['contacts']) {
    renderer.setRenderTarget(target)
    renderer.render(scene, camera)
    material.uniforms.grounded.value = !!contacts
    if (contacts) {
      for (let i = 0; i < 2; i++) {
        projectContact(front[i], contacts.front[i], camera, .15)
        projectContact(rear[i], contacts.rear[i], camera, .17)
      }
      projectContact(tail, contacts.tail, camera, .59)
    }
    renderer.setRenderTarget(null)
    output.render(renderer)
  }
  return { render, resize, dispose() { output.dispose(); material.dispose(); target.dispose() } }
}
