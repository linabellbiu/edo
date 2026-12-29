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
  function advance(seconds, pose = 'idle', { x = 0, y = 0, near = 0, pet = 0 } = {}) {
    for (let i = 0; i < Math.round(seconds * 30); ++i) {
      fox.update(pose, 'left', false, false, x, y, 1 / 30, near, pet)
    }
    fox.root.updateMatrixWorld()
  }
  return { ...fox, advance }
}

const bounds = object => new three.Box3().setFromObject(object, true)

test('站立时脚掌着地，迈步有支撑脚，挥手时腕关节把有分趾的掌垫翻向正面', t => {
  const { sides, advance } = sampleFox(t)
  const [left, right] = sides
  advance(.5)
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
  advance(.6, 'wave')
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
      const active = ['gaze', 'groom', 'stretch', 'sniff'].filter(k => Math.abs(a[k]) > .1)
      if (active.length === 0) stillFrames++
      else if (actions.at(-1) !== active[0]) actions.push(active[0])
      if (a.blink >= .85 && !closed) {
        if (t - last < .5) double = true
        last = t
      }
      closed = a.blink >= .85
    }
    assert.ok(stillFrames > 180)
    assert.deepEqual(new Set(actions), new Set(['gaze', 'groom', 'stretch', 'sniff']))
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
