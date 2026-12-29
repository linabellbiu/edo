import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import * as three from 'three'
import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js'
import { MeshoptDecoder } from 'three/addons/libs/meshopt_decoder.module.js'
import { loadFrontend } from './acceptanceHarness.mjs'

const idle = loadFrontend('../packages/kit-pet/src/kitFoxIdle.ts')
const rig = loadFrontend('../packages/kit-pet/src/kitFoxRig.ts', { three })
const { createKitFox } = loadFrontend('../packages/kit-pet/src/kitFoxModel.ts', {
  three, './kitFoxRig': rig, './kitFoxIdle': idle,
})
const bytes = readFileSync(new URL('../packages/kit-pet/src/assets/kit.glb', import.meta.url))
const loader = new GLTFLoader().setMeshoptDecoder(MeshoptDecoder)
// Node 没有浏览器的位图解码器。检查内嵌材质字节，蒙皮、动作和顶点仍走实际加载器。
loader.register(parser => ({
  name: 'KitEmbeddedMaps',
  async loadTexture(index) {
    const image = parser.json.images[parser.json.textures[index].source]
    assert.equal(image.mimeType, 'image/jpeg')
    assert.equal(image.uri, undefined)
    const data = new Uint8Array(await parser.getDependency('bufferView', image.bufferView))
    assert.deepEqual([...data.subarray(0, 2), ...data.subarray(-2)], [255, 216, 255, 217])
    return new three.Texture()
  },
}))
const camera = rig.createFoxCamera()
camera.updateMatrixWorld()
const sides = ['_L', '_R']
const edge = { perched: true }

// 使用浏览器实际加载的 GLB。按最大蒙皮权重分组，再量变形后的顶点，避免只检查骨头位置。
function regions(mesh) {
  const { position, skinIndex, skinWeight } = mesh.geometry.attributes
  const groups = new Map()
  for (let i = 0; i < position.count; i++) {
    let slot = 0
    for (let j = 1; j < 4; j++) {
      if (skinWeight.getComponent(i, j) > skinWeight.getComponent(i, slot)) slot = j
    }
    const name = mesh.skeleton.bones[skinIndex.getComponent(i, slot)].name
    if (!groups.has(name)) groups.set(name, [])
    groups.get(name).push(i)
  }
  return groups
}

async function sampleFox(t) {
  const asset = await loader.parseAsync(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.length), '')
  const fox = createKitFox(asset, () => .16)
  t?.after(fox.dispose)
  const node = name => fox.root.getObjectByName(name)
  const at = name => node(name).getWorldPosition(new three.Vector3())
  const rotation = name => node(name).getWorldQuaternion(new three.Quaternion())
  const skin = node('CoatPlush'), groups = regions(skin)
  const sole = new three.Vector3(0, -1, 0).applyQuaternion(rotation('hand_L').invert())
  const palm = () => sole.clone().applyQuaternion(rotation('hand_L'))
  function bounds(name, project = false) {
    const box = new three.Box3(), vertex = new three.Vector3()
    const parts = name === 'tail' ? ['tail', 'tail1', 'tail2', 'tail3', 'tail4', 'tail5']
      : name.startsWith('hand') ? [name, name.replace('hand', 'toes')] : [name]
    for (const part of parts) {
      for (const i of groups.get(part)) {
        skin.getVertexPosition(i, vertex).applyMatrix4(skin.matrixWorld)
        box.expandByPoint(project ? vertex.project(camera) : vertex)
      }
    }
    return box
  }
  function advance(seconds, pose = 'idle', options = {}) {
    const { x = 0, y = 0, near = 0, pet = 0, perched = false, facing = 'left', seasonal = false, reduced = false } = options
    for (let i = 0; i < Math.round(seconds * 30); ++i) {
      fox.update(pose, facing, seasonal, reduced, x, y, 1 / 30, near, pet, perched, options)
    }
    fox.root.updateMatrixWorld(true)
  }
  return { ...fox, advance, node, at, rotation, bounds, palm }
}

