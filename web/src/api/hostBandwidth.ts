import client from '@/api/client'

export interface BandwidthMember {
  host_id: string
  interface: string
  max_mbps: number
}

export interface BandwidthPolicy {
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
  primary_kbps: number | null
  sampled_at: string | null
  state: BandwidthState
  message: string
  candidates: { id: string; name: string }[]
  members: (BandwidthMember & { applied_kbps: number; state: string; message: string })[]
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
    version: row.version, enabled: row.enabled,
    total_mbps: row.total_mbps, reserve_mbps: row.reserve_mbps, margin_mbps: row.margin_mbps,
    interface: row.interface, exclude_cidrs: [...(row.exclude_cidrs ?? [])],
    members: (row.members ?? []).map(m => ({ host_id: m.host_id, interface: m.interface, max_mbps: m.max_mbps })),
  }
}
