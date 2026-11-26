import type { ResourceRecord } from '@/api/resources'

export interface ProjectResourceKind { kind: string; label: string; count: number }
export interface ProjectResource extends ResourceRecord {
  kind: string
  id: string
  name: string
  owner_project_id: string
  association: 'owned' | 'assigned' | 'removed'
  revision: string
  can_change: boolean
}
export interface ProjectResourceList {
  project_id: string
  kinds: ProjectResourceKind[]
  resources: ProjectResource[]
  total: number
  page: number
  page_size: number
}
