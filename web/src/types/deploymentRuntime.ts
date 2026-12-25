import type { ComposeContainerState, ComposeServiceState, ContainerPlatform } from '@/utils/composeRuntime'
import type { ResourceSnapshot } from './resourceSnapshot'

export type ContainerControlAction = 'restart' | 'stop' | 'recreate'
export interface RuntimeUsage {
  state: ResourceSnapshot['state']
  interval_seconds: number
  history_interval_seconds?: number
  history_before?: string
  history_partial?: boolean
  from?: string
  to?: string
  samples?: { at: string; cpu_millicores: number; memory_bytes: number }[]
}
export interface ContainerControlPreview {
  kind?: 'docker'|'compose'|'custom'; effective_action?: ContainerControlAction; configuration_changed?: boolean; configuration_files?: Array<{path:string;version:number}>
  service: string; action: ContainerControlAction; container_id: string; digest: string
  run_to_completion: boolean; containers: ComposeContainerState[]
}
export interface DeploymentRuntimeState extends ContainerPlatform {
  terminal_unavailable_reason?: string
  usage?: RuntimeUsage
  runtime_id?: string; services?: ComposeServiceState[]; deployment_id: string; kind: string
  resource_id?: string; name: string; namespace?: string; state: string; running: boolean; count?: number
  replicas?: number; ready_replicas?: number; available_replicas?: number; unavailable_replicas?: number
  restart_configured?: boolean; stop_configured?: boolean; output?: string
}
export interface DeploymentRuntimeResponse {
  runtime: DeploymentRuntimeState | null
  snapshot?: ResourceSnapshot
}
