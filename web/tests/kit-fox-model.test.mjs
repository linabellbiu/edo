import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as three from 'three'
import { loadFrontend } from './acceptanceHarness.mjs'

const idle = loadFrontend('../src/components/companion/kitFoxIdle.ts')
const { createKitFox } = loadFrontend('../src/components/companion/kitFoxModel.ts', {
  three, './kitFoxPaw': loadFrontend('../src/components/companion/kitFoxPaw.ts', { three }),
  './kitFoxIdle': idle,
})

function sampleFox(t) {
  const fox = createKitFox(() => .16)
  t.after(fox.dispose)
  function advance(seconds, pose = 'idle', { x = 0, y = 0, near = 0, pet = 0, perched = false, swing, upright } = {}) {
    for (let i = 0; i < Math.round(seconds * 30); ++i) {
      fox.update(pose, 'left', false, false, x, y, 1 / 30, near, pet, perched, { swing, upright })
    }
    fox.root.updateMatrixWorld()
  }
  return { ...fox, advance }
}

const bounds = object => new three.Box3().setFromObject(object, true)
const position = object => object.getWorldPosition(new three.Vector3())

test('提起时头先回正、四爪和尾巴滞后，手停稳后腿不再周期踢动', t => {
  const { head, tail, sides, advance } = sampleFox(t)
  advance(.55, 'drag', { swing: .7 })
  assert.ok(head.rotation.z > .2 && tail.rotation.z < -.3)
  assert.ok(sides.every(({ leg }) => leg.rotation.z < -.15))
  advance(1 / 30, 'drag', { swing: -.7 })
  assert.ok(head.rotation.z < -.2 && tail.rotation.z < -.25)
  advance(.6, 'drag', { swing: -.7 })
  assert.ok(tail.rotation.z > .3 && sides.every(({ leg }) => leg.rotation.z > .15))
  advance(1.5, 'drag')
  const feet = sides.map(({ foot }) => position(foot))
  advance(.45, 'drag')
  sides.forEach(({ foot }, i) => assert.ok(position(foot).distanceTo(feet[i]) < .01))
  assert.ok(Math.abs(tail.rotation.z) < .01)
})

test('起跳前先抬头再蹲下，向上跳和向前扑的脊背角度不同', t => {
  const { head, sides, advance } = sampleFox(t)
  advance(.4, 'lookUp')
  const high = position(head).y
  assert.ok(head.rotation.x < -.2)
  advance(.2, 'crouch')
  assert.ok(position(head).y < high - .35)
  advance(.4, 'jump', { upright: 1 })
  const vertical = position(head).y - position(sides[0].foot).y
  advance(.4, 'jump')
  assert.ok(vertical > position(head).y - position(sides[0].foot).y + .75)
})

test('坐在入口时头身比例平衡，后腿收起，前爪越过按钮边缘但不遮字', t => {
  const { head, sides, advance } = sampleFox(t)
  const edge = { perched: true }
  advance(.5, 'idle', edge)
  const headBox = bounds(head)
  const hips = bounds(sides[0].foot).union(bounds(sides[1].foot))
  assert.ok(headBox.max.x - headBox.min.x < 1.35 * (hips.max.x - hips.min.x))
  assert.ok(headBox.min.y > 1.35)
  const wrists = sides.map(s => position(s.hand))
  let highest = position(head).y, lowest = highest
  // 三维相机从前上方看向按钮，按最大档高度 104px 换算投影。
  const camera = new three.OrthographicCamera(-3, 3, 4.5, -.9, .1, 30)
  camera.position.set(0, .85, 9)
  camera.rotation.x = -.096
  camera.updateMatrixWorld()
  for (let frame = 0; frame < 80; frame++) {
    advance(1 / 30, 'idle', edge)
    highest = Math.max(highest, position(head).y)
    lowest = Math.min(lowest, position(head).y)
    for (const [i, { foot, leg, hand }] of sides.entries()) {
      assert.ok(leg.rotation.x < -.9 && Math.abs(bounds(foot).min.y) < .001)
      assert.ok(position(hand).distanceTo(wrists[i]) < .16)
      const toe = hand.localToWorld(new three.Vector3(0, -.382, 0)).project(camera)
      const depth = (1 - toe.y) * 104 * .75 - 104 * 1.25
      assert.ok(depth > 5 && depth < 10.5, `爪尖越过边缘 ${depth}px`)
    }
  }
  assert.ok(highest - lowest > .07)
  advance(.65, 'wave', edge)
  assert.ok(bounds(sides[0].hand).min.y < -.16 && position(sides[1].hand).y > 1)
  assert.ok(sides.every(s => s.leg.rotation.x < -.9))
})

