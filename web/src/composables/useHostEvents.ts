import { watch } from 'vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'

interface HostEvents {
  scope: () => Record<string, string[]>
  initial: () => Promise<void>
  blocked: () => boolean
  hosts: (includeResources: boolean, ids?: string[]) => Promise<void>
  clusters: (ids?: string[]) => Promise<void>
}

export function subscribeHostEvents(options: HostEvents) {
  return watch(() => Object.keys(options.scope()).length > 0, (allowed, _, cleanup) => {
    if (allowed) cleanup(observeHosts(options))
  }, { immediate: true })
}

// 主机状态和资源一同变化时，完整资源已经包含状态，只读一次。
function observeHosts(options: HostEvents) {
  let disposed = false, reading = false, ready = false, initialized = false
  const pending = new Map<string, Set<string> | null>()
  // null 表示目录结构有变化，普通状态通知只读取具体变化的可见对象。
  function mark(name: string, ids?: string[]) {
    if (!ids) { pending.set(name, null); return }
    if (!ids.length || pending.get(name) === null) return
    const selected = pending.get(name) ?? new Set<string>()
    for (const id of ids) selected.add(id)
    pending.set(name, selected)
  }
  function take(name: string, scope: Record<string, string[]>) {
    const ids = pending.get(name)
    pending.delete(name)
    if (ids === null && scope[name]) return undefined
    return (scope[name] ?? []).filter(id => ids?.has(id))
  }
  async function flush() {
    if (disposed || !ready || reading || document.hidden || options.blocked()) return
    if (initialized && !pending.size) return
    reading = true
    try {
      if (!initialized) await options.initial()
      else {
        const scope = options.scope()
        const hosts = take('hosts', scope), resources = take('host_resources', scope), clusters = take('clusters', scope)
        const ids = hosts && resources ? [...new Set([...hosts, ...resources])] : undefined
        await Promise.all([
          (!ids || ids.length > 0) && options.hosts(!resources || resources.length > 0, ids),
          (!clusters || clusters.length > 0) && options.clusters(clusters),
        ])
      }
    } finally {
      initialized = true
      reading = false
      void flush()
    }
  }
  const stop = watch(options.blocked, flush)
  const stopPage = watch(options.scope, (current, previous) => {
    if (!initialized || document.hidden) return
    for (const [name, ids] of Object.entries(current)) mark(name, ids.filter(id => !previous[name]?.includes(id)))
    void flush()
  }, { flush: 'post' })
  const unsubscribe = subscribeDeliveryEvents({
    scope: options.scope,
    initial() { ready = true; void flush() },
    state() {},
    event(event) {
      const scope = options.scope()
      for (const name of Object.keys(scope)) {
        if (event.type === 'resync') {
          // 断连期间也可能有新增或删除。恢复时仅核对一次目录，普通变化仍按 ID 补读。
          mark(name)
          continue
        }
        if (!event.resources?.includes(name)) continue
        const changes = event.changes?.filter(change => change.resource === name)
        if (!changes?.length || changes.some(change => !change.id)) mark(name)
        else mark(name, changes.map(change => change.id!).filter(id => scope[name]!.includes(id)))
      }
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