test('毛发、围巾和五官使用同一副骨架，季节切换只替换帽子和前额毛', async t => {
  const { root, node, advance } = await sampleFox(t)
  advance(.1)
  const skeleton = node('CoatPlush').skeleton
  assert.equal(skeleton.bones.length, 41)
  const groom = regions(node('CoatGroom'))
  for (const name of ['head', 'ear_L', 'ear_R', 'chest', 'tail', 'tail5']) assert.ok(groom.has(name), name)
  root.traverse(o => {
    if (!o.isMesh) return
    assert.equal(o.skeleton, skeleton)
    const { color, position, skinWeight } = o.geometry.attributes
    assert.ok(o.geometry.index && color.count === position.count)
    for (let i = 0; i < skinWeight.count; i++) {
      const total = skinWeight.getX(i) + skinWeight.getY(i) + skinWeight.getZ(i) + skinWeight.getW(i)
      assert.ok(Math.abs(total - 1) < .001)
    }
  })
  assert.ok(node('QuiffGroom').visible && !node('WinterPlush').visible && !node('WinterGroom').visible)
  advance(.1, 'idle', { seasonal: true })
  assert.ok(node('WinterPlush').visible && node('WinterGroom').visible && node('WinterSilk').visible && node('hat').scale.x === 1)
  assert.ok(!node('QuiffGroom').visible && !node('QuiffPlush').visible)
  advance(.1)
  assert.ok(node('QuiffGroom').visible && !node('WinterSilk').visible)
})

test('短绒和织物随模型加载，外层毛束单面渐隐，切换季节复用底绒贴图', async t => {
  const { node, root } = await sampleFox(t)
  const undercoat = node('CoatPlush').material.map
  assert.ok(undercoat && node('CoatSilk').material.map)
  assert.equal(node('WinterPlush').material.map, undercoat)
  assert.equal(node('QuiffPlush').material.map, undercoat)
  assert.notEqual(node('CoatSilk').material.map, undercoat)
  let triangles = 0
  root.traverse(o => {
    if (o.isMesh) triangles += o.geometry.index.count / 3
  })
  assert.ok(triangles <= 123000 && bytes.length < 1_150_000)
  for (const name of ['CoatGroom', 'QuiffGroom', 'WinterGroom']) {
    const { material, geometry } = node(name)
    assert.ok(material.transparent && !material.depthWrite)
    assert.equal(material.side, three.FrontSide)
    const { color } = geometry.attributes
    assert.equal(color.itemSize, 4)
    let tips = 0, roots = 0
    for (let i = 0; i < color.count; i++) {
      if (color.getW(i) < .01) tips++
      if (color.getW(i) > .7) roots++
    }
    assert.ok(tips > color.count * .15 && roots > color.count * .3, name)
  }
})

test('提起时头先回正、四爪和尾巴滞后，手停稳后腿不再周期踢动', async t => {
  const { head, at, advance } = await sampleFox(t)
  advance(.55, 'drag', { swing: .86 })
  const feet = () => sides.map(s => at('foot' + s))
  const start = feet()
  assert.ok(head.rotation.z > .2 && at('tail5').y < -.7)
  advance(1 / 30, 'drag', { swing: -.86 })
  assert.ok(head.rotation.z < -.2 && at('tail5').y < -.5)
  const reversing = feet()
  advance(.6, 'drag', { swing: -.86 })
  assert.ok(at('tail5').y > 1)
  feet().forEach((p, i) => assert.ok(p.x > reversing[i].x && reversing[i].x > start[i].x))
  advance(1.5, 'drag')
  const stopped = [...feet(), at('tail5')]
  advance(.45, 'drag')
  ;[...feet(), at('tail5')].forEach((p, i) => assert.ok(p.distanceTo(stopped[i]) < .01))
})

test('最大幅度左右甩动时，实际相机不裁掉尾尖、耳朵或毛发', async t => {
  const { root, advance } = await sampleFox(t)
  for (const facing of ['left', 'right']) {
    for (const swing of [.86, -.86]) {
      advance(.9, 'drag', { facing, swing, seasonal: true })
      root.traverseVisible(o => {
        if (!o.isMesh) return
        const box = new three.Box3().setFromObject(o, true)
        box.applyMatrix4(camera.matrixWorldInverse).applyMatrix4(camera.projectionMatrix)
        assert.ok(box.min.x > -1 && box.max.x < 1 && box.min.y > -1 && box.max.y < 1, o.name)
      })
    }
  }
})

