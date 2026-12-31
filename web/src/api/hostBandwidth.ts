import client from '@/api/client'

export interface BandwidthHost {
  id: string
  name: string
  primary_id: string
  setup_required?: boolean
}

export type BandwidthMode = 'shared' | 'fixed'

export interface BandwidthMember {
  host_id: string
  interface: string
  max_mbps: number
}

export interface BandwidthPolicy {
  mode?: BandwidthMode
  version: string
  enabled: boolean
  total_mbps: number
  reserve_mbps: number
  margin_mbps: number
  interface: string
  exclude_cidrs: string[]
  members: BandwidthMember[]
}

type BandwidthState = 'disabled' | 'pending' | 'active' | 'degraded' | 'removing'
export interface BandwidthSnapshot extends BandwidthPolicy {
  primary_id: string
  applied_kbps?: number
  primary_kbps: number | null
  sampled_at: string | null
  state: BandwidthState
  message: string
  candidates: Omit<BandwidthHost, 'primary_id'>[]
  members: (BandwidthMember & { applied_kbps: number; state: string; message: string })[]
}

export async function listBandwidthHosts(signal: AbortSignal) {
  return (await client.get<{ hosts: BandwidthHost[] }>('/hosts/bandwidth', { signal })).data.hosts
}

const path = (hostID: string) => `/hosts/${encodeURIComponent(hostID)}/bandwidth`
export async function getBandwidth(hostID: string, signal: AbortSignal) {
  return (await client.get<{ bandwidth: BandwidthSnapshot }>(path(hostID), { signal })).data.bandwidth
}

export async function saveBandwidth(hostID: string, policy: BandwidthPolicy, signal: AbortSignal) {
  return (await client.put<{ bandwidth: BandwidthSnapshot }>(path(hostID), policy, { signal, timeout: 35_000 })).data.bandwidth
}

// 写入只携带策略字段，避免将候选清单、主机状态和采样值回传。
export function policyFrom(row: BandwidthPolicy): BandwidthPolicy {
  return {
    mode: row.mode ?? 'shared', version: row.version, enabled: row.enabled,
    total_mbps: row.total_mbps, reserve_mbps: row.mode === 'fixed' ? 0 : row.reserve_mbps, margin_mbps: row.mode === 'fixed' ? 0 : row.margin_mbps,
    interface: row.interface, exclude_cidrs: [...(row.exclude_cidrs ?? [])],
    members: row.mode === 'fixed' ? [] : (row.members ?? []).map(m => ({ host_id: m.host_id, interface: m.interface, max_mbps: m.max_mbps })),
  }
}