test('理毛时抬爪擦到眼旁，随后俯身歇一会儿，另一爪保持支撑，翻腕连续', t => {
  const { head, sides: [left, right], advance } = sampleFox(t)
  const edge = { perched: true }
  advance(.6, 'idle', edge)
  const upright = position(head).y
  let wipe = 0, lounge = 0, resumed = false
  const last = left.hand.getWorldQuaternion(new three.Quaternion())
  for (let i = 0; i < 26 * 30; i++) {
    advance(1 / 30, 'idle', edge)
    const rotation = left.hand.getWorldQuaternion(new three.Quaternion())
    assert.ok(last.angleTo(rotation) < .4)
    last.copy(rotation)
    if (position(left.hand).distanceTo(position(left.eye)) < .49 && left.lid.visible) {
      assert.ok(bounds(right.hand).min.y < -.16)
      wipe++
    }
    if (position(head).y < upright - .65 && left.eye.visible) {
      assert.ok(bounds(left.hand).min.y < -.16 && bounds(right.hand).min.y < -.16)
      lounge++
    }
    if (lounge && position(head).y > upright - .2) resumed = true
  }
  assert.ok(wipe > 10 && lounge > 30 && resumed)
})

test('离开按钮后着地坐稳，前爪翻到掌垫朝下，迈步时与对侧后爪同时支撑', t => {
  const { sides, advance } = sampleFox(t)
  advance(.5, 'idle', { perched: true })
  advance(.6, 'jump')
  advance(.32, 'land')
  advance(1, 'idle')
  for (const { hand, foot, leg } of sides) {
    assert.ok(Math.abs(bounds(hand).min.y) < .002 && Math.abs(bounds(foot).min.y) < .002)
    assert.ok(leg.rotation.x < -.9)
    assert.ok(new three.Vector3(0, 0, -1).transformDirection(hand.matrixWorld).y < -.99)
  }
  advance(.8, 'walk')
  const raised = new Set()
  for (let i = 0; i < 32; ++i) {
    advance(1 / 30, 'walk')
    const heights = sides.map(s => bounds(s.hand).min.y)
    assert.ok(Math.abs(Math.min(...heights)) < .002)
    heights.forEach((y, j) => {
      if (y > .09) {
        raised.add(j)
        assert.ok(bounds(sides[1 - j].foot).min.y > .05)
      }
    })
  }
  assert.equal(raised.size, 2)
})

test('坐稳时后掌着地，迈步有支撑脚，挥手时腕关节把有分趾的掌垫翻向正面', t => {
  const { sides, advance } = sampleFox(t)
  const [left, right] = sides
  advance(.5, 'idle', { perched: true })
  for (const { foot, hand } of sides) {
    assert.ok(Math.abs(bounds(foot).min.y) < .001)
    const palm = hand.children[0].geometry, sole = foot.children[0].geometry
    assert.notEqual(palm, sole)
    for (const geo of [palm, sole]) {
      assert.ok(geo.index && geo.getAttribute('color'))
      const points = geo.getAttribute('position')
      const front = []
      for (let i = 0; i < points.count; ++i) {
        if ((geo === palm ? -points.getY(i) : points.getZ(i)) > (geo === palm ? .337 : .402)) {
          front.push(Math.sign(Math.round(points.getX(i) * 10)))
        }
      }
      assert.deepEqual(new Set(front), new Set([-1, 0, 1]))
    }
  }
  const palmDirection = () => new three.Vector3(0, 0, -1).transformDirection(right.hand.matrixWorld).z
  assert.ok(palmDirection() < 0)
  advance(.6, 'wave', { perched: true })
  assert.ok(palmDirection() > .6 && bounds(right.hand).max.y > bounds(left.hand).max.y + .6)
  advance(.8, 'walk')
  const raised = new Set()
  for (let i = 0; i < 32; ++i) {
    advance(1 / 30, 'walk')
    const heights = sides.map(s => bounds(s.foot).min.y)
    assert.ok(Math.abs(Math.min(...heights)) < .002)
    heights.forEach((y, i) => { if (y > .09) raised.add(i) })
  }
  assert.equal(raised.size, 2)
})

