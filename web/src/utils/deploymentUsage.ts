import type { RuntimeUsage } from '@/types/deploymentRuntime'
import type { ResourceSnapshot } from '@/types/resourceSnapshot'

export function deploymentUsage(usage?: RuntimeUsage, snapshot?: ResourceSnapshot, failed = false) {
  const timestamps: number[] = []
  const cpu: (number | null)[] = []
  const memory: (number | null)[] = []
  const empty = { timestamps, cpu, memory }
  if (failed || snapshot?.state === 'unavailable') return { ...empty, state: 'unavailable' }
  if (snapshot?.state === 'pending') return { ...empty, state: 'pending' }
  if (!usage || !['ok', 'stale'].includes(usage.state)) return { ...empty, state: usage?.state || 'none' }

  // 按采集时间绘制，跨越缺采区间时断线，避免把缺失值画成 0。
  const gap = usage.interval_seconds * 2.5
  for (const sample of usage.samples ?? []) {
    const time = Date.parse(sample.at) / 1000
    const previous = timestamps.at(-1)
    if (!Number.isFinite(time) || (previous !== undefined && time <= previous)) continue
    if (previous !== undefined && gap > 0 && time - previous > gap) {
      timestamps.push((time + previous) / 2)
      cpu.push(null)
      memory.push(null)
    }
    timestamps.push(time)
    cpu.push(Number.isFinite(sample.cpu_millicores) && sample.cpu_millicores >= 0 ? sample.cpu_millicores : null)
    memory.push(Number.isFinite(sample.memory_bytes) && sample.memory_bytes >= 0 ? sample.memory_bytes : null)
  }
  if (cpu.at(-1) == null || memory.at(-1) == null) return { ...empty, state: 'unavailable' }
  return { timestamps, cpu, memory, state: snapshot?.state === 'stale' ? 'stale' : usage.state }
}
