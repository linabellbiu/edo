import client from '@/api/client'

export interface BandwidthNetwork {
  interface: string
  address: string
  transport: 'local' | 'ssh'
  bypass_cidrs: string[]
  read_only?: boolean
}

export type BandwidthMode = 'none' | 'manual' | 'dynamic'
export const defaultMinimumKbps = 100

export interface BandwidthHost {
  id: string
  name: string
  address?: string
  primary_id: string
  transport: BandwidthNetwork['transport']
}

export async function listBandwidthHosts(signal: AbortSignal) {
  return (await client.get<{ hosts: BandwidthHost[] }>('/hosts/bandwidth', { signal })).data.hosts
}

export interface BandwidthMember {
  host_id: string
  name: string
  address: string
  transport: BandwidthNetwork['transport']
  interface: string
  max_mbps: number
  min_kbps?: number
  priority: boolean
  applied_kbps: number
  state: string
  message: string
  sampled_kbps?: number | null
}

export interface BandwidthPool {
  id: string
  name: string
  total_mbps: number
  version: string
  mode: BandwidthMode
  exclude_cidrs: string[]
  members: BandwidthMember[]
  state: string
  message: string
  legacy?: boolean
  has_unassigned_share?: boolean
  sampled_at?: string | null
}

const pools = '/hosts/bandwidth/pools'
const poolPath = (id: string) => `${pools}/${encodeURIComponent(id)}`

export async function listBandwidthPools(signal: AbortSignal) {
  return (await client.get<{ pools: BandwidthPool[] }>(pools, { signal })).data.pools
}

export async function createBandwidthPool(name: string, total_mbps: number, signal: AbortSignal) {
  return (await client.post<{ pool: BandwidthPool }>(pools, { name, total_mbps }, { signal })).data.pool
}

export async function changeBandwidthMembers(id: string, version: string, hostIDs: string[], action: 'add' | 'remove', signal: AbortSignal) {
  const response = await client.post<{ pool: BandwidthPool }>(`${poolPath(id)}/members`, {
    version, host_ids: hostIDs, action,
  }, { signal, timeout: 60_000 })
  return response.data.pool
}

export async function deleteBandwidthPool(id: string, version: string, signal: AbortSignal) {
  await client.delete(poolPath(id), { params: { version }, signal })
}

// 只提交配额和版本。主机信息、通道、检测结果及状态均由服务端维护。
export function poolSettings(pool: BandwidthPool) {
  return {
    version: pool.version, name: pool.name.trim(), total_mbps: pool.total_mbps, mode: pool.mode,
    exclude_cidrs: [...(pool.exclude_cidrs ?? [])],
    members: pool.members.map(({ host_id, interface: device, max_mbps, min_kbps, priority }) => ({
      host_id, interface: device, max_mbps, priority,
      ...(pool.mode === 'dynamic' && !priority ? { min_kbps: min_kbps ?? defaultMinimumKbps } : {}),
    })),
  }
}

export async function saveBandwidthPool(pool: BandwidthPool, signal: AbortSignal) {
  const response = await client.put<{ pool: BandwidthPool }>(poolPath(pool.id), poolSettings(pool), { signal, timeout: 60_000 })
  return response.data.pool
}

export async function getBandwidthNetwork(hostID: string, device: string, signal: AbortSignal) {
  const response = await client.get<{ network: BandwidthNetwork }>(`/hosts/${encodeURIComponent(hostID)}/bandwidth/network`, {
    params: device ? { interface: device } : undefined, signal,
  })
  return response.data.network
}
