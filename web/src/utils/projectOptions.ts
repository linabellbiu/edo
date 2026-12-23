export interface ProjectOptionSource {
  id: string
  name: string
  department_name?: string
  is_default?: boolean
}

// 默认项目由服务端按成员关系动态决定，不参与用户的手动项目分配。
export function explicitProjectIDs(ids: readonly string[], projects: readonly ProjectOptionSource[]) {
  const defaults = new Set(projects.filter(item => item.is_default).map(item => item.id))
  return ids.filter(id => !defaults.has(id))
}

// 只比较个人直授。单独保存角色或权限时，不能覆盖其他管理员刚改过的项目。
export function directProjectChange(original: readonly string[] | undefined, selection: readonly string[], projects: readonly ProjectOptionSource[]) {
  const normalize = (ids: readonly string[]) => [...new Set(explicitProjectIDs(ids, projects))].sort()
  const previous = normalize(original ?? [])
  const next = normalize(selection)
  if (next.length === previous.length && next.every((id, index) => id === previous[index])) return {}
  return { previous_project_ids: previous, project_ids: next }
}

export function isUserProjectsConflict(error: unknown) {
  const response = (error as {response?: {status?: number; data?: {code?: string}}} | null)?.response
  return response?.status === 409 && response.data?.code === 'user_projects_conflict'
}

// 同名普通项目用部门区分，名称唯一时保持简洁。
export function projectSelectOptions(source: readonly ProjectOptionSource[]) {
  const projects = source.filter(item => !item.is_default)
  const counts = new Map<string, number>()
  projects.forEach(item => counts.set(item.name, (counts.get(item.name) || 0) + 1))
  return projects.map(item => ({
    value: item.id,
    label: (counts.get(item.name) || 0) > 1 && item.department_name ? `${item.name}（${item.department_name}）` : item.name,
  }))
}
