import client from '@/api/client'
import { inspectError, inspectResult, type KitSignal } from './kitContext'

// Attach before lazy-loading the illustrated companion so the initial page read is covered.
export function observeKitSignals(report: (signal: KitSignal) => void) {
  let active = true
  const running = new Set<string>()
  const interceptor = client.interceptors.response.use(response => {
    if (!active) return response
    const { method = '', url = '' } = response.config
    const signal = inspectResult(method, url, response.data)
    if (signal) report(signal)
    const run = response.data?.pipeline_run
    if (method === 'get' && /^\/pipeline-runs\/[\w-]+$/.test(url) && typeof run?.id === 'string') {
      if (run.status === 'running') {
        if (running.size > 64) running.clear()
        running.add(run.id)
      } else if (running.delete(run.id) && run.status === 'succeeded') report({ kind: 'success' })
    }
    return response
  }, error => {
    if (active && error?.config) {
      const signal = inspectError(error.config.method, error.config.url, error.code, error.response?.status)
      if (signal) report(signal)
    }
    throw error
  })
  return () => { active = false; client.interceptors.response.eject(interceptor) }
}