test('起跳前先抬头再蹲下，向上跳和向前扑的脊背角度不同', async t => {
  const { head, at, advance } = await sampleFox(t)
  advance(.4, 'lookUp', edge)
  const high = at('head').y
  assert.ok(head.rotation.x < -.2)
  advance(.2, 'crouch', edge)
  assert.ok(at('head').y < high - .35)
  advance(.4, 'jump', { flight: { upright: 1, dive: 0, brace: 0 } })
  const vertical = at('head').y - at('foot_R').y
  advance(.4, 'jump')
  assert.ok(vertical > at('head').y - at('foot_R').y + .75)
})

test('双向俯冲都前低后高，前掌先探地，后脚跟进压肩后才抬头', async t => {
  const { advance, at, bounds } = await sampleFox(t)
  for (const facing of ['left', 'right']) {
    advance(.5, 'drag', { facing })
    advance(.4, 'jump', { facing, flight: { upright: 0, dive: 1, brace: 0 } })
    const head = at('head'), hips = at('hips')
    assert.ok((head.x - hips.x) * (facing === 'left' ? -1 : 1) > 1)
    assert.ok(head.y < hips.y - .5 && at('tail5').y > hips.y + 1)
    assert.ok(bounds('tail', true).max.y < 1)
    advance(.23, 'jump', { facing, flight: { upright: 0, dive: 1, brace: 1 } })
    const reaching = at('head').y
    for (const s of sides) {
      assert.ok(Math.abs(bounds('hand' + s).min.y) < .04)
      assert.ok(bounds('foot' + s).min.y > .1)
    }
    advance(.1, 'land', { facing })
    assert.ok(at('head').y < reaching - .12)
    for (const s of sides) {
      for (const limb of ['hand', 'foot']) assert.ok(Math.abs(bounds(limb + s).min.y) < .04)
    }
    advance(.2, 'land', { facing })
    assert.ok(at('head').y > reaching + .3)
  }
})

test('坐在入口时头身比例平衡，后腿收起，前爪越过按钮边缘但不遮字', async t => {
  const { at, bounds, advance } = await sampleFox(t)
  advance(.5, 'idle', edge)
  const headBox = bounds('head')
  const hips = bounds('foot_L').union(bounds('foot_R'))
  assert.ok(headBox.max.x - headBox.min.x < 1.35 * (hips.max.x - hips.min.x))
  assert.ok(headBox.min.y > 1.35)
  const wrists = sides.map(s => at('hand' + s))
  let highest = at('head').y, lowest = highest
  for (let frame = 0; frame < 80; frame++) {
    advance(1 / 30, 'idle', edge)
    highest = Math.max(highest, at('head').y)
    lowest = Math.min(lowest, at('head').y)
    for (const [i, s] of sides.entries()) {
      assert.ok(at('knee' + s).z > at('hip' + s).z && Math.abs(bounds('foot' + s).min.y) < .01)
      assert.ok(at('hand' + s).distanceTo(wrists[i]) < .16)
      // 画布高是点击区的 11/6，向上偏移 5/12。用最大档 104px 验证实际爪尖投影。
      const y = bounds('hand' + s, true).min.y
      const depth = (1 - y) * 104 * 11 / 12 - 104 * 17 / 12
      assert.ok(depth > 5 && depth < 10.5, `爪尖越过边缘 ${depth}px`)
    }
  }
  assert.ok(highest - lowest > .07)
  advance(.65, 'wave', edge)
  assert.ok(bounds('hand_R').min.y < -.16 && at('hand_L').y > 1)
  advance(.65, 'think', edge)
  assert.ok(bounds('hand_L').min.y < -.16 && at('hand_R').y > 1)
})

