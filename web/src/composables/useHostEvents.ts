import { watch } from 'vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'

// 主机状态和资源一同变化时，完整资源已经包含状态，只读一次。
export function subscribeHostEvents(options: {
  initial: () => Promise<void>
  blocked: () => boolean
  hosts: (includeResources: boolean) => Promise<void>
  clusters: () => Promise<void>
}) {
  let disposed = false, reading = false, initial = true
  let hosts = false, resources = false, clusters = false
  async function flush() {
    if (disposed || reading || document.hidden || options.blocked()) return
    if (!initial && !hosts && !resources && !clusters) return
    reading = true
    const first = initial, needHosts = hosts || resources, full = resources, needClusters = clusters
    initial = hosts = resources = clusters = false
    try {
      if (first) await options.initial()
      else await Promise.all([needHosts && options.hosts(full), needClusters && options.clusters()])
    } finally {
      reading = false
      void flush()
    }
  }
  const stop = watch(options.blocked, flush)
  document.addEventListener('visibilitychange', flush)
  const unsubscribe = subscribeDeliveryEvents({
    initial: flush,
    state() {},
    event(event) {
      const all = event.type === 'resync'
      hosts ||= !!event.resources?.includes('hosts')
      resources ||= all || !!event.resources?.includes('host_resources')
      clusters ||= all || !!event.resources?.includes('clusters')
      void flush()
    },
  })
  return () => {
    disposed = true
    stop()
    unsubscribe()
    document.removeEventListener('visibilitychange', flush)
  }
}
