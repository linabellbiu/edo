export interface ProjectOptionSource {
  id: string
  name: string
  department_name?: string
}

// 不同部门可以有同名项目（例如各自新建时的「默认项目」），
// 选择框只用名称会出现两个一样的选项；同名时用部门名称区分，名称唯一时保持简洁。
export function projectSelectOptions(projects: readonly ProjectOptionSource[]) {
  const counts = new Map<string, number>()
  projects.forEach(item => counts.set(item.name, (counts.get(item.name) || 0) + 1))
  return projects.map(item => ({
    value: item.id,
    label: (counts.get(item.name) || 0) > 1 && item.department_name ? `${item.name}（${item.department_name}）` : item.name,
  }))
}
