import assert from 'node:assert/strict'
import { test } from 'node:test'
import { deploymentUsage } from '../src/utils/deploymentUsage.ts'

const sample = (second, cpu_millicores, memory_bytes) => ({
  at: new Date(1760000000000 + second * 1000).toISOString(), cpu_millicores, memory_bytes,
})
const usage = { state: 'ok', interval_seconds: 15, samples: [sample(0, 0, 0), sample(15, 0.037, 1), sample(90, 450, 8192)] }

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