test('理毛时抬爪擦到眼旁，随后俯身歇一会儿，另一爪保持支撑，翻腕连续', async t => {
  const { node, at, rotation, bounds, advance } = await sampleFox(t)
  const armLength = s => at('arm' + s).distanceTo(at('elbow' + s))
  const forearmLength = s => at('elbow' + s).distanceTo(at('hand' + s))
  const upper = armLength('_R'), lower = forearmLength('_R')
  advance(.6, 'idle', edge)
  const upright = at('head').y
  let wipe = 0, lounge = 0, resumed = false
  const last = rotation('hand_R')
  for (let i = 0; i < 26 * 30; i++) {
    advance(1 / 30, 'idle', edge)
    const wrist = rotation('hand_R')
    assert.ok(last.angleTo(wrist) < .4)
    last.copy(wrist)
    if (at('toes_R').distanceTo(at('eye_R')) < .49 && node('lid_R').scale.x > .9) {
      assert.ok(bounds('hand_L').min.y < -.15)
      wipe++
    }
    if (at('head').y < upright - .65 && node('eye_R').scale.x > .9) {
      for (const s of sides) {
        assert.ok(bounds('hand' + s).min.y < -.12)
        assert.ok(Math.abs(bounds('foot' + s).min.y) < .01, '俯身时后爪仍应贴地')
        assert.ok(Math.abs(armLength(s) - upper) < upper * .08, '弯肘不能压短上臂')
      }
      lounge++
    }
    if (lounge && at('head').y > upright - .2) resumed = true
  }
  assert.ok(wipe > 10 && lounge > 30 && resumed)
  advance(.65, 'think', edge)
  assert.ok(Math.abs(armLength('_R') - upper) < .01 && Math.abs(forearmLength('_R') - lower) < .01,
    '托腮时通过弯肘让爪子贴近脸颊，保持骨长')
})

test('落地后前掌朝下，走跑交替支撑，抬起的前爪和对侧后爪同步', async t => {
  const { advance, bounds, palm } = await sampleFox(t)
  advance(.5, 'idle', edge)
  advance(.6, 'jump')
  advance(.32, 'land')
  advance(1, 'idle')
  for (const s of sides) {
    assert.ok(Math.abs(bounds('hand' + s).min.y) < .04 && Math.abs(bounds('foot' + s).min.y) < .01)
  }
  assert.ok(palm().y < -.99)
  for (const pose of ['walk', 'run']) {
    advance(.8, pose)
    const raised = new Set()
    for (let i = 0; i < 32; ++i) {
      advance(1 / 30, pose)
      const hands = sides.map(s => bounds('hand' + s).min.y)
      const feet = sides.map(s => bounds('foot' + s).min.y)
      // 帧间四元数插值后，着地点相对画面底线的误差控制在约 1px。
      assert.ok(Math.abs(Math.min(...hands)) < .04 && Math.abs(Math.min(...feet)) < .04)
      hands.forEach((y, j) => {
        if (y > .09) {
          raised.add(j)
          assert.ok(feet[1 - j] > .05)
        }
      })
    }
    assert.equal(raised.size, 2)
  }
})

test('前腕向圆掌自然放宽，分趾只占掌前端，四爪都有随骨骼运动的短绒', async t => {
  const { node, advance, bounds } = await sampleFox(t)
  const skin = node('CoatPlush'), groups = regions(skin), groom = regions(node('CoatGroom'))
  const { position } = skin.geometry.attributes
  const span = (indices, axis) => {
    const values = indices.map(i => position.getComponent(i, axis))
    return Math.max(...values) - Math.min(...values)
  }
  advance(.5, 'idle', edge)
  for (const s of sides) {
    for (const joint of ['hand', 'toes', 'foot']) assert.ok(groom.has(joint + s), joint + s)
    // 在绑定姿态量腕部横截面和整个掌面。GLB 的 Y 轴向上，Z 轴朝向趾尖。
    const wrist = groups.get('elbow' + s).filter(i => Math.abs(position.getY(i) + .75) < .015)
    const digits = groups.get('toes' + s)
    const paw = [...groups.get('hand' + s), ...digits]
    assert.ok(wrist.length > 0 && span(wrist, 0) < .8 * span(paw, 0))
    assert.ok(span(digits, 2) < span(paw, 2) / 3)
    const size = bounds('hand' + s, true).getSize(new three.Vector3())
    const width = size.x * (camera.right - camera.left)
    const height = size.y * (camera.top - camera.bottom)
    assert.ok(width > height && width < 1.65 * height, '搭在按钮上的爪子应宽而圆')
  }
})

