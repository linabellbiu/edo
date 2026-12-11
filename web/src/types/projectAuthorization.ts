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