test('闲置时有单独的耳动、自然眨眼、先看再转头、呼吸和尾尖摆动', t => {
  const { head, sides: [l, r], tail, advance } = sampleFox(t)
  advance(.5)
  const ear = s => Math.abs(s.ear.rotation.z)
  const tailTip = () => tail.children[0].morphTargetInfluences[0]
  const height = head.parent.position.y
  advance(.37)
  assert.ok(ear(l) > ear(r) + .38)
  advance(.23)
  assert.ok(l.lid.visible && r.lid.visible && !l.eye.visible)
  const curled = tailTip()
  advance(.27)
  assert.ok(l.eye.visible && !l.lid.visible)
  const first = Math.abs(head.rotation.y)
  assert.ok(Math.abs(l.eye.position.x) > .015 && first < .1)
  advance(.84)
  assert.ok(Math.abs(head.rotation.y) > first + .18 && Math.abs(head.rotation.z) > .12)
  assert.ok(Math.abs(height - head.parent.position.y) > .04)
  assert.ok(curled - tailTip() > .25)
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

test('指针靠近先竖耳再歪头，来回抚摸才眯眼微笑，移开后解除注视', t => {
  const { sides: [l], head, advance } = sampleFox(t)
  const pointer = idle.createFoxPointer()
  advance(.2)
  pointer.move(-.19, -.16, 0, true)
  pointer.move(.19, -.16, 130, true)
  const near = pointer.sample(160, true, true)
  assert.equal(near.pet, 0)
  advance(4 / 30, 'idle', near)
  assert.ok(Math.abs(l.ear.rotation.z) < .13 && Math.abs(head.rotation.z) < .05)
  advance(.37, 'idle', near)
  assert.ok(Math.abs(l.ear.rotation.z) < .13 && Math.abs(head.rotation.z) > .12)
  assert.ok(pointer.move(-.18, -.16, 260, true))
  const pet = pointer.sample(520, true, true)
  assert.equal(pet.pet, 1)
  advance(.32, 'idle', pet)
  assert.ok(l.lid.visible && l.lid.scale.y < 0 && Math.abs(l.ear.rotation.z) > .65)
  const disabled = pointer.sample(520, false, false)
  assert.equal(disabled.pet + disabled.near + Math.hypot(disabled.x, disabled.y), 0)
  const away = pointer.sample(3000, true, true)
  assert.equal(away.near + away.pet + Math.hypot(away.x, away.y), 0)
  advance(.6, 'idle', away)
  assert.ok(l.eye.visible)
})

test('打盹先渐闭双眼，再趴下收尾，睡着仍有轻微呼吸，唤醒会抬头睁眼', t => {
  const { head, sides, advance, tail } = sampleFox(t)
  advance(.5)
  advance(1.1, 'sleep')
  assert.ok(sides.every(s => s.lid.visible))
  const y = () => head.getWorldPosition(new three.Vector3()).y
  const drowsy = y()
  advance(1.5, 'sleep')
  const asleep = y()
  assert.ok(asleep < drowsy - .65 && bounds(tail).max.y < 1.15)
  assert.ok(bounds(tail).max.z > position(sides[1].hand).z)
  assert.ok(sides.every(s => Math.abs(bounds(s.hand).min.y) < .08))
  advance(1.16, 'sleep')
  assert.ok(Math.abs(y() - asleep) > .01 && Math.abs(y() - asleep) < .13)
  advance(.6, 'wave')
  assert.ok(y() > asleep + .75 && sides.every(s => s.eye.visible))
})

test('狐狸在三维空间里渐进侧身，转向时头、尾和四肢分别运动', t => {
  const fox = createKitFox()
  t.after(fox.dispose)
  const advance = (pose, side, frames) => {
    for (let i = 0; i < frames; i++) fox.update(pose, side, false, false, 0, 0, 1 / 60)
  }
  advance('idle', 'right', 60)
  const bounds = new three.Box3().setFromObject(fox.root).getSize(new three.Vector3())
  assert.ok(bounds.z > 1 && bounds.y > 2 && bounds.x > 1)
  const startTail = fox.tail.rotation.y
  advance('walk', 'left', 1)
  assert.ok(fox.root.rotation.y > 0 && fox.tail.rotation.y > 0)
  assert.ok(fox.tail.rotation.y < startTail)
  advance('walk', 'left', 45)
  assert.ok(fox.root.rotation.y < -1.3)
  const [left, right] = fox.sides
  assert.ok(left.leg.rotation.x * right.leg.rotation.x < 0)
  assert.ok((left.arm.rotation.x - right.arm.rotation.x) * (left.leg.rotation.x - right.leg.rotation.x) < 0)
  const head = fox.head.rotation.x
  advance('jump', 'right', 25)
  assert.ok(fox.root.rotation.y > 1.3)
  assert.ok(fox.head.rotation.x < head - .5)
  assert.ok(left.arm.rotation.x < -1 && left.leg.rotation.x > 1)
  advance('land', 'right', 18)
  assert.ok(Math.abs(fox.root.rotation.y) < .5)
})

test('减少动态效果时姿势稳定，卸载时共享的几何体和材质只释放一次', () => {
  const fox = createKitFox()
  const freeze = () => {
    fox.update('idle', 'left', true, true, 0, 0, 1 / 30)
    fox.root.updateMatrixWorld()
    const transforms = []
    fox.root.traverse(node => transforms.push(...node.matrixWorld.elements))
    return transforms
  }
  const pose = freeze()
  assert.ok(pose.every(Number.isFinite))
  assert.deepEqual(freeze(), pose)
  const used = new Set()
  fox.root.traverse(node => {
    if (node.isMesh) { used.add(node.geometry); used.add(node.material) }
  })
  const disposed = []
  for (const item of used) item.addEventListener('dispose', () => disposed.push(item))
  fox.dispose()
  assert.equal(disposed.length, used.size)
  assert.equal(new Set(disposed).size, used.size)
})
