import client from '@/api/client'
import { KubeResourceChanged, kubeTypes, readKubeSnapshotMeta, resourceURL, type KubeObject } from '@/api/kubernetes'
import type { WorkloadRevision } from './kubernetesWorkloadExplorer'

export interface ApplicationWorkload {
  id: string
  runtime_id: string
  namespace: string
  workload_name: string
  container_name: string
  kubernetes_uid?: string
  shared_read_only?: boolean
}
export interface ApplicationPod {
  name: string
  uid: string
  phase?: string
  current: boolean
}

export const deploymentType = kubeTypes.find(type => type.resource === 'deployments')!
export function workloadIdentity(record: ApplicationWorkload) {
  const values = [record.id, record.runtime_id, record.namespace, record.workload_name, record.kubernetes_uid, record.container_name]
  return !record.shared_read_only && values.every(Boolean) ? JSON.stringify(values) : ''
}

export async function readApplicationWorkload(record: ApplicationWorkload, signal: AbortSignal, conflict: string) {
  if (!workloadIdentity(record)) throw new KubeResourceChanged(conflict)
  const url = resourceURL(record.runtime_id, deploymentType, record.workload_name)
  const {data, headers} = await client.get<{object: KubeObject}>(url, {params: {namespace: record.namespace}, signal})
  signal.throwIfAborted()
  const {object} = data
  const metadata = object?.metadata
  if (object?.kind !== deploymentType.kind || !metadata?.resourceVersion || metadata.deletionTimestamp ||
      metadata.uid !== record.kubernetes_uid || metadata.namespace !== record.namespace || metadata.name !== record.workload_name ||
      !object.spec?.template?.spec?.containers?.some((item: KubeObject) => item.name === record.container_name)) {
    throw new KubeResourceChanged(conflict)
  }
  return {object, ...readKubeSnapshotMeta(headers)}
}

// 诊断快照已按 Deployment → ReplicaSet → Pod 逐级核对控制器 UID，不能用名称前缀代替归属。
export async function readApplicationPods(record: ApplicationWorkload, signal: AbortSignal, conflict: string) {
  if (!workloadIdentity(record)) throw new KubeResourceChanged(conflict)
  const url = resourceURL(record.runtime_id, deploymentType, record.workload_name)
  const {data, headers} = await client.get<{uid:string; state:string; revisions?:WorkloadRevision[]}>(
    `${url}/diagnostics`, {params: {namespace:record.namespace, uid:record.kubernetes_uid}, signal},
  )
  signal.throwIfAborted()
  if (data.uid !== record.kubernetes_uid) throw new KubeResourceChanged(conflict)
  const items = (data.revisions ?? []).filter(revision => revision.uid).flatMap(revision =>
    (revision.pods ?? []).filter(pod => pod.uid && pod.name).map(pod => ({...pod, current: revision.current === true})))
  items.sort((a,b) => Number(b.current) - Number(a.current))
  return {items, state:data.state, ...readKubeSnapshotMeta(headers, data.state)}
}

export function applicationPodLogPath(record: ApplicationWorkload, pod: ApplicationPod, project: string) {
  if (!workloadIdentity(record) || !pod.uid || !pod.name || !project) return ''
  const [cluster, namespace, name, container] = [record.runtime_id, record.namespace, pod.name, record.container_name].map(encodeURIComponent)
  const query = new URLSearchParams({project_id: project, pod_uid: pod.uid})
  return `/api/v1/kubernetes/clusters/${cluster}/namespaces/${namespace}/pods/${name}/containers/${container}/logs/ws?${query}`
}
