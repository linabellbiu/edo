import { watch } from 'vue'
import { KubeWatchError, streamKubeEvents, type KubeWatchEvent, type KubeWatchResources, type KubeWatchView } from '@/api/kubernetes'

interface ResourceEvents {
  scope: () => string
  cluster: () => string
  namespaces: () => string[]
  project: () => string
  refresh: () => void
  delivery?: () => 'helmreleases' | 'rollouts'
  resources: () => KubeWatchResources
  view?: KubeWatchView
  resource?: 'pods' | 'nodes'
  matches?: (event: KubeWatchEvent) => boolean
  initial?: boolean
  onError?: (status: number) => void
}

// 首次就绪和断线恢复后各校准一次，网络异常只重连事件流，不定时请求快照。
export function useKubeResourceEvents(options: ResourceEvents) {
  watch(options.scope, (scope, _, onCleanup) => {
    if (!scope) return
    let stream: AbortController | undefined
    let retry: ReturnType<typeof setTimeout> | undefined
    let first: ReturnType<typeof setTimeout> | undefined
    let stopped = false, skipInitial = options.initial === false, wait = 1000
    function disconnect() {
      clearTimeout(retry)
      clearTimeout(first)
      stream?.abort()
      stream = undefined
    }
    function connect() {
      if (stopped || stream || document.hidden || options.scope() !== scope) return
      const controller = new AbortController()
      stream = controller
      const active = () => stream === controller && options.scope() === scope
      void streamKubeEvents(options.cluster(), options.namespaces(), options.project(), controller.signal, event => {
        if (!active() || event.type === 'ping') return
        if (event.type === 'ready') {
          wait = 1000
          clearTimeout(first)
          if (skipInitial) { skipInitial = false; return }
        }
        if (options.resource && 'resource' in event && event.resource !== options.resource) return
        if (!options.matches || options.matches(event)) options.refresh()
      }, options.delivery?.(), options.resources, options.view).catch(error => {
        if (!active()) return
        stream = undefined
        skipInitial = false
        const status = error instanceof KubeWatchError ? error.status : 0
        if ([401, 403, 404].includes(status)) {
          stopped = true
          clearTimeout(first)
          if (!options.onError) options.refresh()
        } else {
          retry = setTimeout(connect, wait)
          wait = Math.min(wait * 2, 30000)
        }
        options.onError?.(status)
      })
    }
    function visibility() {
      if (document.hidden) { disconnect(); skipInitial = false }
      else connect()
    }
    document.addEventListener('visibilitychange', visibility)
    if (!skipInitial && !document.hidden) first = setTimeout(() => {
      if (!stopped && scope === options.scope() && !document.hidden) { options.refresh(); skipInitial = true }
    }, 250)
    connect()
    onCleanup(() => {
      stopped = true
      document.removeEventListener('visibilitychange', visibility)
      disconnect()
    })
  }, { immediate: true })
}
