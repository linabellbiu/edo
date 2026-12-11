export const projectAuthorizationZh = {
  title: '项目权限', inherited: '继承全局授权', independent: '项目独立授权',
  inheritedHint: '当前为继承预览，尚未启用项目独立授权。',
  independentHint: '成员业务权限由本项目单独配置，新加入的成员需显式授权。',
  denyHint: '个人拒绝优先于允许；全局个人拒绝仍然生效。系统超级管理员始终拥有全部 EDO 操作权限。',
  roles: '项目角色', rolePermissions: '查看角色权限', noRoles: '未分配角色',
  overrides: '个人权限例外', allow: '个人允许', deny: '个人拒绝', empty: '暂无项目成员',
  enable: '启用项目独立授权', enableHint: '保存后，本项目成员的业务权限将按当前配置生效，以后不再跟随用户全局业务角色和个人允许。平台与基础设施管理权限不变，全局个人拒绝继续生效。',
  confirmSave: '保存项目权限？', saveHint: '当前配置将应用到本项目的全部成员，替换已保存的项目角色与个人例外。',
  conflict: '项目成员或授权配置已变化，草稿已保留。请重新读取后核对并保存。',
  reload: '重新读取', confirmReload: '重新读取项目权限？', reloadHint: '重新读取会丢弃当前未保存的修改。',
  saved: '项目权限已保存', loading: '正在读取项目权限',
}

export const projectAuthorizationEn: Record<keyof typeof projectAuthorizationZh, string> = {
  title: 'Project permissions', inherited: 'Inherited authorization', independent: 'Independent authorization',
  inheritedHint: 'This is an inherited preview. Independent project authorization is not enabled.',
  independentHint: 'Business permissions are configured in this project. New members need explicit grants.',
  denyHint: 'Personal denies take priority, including global personal denies. System superusers retain all EDO permissions.',
  roles: 'Project roles', rolePermissions: 'View role permissions', noRoles: 'No roles assigned',
  overrides: 'Personal overrides', allow: 'Personal allow', deny: 'Personal deny', empty: 'No project members',
  enable: 'Enable independent project authorization', enableHint: 'Saving applies this configuration to project members. Future global business role assignments and personal allows will no longer apply here. Platform and infrastructure management permissions are unchanged. Global personal denies still apply.',
  confirmSave: 'Save project permissions?', saveHint: 'This configuration replaces the saved project roles and personal overrides for all project members.',
  conflict: 'Project membership or authorization has changed. Your draft is retained. Reload and review before saving.',
  reload: 'Reload', confirmReload: 'Reload project permissions?', reloadHint: 'Reloading discards unsaved changes.',
  saved: 'Project permissions saved', loading: 'Loading project permissions',
}
