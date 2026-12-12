import type { FailureSummary } from '@/utils/deliveryFailures'

export interface DeliveryDay {
  date: string
  total: number
  succeeded: number
  failed: number
  rollbacks: number
  timed: number
  duration_ms: number
}

export interface DeliveryOverview {
  days: DeliveryDay[]
  recent: {
    application_id?: string
    application_name?: string
    pipeline_run_id?: string
    target_name: string
    version: string
    requested_by: string
    status: string
    operation: string
    created_at: string
  }[]
}

export interface RunOverview {
  pending: Record<string, number>
  first: Record<string, string>
  failures: { date: string; pipeline: number; release_plan: number }[]
}

export function deliveryTotals(days: DeliveryDay[]) {
  const result: DeliveryDay = { date: '', total: 0, succeeded: 0, failed: 0, rollbacks: 0, timed: 0, duration_ms: 0 }
  for (const day of days) {
    result.total += day.total
    result.succeeded += day.succeeded
    result.failed += day.failed
    result.rollbacks += day.rollbacks
    result.timed += day.timed
    result.duration_ms += day.duration_ms
  }
  return result
}

export function successRate(day?: DeliveryDay) {
  if (!day || !day.succeeded && !day.failed) return '—'
  return (day.succeeded * 100 / (day.succeeded + day.failed)).toFixed(1) + '%'
}

export function meanDuration(day?: DeliveryDay) {
  if (!day?.timed) return '—'
  const seconds = day.duration_ms / day.timed / 1000
  if (seconds < 60) return seconds.toFixed(1) + ' 秒'
  const minutes = Math.floor(Math.round(seconds) / 60)
  return minutes + ' 分 ' + Math.round(seconds) % 60 + ' 秒'
}

export function failureSummary(days: RunOverview['failures']): FailureSummary {
  const buckets = days.map(day => {
    const start = Date.parse(day.date + 'T00:00:00+08:00')
    return { label: day.date.slice(5), start, end: start + 86_400_000, pipeline: day.pipeline, releasePlan: day.release_plan }
  })
  return {
    buckets,
    pipelineTotal: buckets.reduce((n, day) => n + day.pipeline, 0),
    releasePlanTotal: buckets.reduce((n, day) => n + day.releasePlan, 0),
  }
}
