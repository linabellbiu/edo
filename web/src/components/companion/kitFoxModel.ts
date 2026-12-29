import {
  BufferGeometry, CatmullRomCurve3, Color, Float32BufferAttribute, Group, Mesh,
  MeshBasicMaterial, MeshPhongMaterial, SphereGeometry, TubeGeometry, Vector3, type Object3D,
} from 'three'
import type { Pose } from './useKitMotion'

type XYZ = [number, number, number]
type Side = 'left' | 'right'
const fur = '#fa671d', cream = '#fff1d8', cocoa = '#442322', red = '#cb1b21'
const { sin, cos, exp, max, min } = Math

// 模型以脚下为原点，正面朝 +Z。各关节在父节点的局部坐标系里转动。
export function createKitFox() {
  const materials = new Map<string, MeshPhongMaterial | MeshBasicMaterial>()
  const geometries = new Set<BufferGeometry>()
  const oval = new SphereGeometry(1, 20, 14)
  function material(color: string) {
    let mat = materials.get(color)
    if (!mat) {
      const glass = color === '#241419'
      mat = color === 'glint' ? new MeshBasicMaterial({ color: 0xffffff }) : new MeshPhongMaterial({
        color: color === 'coat' ? 'white' : color, vertexColors: color === 'coat',
        specular: glass ? 0x666055 : 0x151111, shininess: glass ? 55 : 12,
      })
      materials.set(color, mat)
    }
    return mat
  }
  function joint(parent: Object3D, x = 0, y = 0, z = 0) {
    const group = new Group()
    group.position.set(x, y, z)
    parent.add(group)
    return group
  }
  function shape(parent: Object3D, color: string, pos: XYZ, size: XYZ, geometry: BufferGeometry = oval) {
    geometries.add(geometry)
    const mesh = new Mesh(geometry, material(color))
    mesh.position.set(...pos)
    mesh.scale.set(...size)
    parent.add(mesh)
    return mesh
  }
  function line(parent: Object3D, color: string, path: XYZ[], radius: number) {
    const curve = new CatmullRomCurve3(path.map(p => new Vector3(...p)))
    return shape(parent, color, [0, 0, 0], [1, 1, 1], new TubeGeometry(curve, 12, radius, 6))
  }
  // 在曲面上做毛色过渡，侧面和背面仍保留连续的轮廓。
  function sculpt(fn: (point: Vector3) => number) {
    const geo = new SphereGeometry(1, 44, 32)
    const coords = geo.getAttribute('position'), colors = []
    const orange = new Color(fur), white = new Color(cream), color = new Color(), p = new Vector3()
    for (let i = 0; i < coords.count; i++) {
      p.fromBufferAttribute(coords, i)
      const mix = fn(p)
      color.copy(orange).lerp(white, min(1, max(0, mix)))
      colors.push(color.r, color.g, color.b)
      coords.setXYZ(i, p.x, p.y, p.z)
    }
    geo.setAttribute('color', new Float32BufferAttribute(colors, 3))
    geo.computeVertexNormals()
    return geo
  }
  const root = new Group(), body = joint(root, 0, 1), head = joint(body, 0, 1.16, .06)
  const face = sculpt(p => {
    const edge = -.34 + .43 * Math.abs(p.x) - .6 * max(0, .42 - p.z)
    p.x *= 1 + .13 * exp(-((p.y + .22) ** 2) * 8)
    return (edge - p.y) * 13 + .5
  })
  shape(head, 'coat', [0, 0, 0], [1.015, .91, .88], face)
  const earGeo = sculpt(p => {
    const taper = .74 - .46 * p.y
    p.x = p.x * taper + .17 * p.y
    p.z *= taper
    return 0
  })
  const sides = [-1, 1].map(s => {
    const ear = joint(head, s * .69, .53, -.03)
    ear.scale.x = s
    ear.rotation.y = .24
    shape(ear, fur, [.04, .19, 0], [.48, .61, .32], earGeo)
    shape(ear, '#863624', [.04, .2, .105], [.355, .475, .268], earGeo)
    shape(ear, '#ffad80', [.04, .15, .184], [.25, .36, .202], earGeo)
    const eye = joint(head, s * .435, .015, .787)
    eye.rotation.y = s * .36
    shape(eye, '#241419', [0, 0, 0], [.15, .196, .104])
    shape(eye, '#965230', [.01, -.109, .073], [.083, .047, .019])
    shape(eye, 'glint', [-.044, .063, .096], [.044, .047, .018])
    shape(eye, 'glint', [.05, -.053, .098], [.016, .016, .009])
    const brow = shape(head, cream, [s * .43, .29, .73], [.108, .042, .054])
    brow.rotation.z = -s * .28
    shape(head, '#ffb28c', [s * .68, -.206, .687], [.125, .049, .036]).rotation.y = s * .54
    shape(head, cream, [s * .134, -.255, .802], [.285, .195, .232])
    line(head, cocoa, [[0, -.32, 1.028], [s * .08, -.36, 1.006], [s * .165, -.31, 1.031]], .014)
    const arm = joint(body, s * .485, .215)
    shape(arm, fur, [0, -.205, 0], [.174, .319, .183])
    shape(arm, '#643126', [0, -.48, .026], [.154, .171, .165])
    const leg = joint(root, s * .295, .595)
    shape(leg, fur, [0, -.13, 0], [.21, .285, .22])
    const foot = shape(leg, cocoa, [0, -.435, .063], [.196, .158, .271])
    return { s, ear, eye, arm, leg, foot, brow }
  })
  const nose = sculpt(p => { p.x *= 1 + .35 * p.y; return 0 })
  shape(head, '#241419', [0, -.176, 1.021], [.146, .101, .096], nose)
  shape(head, 'glint', [-.034, -.138, 1.107], [.034, .016, .009])
  for (const n of [-1, 0, 1]) {
    const tuft = shape(head, fur, [.135 * n, .835, .07], [.124, .203 - .035 * Math.abs(n), .124])
    tuft.rotation.z = -.62 + .24 * n
  }

  const torso = shape(body, fur, [0, 0, 0], [.564, .674, .515])
  const bib = shape(body, cream, [0, -.02, .332], [.385, .49, .208])
  const collar = shape(body, red, [0, .4, 0], [.65, .179, .604])
  shape(body, '#ffbf30', [0, .293, .594], [.119, .124, .074])
  const tail = joint(body, 0, -.28, -.308)
  const plume = sculpt(p => {
    const h = p.y
    p.x *= 1.03 + .15 * h
    p.z = p.z * .92 - .46 * (1 - h * h)
    return (h - .34 - .055 * cos(p.x * 11)) * 14
  })
  shape(tail, 'coat', [0, .902, 0], [.432, 1, .427], plume)

  const hat = joint(head, 0, .716, -.032)
  shape(hat, red, [0, .185, 0], [.765, .542, .715], earGeo).rotation.z = -.32
  shape(hat, cream, [0, 0, 0], [.812, .147, .695])
  shape(hat, cream, [.382, .654, .04], [.178, .178, .178])
  const jacket = joint(body)
  shape(jacket, cream, [0, -.34, 0], [.521, .091, .478])
  for (const y of [-.165, .028]) shape(jacket, '#ffcd49', [0, y, .508], [.048, .048, .043])

  let time = 0, age = 0, last: Pose = 'idle', yaw = 0, lookX = 0, lookY = 0, stride = 0
  const blend = { walk: 0, run: 0, jump: 0, drag: 0, rest: 0, sleep: 0, wave: 0, think: 0, celebrate: 0, hide: 0 }
  const actions = Object.keys(blend) as (keyof typeof blend)[]
  function update(pose: Pose, facing: Side, seasonal: boolean, reduced: boolean, x: number, y: number, dt: number) {
    const side = facing === 'left' ? -1 : 1
    const delta = min(dt, .1)
    if (pose !== last) { age = 0; last = pose }
    time += reduced ? 0 : delta
    age += delta
    const damp = (from: number, to: number, rate: number) => reduced ? to : to + (from - to) * exp(-rate * delta)
    for (const key of actions) blend[key] = damp(blend[key], pose === key ? 1 : 0, key === 'jump' ? 21 : 12)
    const { walk, run, jump, drag, rest, sleep, wave, think, celebrate, hide } = blend
    const travel = min(1, walk + run + jump), curl = rest + sleep, pace = walk + run
    if (!reduced) stride += delta * (walk * 9.3 + run * 15)
    const swing = sin(stride), bounce = reduced ? 0 : sin(time * 3.15)
    const land = pose === 'land' && !reduced ? sin(age * 21) * exp(-age * 10) : 0
    const idle = max(0, 1 - travel - curl - drag)
    const blink = reduced ? 0 : max(0, (cos(time * 1.93) - .99) * 100)
    lookX = damp(lookX, x, 7)
    lookY = damp(lookY, y, 7)
    // 身体先转到行进方向，颈部与尾巴各自延迟，脚掌在支撑相落地。
    yaw = damp(yaw, side * (1.49 * travel + .74 * curl + .22 * idle) + .52 * lookX * idle, 11)
    root.rotation.y = yaw
    const hop = .139 * Math.abs(swing) * pace + .21 * celebrate * Math.abs(sin(time * 6))
    const squash = .54 * curl + .58 * hide + .255 * land
    body.position.y = 1 + .025 * bounce + hop - squash
    body.rotation.x = .21 * run + .09 * walk + .99 * jump + .33 * curl - .13 * drag + .12 * land
    body.rotation.z = .048 * sin(time * 2) * idle + .061 * swing * pace
    head.position.y = 1.122 + .017 * sin(time * 3.15 - .5) - .145 * curl
    head.rotation.x = -body.rotation.x * .85 + .32 * lookY * idle + .085 * sin(time * 2.31) + .23 * sleep - .12 * wave
    head.rotation.y = damp(head.rotation.y, .48 * lookX * idle + .095 * sin(time * 1.47) - .17 * travel * side, 15)
    head.rotation.z = .059 * sin(time * 1.96) + .235 * think + .17 * wave + .11 * drag * sin(time * 6)
    for (const { s, arm, leg, eye, ear, foot, brow } of sides) {
      const step = swing * s
      const greet = s > 0 ? wave : 0
      ear.rotation.z = -s * (.22 + .33 * jump + .58 * sleep + .13 * sin(time * 2 + s) + .18 * max(0, sin(time * 5 + s)) ** 8)
      eye.scale.y = max(.06, 1 - max(blink, sleep, celebrate * .92))
      brow.position.y = .29 + .05 * greet + .035 * think * s
      arm.rotation.order = 'ZXY'
      arm.rotation.z = s * (.16 + 1.98 * greet + .35 * greet * sin(time * 12) + 1.78 * celebrate + .54 * drag)
      arm.rotation.x = -.27 + step * (.51 * walk + .87 * run) - 1.99 * jump - 1.34 * curl - (s < 0 ? 1.29 * think : .15 * greet)
      leg.position.y = .595 - .17 * land + hop * .45 - .28 * curl + .33 * jump
      leg.rotation.x = -step * (.58 * walk + .9 * run) + 1.28 * jump + .18 * drag * s + .2 * sin(time * 4 + s) * drag - 1.2 * curl
      leg.position.z = -.39 * jump
      foot.rotation.x = -leg.rotation.x * (1 - jump) * .68
      foot.position.y = -.435 + .117 * max(0, cos(stride) * s) * pace + .158 * land
    }
    tail.rotation.order = 'YXZ'
    const tailYaw = side * (.78 + .185 * sin(time * 2.83 - .56)) * (1 - travel) + .16 * sin(time * 4) * travel
    tail.rotation.y = damp(tail.rotation.y, tailYaw, 7)
    tail.rotation.x = -.94 - .5 * travel + .16 * sin(time * 2.7) + .11 * swing * pace
    tail.rotation.z = .13 * sin(time * 2.21)
    hat.visible = jacket.visible = seasonal
    hat.rotation.z = -.24 + .05 * sin(time * 2.15)
    torso.material = material(seasonal ? red : fur)
    collar.material = material(seasonal ? cream : red)
    bib.visible = !seasonal
  }
  function dispose() {
    for (const geo of geometries) geo.dispose()
    for (const mat of materials.values()) mat.dispose()
  }
  return { root, head, tail, sides, update, dispose }
}
