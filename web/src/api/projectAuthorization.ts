import client from '@/api/client'
import type { ProjectAuthorization, ProjectAuthorizationUpdate } from '@/types/projectAuthorization'

export async function getProjectAuthorization(id: string, signal: AbortSignal): Promise<ProjectAuthorization> {
  return (await client.get<ProjectAuthorization>(`/projects/${encodeURIComponent(id)}/authorization`, { signal })).data
}

export async function updateProjectAuthorization(id: string, value: ProjectAuthorizationUpdate, signal: AbortSignal): Promise<void> {
  await client.put(`/projects/${encodeURIComponent(id)}/authorization`, value, { signal })
}