test('四爪各有三个独立趾垫，挥手时腕关节把掌垫翻向正面', async t => {
  const { advance, node, bounds, palm } = await sampleFox(t)
  advance(.5, 'idle', edge)
  const pads = node('CoatVelvet'), groups = regions(pads)
  const { position, color } = pads.geometry.attributes
  for (const s of sides) {
    for (const joint of ['hand', 'foot']) {
      const vertices = [...groups.get(joint + s)]
      if (joint === 'hand') {
        // 前趾单独绑定，抬爪时趾垫随趾尖转动，掌垫仍跟随手腕。
        const digits = groups.get('toes' + s)
        assert.ok(digits?.length && digits.every(i => color.getX(i) > .6))
        assert.ok(vertices.every(i => color.getX(i) <= .6))
        vertices.push(...digits)
      }
      const toes = vertices.filter(i => color.getX(i) > .6)
      assert.ok(toes.length > 0 && toes.length < vertices.length)
      const xs = toes.map(i => position.getX(i)).sort((a, b) => a - b)
      const gaps = xs.filter((v, i) => i && v - xs[i - 1] > .015)
      assert.equal(gaps.length, 2)
    }
  }
  assert.ok(palm().z < 0)
  advance(.6, 'wave', edge)
  assert.ok(palm().z > .6 && bounds('hand_L').max.y > bounds('hand_R').max.y + .6)
})

test('闲置时有单独的耳动、自然眨眼、先看再转头、呼吸和尾尖摆动', async t => {
  const { advance, node, at, head } = await sampleFox(t)
  advance(.5)
  const ears = sides.map(s => node('ear' + s).quaternion.clone())
  const iris = node('iris_R').position.x
  const height = at('head').y
  advance(.37)
  assert.ok(ears[1].angleTo(node('ear_R').quaternion) > ears[0].angleTo(node('ear_L').quaternion) + .38)
  advance(.23)
  assert.ok(sides.every(s => node('lid' + s).scale.x > .9 && node('eye' + s).scale.x < .01))
  const curled = at('tail5')
  advance(.3)
  assert.ok(node('eye_R').scale.x > .9 && node('lid_R').scale.x < .01)
  const first = Math.abs(head.rotation.y)
  assert.ok(Math.abs(node('iris_R').position.x - iris) > .014 && first < .1)
  advance(.84)
  assert.ok(Math.abs(head.rotation.y) > first + .18 && Math.abs(head.rotation.z) > .12)
  assert.ok(Math.abs(height - at('head').y) > .04)
  assert.ok(curled.distanceTo(at('tail5')) > .25)
})

test('空闲时两轮摆尾经过中线也保持连续，动作间歇降频，抚摸再提帧', async t => {
  const { update, at } = await sampleFox(t)
  const tick = (pose = 'idle', pet = 0) => update(pose, 'left', false, false, 0, 0, 1 / 60, 0, pet, true)
  let last, fastest = 0, resting = 0
  for (let i = 1; i <= 11 * 60; i++) {
    const fps = tick()
    const phase = i / 60 % 6.86
    const tip = at('tail5').project(camera)
    if (phase >= 1.72 && phase < 3.93) {
      assert.equal(fps, 60)
      // 常规尺寸画布的屏幕投影，保留摆幅，同时限制尾尖单帧跳动。
      fastest = Math.max(fastest, Math.hypot((tip.x - last.x) * 68.33, (tip.y - last.y) * 75.17))
    }
    if (fps === 20) resting++
    last = tip
  }
  assert.ok(fastest > .9 && fastest < 2.3)
  assert.ok(resting > 60)
  assert.equal(tick('rest', 1), 60)
  assert.equal(tick('sleep'), 30)
  for (let i = 0; i < 150; i++) tick('sleep')
  assert.equal(tick('sleep'), 10)
})

