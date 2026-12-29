import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as three from 'three'
import { loadFrontend } from './acceptanceHarness.mjs'

const { createKitFox } = loadFrontend('../src/components/companion/kitFoxModel.ts', { three })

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
