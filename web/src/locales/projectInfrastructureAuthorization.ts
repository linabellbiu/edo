export const projectInfrastructureAuthorizationZh = {
  authorizeProjects: '授权项目', searchProjects: '搜索项目或所属部门', projectCount: '已选 {count} 个项目', byDepartment: '部门继承', defaultScope: '按成员部门使用',
  hostChanged: '主机已变化，请重新打开', hostSaved: '项目授权已保存', confirmProjects: '确认授权变更',
  enableProjects: '以下项目将启用独立授权', enableImpact: '保留目前的其他主机和集群。以后新增的部门资源需单独授权。',
  revokeImpact: '取消授权后，后续部署和排队任务将重新校验。已运行的服务不受影响。',
  title: '主机与集群授权', inherited: '当前继承部门范围，保存后启用独立授权。', independent: '当前使用独立授权。移除主机只影响本项目。',
  hosts: '项目主机', clusters: 'Kubernetes 集群', noHosts: '尚未选择主机', noClusters: '暂无可授权集群', unavailable: '不可用，请取消勾选后保存',
  addHosts: '添加已有主机', add: '添加', remove: '移除', searchHosts: '搜索主机或所属部门', noMatches: '没有匹配的主机', noCandidates: '当前范围内没有可添加的主机', hostImpact: '同一台主机可以分配给多个项目。保存后生效，原部门和其他项目不受影响。', staleHost: '主机不可用，请移除后保存',
  allNamespaces: '全部命名空间', namespaces: '命名空间', namespacePlaceholder: '每行一个，或使用逗号分隔', namespaceRequired: '请至少填写一个命名空间，或明确选择全部命名空间', namespaceInvalid: '命名空间只能使用小写字母、数字和连字符，长度不能超过 63 个字符', fixNamespaces: '请修正命名空间范围',
  loading: '正在读取授权…', checking: '正在核验当前权限…', projectChanged: '项目已变化，请关闭后重新打开', saved: '基础设施使用授权已保存', cancel: '取消', reload: '重新读取', save: '保存',
  enable: '启用独立授权', confirmEnable: '确认启用并保存', impact: '保存后，仅允许项目使用本次勾选的主机、集群及命名空间。未选择任何目标时，普通成员不能执行后续部署或实例写操作。', runningImpact: '正在运行的服务和历史记录保留；排队任务和后续操作按新授权核验。此授权不提供主机管理、终端、日志或凭据访问权限。', writeUnknown: '保存结果尚未确认，请重新读取当前授权，勿重复提交。',
}
export const projectInfrastructureAuthorizationEn = {
  authorizeProjects: 'Authorize projects', searchProjects: 'Search projects or departments', projectCount: '{count} projects selected', byDepartment: 'Inherited', defaultScope: 'Limited to member department',
  hostChanged: 'The host changed. Reopen this dialog.', hostSaved: 'Project access saved', confirmProjects: 'Confirm access changes',
  enableProjects: 'These projects will use independent access', enableImpact: 'Other current hosts and clusters will be kept. New department resources will need explicit access.',
  revokeImpact: 'Future deployments and queued jobs will recheck access. Running services will continue.',
  title: 'Host and cluster access', inherited: 'This project inherits its department scope. Saving enables independent authorization.', independent: 'Independent authorization is enabled. Removing a host only affects this project.',
  hosts: 'Project hosts', clusters: 'Kubernetes clusters', noHosts: 'No hosts selected', noClusters: 'No clusters available to authorize', unavailable: 'Unavailable. Deselect before saving.',
  addHosts: 'Add existing hosts', add: 'Add', remove: 'Remove', searchHosts: 'Search hosts or departments', noMatches: 'No matching hosts', noCandidates: 'No more hosts available in this scope', hostImpact: 'A host can serve multiple projects. Saving keeps its department and other projects unchanged.', staleHost: 'Host unavailable. Remove it before saving.',
  allNamespaces: 'All namespaces', namespaces: 'Namespaces', namespacePlaceholder: 'One per line, or separated by commas', namespaceRequired: 'Enter at least one namespace or explicitly select all namespaces', namespaceInvalid: 'Use lowercase letters, numbers and hyphens, up to 63 characters per namespace', fixNamespaces: 'Correct the namespace scope',
  loading: 'Loading authorization…', checking: 'Checking current permissions…', projectChanged: 'The project changed. Close and reopen this drawer.', saved: 'Infrastructure usage authorization saved', cancel: 'Cancel', reload: 'Reload', save: 'Save',
  enable: 'Enable independent authorization', confirmEnable: 'Enable and save', impact: 'The project will only be allowed to use the selected hosts, clusters and namespaces. If no targets are selected, ordinary members cannot perform subsequent deployments or instance changes.', runningImpact: 'Running services and history are preserved. Queued jobs and later operations use the new authorization. This does not grant host management, terminal, log or credential access.', writeUnknown: 'The save result is unconfirmed. Reload current authorization before submitting again.',
}