test('空闲动作交替并保留停顿，不同顺序都有理毛和伸懒腰，单眨和连眨都有', () => {
  const watch = (r) => {
    const sample = idle.createFoxIdle(() => r)
    let stillFrames = 0, closed = false, double = false, last = 0
    const actions = []
    for (let i = 0; i < 30 * 30; i++) {
      const t = i / 30, a = sample(t)
      const active = ['gaze', 'groom', 'stretch', 'sniff', 'lounge'].filter(k => Math.abs(a[k]) > .1)
      if (active.length === 0) stillFrames++
      else if (actions.at(-1) !== active[0]) actions.push(active[0])
      if (a.blink >= .85 && !closed) {
        if (t - last < .5) double = true
        last = t
      }
      closed = a.blink >= .85
    }
    assert.ok(stillFrames > 180)
    assert.deepEqual(new Set(actions), new Set(['gaze', 'groom', 'stretch', 'sniff', 'lounge']))
    return { actions, double }
  }
  const fast = watch(.1), slow = watch(.87)
  assert.notDeepEqual(fast.actions, slow.actions)
  assert.ok(fast.double && !slow.double)
})

test('指针靠近先竖耳再歪头，来回抚摸才眯眼微笑，移开后解除注视', async t => {
  const { node, head, advance } = await sampleFox(t)
  const pointer = idle.createFoxPointer()
  advance(.2)
  const ear = node('ear_R').quaternion.clone()
  pointer.move(-.19, -.16, 0, true)
  pointer.move(.19, -.16, 130, true)
  const near = pointer.sample(160, true, true)
  assert.equal(near.pet, 0)
  advance(4 / 30, 'idle', near)
  assert.ok(ear.angleTo(node('ear_R').quaternion) > .15 && Math.abs(head.rotation.z) < .1)
  advance(.37, 'idle', near)
  assert.ok(Math.abs(head.rotation.z) > .2)
  assert.ok(pointer.move(-.18, -.16, 260, true))
  const pet = pointer.sample(520, true, true)
  assert.equal(pet.pet, 1)
  advance(.32, 'idle', pet)
  assert.ok(node('lid_R').scale.y > .9 && Math.abs(node('lid_R').rotation.z) > 3)
  assert.ok(ear.angleTo(node('ear_R').quaternion) > .65)
  const disabled = pointer.sample(520, false, false)
  assert.equal(disabled.pet + disabled.near + Math.hypot(disabled.x, disabled.y), 0)
  const away = pointer.sample(3000, true, true)
  assert.equal(away.near + away.pet + Math.hypot(away.x, away.y), 0)
  advance(.6, 'idle', away)
  assert.ok(node('eye_R').scale.x > .9)
})

test('打盹先打哈欠、闭眼，再趴下收尾，睡着仍有轻微呼吸，唤醒会抬头睁眼', async t => {
  const { at, node, bounds, advance } = await sampleFox(t)
  advance(.5)
  const tip = at('tail5')
  advance(.6, 'sleep')
  assert.ok(node('jaw').scale.y > 1.6)
  advance(.5, 'sleep')
  assert.ok(sides.every(s => node('lid' + s).scale.x > .9))
  const drowsy = at('head').y
  advance(1.5, 'sleep')
  const asleep = at('head').y
  assert.ok(asleep < drowsy - .65 && bounds('tail').max.y < 1.35 && node('jaw').scale.y < .05)
  assert.ok(at('tail5').z > tip.z + 1.5 && at('tail5').z > at('head').z)
  assert.ok(sides.every(s => Math.abs(bounds('hand' + s).min.y) < .08))
  advance(1.16, 'sleep')
  const breath = Math.abs(at('head').y - asleep)
  assert.ok(breath > .01 && breath < .13)
  advance(.6, 'wave')
  assert.ok(at('head').y > asleep + .75 && sides.every(s => node('eye' + s).scale.x > .9))
})

