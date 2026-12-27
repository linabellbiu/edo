import 'ant-design-vue/dist/reset.css'
import '/src/styles/vben.css'
import { createApp, h, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia } from 'pinia'
import { ConfigProvider, theme } from 'ant-design-vue'
import client from '/src/api/client'
import i18n from '/src/locales'
import { useAuthStore } from '/src/stores/auth'
import AccessView from '/src/views/AccessView.vue'
import OrganizationView from '/src/views/OrganizationView.vue'

const params = new URLSearchParams(location.search)
const dark = params.get('theme') === 'dark'
const view = params.has('roles') ? AccessView : OrganizationView
const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: view }] })
const permissions = [{ code: 'system.read', name: '查看概览', group: '概览', resource: 'system', resource_name: '概览', scope: 'platform' }]
const areas = ['持续交付', '基础设施', 'Kubernetes', '组织与项目', '系统与安全']
const names = ['代码仓库', '应用', '部署与发布记录', '镜像仓库', '构建机', '流水线', '主机组', '主机', '工作负载', '配置和密钥']
for (let i = 0; i < 34; i++) {
  const resource = 'resource-' + i, resource_name = names[i] || '示例资源 ' + i
  for (const [action, verb] of Object.entries({ read: '查看', create: '创建', update: '修改', delete: '删除', sync: '同步与测试' })) {
    const name = verb + resource_name
    permissions.push({ code: resource + '.' + action, name, action, resource, resource_name, description: name + '的配置',
      group: areas[Math.floor(i / 7)], scope: i >= 28 ? 'platform' : 'project', dangerous: action === 'delete' || action === 'sync' })
  }
}
const role = { id: 'dev', name: 'developer', display_name: '项目开发成员', permissions: permissions.filter(p => !p.dangerous).slice(0, 45).map(p => p.code), visible_member_count: 1, in_use: true }
const department = { id: 'dept', name: '产品研发', member_count: 1, is_default: true }
const member = { id: 'member', username: 'tester', nickname: '测试成员', department_id: department.id, role_ids: [role.id], is_active: true,
  role_names: { [role.id]: role.display_name }, permission_overrides: { allow: ['resource-0.sync'], deny: [] }, project_ids: [], inherited_project_ids: ['project'] }
const reviewer = { id: 'reviewer', name: 'reviewer', display_name: '发布审核员', permissions: ['resource-2.sync'] }
const departmentAccess = { role_ids: [], permission_overrides: {allow: [], deny: []}, revision: 'initial' }
function setDepartmentAccess(data) {
  Object.assign(departmentAccess, data)
  member.inherited_role_ids = data.role_ids
  member.inherited_permission_overrides = data.permission_overrides
}
if (params.has('department')) {
  member.role_names[reviewer.id] = reviewer.display_name
  setDepartmentAccess({ role_ids: [reviewer.id], permission_overrides: { allow: ['resource-0.delete'], deny: ['resource-0.sync'] } })
}
const requests = {
  '/departments/dept/access': departmentAccess,
  '/roles': { roles: params.has('department') ? [role, reviewer] : [role] }, '/permissions': { permissions }, '/organization': { organization: { name: '示例公司' } },
  '/users': { users: [member] }, '/projects': { projects: [{ id: 'project', name: '测试项目' }] }, '/departments': { departments: [department] },
}
const saved = ref('')
client.defaults.adapter = async config => {
  const path = config.url.split('?')[0]
  let data
  if (config.method === 'get' && requests[path]) data = structuredClone(requests[path])
  else if (config.method === 'put' && path === '/departments/dept/access') {
    setDepartmentAccess(JSON.parse(config.data))
    saved.value = config.data
    data = structuredClone(departmentAccess)
  }
  else if (config.method === 'put' && path === '/users/member/access') {
    const { allow, deny, role_ids, project_ids } = JSON.parse(config.data)
    Object.assign(member, { role_ids, permission_overrides: { allow, deny }, project_ids: project_ids ?? member.project_ids })
    saved.value = config.data
    data = {}
  } else throw new Error('隔离验收未登记请求')
  return { data, status: 200, statusText: 'OK', headers: {}, config }
}
const pinia = createPinia(), auth = useAuthStore(pinia)
auth.user = { id: 'operator', is_superuser: true, permissions: [], department_id: department.id }
auth.loaded = true
auth.authorizationState = 'ready'
document.documentElement.dataset.theme = dark ? 'dark' : 'light'
createApp({render: () => h(ConfigProvider, { theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } },
  { default: () => [h('output', saved.value), h(view)] })}).use(pinia).use(router).use(i18n).mount('#root')
