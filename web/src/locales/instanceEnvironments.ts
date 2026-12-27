export const instanceEnvironmentsZh = {
  all: '全部', unassigned: '未分配', filter: '实例环境', create: '创建环境', edit: '编辑环境', remove: '删除环境',
  name: '环境名称', production: '生产', test: '测试', development: '开发', placeholder: '输入名称或选择常用环境',
  workflows: '关联流水线', choose: '选择包含部署任务的流水线', empty: '该应用暂无包含部署任务的流水线',
  independent: '环境只对实例分组。要独立部署，请为各环境配置不同的部署目标。',
  transfer: '保存后，所选流水线及其实例将移出以下环境：{names}',
  removeConfirm: '删除「{name}」后，关联的流水线和实例将变为未分配。不会停止或删除实例。',
  duplicate: '环境名称已存在', invalid: '请输入 1 至 32 个字符的环境名称', limit: '每个应用最多创建 32 个环境',
  changed: '关联流水线已变更，请重新读取', retry: '重新读取', cancel: '取消', save: '保存', saved: '环境已更新',
  rollback: '回退', workflow: '流水线', branch: '分支', ref: '版本', tag: 'Tag', pr: 'PR', commit: '提交', unknown: '来源未记录',
}
export const instanceEnvironmentsEn = {
  all: 'All', unassigned: 'Unassigned', filter: 'Instance environment', create: 'Create environment', edit: 'Edit environment', remove: 'Delete environment',
  name: 'Environment name', production: 'Production', test: 'Test', development: 'Development', placeholder: 'Enter a name or select a preset',
  workflows: 'Pipelines', choose: 'Select pipelines with a deployment task', empty: 'No pipelines in this application have a deployment task.',
  independent: 'Environments group instances. Use separate deployment targets to deploy independently.',
  transfer: 'Selected pipelines and their instances will move out of these environments: {names}',
  removeConfirm: 'Deleting “{name}” will unassign its pipelines and instances. Instances will not be stopped or deleted.',
  duplicate: 'This environment name is already in use.', invalid: 'Enter a name of 1 to 32 characters.', limit: 'An application can have up to 32 environments.',
  changed: 'Pipeline assignments have changed. Reload to continue.', retry: 'Reload', cancel: 'Cancel', save: 'Save', saved: 'Environment updated',
  rollback: 'Rollback', workflow: 'Pipeline', branch: 'Branch', ref: 'Ref', tag: 'Tag', pr: 'PR', commit: 'Commit', unknown: 'No source recorded',
}
