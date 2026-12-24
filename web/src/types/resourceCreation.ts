import type { PipelineBuildPlan } from '@/types/pipeline'

// 选择器只消费资源标识与可公开的目录信息，不传递创建表单中的密钥。
export interface CreatedResource {
  id: string
  name: string
  project_id: string
  is_active: boolean
  repository_id?: string
  build?: PipelineBuildPlan
  namespace?: string
  kind?: string
  version?: number
  usage?: string
  is_secret?: boolean
  application_id?: string
  environment_id?: string
}
