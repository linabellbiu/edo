export const applicationAssignmentZh = {
  title: '分配项目', application: '应用', chooseApplication: '选择应用', ownerProject: '所属项目',
  projects: '分配到项目', search: '搜索项目名称或部门', assigned: '已选 {count} 个项目',
  save: '保存分配', saved: '项目分配已保存', reload: '重新读取', cancel: '取消',
  emptyApplications: '当前项目没有可分配的应用', emptyProjects: '没有可分配的其他项目', noMatches: '没有匹配的项目',
  unavailableProject: '项目资料暂不可用', unavailableApplication: '所选应用已不可用，请重新选择',
  cannotAdd: '当前不可新增分配', retained: '已分配，可取消',
  fromAssignment: '项目分配',
  accessHint: '目标项目仅可查看应用基本信息。',
  noPermission: '当前没有分配应用项目的权限，请重新核对授权。',
  contextChanged: '应用或所属项目已变化，请重新读取。',
  selectProject: '分配到 {name}',
}

export const applicationAssignmentEn: Record<keyof typeof applicationAssignmentZh, string> = {
  title: 'Assign projects', application: 'Application', chooseApplication: 'Select an application', ownerProject: 'Owner project',
  projects: 'Assigned projects', search: 'Search projects or departments', assigned: '{count} projects selected',
  save: 'Save assignments', saved: 'Project assignments saved', reload: 'Reload', cancel: 'Cancel',
  emptyApplications: 'No applications owned by the current project are available for assignment', emptyProjects: 'No other projects are available', noMatches: 'No matching projects',
  unavailableProject: 'Project details unavailable', unavailableApplication: 'The selected application is no longer available. Select it again.',
  cannotAdd: 'New assignments are unavailable', retained: 'Assigned; can be removed',
  fromAssignment: 'Assigned',
  accessHint: 'Assigned projects can only view basic application information.',
  noPermission: 'Application assignment is not permitted. Check your current authorization.',
  contextChanged: 'The application or owner project changed. Reload before continuing.',
  selectProject: 'Assign to {name}',
}
