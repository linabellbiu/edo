import { Group, Matrix3, Vector3, type Bone } from 'three'
import { createFoxIdle, foxDoze } from './kitFoxIdle'
import { readFoxRig, releaseFox, type FoxAsset } from './kitFoxRig'
import type { FoxFlight, Pose } from './types'

const { exp, max, min, sin, abs, PI } = Math

function smooth(t: number) {
  t = max(0, min(t, 1))
  return t * t * (3 - 2 * t)
}

export function createKitFox(asset: FoxAsset, random = Math.random) {
  const { scene } = asset
  const { joint, pivot, blend, settle } = readFoxRig(asset)
  const head = joint('head'), neck = joint('neck'), jaw = joint('jaw'), nose = joint('nose')
  const spine = joint('spine'), chest = joint('chest')
  const forelegs = ['_L', '_R'].map(s => ({ elbow: joint('elbow' + s), paw: joint('hand' + s) }))
  const axis = new Vector3(), local = new Matrix3()
  // 趴下后各节骨骼朝向不同，将竖直位移换算到父关节坐标，避免呼吸时爪子前后滑动。
  function lift(bone: Bone, height: number) {
    const parent = bone.parent!
    parent.updateWorldMatrix(true, false)
    local.setFromMatrix4(parent.matrixWorld).invert()
    bone.position.addScaledVector(axis.setFromMatrix3Column(local, 1), height)
  }
  const bell = pivot(joint('bell')), fringe = pivot(joint('quiff'))
  const tail = Array.from({ length: 6 }, (_, i) => pivot(joint(i ? 'tail' + i : 'tail')))
  const contacts = {
    front: [joint('toes_L'), joint('toes_R')],
    rear: [joint('foot_L'), joint('foot_R')],
    tail: joint('tail3'),
  }
  const sides = (['_R', '_L'] as const).map((suffix, i) => ({
    sign: i ? 1 : -1, ear: pivot(joint('ear' + suffix)), brow: joint('brow' + suffix),
    eye: joint('eye' + suffix), iris: joint('iris' + suffix), lid: joint('lid' + suffix),
    arm: pivot(joint('arm' + suffix)), hand: pivot(joint('hand' + suffix)),
    thigh: pivot(joint('hip' + suffix)), foot: pivot(joint('foot' + suffix)),
  }))
  const hat = joint('hat'), winter = scene.children.filter(n => n.name.startsWith('Winter'))
  const bangs = scene.children.filter(n => n.name.startsWith('Quiff'))
  const root = new Group()
  root.scale.setScalar(1.82)
  scene.position.y = 1
  root.add(scene)
  const idleMotion = createFoxIdle(random)
  let last: Pose | undefined, age = 0, time = 0, stride = 0, prone = false, touchdown = false
  let yaw = 0, lookX = 0, lookY = 0, interest = 0, tilt = 0, relaxed = 0, settled = 0
  let paws = 0, plumeLag = 0, travel = 0, sleep = 0, drag = 0, wave = 0, happy = 0
  let chestRise = 0

  function update(pose: Pose, facing: 'left' | 'right', seasonal: boolean, reduced: boolean, x: number, y: number, dt: number,
    near = 0, pet = 0, perched = false, movement: { swing?: number; flight?: FoxFlight } = {}) {
    const first = !last, side = facing === 'left' ? -1 : 1
    const delta = min(dt, .1)
    if (pose !== last) {
      prone = last === 'rest' && pose === 'sleep'
      touchdown = last === 'jump' && pose === 'land'
      last = pose
      age = 0
    }
    // 熟睡只渲染 10 帧，保留实际间隔，避免与呼气提示逐渐错开。
    age += reduced ? 0 : pose === 'sleep' ? dt : delta
    time += reduced ? 0 : delta
    const ease = (rate: number) => first || reduced ? 1 : 1 - exp(-rate * delta)
    const damp = (from: number, to: number, rate: number) => from + (to - from) * ease(rate)
    const jumping = pose === 'jump', pacing = pose === 'walk' || pose === 'run'
    const flight = jumping && !reduced ? movement.flight : undefined
    const up = flight?.upright ?? 0, down = flight?.dive ?? 0, brace = flight?.brace ?? 0
    const doze = !reduced && pose === 'sleep' ? foxDoze(age) : undefined
    const curl = pose === 'sleep' ? (prone ? 1 : doze?.settle ?? 1) : 0
    const friendly = !reduced && (pose === 'idle' || pose === 'rest')
    settled = damp(settled, !reduced && pose === 'idle' ? 1 : 0, pose === 'idle' ? 4 : 16)
    travel = damp(travel, Number(jumping || pacing), 15)
    sleep = damp(sleep, curl, 13)
    drag = damp(drag, Number(pose === 'drag'), 16)
    wave = damp(wave, Number(pose === 'wave'), 13)
    happy = damp(happy, Number(pose === 'celebrate'), 14)
    const following = !reduced && (friendly || pose === 'think' || pose === 'wave')
    lookX = damp(lookX, following ? x : 0, 11)
    lookY = damp(lookY, following ? y : 0, 11)
    interest = damp(interest, friendly ? near : 0, 18)
    tilt = damp(tilt, interest, 4.8)
    relaxed = damp(relaxed, friendly ? pet : 0, 17)
    const curious = interest * (1 - relaxed)
    const motion = idleMotion(time)
    const quiet = settled * (1 - tilt)
    const groom = motion.groom * quiet, stretch = motion.stretch * quiet, lounge = motion.lounge * quiet
    const attention = settled * max(0, 1 - max(interest, relaxed, Math.hypot(lookX, lookY))) * (1 - groom)
    const gaze = side * motion.gaze * attention, listen = side * motion.listen * attention
    const lean = side * motion.lean * attention
    const yawn = doze?.yawn ?? 0
    const landing = touchdown && !reduced
    const rise = landing ? smooth((age - .09) / .19) : 1
    const hanging = reduced ? 0 : drag * (movement.swing ?? 0)
    paws = damp(paws, hanging, 14)
    plumeLag = damp(plumeLag, paws, 8)

    // 先选主姿势。抬起一只爪子时，另一只仍搭在入口边沿。
    const edge = perched ? 'Seat' : ''
    if (pacing) {
      if (!reduced) stride += delta * (pose === 'walk' ? 9.3 : 15)
      const phase = stride * 4 / PI % 8, i = Math.floor(phase)
      blend(pose + i)
      blend(pose + ((i + 1) % 8), phase - i)
    } else if (jumping) {
      blend('jump')
      blend('up', up)
      blend('dive', down)
      blend('brace', brace)
    } else if (landing) {
      // 前掌先撑稳，后脚收至腹下，屈肘卸力后再抬头回正。
      blend('brace')
      blend('impact', smooth(age / .08))
      blend(perched ? 'perch' : 'sit', rise)
    } else if (pose === 'idle' || pose === 'land' || pose === 'sleep') {
      blend(perched ? 'perch' : 'sit')
      if (pose === 'land' && !reduced) blend('crouch' + edge, max(0, sin(age * 19)) * exp(-age * 4))
      blend('sleep', curl)
      blend('lounge' + edge, lounge)
      blend('stretch', stretch)
      blend((motion.paw > 0 ? 'groom_L' : 'groom_R') + edge, groom)
    } else if (pose === 'wave' || pose === 'think' || pose === 'lookUp' || pose === 'crouch') {
      blend(pose + edge)
    } else {
      blend(pose)
    }
    const airRate = 26 - 22 * drag + 18 * brace
    settle(ease(pacing || pose === 'land' ? 44 : jumping ? airRate : pose === 'crouch' ? 25 : 14))
    // 进入侧向奔跑时先转身，头、尾和铃铛保留各自的跟随速度。
    const facingAngle = jumping || pacing ? (1.47 - .97 * up) * (1 - brace) + .86 * brace
      : .145 + .143 * sleep + .715 * (1 - rise)
    yaw = damp(yaw, side * facingAngle + .12 * lean + .147 * lookX, 10)
    root.rotation.y = yaw
    root.position.x = -.152 * (1 - travel) + .048 * lean + .265 * sin(yaw) * travel
    root.position.y = .08 * happy * (reduced ? 0 : abs(sin(time * 6))) + .26 * travel * (jumping ? (1 - up) * (1 - brace) : 0)

    const vitality = reduced ? 0 : 1 - drag
    const breath = vitality * (1 - sleep) * sin(time * 2.32 + .32 * sin(time * 1.27))
    chestRise = damp(chestRise, .15 * sleep * (doze?.breath ?? 0), 16)
    if (chestRise > .0001) {
      // 胸腹带动肩颈，肘腕屈伸吸收位移，掌垫和后腿留在原处。
      lift(spine, .4 * chestRise)
      lift(chest, .6 * chestRise)
      lift(neck, -.33 * chestRise)
      for (const { elbow, paw } of forelegs) {
        lift(elbow, -.65 * chestRise)
        lift(paw, -.35 * chestRise)
      }
    }
    const sniff = motion.sniff * quiet
    neck.position.y += .012 * breath
    head.position.y += .012 * breath + .02 * curious - .027 * relaxed + .018 * sniff
    head.position.x += .024 * lean + .038 * lookX * relaxed
    head.rotateY(.346 * lookX + .261 * listen + .131 * lean - .07 * wave)
    head.rotateX(.225 * lookY - .246 * yawn + .09 * relaxed - .088 * sniff + .023 * breath)
    head.rotateZ(.18 * listen + .103 * lean + .269 * side * tilt + .36 * hanging + .082 * relaxed * sin(time * 8))
    jaw.scale.y *= max(.05, .81 + .124 * breath + 1.08 * yawn - .68 * relaxed - .48 * lounge - .74 * drag)
    nose.position.z += .022 * sniff
    const lids = max(doze?.lids ?? sleep, happy, relaxed, stretch, Number(pose === 'hide'), motion.blink * vitality * (1 - travel))
    for (const { sign: s, ear, brow, iris, eye, lid, arm, hand, thigh, foot } of sides) {
      const blink = max(lids, (s === motion.paw ? .95 : .33) * groom)
      const close = blink > .79
      const flick = (s > 0 ? motion.rightEar : motion.leftEar) * settled * (1 - interest)
      ear(-.32 * travel - .26 * flick - .236 * sleep + .136 * listen * s,
        .169 * gaze, -s * (.48 * flick - .205 * curious + .665 * relaxed + .254 * sleep + .18 * lounge + .147 * stretch))
      eye.scale.setScalar(close ? .0003 : 1)
      if (!close) eye.scale.y = max(.1, 1 - blink + .064 * curious - .13 * lounge)
      lid.scale.setScalar(close ? 1 : .0003)
      if (relaxed + happy + stretch > .5) lid.rotateZ(PI)
      iris.position.x += .021 * gaze + .016 * lookX
      iris.position.y += .012 * abs(gaze) - .014 * lookY - .018 * groom
      const lift = .024 * max(0, listen * s) + .023 * curious - .025 * blink + .022 * wave
      brow.position.y += lift
      brow.position.z -= lift * .61
      brow.rotateZ(-s * .21 * blink - .16 * listen)
      const rub = s === motion.paw ? groom * motion.wipe : 0
      const greeting = s === 1 ? wave * vitality : 0
      arm(-.084 * rub, 0, .155 * greeting * sin(time * 11) - .335 * paws + s * .069 * rub)
      hand(.112 * rub + .066 * breath * settled, -.082 * paws, .305 * greeting * sin(time * 11 - .54) + .211 * rub)
      thigh(.087 * s * paws, 0, -.386 * paws)
      foot(.121 * s * plumeLag, 0, -.19 * plumeLag)
    }
    // 尾根先转向，尾尖稍后跟上。按经过的时间传递摆动，不依赖实际绘制帧数。
    const playful = .37 * curious + .67 * relaxed
    const flow = vitality * (1 - .93 * sleep) * (1 - .85 * travel)
    for (let i = 0; i < tail.length; i++) {
      const phase = time * 1.92 - .42 * i
      const lag = time - .034 * i
      const swish = motion.swish * quiet * sin(lag * 6.42) + playful * sin(lag * 9.3)
      tail[i](.041 * flow * sin(phase), flow * (.041 * sin(phase + .76) + .062 * swish),
        flow * (.06 * sin(phase) + .07 * swish) - (i ? .103 : .542) * plumeLag)
    }
    bell(.046 * breath, 0, -.32 * plumeLag + .155 * lean)
    fringe(.044 * breath, -.053 * lean, .15 * paws)
    if (seasonal) hat.scale.setScalar(1)
    for (const part of winter) part.visible = seasonal
    for (const part of bangs) part.visible = !seasonal
    // 只在快速动作期间提帧。哈欠和趴下完成后再降到熟睡档。
    if (pose === 'sleep') return age > 2.3 ? 10 : 30
    if (!friendly || (motion.wagging && quiet > .02) || playful > .03) return 60
    if (age < .5 || interest > .02 || relaxed > .02 ||
      abs(lookX - x) + abs(lookY - y) > .02 || motion.blink > 0 ||
      abs(motion.leftEar) + abs(motion.rightEar) + groom + stretch + sniff > .01) return 30
    return 20
  }
  return { root, head, contacts, update, dispose: () => releaseFox(scene) }
}
