import client from '@/api/client'
import type { PermissionDiagnosis, ProjectAuthorization, ProjectAuthorizationUpdate } from '@/types/projectAuthorization'

export async function getProjectAuthorization(id: string, signal: AbortSignal): Promise<ProjectAuthorization> {
  return (await client.get<ProjectAuthorization>(`/projects/${encodeURIComponent(id)}/authorization`, { signal })).data
}

export async function updateProjectAuthorization(id: string, value: ProjectAuthorizationUpdate, signal: AbortSignal): Promise<void> {
  await client.put(`/projects/${encodeURIComponent(id)}/authorization`, value, { signal })
}

export async function diagnoseProjectPermission(id: string, user: string, permission: string, signal: AbortSignal): Promise<PermissionDiagnosis> {
  return (await client.get<PermissionDiagnosis>(`/projects/${encodeURIComponent(id)}/authorization/diagnosis`, {
    params: { user_id: user, permission }, signal,
  })).data
}
