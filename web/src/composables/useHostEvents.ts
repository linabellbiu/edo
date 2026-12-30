import { watch } from 'vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'

interface HostEvents {
  scope: () => Record<string, string[]>
  initial: () => Promise<void>
  blocked: () => boolean
  hosts: (includeResources: boolean) => Promise<void>
  clusters: () => Promise<void>
}

export function subscribeHostEvents(options: HostEvents) {
  return watch(() => Object.keys(options.scope()).length > 0, (allowed, _, cleanup) => {
    if (allowed) cleanup(observeHosts(options))
  }, { immediate: true })
}

// 主机状态和资源一同变化时，完整资源已经包含状态，只读一次。
function observeHosts(options: HostEvents) {
  let disposed = false, reading = false, ready = false, initialized = false
  let hosts = false, resources = false, clusters = false
  async function flush() {
    if (disposed || !ready || reading || document.hidden || options.blocked()) return
    if (initialized && !hosts && !resources && !clusters) return
    reading = true
    const needHosts = hosts || resources, full = resources, needClusters = clusters
    hosts = resources = clusters = false
    try {
      if (!initialized) await options.initial()
      else await Promise.all([needHosts && options.hosts(full), needClusters && options.clusters()])
    } finally {
      initialized = true
      reading = false
      void flush()
    }
  }
  const stop = watch(options.blocked, flush)
  // 首屏清单已经带有快照。翻页、筛选或打开详情后，只校准新增范围。
  const stopPage = watch(options.scope, (current, previous) => {
    if (!initialized || document.hidden || options.blocked()) return
    const added = (name: string) => current[name]?.some(id => !previous[name]?.includes(id))
    hosts ||= !!added('hosts')
    resources ||= !!added('host_resources')
    clusters ||= !!added('clusters')
    void flush()
  }, { flush: 'post' })
  const unsubscribe = subscribeDeliveryEvents({
    scope: options.scope,
    initial() { ready = true; void flush() },
    state() {},
    event(event) {
      const scope = options.scope()
      const matches = (name: string) => {
        if (!scope[name]) return false
        if (event.type === 'resync') return true
        const changes = event.changes?.filter(change => change.resource === name)
        return changes?.length ? changes.some(change => !change.id || scope[name].includes(change.id)) : !!event.resources?.includes(name)
      }
      hosts ||= matches('hosts')
      resources ||= matches('host_resources')
      clusters ||= matches('clusters')
      void flush()
    },
  })
  return () => {
    disposed = true
    stopPage()
    stop()
    unsubscribe()
  }
}
