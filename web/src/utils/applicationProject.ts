interface ProjectApplication {
  id: string
  project_id?: string
  owner_project_id?: string
  access_project_id?: string
  is_shared?: boolean
}

// 分配只授予应用本身的可见性。发布、关联和管理入口始终核对当前项目。
export function ownsProjectApplication(app: ProjectApplication, project?: string) {
  return Boolean(project && !app.is_shared && app.project_id === project &&
    (!app.owner_project_id || app.owner_project_id === project) &&
    (!app.access_project_id || app.access_project_id === project))
}

export function assignedToProject(app: ProjectApplication, project: string) {
  return Boolean(project && app.is_shared && app.project_id && app.project_id !== project &&
    app.access_project_id === project && app.owner_project_id === app.project_id)
}
