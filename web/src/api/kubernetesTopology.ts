import client from '@/api/client'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'
import type { NodeTopologyData } from '@/utils/kubernetesTopology'

export async function getClusterNodeTopology(cluster: string, signal?: AbortSignal): Promise<NodeTopologyData> {
  const { data } = await client.get<NodeTopologyData>(`/kubernetes/clusters/${encodeURIComponent(cluster)}/topology`, { signal, timeout: 35_000 })
  return data
}

const hostReads = new Map<string, { at: number; data?: NodeTopologyData; pending?: Promise<NodeTopologyData> }>()
type HostListener = () => Promise<void>
const hostSubscriptions = new Map<string, ReturnType<typeof watchHostTopology>>()

export function refreshHostTopologies() {
  for (const entry of hostSubscriptions.values()) entry.refresh()
}

// 同集群共用一份快照。页面隐藏或读取期间的多次变化只补读一次。
function watchHostTopology(key: string, cluster: string, project: string, first: HostListener) {
  const listeners = new Set([first])
  let ready = false, dirty = false, reading = 0
  const active = () => listeners.size > 0 && !document.hidden && (localStorage.getItem('edo.project') ?? '') === project
  async function read(targets: HostListener[]) {
    reading++
    try {
      await Promise.all(targets.map(load => load()))
    } finally {
      reading--
      flush()
    }
  }
  function flush() {
    if (!ready || !dirty || reading || !active()) return
    dirty = false
    hostReads.delete(key)
    void read([...listeners])
  }
  function refresh() { dirty = true; flush() }
  const unsubscribe = subscribeDeliveryEvents({
    scope: () => ({ cluster_topology: [cluster] }),
    state() {},
    initial() { ready = true; refresh() },
    event(event) {
      if (event.type === 'resync') return refresh()
      const changes = event.changes?.filter(change => change.resource === 'cluster_topology')
      if (changes?.length ? changes.some(change => !change.id || change.id === cluster) : event.resources?.includes('cluster_topology')) refresh()
    },
  })
  return {
    refresh,
    add(load: HostListener) {
      listeners.add(load)
      if (!ready || dirty) return
      if (active()) void read([load])
      else dirty = true
    },
    remove(load: HostListener) {
      if (!listeners.delete(load) || listeners.size) return
      hostSubscriptions.delete(key)
      hostReads.delete(key)
      unsubscribe()
    },
  }
}

export function subscribeHostTopology(cluster: string, scope: string, project: string, refresh: HostListener) {
  const key = `${scope}:${cluster}`
  let entry = hostSubscriptions.get(key)
  if (entry) entry.add(refresh)
  else {
    entry = watchHostTopology(key, cluster, project, refresh)
    hostSubscriptions.set(key, entry)
  }
  return () => entry.remove(refresh)
}

// 同集群的主机徽标共用一次请求，缓存按用户、项目和权限隔离。
export function getHostNodeTopology(cluster: string, scope: string): Promise<NodeTopologyData> {
  const key = `${scope}:${cluster}`
  const existing = hostReads.get(key)
  if (existing?.pending) return existing.pending
  if (existing?.data && Date.now() - existing.at < 20_000) return Promise.resolve(existing.data)
  if (hostReads.size >= 64) {
    for (const [id, cached] of hostReads) {
      if (!cached.pending && !hostSubscriptions.has(id)) { hostReads.delete(id); break }
    }
  }
  const entry: { at: number; data?: NodeTopologyData; pending?: Promise<NodeTopologyData> } = { at: 0 }
  entry.pending = getClusterNodeTopology(cluster).then(data => {
    entry.at = Date.now(); entry.data = data; entry.pending = undefined
    return data
  }, error => {
    if (hostReads.get(key) === entry) hostReads.delete(key)
    throw error
  })
  hostReads.set(key, entry)
  return entry.pending
}
