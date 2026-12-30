import client from '@/api/client'
import { effectScope } from 'vue'
import { useKubeResourceEvents } from '@/composables/useKubeResourceEvents'
import type { NodeTopologyData } from '@/utils/kubernetesTopology'

export async function getClusterNodeTopology(cluster: string, signal?: AbortSignal): Promise<NodeTopologyData> {
  const { data } = await client.get<NodeTopologyData>(`/kubernetes/clusters/${encodeURIComponent(cluster)}/topology`, { signal, timeout: 35_000 })
  return data
}

const hostReads = new Map<string, { at: number; data?: NodeTopologyData; pending?: Promise<NodeTopologyData> }>()
// 给 HTTP/1.1 同源下的登录、主机操作和日志预留连接，其余集群保留首屏与手动读取。
const maxHostStreams = 2
const hostSubscriptions = new Map<string, {
  listeners: Set<() => void>
  refresh: () => void
  start: (resync: boolean) => () => void
  stop?: () => void
}>()

export function refreshHostTopologies() {
  for (const entry of hostSubscriptions.values()) entry.refresh()
}

function resumeWaitingStreams() {
  const entries = [...hostSubscriptions.values()]
  let slots = maxHostStreams - entries.filter(item => item.stop).length
  for (const entry of entries) {
    if (slots <= 0) break
    if (!entry.stop) { entry.stop = entry.start(true); slots-- }
  }
}

// 同一集群只开一个节点事件流，最后一个主机徽标卸载时释放。
export function subscribeHostTopology(cluster: string, scope: string, project: string, refresh: () => void) {
  const key = `${scope}:${cluster}`
  let entry = hostSubscriptions.get(key)
  if (!entry) {
    const listeners = new Set<() => void>()
    const reload = () => {
      hostReads.delete(key)
      listeners.forEach(callback => callback())
    }
    entry = {
      listeners, refresh: reload,
      start(resync) {
        const owner = effectScope(true)
        owner.run(() => useKubeResourceEvents({
          scope: () => key, cluster: () => cluster, project: () => project, namespaces: () => ['*'],
          initial: resync, resource: 'nodes', refresh: reload,
        }))
        return () => owner.stop()
      },
    }
    if (hostSubscriptions.size < maxHostStreams) entry.stop = entry.start(false)
    hostSubscriptions.set(key, entry)
  }
  entry.listeners.add(refresh)
  return () => {
    if (!entry.listeners.delete(refresh)) return
    if (!entry.listeners.size) {
      hostSubscriptions.delete(key)
      if (!entry.stop) return
      entry.stop()
      // 翻页时先让整批旧行卸载，避免为即将消失的行短暂打开连接。
      void Promise.resolve().then(resumeWaitingStreams)
    }
  }
}

// 同集群的主机徽标共用一次请求，缓存按用户、项目和权限隔离。
export function getHostNodeTopology(cluster: string, scope: string): Promise<NodeTopologyData> {
  const key = `${scope}:${cluster}`
  const existing = hostReads.get(key)
  if (existing?.pending) return existing.pending
  if (existing?.data && Date.now() - existing.at < 20_000) return Promise.resolve(existing.data)
  if (hostReads.size >= 64) hostReads.delete(hostReads.keys().next().value!)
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
