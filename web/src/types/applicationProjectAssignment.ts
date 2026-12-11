export interface AssignmentProject {
  id: string
  name: string
  department_name?: string
  is_default?: boolean
}

export interface AssignableApplication {
  id: string
  name: string
  project_id?: string
  owner_project_id?: string
  access_project_id?: string
}

export interface ApplicationProjectAssignments {
  application: { id: string; name: string; owner_project: AssignmentProject }
  assigned_project_ids: string[]
  projects: Array<AssignmentProject & { assignable: boolean }>
  revision: string
}

export interface ApplicationProjectAssignmentInput {
  project_ids: string[]
  revision: string
}

export interface ApplicationProjectAssignmentResult {
  application_id: string
  access_project_id: string
  assignments: ApplicationProjectAssignments
}