test('熟睡呼吸带动胸腹和头部，低帧率下仍按呼气节奏起伏，四爪贴地', async t => {
  const { advance, update, at, root, bounds } = await sampleFox(t)
  advance(.5, 'idle', edge)
  advance(3, 'sleep', edge)
  let age = 3
  const contacts = ['toes_L', 'toes_R', 'foot_L', 'foot_R']
  const anchors = contacts.map(at)
  const peaks = [], lows = []
  // 交替模拟 80/120 ms 的熟睡帧间隔，检查真实蒙皮表面，不能整只抬起。
  for (let i = 0; i < 108; i++) {
    const dt = i % 2 ? .12 : .08
    age += dt
    assert.equal(update('sleep', 'left', false, false, 0, 0, dt, 0, 0, true), 10)
    root.updateMatrixWorld(true)
    contacts.forEach((name, j) => assert.ok(at(name).distanceTo(anchors[j]) < .002, name))
    const phase = (age - idle.firstExhale) % idle.sleepCycle
    const peak = phase < .1
    if (!peak && Math.abs(phase - 2.1) > .045) continue
    const sample = ['chest', 'spine', 'head'].map(name => bounds(name).max.y)
    ;(peak ? peaks : lows).push(sample)
    for (const s of sides) assert.ok(Math.abs(bounds('hand' + s).min.y) < .02)
  }
  assert.equal(peaks.length, 3)
  assert.equal(lows.length, 3)
  for (let i = 0; i < peaks.length; i++) {
    const [chest, belly, head] = peaks[i].map((y, j) => y - lows[i][j])
    assert.ok(chest > .13 && chest < .17)
    assert.ok(belly > .06 && belly < chest && head > .07 && head < chest)
  }
  advance(.1, 'sleep', { ...edge, reduced: true })
  const still = at('chest')
  advance(1.6, 'sleep', { ...edge, reduced: true })
  assert.ok(at('chest').distanceTo(still) < .0001)
})

test('狐狸在三维空间里渐进侧身，转向时头、尾和四肢分别运动', async t => {
  const { root, head, at, advance } = await sampleFox(t)
  const right = { facing: 'right' }
  advance(1, 'idle', right)
  const size = new three.Box3().setFromObject(root, true).getSize(new three.Vector3())
  assert.ok(size.z > 1 && size.y > 2 && size.x > 1)
  const tail = at('tail5')
  advance(1 / 30, 'walk')
  assert.ok(root.rotation.y > -.5 && root.rotation.y < 0)
  assert.ok(tail.distanceTo(at('tail5')) > .1 && at('tail5').z < -.5)
  advance(.75, 'walk')
  assert.ok(root.rotation.y < -1.3)
  assert.ok((at('hand_R').x - at('hand_L').x) * (at('foot_R').x - at('foot_L').x) < 0)
  const angle = head.rotation.x
  advance(.42, 'jump', right)
  assert.ok(root.rotation.y > 1.3 && head.rotation.x < angle - .3)
  assert.ok(at('hand_L').x > 1 && at('foot_L').x < -1)
  advance(.3, 'land', right)
  assert.ok(Math.abs(root.rotation.y) < .5)
})

test('减少动态效果时姿势稳定，卸载时共用的骨骼、几何体和材质只释放一次', async () => {
  const fox = await sampleFox()
  const freeze = () => {
    fox.advance(1 / 30, 'idle', { seasonal: true, reduced: true })
    const transforms = []
    fox.root.traverse(node => transforms.push(...node.matrixWorld.elements))
    return transforms
  }
  const pose = freeze()
  assert.ok(pose.every(Number.isFinite))
  assert.deepEqual(freeze(), pose)
  const used = new Set()
  fox.root.traverse(node => {
    if (!node.isMesh) return
    used.add(node.geometry)
    used.add(node.material)
    if (node.material.map) used.add(node.material.map)
  })
  const disposed = []
  for (const item of used) item.addEventListener('dispose', () => disposed.push(item))
  const skeleton = fox.node('CoatPlush').skeleton
  skeleton.computeBoneTexture()
  const texture = skeleton.boneTexture
  texture.addEventListener('dispose', () => disposed.push(texture))
  used.add(texture)
  fox.dispose()
  assert.equal(disposed.length, used.size)
  assert.equal(new Set(disposed).size, used.size)
})
