import assert from 'node:assert/strict'
import { test } from 'node:test'
import { deploymentUsage } from '../src/utils/deploymentUsage.ts'
import { usagePreference } from '../src/utils/monitorTimeRange.ts'

const sample = (second, cpu_millicores, memory_bytes) => ({
  at: new Date(1760000000000 + second * 1000).toISOString(), cpu_millicores, memory_bytes,
})
const usage = { state: 'ok', interval_seconds: 15, samples: [sample(0, 0, 0), sample(15, 0.037, 1), sample(90, 450, 8192)] }

test('7 天坐标轴只显示最近 72 小时，峰值与近期明细各自按采样间隔断线', () => {
  const day = 86400
  for (const interval of [300, 900]) {
    const samples = [-4*day, -3*day, -3*day+1, -3*day+1+interval, -interval-120, -120, -105, 0].map((at,i) => sample(at, i, i*2))
    const view = deploymentUsage({...usage, samples, history_before: sample(-120).at, history_interval_seconds: interval}, undefined, false, 10080)
    assert.equal(view.to - view.from, 7*day)
    assert.equal(view.timestamps[0], view.to - 3*day+1)
    assert.deepEqual(view.cpu, [2,3,null,4,5,6,null,7])
    assert.deepEqual(view.memory, [4,6,null,8,10,12,null,14])
  }
})

test('按服务端时间裁切四档用量，断采后保留空白，不把有限历史撑满一小时', () => {
  const samples = [0, 1799, 1800, 2700, 3300, 3570, 3600, 3601].map(v => sample(v, v, v * 2))
  const hour = { ...usage, samples, from: sample(0).at, to: sample(3600).at }
  for (const [minutes, expected] of [[5, 3], [15, 4], [30, 5], [60, 7]]) {
    const view = deploymentUsage(hour, undefined, false, minutes)
    assert.equal(view.to - view.from, minutes * 60)
    assert.equal(view.cpu.filter(v => v != null).length, expected)
    assert.equal(view.timestamps[0], view.from)
    assert.equal(view.cpu.at(-1), 3600)
    assert.equal(view.memory.at(-1), 7200)
    assert.ok(view.cpu.includes(null))
  }
  const short = deploymentUsage({ ...hour, samples: samples.slice(-3) }, undefined, false, 60)
  assert.equal(short.timestamps[0] - short.from, 3570)
  assert.deepEqual(short.cpu, [3570, 3600])
  assert.deepEqual(deploymentUsage(hour).cpu, deploymentUsage(hour, undefined, false, 15).cpu)
})

test('时间偏好按用户及项目隔离，禁用存储或格式无效时仍能查看默认范围', () => {
  const saved = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  const store = new Map()
  try {
    Object.defineProperty(globalThis, 'localStorage', { configurable: true,
      value: { getItem: key => store.get(key), setItem: (key, value) => store.set(key, value) } })
    usagePreference('alice', 'one').write(60)
    assert.equal(usagePreference('alice', 'one').read(), 60)
    assert.equal(usagePreference('bob', 'one').read(), 15)
    assert.equal(usagePreference('alice', 'two').read(), 15)
    usagePreference('', 'one').write(30)
    assert.equal(store.size, 1)
    store.set([...store.keys()][0], '888')
    assert.equal(usagePreference('alice', 'one').read(), 15)
    Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw new Error('disabled') } })
    usagePreference('alice', 'one').write(5)
    assert.equal(usagePreference('alice', 'one').read(), 15)
  } finally {
    if (saved) Object.defineProperty(globalThis, 'localStorage', saved)
    else delete globalThis.localStorage
  }
})

test('应用用量区分真实零值和缺采，按真实时间断线并保留小数毫核', () => {
  const result = deploymentUsage(usage)
  assert.deepEqual(result.cpu, [0, 0.037, null, 450])
  assert.deepEqual(result.memory, [0, 1, null, 8192])
  assert.deepEqual(result.timestamps.map(t => t - 1760000000), [0, 15, 52.5, 90])
  assert.equal(result.state, 'ok')
})

test('等待、无权限和同步失败都不复用之前的样本，已过期数据带标识', () => {
  assert.equal(deploymentUsage().state, 'none')
  for (const state of ['pending', 'unavailable']) {
    for (const data of [deploymentUsage(usage, {state}), deploymentUsage({...usage, state})]) {
      assert.equal(data.state, state)
      assert.deepEqual(data.cpu, [])
    }
  }
  assert.deepEqual(deploymentUsage(usage, {state:'ok'}, true).timestamps, [])
  assert.equal(deploymentUsage(usage, {state:'stale'}).state, 'stale')
  assert.equal(deploymentUsage({...usage, state:'stale'}).memory.at(-1), 8192)
})

test('空样本和不完整的采集结果不会显示成零或继续使用上个值', () => {
  for (const samples of [[], [sample(1, NaN, 12)], [sample(1, 0, 1), sample(2, 1, -1)]]) {
    assert.equal(deploymentUsage({...usage,samples}).state, 'unavailable')
  }
})
