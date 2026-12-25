import type { PipelineStageTiming } from '@/types/pipeline'

const states: Record<string, [string, string]> = {
  pending: ['未开始', 'Pending'],
  not_executed: ['未执行', 'Not run'],
  skipped: ['已跳过', 'Skipped'],
  unavailable: ['状态未知', 'Unknown'],
  queued: ['排队中', 'Queued'],
  running: ['执行中', 'Running'],
  waiting: ['等待中', 'Waiting'],
  blocked: ['等待放行', 'Blocked'],
  awaiting_approval: ['等待审核', 'In review'],
  failed: ['失败', 'Failed'],
  canceled: ['已停止', 'Stopped'],
  succeeded: ['成功', 'Succeeded'],
}

export function stageStateLabel(state: string, locale = 'zh-CN'): string {
  return (states[state] ?? states.unavailable!)[locale === 'en-US' ? 1 : 0]
}

export function stageDurationParts(
  timing?: PipelineStageTiming,
  elapsed = 0,
  locale = 'zh-CN',
  compact = false,
): {label: string; status?: string} {
  const unknown = locale === 'en-US' ? 'Unknown' : '耗时未知'
  if (!timing || timing.state === 'unavailable') return { label: unknown }
  if (['pending', 'not_executed', 'skipped'].includes(timing.state))
    return { label: stageStateLabel(timing.state, locale) }
  if (timing.duration_ms == null || !Number.isFinite(timing.duration_ms) || timing.duration_ms < 0)
    return { label: unknown }
  const ms = timing.duration_ms + (timing.running ? Math.max(0, elapsed) : 0)
  const duration = formatPipelineDuration(ms, locale, compact)
  if (!timing.running && !['failed', 'canceled'].includes(timing.state)) return { label: duration }
  const status = timing.state === 'running' && locale !== 'en-US' ? '进行中' : stageStateLabel(timing.state, locale)
  return { label: duration, status }
}

export function formatPipelineDuration(milliseconds?: number | null, locale = 'zh-CN', compact = false): string {
  const english = locale === 'en-US'
  if (milliseconds == null || !Number.isFinite(milliseconds) || milliseconds < 0) return english ? 'Unknown' : '耗时未知'
  if (milliseconds < 1000) return `${Math.floor(milliseconds)}${english || compact ? 'ms' : ' 毫秒'}`
  const seconds = Math.floor(milliseconds / 1000)
  if (compact && seconds >= 60) {
    const clock = [Math.floor((seconds % 3600) / 60), seconds % 60]
    if (seconds >= 3600) clock.unshift(Math.floor(seconds / 3600))
    return clock.map(value => String(value).padStart(2, '0')).join(':')
  }
  return [
    seconds >= 3600 ? `${Math.floor(seconds / 3600)}${english ? 'h' : ' 小时'}` : '',
    seconds >= 60 ? `${Math.floor((seconds % 3600) / 60)}${english ? 'm' : ' 分'}` : '',
    `${seconds % 60}${english ? 's' : ' 秒'}`,
  ].filter(Boolean).join(' ')
}
