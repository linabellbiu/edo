import client from '@/api/client'
import type { InfrastructureHost, InfrastructureEnvironment, InfrastructureCluster } from '@/api/infrastructure'

export interface InfrastructureHostGrant { id: string; name: string; department_name?: string; selected: boolean; available: boolean }
export interface InfrastructureClusterGrant extends InfrastructureHostGrant { all_namespaces: boolean; namespaces: string[] }
export interface InfrastructureAuthorization {
  project_id: string; revision: string; mode: 'inherited' | 'independent'
  hosts: InfrastructureHostGrant[]; additional_hosts?: InfrastructureHostGrant[]; clusters: InfrastructureClusterGrant[]
  can_assign_hosts: boolean; can_assign_clusters: boolean
}
export interface InfrastructureAuthorizationInput {
  revision: string; hosts: string[]; added_host_ids?: string[]; clusters: Array<{ id: string; all_namespaces: boolean; namespaces: string[] }>
}
export const getInfrastructureAuthorization = async (project: string, signal: AbortSignal) => (await client.get<InfrastructureAuthorization>(`/projects/${encodeURIComponent(project)}/infrastructure-authorization`, { signal })).data
export const saveInfrastructureAuthorization = async (project: string, value: InfrastructureAuthorizationInput, signal: AbortSignal) => client.put(`/projects/${encodeURIComponent(project)}/infrastructure-authorization`, value, { signal })

export interface HostProjectChoice {
  id: string
  name: string
  department_name: string
  is_default: boolean
  inherited: boolean
  selected: boolean
}
export interface HostProjectAuthorization { host_id: string; revision: string; projects: HostProjectChoice[] }
const hostProjectsPath = (host: string) => `/hosts/${encodeURIComponent(host)}/project-authorization`
export const getHostProjects = async (host: string, signal: AbortSignal) => (await client.get<HostProjectAuthorization>(hostProjectsPath(host), { signal })).data
export const saveHostProjects = (host: string, value: { revision: string; add: string[]; remove: string[] }, signal: AbortSignal) => client.put(hostProjectsPath(host), value, { signal })

export interface DeploymentInfrastructureOptions {
  hosts: InfrastructureHost[]; environments: InfrastructureEnvironment[]; clusters: InfrastructureCluster[]
  endpoints: Array<{ id: string; name: string; host_id: string; is_active: boolean }>
}

// 未限制的集群允许手动输入。明确限制但没有候选项时不能退回自由输入。
export function deploymentNamespaceOptions(cluster?: Pick<InfrastructureCluster, 'all_namespaces' | 'namespaces'>) {
  if (cluster?.all_namespaces !== false) return undefined
  return [...new Set(cluster.namespaces || [])].filter(Boolean).map(value => ({ value, label: value }))
}

export function namespaceOutsideGrant(options: ReturnType<typeof deploymentNamespaceOptions>, namespace: string) {
  return options !== undefined && !options.some(option => option.value === namespace.trim())
}
// 同一读取批次共用一次候选快照；完成后立即释放，不缓存授权结果。
const pending = new Map<string, Promise<DeploymentInfrastructureOptions>>()
export function deploymentInfrastructureOptions(signal?: AbortSignal): Promise<DeploymentInfrastructureOptions> {
  const project = typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') || ''
  let request = pending.get(project)
  if (!request) {
    request = client.get<DeploymentInfrastructureOptions>('/deployment-plans/infrastructure-options', { headers: { 'X-EDO-Project-ID': project } }).then(response => response.data)
    pending.set(project, request)
    const clear = () => { if (pending.get(project) === request) pending.delete(project) }
    void request.then(clear, clear)
  }
  // 各使用者独立取消，不让一个辅助目录取消其他并发读取。
  return new Promise((resolve, reject) => {
    const abort = () => reject(new DOMException('请求已取消', 'AbortError'))
    if (signal?.aborted) { abort(); return }
    signal?.addEventListener('abort', abort, { once: true })
    void request!.then(value => { if (!signal?.aborted) resolve(value) }, reject).finally(() => signal?.removeEventListener('abort', abort))
  })
}
