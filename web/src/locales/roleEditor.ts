export const roleEditorZh = {
  create: '创建角色', edit: '编辑角色 · {name}', configure: '权限配置 · {name}',
  id: '角色标识', regenerate: '重新生成角色标识', name: '角色名称', description: '说明',
  idExample: 'release_manager', nameExample: '发布管理员', noteExample: '负责应用构建和发布',
  directory: '权限目录', allGroups: '全部目录', other: '其他', search: '搜索权限名称、说明或代码',
  filter: '勾选状态', all: '全部', checked: '已勾选', unchecked: '未勾选',
  expand: '展开详情', collapse: '收起详情', selected: '已选 {count} 项',
  impact: '保存后对已有成员立即生效', cancel: '取消', saveBasic: '保存基本信息', savePermissions: '保存权限',
}

export const roleEditorEn: Record<keyof typeof roleEditorZh, string> = {
  create: 'Create role', edit: 'Edit role · {name}', configure: 'Permissions · {name}',
  id: 'Role ID', regenerate: 'Generate a new role ID', name: 'Role name', description: 'Description',
  idExample: 'e.g. release_manager', nameExample: 'e.g. Release manager', noteExample: 'e.g. Manages builds and releases',
  directory: 'Permission categories', allGroups: 'All categories', other: 'Other', search: 'Search names, descriptions or codes',
  filter: 'Selection status', all: 'All', checked: 'Checked', unchecked: 'Unchecked',
  expand: 'Show details', collapse: 'Hide details', selected: '{count} selected',
  impact: 'Changes apply immediately to existing members', cancel: 'Cancel', saveBasic: 'Save details', savePermissions: 'Save permissions',
}
