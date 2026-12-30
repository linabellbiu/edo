import client from '@/api/client'
import { idBatches } from '@/utils/pagination'
import type { HostResources } from '@/api/hostResources'

export type HostMode = 'local' | 'ssh'
export type HostAuthType = 'password' | 'private_key' | 'legacy' | ''
export type HostCapabilityKind = 'ssh' | 'docker' | 'kubernetes' | 'local_exec'
export type HostCapabilityStatus = 'ready' | 'unchecked' | 'unreachable'
export type HostArchitecture = 'amd64' | 'arm64' | ''

export interface HostCapability {
  kind: HostCapabilityKind
  runtime_id: string
  status: HostCapabilityStatus
  version?: string
  use_sudo?: boolean
}

export interface HostCapabilityOption {
  kind: HostCapabilityKind
  available: boolean
  reason?: string
  version?: string
}

export interface InfrastructureHost {
  id: string
  name: string
  mode: HostMode
  address: string
  ssh_port: number
  ssh_username: string
  ssh_auth_type: HostAuthType
  ssh_host_key_fingerprint: string
  architecture: HostArchitecture
  environment_ids: string[]
  /** 兼容迁移期间的旧接口；新逻辑以 environment_ids 为准。 */
  environment_id?: string
  is_builtin: boolean
  is_active: boolean
  capabilities: HostCapability[]
  capability_options?: HostCapabilityOption[]
  resources?: HostResources
  credential_configured?: boolean
  use_sudo?: boolean
  created_at?: string
  updated_at?: string
}

export interface InfrastructureHostStatus {
  id: string
  is_active: boolean
  capabilities: HostCapability[]
}

export type InfrastructureHostOption = Pick<InfrastructureHost, 'id' | 'name' | 'mode' | 'is_builtin' | 'is_active' | 'architecture' | 'environment_ids' | 'environment_id' | 'capabilities'> & Partial<Pick<InfrastructureHost, 'address' | 'ssh_port'>>

export interface ClusterHost {
  id: string
  name: string
  address: string
  is_active: boolean
}

export interface InfrastructureCluster {
  id: string
  name: string
  api_server: string
  default_namespace: string
  all_namespaces?: boolean
  namespaces?: string[]
  is_active: boolean
  k3d?: boolean
  hosts?: ClusterHost[] | null
  created_at?: string
  updated_at?: string
}

export async function setClusterHosts(clusterID: string, hostIDs: string[]) {
  const response = await client.put<{ cluster: InfrastructureCluster }>(
    `/kubernetes/clusters/${encodeURIComponent(clusterID)}/hosts`,
    { host_ids: [...new Set(hostIDs)] },
    { timeout: 35_000 },
  )
  return response.data.cluster
}

export interface InfrastructureEnvironment {
  parent_id?: string
  id: string
  name: string
  description: string
  is_active: boolean
  hosts: InfrastructureHost[]
  created_at?: string
  updated_at?: string
}

async function inventoryRows<T>(path: string, field: 'hosts' | 'clusters', signal?: AbortSignal, ids?: string[]): Promise<T[]> {
  const rows: T[] = []
  for (const batch of ids ? idBatches(ids) : [undefined]) {
    const { data } = await client.get<Partial<Record<typeof field, T[]>>>(path, {
      signal, params: batch ? { ids: batch.join(',') } : undefined,
    })
    for (const row of data[field] ?? []) rows.push(row)
  }
  return rows
}

export function listHosts(signal?: AbortSignal, ids?: string[]) {
  return inventoryRows<InfrastructureHost>('/hosts', 'hosts', signal, ids)
}

export function listHostStatuses(signal?: AbortSignal, ids?: string[]) {
  return inventoryRows<InfrastructureHostStatus>('/hosts/statuses', 'hosts', signal, ids)
}

export function listClusterRows<T extends {id: string}>(signal?: AbortSignal, ids?: string[]) {
  return inventoryRows<T>('/kubernetes/clusters', 'clusters', signal, ids)
}

// 只替换本批请求的对象。缺失、越界或重复时由调用方重新核对目录。
export function mergeInventory<T extends { id: string }, U extends { id: string }>(
  current: T[], updates: U[], ids: string[] | undefined, merge: (old: T, value: U) => T,
): T[] | undefined {
  const expected = new Set(ids ?? current.map(row => row.id))
  const received = new Map(updates.map(row => [row.id, row]))
  if (expected.size !== received.size || updates.length !== received.size) return
  const next = current.map(row => {
    if (!expected.has(row.id)) return row
    const update = received.get(row.id)
    if (!update) return row
    expected.delete(row.id)
    return merge(row, update)
  })
  return expected.size ? undefined : next
}

export function mergeHostStatuses(
  hosts: InfrastructureHost[],
  statuses: InfrastructureHostStatus[],
  ids?: string[],
): InfrastructureHost[] | undefined {
  return mergeInventory(hosts, statuses, ids, (host, status) => ({
    ...host, is_active: status.is_active, capabilities: status.capabilities,
  }))
}

export async function listEnvironments(signal?: AbortSignal): Promise<InfrastructureEnvironment[]> {
  const response = await client.get<{ environments: InfrastructureEnvironment[] }>('/environments', { signal })
  return response.data.environments ?? []
}

export function capabilityOf(host: InfrastructureHost, kind: HostCapabilityKind) {
  return host.capabilities.find(capability => capability.kind === kind)
}

export function environmentIDsOf(host: Pick<InfrastructureHost, 'environment_ids' | 'environment_id'>) {
  if (Array.isArray(host.environment_ids)) return [...new Set(host.environment_ids.filter(Boolean))]
  return host.environment_id ? [host.environment_id] : []
}

export function hostRuntimeKinds(host: InfrastructureHost) {
  return host.capabilities.map(capability => capability.kind)
}
