export interface ProjectPermission {
  code: string
  resource: string
  resource_name: string
  action: string
  action_name: string
  description: string
}

export interface ProjectMemberAuthorization {
  user_id: string
  role_ids: string[]
  allow: string[]
  deny: string[]
}

export interface ProjectAuthorization {
  revision: string
  mode: 'inherited' | 'independent'
  members: ProjectMemberAuthorization[]
  roles: Array<{ id: string; name: string; display_name: string; permissions: string[] }>
  catalog: ProjectPermission[]
}

export type ProjectAuthorizationUpdate = Pick<ProjectAuthorization, 'revision' | 'members'>

export interface PermissionDiagnosis {
  permission: string
  mode: ProjectAuthorization['mode']
  role_ids: string[]
  global_effect?: 'allow' | 'deny'
  project_effect?: 'allow' | 'deny'
  allowed: boolean
  reason: 'role' | 'personal' | 'superuser' | 'global_deny' | 'project_deny' | 'missing' | 'not_member' | 'user_inactive' | 'project_inactive' | 'policy_pending'
}
