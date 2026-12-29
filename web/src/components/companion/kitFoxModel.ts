import {
  BufferGeometry, CatmullRomCurve3, Color, Float32BufferAttribute, Group, Mesh,
  MeshBasicMaterial, MeshPhongMaterial, SphereGeometry, TubeGeometry, Vector3, type Object3D,
} from 'three'
import { createForelegPose, createPawGeometry } from './kitFoxPaw'
import { createFoxIdle, foxDoze } from './kitFoxIdle'
import type { Pose } from './useKitMotion'

type XYZ = [number, number, number]
type Side = 'left' | 'right'
const fur = '#fa671d', cream = '#fff1d8', cocoa = '#442322', red = '#cb1b21'
const { sin, cos, exp, max, min } = Math

// 模型以脚下为原点，正面朝 +Z。各关节在父节点的局部坐标系里转动。
export function createKitFox(random = Math.random) {
  const idleMotion = createFoxIdle(random)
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
  head.scale.setScalar(.81)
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
  const palm = createPawGeometry(true), sole = createPawGeometry(false)
  const sleeve = sculpt(p => {
    const k = 1 + .095 * p.y + .145 * p.y ** 2
    p.x *= k
    p.z *= k
    return 0
  })
  const sides = [-1, 1].map(s => {
    const ear = joint(head, s * .69, .53, -.03)
    ear.scale.x = s
    ear.rotation.y = .24
    shape(ear, fur, [.04, .19, 0], [.48, .61, .32], earGeo)
    shape(ear, '#863624', [.04, .2, .105], [.355, .475, .268], earGeo)
    shape(ear, '#ffad80', [.04, .15, .184], [.25, .36, .202], earGeo)
    const socket = joint(head, s * .435, .015, .787)
    socket.rotation.y = s * .36
    const eye = joint(socket)
    shape(eye, '#241419', [0, 0, 0], [.171, .22, .104])
    shape(eye, '#965230', [.01, -.109, .073], [.083, .047, .019])
    shape(eye, 'glint', [-.044, .063, .096], [.051, .054, .018])
    shape(eye, 'glint', [.05, -.053, .098], [.016, .016, .009])
    const lid = line(socket, cocoa, [[-.143, .018, .033], [0, -.036, .05], [.143, .018, .033]], .028)
    const brow = shape(head, cream, [s * .43, .29, .73], [.115, .043, .054])
    const blush = shape(head, '#ff9e80', [s * .68, -.206, .687], [.125, .049, .036])
    blush.rotation.y = s * .54
    shape(head, cream, [s * .134, -.255, .802], [.285, .195, .232])
    line(head, cocoa, [[0, -.32, 1.028], [s * .08, -.36, 1.006], [s * .165, -.31, 1.031]], .014)
    const arm = joint(body, s * .485, .215)
    arm.rotation.order = 'ZXY'
    const upper = shape(arm, fur, [0, 0, 0], [.198, .32, .194], sleeve)
    const lower = shape(arm, fur, [0, 0, 0], [.171, .32, .17], sleeve)
    const hand = joint(arm, 0, -.35, .018)
    hand.rotation.order = 'ZXY'
    shape(hand, 'coat', [0, 0, 0], [s, 1, 1], palm)
    const leg = joint(root, s * .295, .595)
    const thigh = shape(leg, fur, [0, -.13, 0], [.236, .34, .24])
    const foot = joint(leg, 0, -.405)
    shape(foot, 'coat', [0, 0, 0], [1, 1, 1], sole)
    const foreleg = createForelegPose(body, head, arm, upper, lower, hand, s)
    return { s, ear, eye, lid, arm, upper, lower, foreleg, hand, leg, thigh, foot, brow, blush }
  })
  const mouth = joint(head, 0, -.344, 1.01)
  shape(mouth, '#61222a', [0, -.07, 0], [.122, .112, .032])
  shape(mouth, '#ff887a', [0, -.117, .02], [.088, .049, .018])
  const nose = sculpt(p => { p.x *= 1 + .35 * p.y; return 0 })
  shape(head, '#241419', [0, -.176, 1.021], [.146, .101, .096], nose)
  shape(head, 'glint', [-.034, -.138, 1.107], [.034, .016, .009])
  for (const n of [-1, 0, 1]) {
    const tuft = shape(head, fur, [.131 * n, .835, .12], [.155, .24 - .039 * Math.abs(n), .149], earGeo)
    tuft.rotation.z = -.48 + .33 * n
  }

  const chest = sculpt(p => {
    p.x *= 1 - .15 * p.y + .2 * p.y ** 2
    p.z *= 1 - .08 * p.y
    return 0
  })
  const torso = shape(body, fur, [0, 0, 0], [.612, .914, .553], chest)
  const bib = shape(body, cream, [0, -.009, .366], [.392, .654, .243])
  const collar = shape(body, red, [0, .557, 0], [.638, .169, .573])
  shape(body, '#ffbf30', [0, .443, .566], [.115, .128, .074])
  const tail = joint(root)
  tail.rotation.order = 'YXZ'
  const plume = sculpt(p => {
    const h = p.y
    p.x *= 1.07 + .13 * h - .34 * h ** 4
    p.z = p.z * (.97 - .25 * h ** 4) - .4 * (1 - h * h)
    return (h - .34 - .055 * cos(p.x * 11)) * 14
  })
  // 末端晚于尾根卷起，只混合一次生成的曲面，不逐帧重建网格。
  const bent = plume.clone(), points = bent.getAttribute('position')
  const tucked = plume.clone(), tuckedPoints = tucked.getAttribute('position')
  const tailWidth = .432, tailCenter = .902
  for (let i = 0; i < points.count; i++) {
    const t = (points.getY(i) + 1) / 2, h = t ** 3
    points.setY(i, points.getY(i) - .135 * h)
    points.setZ(i, points.getZ(i) + h)
    // 伏睡时沿身体侧面绕向前爪，每一截都保留原来的蓬松厚度。
    const angle = t * 2.39, radius = .965 - tailWidth * points.getX(i)
    tuckedPoints.setX(i, (.965 - radius * cos(angle)) / tailWidth)
    tuckedPoints.setY(i, radius * sin(angle) - tailCenter)
  }
  bent.computeVertexNormals()
  tucked.computeVertexNormals()
  plume.morphAttributes.position = [points, tuckedPoints]
  plume.morphAttributes.normal = [bent.getAttribute('normal'), tucked.getAttribute('normal')]
  const brush = shape(tail, 'coat', [0, tailCenter, 0], [tailWidth, 1, .427], plume)

  const hat = joint(head, 0, .716, -.032)
  shape(hat, red, [0, .185, 0], [.765, .542, .715], earGeo).rotation.z = -.32
  shape(hat, cream, [0, 0, 0], [.812, .147, .695])
  shape(hat, cream, [.382, .654, .04], [.178, .178, .178])
  const jacket = joint(body)
  shape(jacket, cream, [0, -.48, 0], [.615, .086, .514])
  for (const y of [-.183, .092]) shape(jacket, '#ffcd49', [0, y, .548], [.054, .054, .048])

  let time = 0, age = 0, last: Pose = 'idle', yaw = 0, lookX = 0, lookY = 0, stride = 0
  let prone = false, settled = 0, interest = 0, tilt = 0, relaxed = 0, seated = 0, overhang = 0
  let paws = 0, plumeLag = 0, upright = 0
  const blend = { walk: 0, run: 0, jump: 0, drag: 0, rest: 0, sleep: 0, wave: 0, think: 0, celebrate: 0, hide: 0,
    lookUp: 0, crouch: 0 }
  const actions = Object.keys(blend) as (keyof typeof blend)[]
  function update(pose: Pose, facing: Side, seasonal: boolean, reduced: boolean, x: number, y: number, dt: number,
    near = 0, pet = 0, perched = false, movement: { swing?: number; upright?: number } = {}) {
    const side = facing === 'left' ? -1 : 1
    const delta = min(dt, .1)
    const firstFrame = time === 0
    if (pose !== last) {
      prone = last === 'rest' && pose === 'sleep'
      age = 0
      last = pose
    }
    time += reduced ? 0 : delta
    age += reduced ? 0 : delta
    const damp = (from: number, to: number, rate: number) => reduced ? to : to + (from - to) * exp(-rate * delta)
    const doze = pose === 'sleep' && !reduced ? foxDoze(age) : undefined
    const yawn = doze?.yawn ?? 0
    for (const key of actions) {
      const target = key === 'sleep' && doze && !prone ? doze.settle : 1
      blend[key] = damp(blend[key], pose === key ? target : 0, pose === 'jump' ? 21 : 12)
    }
    const { walk, run, jump, drag, rest, sleep, wave, think, celebrate, hide, lookUp, crouch } = blend
    // 手提时头部稍稍回正，脚和尾巴晚一些跟上。鼠标停稳后不再周期性踢腿。
    const hanging = reduced ? 0 : drag * (movement.swing ?? 0)
    paws = damp(paws, hanging, 14)
    plumeLag = damp(plumeLag, paws, 8)
    upright = damp(upright, movement.upright ?? 0, 24)
    const leap = jump * (1 - .86 * upright)
    const travel = min(1, walk + run + jump), curl = rest + sleep, pace = walk + run
    // 落地先屈膝再坐稳，招手和思考时保留坐姿。
    const seat = pose === 'idle' || pose === 'land' || pose === 'wave' || pose === 'think' || pose === 'sleep' || pose === 'crouch'
    seated = firstFrame ? Number(seat) : damp(seated, Number(seat), seat ? 6.8 : 18)
    overhang = firstFrame ? Number(perched) : damp(overhang, Number(perched), 16)
    const sit = seated * (1 - curl)
    if (!reduced) stride += delta * (walk * 9.3 + run * 15)
    const swing = sin(stride)
    const land = pose === 'land' && !reduced ? sin(age * 21) * exp(-age * 10) : 0
    const bend = land + crouch
    const idle = max(0, 1 - travel - curl - drag)
    // 后腿蹬出、前爪探向落点。腾空时两只脚稍微错开，侧面也能看到远侧的爪子。
    const reach = leap * (1 - exp(-age * 8))
    settled = damp(settled, pose === 'idle' && !reduced ? 1 : 0, pose === 'idle' ? 4 : 13)
    const quiet = settled * idle
    const motion = idleMotion(reduced ? 0 : time)
    const breath = reduced ? 0 : sin(time * 2.32 + .32 * sin(time * 1.27))
    const sleepyBreath = sin(time * 1.68)
    const breathing = breath * (1 - sleep) + sleepyBreath * sleep
    // 指针靠近先竖耳，随后歪头。摸头时收起观察动作，闭眼蹭向手指。
    const receptive = reduced ? 0 : quiet + rest
    interest = damp(interest, near * receptive, 18)
    tilt = damp(tilt, interest, 4.8)
    relaxed = damp(relaxed, pet * receptive, 17)
    const curious = interest * (1 - relaxed)
    const groom = motion.groom * quiet * (1 - tilt), stretch = motion.stretch * quiet * (1 - tilt)
    const sniff = motion.sniff * receptive * (1 - tilt)
    const lounge = motion.lounge * quiet * sit * (1 - tilt)
    const attention = receptive * max(0, 1 - max(interest, relaxed, Math.hypot(lookX, lookY))) * (1 - groom)
    const gaze = side * motion.gaze * attention, listen = side * motion.listen * attention
    const lean = side * motion.lean * attention
    const blink = max(doze?.lids ?? sleep, celebrate, .95 * relaxed, .86 * stretch, motion.blink * (1 - jump))
    lookX = damp(lookX, x * (idle + rest), 11)
    lookY = damp(lookY, y * (idle + rest) * (1 - lookUp - crouch) - lookUp, 11)
    yaw = damp(yaw, side * (1.49 * travel - .93 * upright * jump + .65 * curl + .22 * idle)
      + (.44 * lookX + .23 * lean) * (1 - .73 * sit), 10)
    root.rotation.y = yaw
    const hop = .118 * Math.abs(swing) * pace + .21 * celebrate * Math.abs(sin(time * 6))
    const squash = .59 * curl + .245 * sit + .77 * hide + .255 * bend
    body.position.x = .11 * lean + .036 * sin(time * 1.26) * quiet + .094 * lookX * tilt + .09 * side * lounge
    body.position.y = 1.19 + .035 * breathing + hop - squash + .16 * jump - .241 * pace + .092 * stretch - .072 * groom
      - .113 * sit * sniff - .235 * lounge
      + (.059 * curious - .088 * relaxed) * idle
    body.position.z = -.32 * curl - .107 * sit - .115 * lounge
    body.rotation.x = 1.26 * run + 1.13 * walk + 1.38 * leap + .87 * curl - .13 * drag + .3 * bend + .084 * sniff - .13 * stretch
      + sit * (.213 + .154 * sniff + .059 * Math.abs(listen)) + .575 * lounge
    body.rotation.z = .042 * sin(time * 1.56) * idle + .061 * swing * pace - .073 * lean * idle - .052 * motion.paw * groom
    torso.scale.x = .612 + .017 * breathing
    torso.scale.y = .914 - .24 * curl - .177 * lounge
    torso.scale.z = .553 - .073 * curl
    jacket.scale.set(1, torso.scale.y / .914, torso.scale.z / .553)
    bib.position.z = .366 - .082 * curl
    bib.scale.y = .654 - .18 * curl
    bib.scale.z = .243 + .015 * breathing
    head.position.y = 1.334 + .016 * breathing - .305 * curl - .177 * sleep + .05 * Math.abs(listen) - .052 * sniff
      + .044 * curious + .036 * relaxed * sin(time * 8) - .322 * lounge
    head.rotation.x = -body.rotation.x * .81 - .065 * pace - .45 * jump + .31 * lookY + .062 * breathing - .107 * Math.abs(listen)
      + .14 * sleep - .12 * wave + .18 * sniff + .16 * groom - .26 * yawn - .12 * stretch - .19 * relaxed
    head.rotation.y = damp(head.rotation.y, (.49 + .23 * sit) * lookX + (.32 + .14 * sit) * listen + .045 * sin(time * 1.55) * idle
      - .17 * travel * side + .19 * motion.paw * groom - .29 * curl * side, 14)
    head.rotation.z = .043 * sin(time * 1.87) * idle + .19 * listen + .235 * think + .17 * wave
      + .35 * hanging - .14 * motion.paw * groom - .12 * side * sleep + .25 * side * lounge
      + side * .24 * tilt * (1 - relaxed) + .16 * relaxed * sin(time * 6.3)
    mouth.scale.y = .58 * wave + .85 * celebrate + yawn + .52 * stretch + .31 * groom + .62 * relaxed
    mouth.visible = mouth.scale.y > .04
    for (const { s, arm, upper, lower, foreleg, hand, leg, thigh, eye, lid, ear, foot, brow, blush } of sides) {
      const step = swing * s
      const greet = s > 0 ? wave : 0
      const flick = (s < 0 ? motion.leftEar : motion.rightEar) * (quiet + rest + .18 * sleep)
      ear.rotation.z = -s * (.23 + .42 * jump + .61 * sleep + .25 * yawn + .054 * breathing
        - .24 * s * listen + .52 * flick * (1 - interest) + .21 * stretch - .23 * curious + .58 * relaxed + .27 * lounge)
      ear.rotation.x = -.26 * jump + .19 * s * listen - .35 * flick - .23 * sleep - .34 * crouch + .15 * lookUp
      ear.rotation.y = .24 - .27 * flick + .17 * s * gaze
      eye.position.x = .049 * gaze + .033 * lookX
      eye.position.y = -.036 * lookY + .033 * Math.abs(gaze) - .04 * groom + .042 * lookUp
      eye.scale.x = 1 + .083 * curious
      eye.scale.y = max(.035, 1 - blink - (s === motion.paw ? .9 : .35) * groom + .082 * Math.abs(listen) + .096 * curious - .27 * lounge)
      eye.visible = eye.scale.y > .21
      lid.visible = !eye.visible
      lid.scale.y = celebrate + stretch + relaxed > .5 ? -1 : 1
      const rise = .057 * greet + .05 * think * s + .072 * max(0, listen * s) - .04 * blink + .055 * curious
      brow.position.y = .305 + rise
      brow.position.z = .736 - .42 * rise
      brow.rotation.z = -s * (.25 - .25 * blink + .12 * s * listen)
      blush.scale.y = .049 + .037 * relaxed
      blush.scale.x = .125 + .039 * relaxed
      const raised = min(1, greet + celebrate + stretch)
      const rub = s === motion.paw ? groom : 0, ponder = s < 0 ? think : 0
      const planted = sit * (1 - raised)
      const strideAngle = step * (.58 * walk + .9 * run)
      const lifting = cos(stride) * s
      const nearSide = -s * side
      arm.position.x = s * (.52 - .116 * planted - .151 * pace)
      arm.position.z = .593 * curl + .47 * jump + .23 * raised + .266 * planted
      arm.position.y = .309 - .094 * curl + (.075 + .097 * nearSide) * reach + .174 * pace
      arm.rotation.z = s * (.18 + 1.77 * raised + .21 * greet * sin(time * 11) - .18 * curl) - .38 * paws
      arm.rotation.x = -.31 - .93 * pace + strideAngle - 2.01 * jump - (.28 - .093 * nearSide) * reach - 1.86 * curl
        + .68 * upright * jump
        - .15 * greet + .059 * breathing - .42 * relaxed * idle
      hand.position.set(0, -.53 + .18 * curl, .018)
      hand.rotation.z = s * (.62 * raised + .31 * greet * sin(time * 11 - .54) - .12 * idle)
      hand.rotation.y = s * (.57 * idle + 2.46 * raised + .28 * drag)
      hand.rotation.x = .22 * idle - .29 * jump - .22 * curl - .25 * step * pace
      // 四足交替迈步，同侧前后爪错开半个周期，支撑爪不会随脊背的起伏离地。
      foreleg.support(min(1, planted + pace), overhang, sin(time * 3.6 + .9 * s) * quiet,
        -.405 * sin(strideAngle), max(0, -lifting) * (.16 * walk + .222 * run))
      foreleg.touchFace(rub, motion.wipe, ponder)
      foreleg.finish(firstFrame || reduced ? 0 : delta)
      upper.material = lower.material = material(seasonal ? red : fur)
      // 支撑脚踩平，向前迈的脚先提踝、再抬脚尖。落地缓冲时收腿而不移动脚底。
      const lift = max(0, lifting) * pace
      leg.rotation.x = -strideAngle + 1.04 * leap + (.25 + .18 * nearSide) * reach
        + .16 * drag * s + .22 * s * paws + .32 * curl - 1.12 * sit
      leg.rotation.z = -.32 * paws
      leg.position.x = s * (.295 + .176 * sit)
      leg.position.y = .19 + (.405 - .16 * bend) * cos(leg.rotation.x) + .155 * lift + .74 * leap + .2 * celebrate * Math.abs(sin(time * 6))
      leg.position.z = -.39 * leap - .55 * curl - .11 * nearSide * reach - .424 * sit - .649 * pace
      thigh.position.z = .132 * sit
      thigh.scale.set(.236 + .045 * sit, .34 + .026 * sit, .24 + .151 * sit)
      foot.rotation.x = -leg.rotation.x * (1 - jump) - .23 * lift + .2 * drag + .37 * reach
      foot.rotation.y = s * (.14 * idle + .57 * curl + .232 * sit)
      foot.position.y = -.405 + .16 * bend
    }
    tail.position.set(0, -.28 - .317 * sit - .455 * pace, -.308).applyEuler(body.rotation).add(body.position)
    tail.position.y -= .043 * sleep
    const swish = motion.swish * receptive * (1 - interest) + (.39 * curious + .93 * relaxed) * sin(time * 9.3)
    const tailYaw = side * ((.9 + .19 * sin(time * 2.46) + .28 * swish + .274 * sit) * (1 - travel - sleep) + Math.PI / 2 * sleep)
      + .16 * sin(time * 4) * travel
    tail.rotation.y = damp(tail.rotation.y, tailYaw, 7)
    tail.rotation.x = -.98 - .4 * travel - .59 * sleep + .11 * swing * pace + .14 * sit
      + (.16 * sin(time * 2.57) + .28 * swish) * (1 - sleep)
    tail.rotation.z = .13 * sin(time * 2.21) * (1 - sleep - drag) - .62 * plumeLag
    tail.rotation.x -= 1.32 * drag
    brush.scale.x = -side * tailWidth
    brush.morphTargetInfluences![0] = (.44 + .32 * sin(time * 2.57 - 1.13) + .22 * swish) * (1 - sleep)
    brush.morphTargetInfluences![1] = (.98 + .02 * sleepyBreath) * sleep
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
