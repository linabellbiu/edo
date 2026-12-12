import type { NotificationOption } from '@/types/applicationDomain'
import type { InfrastructureCluster, InfrastructureEnvironment, InfrastructureHostOption } from '@/api/infrastructure'
import type { PipelineBuildPlan, WorkflowDeploymentPlan } from '@/types/pipeline'

export interface ApplicationOperationVariable {
  id: string
  name: string
  project_id: string
  application_id?: string
  environment_id?: string
  kind: string
  usage?: string
  version: number
  is_active: boolean
  is_secret: boolean
  auto_deploy?: boolean
}

export interface ApplicationOperationRegistry {
  project_associated?: boolean
  id: string
  name: string
  namespace: string
  project_id: string
  is_active: boolean
}

export interface ApplicationOperationCollections {
  repositories: Array<{ id: string; name: string; provider?: string; default_branch?: string }>
  build_plans: Array<PipelineBuildPlan & { project_associated?: boolean }>
  image_registries: ApplicationOperationRegistry[]
  deployment_plans: Array<WorkflowDeploymentPlan & { id: string; is_active: boolean; project_associated?: boolean }>
  environments: Array<Omit<InfrastructureEnvironment, 'hosts'> & { hosts: InfrastructureHostOption[] }>
  clusters: Array<Pick<InfrastructureCluster, 'id' | 'name' | 'default_namespace' | 'is_active' | 'k3d'>>
  delivery_variables: ApplicationOperationVariable[]
  databases: Array<{ id: string; name: string; application_id?: string; environment_id?: string; is_active: boolean }>
  hosts: InfrastructureHostOption[]
  notification_channels: Array<NotificationOption & { is_active: boolean }>
  docker_endpoints: Array<{ id: string; name: string; is_active: boolean }>
}

export interface ApplicationOperationResources extends ApplicationOperationCollections {
  application_id: string
  owner_project_id: string
  access_project_id: string
}
