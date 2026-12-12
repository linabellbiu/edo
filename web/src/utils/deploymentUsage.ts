import type { RuntimeUsage } from '@/types/deploymentRuntime'
import type { ResourceSnapshot } from '@/types/resourceSnapshot'

export const usageRanges = [5, 15, 30, 60] as const
export type UsageMinutes = typeof usageRanges[number]

export function usagePreference(user?: string, project?: string) {
  const key = user && project ? `edo.usage.minutes:${encodeURIComponent(user)}:${encodeURIComponent(project)}` : ''
  return {
    read(): UsageMinutes {
      try {
        const value = key && localStorage.getItem(key)
        return usageRanges.find(minutes => String(minutes) === value) ?? 15
      } catch { return 15 }
    },
    write(minutes: UsageMinutes) {
      try { if (key) localStorage.setItem(key, String(minutes)) } catch { /* 不影响本次选择 */ }
    },
  }
}

export function deploymentUsage(usage?: RuntimeUsage, snapshot?: ResourceSnapshot, failed = false, minutes: UsageMinutes = 15) {
  const timestamps: number[] = []
  const cpu: (number | null)[] = []
  const memory: (number | null)[] = []
  // 使用服务端时钟。旧快照按最后一个采样时间定位，避免客户端时间偏差。
  const to = Date.parse(usage?.to || usage?.samples?.at(-1)?.at || '') / 1000
  const from = to - minutes * 60
  const empty = { timestamps, cpu, memory, from, to }
  if (failed || snapshot?.state === 'unavailable') return { ...empty, state: 'unavailable' }
  if (snapshot?.state === 'pending') return { ...empty, state: 'pending' }
  if (!usage || !['ok', 'stale'].includes(usage.state)) return { ...empty, state: usage?.state || 'none' }

  // 按采集时间绘制，跨越缺采区间时断线，避免把缺失值画成 0。
  const gap = usage.interval_seconds * 2.5
  for (const sample of usage.samples ?? []) {
    const time = Date.parse(sample.at) / 1000
    const previous = timestamps.at(-1)
    if (!Number.isFinite(time) || time < from || time > to || (previous !== undefined && time <= previous)) continue
    if (previous !== undefined && gap > 0 && time - previous > gap) {
      timestamps.push((time + previous) / 2)
      cpu.push(null)
      memory.push(null)
    }
    timestamps.push(time)
    cpu.push(Number.isFinite(sample.cpu_millicores) && sample.cpu_millicores >= 0 ? sample.cpu_millicores : null)
    memory.push(Number.isFinite(sample.memory_bytes) && sample.memory_bytes >= 0 ? sample.memory_bytes : null)
  }
  if (!Number.isFinite(to) || cpu.at(-1) == null || memory.at(-1) == null) {
    return { ...empty, timestamps: [], cpu: [], memory: [], state: 'unavailable' }
  }
  return { timestamps, cpu, memory, from, to, state: snapshot?.state === 'stale' ? 'stale' : usage.state }
}
