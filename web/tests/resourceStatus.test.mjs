import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import axios from 'axios'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)) }
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const codes = ['application.read', 'application.update', 'application.delete', 'repository.read', 'repository.update', 'repository.delete', 'build_plan.read', 'build_plan.update', 'build_plan.delete', 'image_registry.read']

async function harness({ section = 'applications', superuser = false, patch, remove, get } = {}) {
  const requests = [], confirmations = [], notifications = [], unmounts = []
  const auth = vue.reactive({ authorizationReady: true, user: { id: 'operator', project_id: 'project-a', department_id: 'department-a', is_superuser: superuser, permissions: [...codes] }, canAny(required) { return this.authorizationReady && (this.user?.is_superuser || required.some(code => this.user?.permissions.includes(code))) } })
  const storage = { project: 'project-a' }, window = new EventTarget()
  const rows = { applications: [{ id: 'app-a', name: '应用甲', project_id: 'project-a', access_project_id: 'project-a', repository_id: 'repo-a', is_active: true, workflows: [] }], repositories: [{ id: 'repo-a', name: '仓库甲', is_active: true }], build_plans: [{ id: 'build-a', name: '构建甲', kind: 'dockerfile', is_active: true }], image_registries: [{ id: 'registry-a', name: '镜像仓库甲', provider: 'generic', endpoint: 'https://registry.example', namespace: 'demo' }] }
  const client = {
    async get(path, options) { requests.push({ method: 'get', path, options }); return await get?.(path, options) || { data: path === '/applications' ? { applications: structuredClone(rows.applications) } : path === '/repositories' ? { repositories: structuredClone(rows.repositories) } : path === '/build-plans' ? { build_plans: structuredClone(rows.build_plans) } : path === '/image-registries' ? { image_registries: structuredClone(rows.image_registries) } : {} } },
    async patch(path, body, options) { requests.push({ method: 'patch', path, body, options }); if (patch) return patch(path, body, options); rows[section][0].is_active = body.active; return { status: 204 } },
    async delete(path, options) { requests.push({ method: 'delete', path, options }); if (remove) await remove(path, options); const [, key, id] = path.split('/'); if (rows[key]) rows[key] = rows[key].filter(row => row.id !== decodeURIComponent(id)); return { status: 204 } },
    async put(path, body, options) { requests.push({ method: 'put', path, body: structuredClone(body), options }); return { data: {} } },
    async post(path, body, options) { requests.push({ method: 'post', path, body: structuredClone(body), options }); return { data: path === '/repositories' ? { repository: { id: 'new-owner-repo', name: body.name, is_active: true } } : {} } },
  }
  const Modal = { confirm(config) { const dialog = { ...config, destroyed: false, destroy() { this.destroyed = true }, update(value) { Object.assign(this, value) } }; confirmations.push(dialog); return dialog } }
  const component = loadFrontend('../src/views/DevOpsView.vue', {
    vue: { ...vue, onMounted() {}, onBeforeUnmount: fn => unmounts.push(fn) },
    'vue-router': { useRoute: () => ({ query: {} }), useRouter: () => ({}) },
    'vue-i18n': { useI18n: () => ({ t: (key, args) => args ? `${key}:${JSON.stringify(args)}` : key, locale: vue.ref('zh-CN') }) },
    '@/stores/auth': { useAuthStore: () => auth }, '@/api/client': { __esModule: true, default: client },
    '@/utils/deliveryEvents': { subscribeDeliveryEvents: () => () => {} },
    '@/api/resources': loadFrontend('../src/api/resources.ts', { axios, '@/api/client': { __esModule: true, default: client } }),
    '@/utils/deploymentInstances': loadFrontend('../src/utils/deploymentInstances.ts'),
    'ant-design-vue': { Modal, message: Object.fromEntries(['error', 'success'].map(kind => [kind, value => notifications.push({ kind, value })])) },
    '@/utils/asyncConfirm': loadFrontend('../src/utils/asyncConfirm.ts', { 'ant-design-vue': { Modal } }),
  }, { localStorage: { getItem: () => storage.project }, window, document: new EventTarget() }).default
  const scope = vue.effectScope(), props = vue.reactive({ section })
  const state = scope.run(() => component.setup(props, { expose() {} }))
  await state.refresh()
  return { state, auth, rows, props, storage, requests, confirmations, notifications, stop() { unmounts.forEach(fn => fn()); scope.stop() } }
}
const writes = h => h.requests.filter(item => item.method === 'patch')
const submit = dialog => { dialog.onOk(() => { dialog.destroyed = true; dialog.afterClose?.() }); return settle() }

test('分配项目使用独立权限和所属项目，切换页面或撤权关闭旧弹窗', async t => {
  const h = await harness(); t.after(h.stop)
  h.state.openApplicationAssignment(h.state.applications.value[0])
  assert.equal(h.state.applicationAssignmentOpen.value, false)
  h.auth.user.permissions = ['application.read', 'application.assign']; await settle(); await h.state.refresh()
  assert.equal(h.state.canUpdate.value, false); assert.equal(h.state.canDelete.value, false)
  assert.equal(h.state.canAssignApplications.value, true)
  assert.equal(h.state.applicationColumns.value.some(column => column.key === 'actions'), true)
  h.state.openApplicationAssignment({ id: 'stale-app', project_id: 'project-a', name: '不在当前列表' })
  assert.equal(h.state.applicationAssignmentOpen.value, false)
  h.state.openApplicationAssignment(h.state.applications.value[0])
  assert.equal(h.state.applicationAssignmentOpen.value, true); assert.equal(h.state.applicationAssignmentID.value, 'app-a')
  h.props.section = 'repositories'; await settle(); assert.equal(h.state.applicationAssignmentOpen.value, false)
  h.props.section = 'applications'; await settle(); await h.state.refresh()
  h.state.openApplicationAssignment(h.state.applications.value[0]); assert.equal(h.state.applicationAssignmentOpen.value, true)
  h.auth.user.permissions = ['application.read']; await settle()
  assert.equal(h.state.applicationAssignmentOpen.value, false); assert.equal(h.state.canAssignApplications.value, false)
})

test('分配后保留来源应用和关联数据，仅刷新展示，旧读取及其他范围回执不能覆盖当前状态', async t => {
  const old = deferred(); let deferOld = false
  const h = await harness({ get: async path => path === '/applications' && deferOld ? old.promise : undefined }); t.after(h.stop)
  h.auth.user.permissions = [...codes, 'application.assign', 'pipeline_run.read', 'deployment.read']; await settle(); await h.state.refresh()
  h.state.openApplicationAssignment(h.state.applications.value[0])
  const app = h.state.applications.value, repositories = h.state.repositories.value, builds = h.state.buildPlans.value
  h.state.runs.value = [{ id: 'run-a', application_id: 'app-a' }]; h.state.deployments.value = [{ id: 'deploy-a', application_id: 'app-a' }]
  const runs = h.state.runs.value, deployments = h.state.deployments.value
  deferOld = true; const pending = h.state.resourceReaders.applications(), request = h.requests.at(-1); deferOld = false
  h.state.applicationProjectsAssigned({ application_id: 'app-a', access_project_id: 'other-project' })
  assert.equal(h.state.applicationAssignmentOpen.value, true)
  h.state.applicationProjectsAssigned({ application_id: 'app-a', access_project_id: 'project-a' })
  assert.equal(request.options.signal.aborted, true); assert.equal(h.state.applicationAssignmentOpen.value, false)
  assert.equal(h.state.applications.value, app); assert.equal(h.state.repositories.value, repositories); assert.equal(h.state.buildPlans.value, builds)
  assert.equal(h.state.runs.value, runs); assert.equal(h.state.deployments.value, deployments)
  old.resolve({ data: { applications: [{ id: 'app-a', name: '过期应用名称' }] } }); await pending; await settle()
  assert.equal(h.state.applications.value[0].name, '应用甲')
})

test('被分配的应用仍在列表中展示，但访问项目不能再次转授', async t => {
  const h = await harness(); t.after(h.stop)
  h.auth.user.permissions = ['application.read', 'application.assign']; await settle()
  h.rows.applications = [{ id: 'shared-app', project_id: 'owner-project', access_project_id: 'project-a', name: '共享应用', workflows: [], is_active: true }]
  await h.state.refresh()
  assert.equal(h.state.applicationCards.value[0].application.id, 'shared-app')
  assert.equal(h.state.canAssignApplication(h.state.applications.value[0]), false)
  assert.equal(h.state.applicationColumns.value.some(column => column.key === 'actions'), false)
  h.state.openApplicationAssignment(h.state.applications.value[0]); assert.equal(h.state.applicationAssignmentOpen.value, false)
  h.auth.user.permissions = ['application.read', 'application.delete']; await settle(); await h.state.refresh()
  assert.equal(h.state.canDeleteApplication(h.state.applications.value[0]), false)
  assert.equal(h.state.applicationColumns.value.some(column => column.key === 'actions'), false)
  h.state.confirmDeleteApplication(h.state.applications.value[0]); assert.equal(h.confirmations.length, 0)
})

test('系统超管在分配项目拥有分配和删除操作，降权后旧确认与编辑立即失效', async t => {
  const h = await harness({ superuser: true }); t.after(h.stop)
  h.auth.user.permissions = []; h.rows.applications = [{ id: 'shared-app', project_id: 'owner-project', access_project_id: 'project-a', name: '共享应用', workflows: [], is_active: true }]
  await settle(); await h.state.refresh()
  const app = h.state.applications.value[0]
  assert.equal(h.state.canAssignApplication(app), true); assert.equal(h.state.canDeleteApplication(app), true)
  h.state.openApplicationAssignment(app); assert.equal(h.state.applicationAssignmentOpen.value, true)
  h.state.confirmDeleteApplication(app); assert.equal(h.confirmations.length, 1)
  assert.equal(h.requests.some(item => item.method === 'delete'), false)
  h.auth.user.is_superuser = false; h.auth.user.permissions = ['application.read', 'application.assign', 'application.delete']; await settle()
  assert.equal(h.state.applicationAssignmentOpen.value, false)
  assert.equal(h.state.canAssignApplication(app), false); assert.equal(h.state.canDeleteApplication(app), false)
  await submit(h.confirmations[0]); assert.equal(h.requests.some(item => item.method === 'delete'), false)
})

test('超管编辑共享应用读取所属项目候选，保存仍使用当前访问项目，新仓库写回所属项目', async t => {
  const h = await harness({ superuser: true, get: async (path, options) => {
    if (options?.headers?.['X-EDO-Project-ID'] !== 'owner-project') return
    return { data: path === '/repositories' ? { repositories: [{ id: 'owner-repo', name: '所属仓库', is_active: true }, { id: 'owner-repo-two', name: '所属第二仓库', is_active: true }] } : path === '/workflow-templates' ? { workflow_templates: [{ id: 'owner-flow', name: '所属流水线', is_active: true }] } : { credentials: [] } }
  } }); t.after(h.stop)
  h.auth.user.permissions = []; h.rows.applications = [{ id: 'shared-app', project_id: 'owner-project', access_project_id: 'project-a', name: 'shared_app', repository_id: 'owner-repo', workflows: [], is_active: true }]
  await settle(); await h.state.refresh()
  h.state.edit(h.state.applications.value[0]); await settle()
  assert.equal(h.state.sharedApplicationEditing.value, false)
  assert.deepEqual(h.state.repositoryOptions.value.map(item => item.value), ['owner-repo', 'owner-repo-two'])
  assert.deepEqual(h.state.availableWorkflowTemplates.value.map(item => item.id), ['owner-flow'])
  assert.equal(h.auth.user.project_id, 'project-a')
  h.state.appForm.repository_id = 'owner-repo-two'; h.state.selectedWorkflowTemplateID.value = 'owner-flow'; await h.state.save()
  const saved = h.requests.find(item => item.method === 'put')
  assert.equal(saved.path, '/applications/shared-app'); assert.equal(saved.options.headers['X-EDO-Project-ID'], 'project-a')
  const workflow = h.requests.find(item => item.method === 'post' && item.path === '/applications/shared-app/workflows')
  assert.equal(workflow.body.workflow_template_id, 'owner-flow'); assert.equal(workflow.options.headers['X-EDO-Project-ID'], 'project-a')
  h.state.edit(h.state.applications.value[0]); await settle(); h.state.createApplicationRepository(); h.state.repoForm.name = '所属新仓库'; await h.state.save()
  const created = h.requests.find(item => item.method === 'post' && item.path === '/repositories')
  assert.equal(created.options.headers['X-EDO-Project-ID'], 'owner-project')
  assert.equal(h.state.appForm.repository_id, 'new-owner-repo')
  assert.equal(h.state.applicationOwnerRepositories.value.some(item => item.id === 'new-owner-repo'), true)
  assert.equal(h.state.repositories.value.some(item => item.id === 'new-owner-repo'), false)
})

test('超管降权或关闭应用表单后，所属项目目录的迟到响应不能回填', async t => {
  for (const change of ['demote', 'close']) {
    const pending = deferred()
    const h = await harness({ superuser: true, get: async (_path, options) => options?.headers?.['X-EDO-Project-ID'] === 'owner-project' ? pending.promise : undefined }); t.after(h.stop)
    h.rows.applications = [{ id: 'shared-app', project_id: 'owner-project', access_project_id: 'project-a', name: 'shared_app', repository_id: 'owner-repo', workflows: [], is_active: true }]
    await h.state.refresh(); h.state.edit(h.state.applications.value[0]); await settle()
    const requests = h.requests.filter(item => item.options?.headers?.['X-EDO-Project-ID'] === 'owner-project')
    assert.equal(requests.length, 3)
    if (change === 'demote') h.auth.user.is_superuser = false
    else h.state.closeForm()
    await settle(); assert.ok(requests.every(item => item.options.signal.aborted), change)
    pending.resolve({ data: { repositories: [{ id: 'late-owner-repo', name: '迟到仓库', is_active: true }], workflow_templates: [], credentials: [] } }); await settle()
    assert.deepEqual(h.state.applicationOwnerRepositories.value, [])
  }
})

test('超管应用表单的所属项目目录独立回填，慢流水线目录不阻塞仓库候选', async t => {
  const pending = deferred()
  const h = await harness({ superuser: true, get: async (path, options) => {
    if (options?.headers?.['X-EDO-Project-ID'] !== 'owner-project') return
    if (path === '/workflow-templates') return pending.promise
    return { data: path === '/repositories' ? { repositories: [{ id: 'owner-repo', name: '所属仓库', is_active: true }] } : { credentials: [] } }
  } }); t.after(h.stop)
  h.rows.applications = [{ id: 'shared-app', project_id: 'owner-project', access_project_id: 'project-a', name: 'shared_app', repository_id: 'owner-repo', workflows: [], is_active: true }]
  await h.state.refresh(); h.state.edit(h.state.applications.value[0]); await settle()
  assert.deepEqual(h.state.repositoryOptions.value.map(item => item.value), ['owner-repo'])
  assert.equal(h.state.applicationOwnerPending.value.repositories, undefined)
  assert.equal(h.state.applicationOwnerPending.value['workflow-templates'], true)
  pending.resolve({ data: { workflow_templates: [{ id: 'owner-flow', name: '所属流水线', is_active: true }] } }); await settle()
  assert.deepEqual(h.state.availableWorkflowTemplates.value.map(item => item.id), ['owner-flow'])
  assert.deepEqual(h.state.applicationOwnerPending.value, {})
})

test('所属项目取消仓库独立关联后编辑应用仍回显真实原引用，保存不清空或替换仓库',async t=>{
 const h=await harness();t.after(h.stop)
 h.rows.repositories=[];h.rows.applications=[{id:'app-a',project_id:'project-a',access_project_id:'project-a',name:'own_app',repository_id:'removed-repo',repository:{id:'removed-repo',name:'已引用仓库'},workflows:[],is_active:true}]
 await h.state.refresh();h.state.edit(h.state.applications.value[0]);await settle()
 assert.equal(h.state.appForm.repository_id,'removed-repo')
 assert.deepEqual(h.state.repositoryOptions.value.map(item=>[item.value,item.label,item.disabled]),[['removed-repo','已引用仓库',true]])
 h.state.appForm.description='只修改说明';await h.state.save()
 const saved=h.requests.find(item=>item.method==='put');assert.equal(saved.body.repository_id,'removed-repo');assert.equal(saved.body.description,'只修改说明')
 assert.equal(saved.options.headers['X-EDO-Project-ID'],'project-a')
})

test('共享应用编辑回显原仓库，不从当前目录替换关联，仍可独立修改名称和说明', async t => {
  const h = await harness(); t.after(h.stop)
  h.rows.applications = [{ id: 'shared-app', project_id: 'owner-project', access_project_id: 'project-a', name: 'shared_app', repository_id: 'owner-repo', repository: { id: 'owner-repo', name: '原应用仓库' }, workflows: [], is_active: true }]
  h.auth.user.permissions = ['application.read', 'application.update', 'repository.read', 'repository.create']; await settle(); await h.state.refresh()
  h.state.edit(h.state.applications.value[0])
  assert.equal(h.state.sharedApplicationEditing.value, true)
  assert.deepEqual(h.state.repositoryOptions.value.map(item => [item.value, item.label]), [['owner-repo', '原应用仓库']])
  h.state.createApplicationRepository(); assert.equal(h.state.creatingApplicationRepository.value, false)
  h.state.openWorkflowPicker(); assert.equal(h.state.workflowPickerOpen.value, false)
  h.state.appForm.repository_id = 'repo-a'; await h.state.save()
  assert.equal(h.requests.some(item => item.method === 'put'), false)
  h.state.appForm.repository_id = 'owner-repo'; h.state.appForm.name = 'renamed_app'; h.state.appForm.description = '更新说明'; await h.state.save()
  const saved = h.requests.find(item => item.method === 'put')
  assert.equal(saved.path, '/applications/shared-app'); assert.equal(saved.body.repository_id, 'owner-repo'); assert.equal(saved.body.name, 'renamed_app'); assert.equal(saved.body.description, '更新说明')
  assert.equal(saved.options.headers['X-EDO-Project-ID'], 'project-a')
})

test('删除应用使用独立权限和当前项目，失败可重试，成功后移除对应应用', async t => {
  let attempts = 0
  const h = await harness({ remove: async () => { if (++attempts === 1) throw new Error('仍有运行') } }); t.after(h.stop)
  h.auth.user.permissions = ['application.read', 'application.update']; await settle()
  h.state.confirmDeleteApplication(h.state.applications.value[0]); assert.equal(h.confirmations.length, 0)
  h.auth.user.permissions = ['application.read', 'application.delete']; await settle()
  assert.equal(h.state.applicationColumns.value.some(column => column.key === 'actions'), true)
  h.state.confirmDeleteApplication(h.state.applications.value[0]); assert.equal(h.confirmations.length, 1)
  const dialog = h.confirmations[0]
  assert.equal(dialog.okType, 'danger'); assert.match(dialog.title, /应用甲/)
  await submit(dialog)
  assert.equal(dialog.destroyed, false); assert.equal(h.state.applications.value.length, 1)
  await Promise.all([submit(dialog), submit(dialog)])
  assert.equal(attempts, 2); assert.equal(dialog.destroyed, true); assert.equal(h.state.applications.value.length, 0)
  const request = h.requests.find(item => item.method === 'delete')
  assert.equal(request.path, '/applications/app-a'); assert.equal(request.options.headers['X-EDO-Project-ID'], 'project-a')
})

test('删除代码仓库只需独立删除权限，引用冲突保留确认及真实提示，重试防重并准确移除目标', async t => {
  let attempts = 0
  const pending = deferred(), hint = '代码仓库仍被应用使用，请先解除关联'
  const h = await harness({ section: 'repositories', remove: async () => {
    if (++attempts === 1) throw new axios.AxiosError('Conflict', undefined, undefined, undefined, { status: 409, data: { message: hint } })
    await pending.promise
  } }); t.after(h.stop)
  h.auth.user.permissions = ['repository.read', 'repository.update', 'application.delete']; await settle()
  assert.equal(h.state.canDelete.value, false)
  h.state.confirmDeleteRepository(h.state.repositories.value[0]); assert.equal(h.confirmations.length, 0)
  h.auth.user.permissions = ['repository.read', 'repository.delete']; await settle()
  assert.equal(h.state.canDelete.value, true); assert.equal(h.state.canUpdate.value, false)
  h.rows.repositories.push({ id: 'repo-other', name: '其他仓库', is_active: true }); await h.state.refresh()
  h.state.confirmDeleteRepository(h.state.repositories.value[0]); const dialog = h.confirmations[0]
  assert.match(dialog.title, /仓库甲/); assert.equal(dialog.okType, 'danger'); assert.equal(dialog.content, 'repositoryActions.deleteHint')
  await submit(dialog)
  assert.equal(dialog.destroyed, false); assert.equal(dialog.okButtonProps.loading, false); assert.equal(dialog.cancelButtonProps.disabled, false)
  assert.deepEqual(h.state.repositories.value.map(row => row.id), ['repo-a', 'repo-other'])
  assert.deepEqual(h.notifications, [{ kind: 'error', value: hint }])
  await Promise.all([submit(dialog), submit(dialog)])
  assert.equal(attempts, 2); assert.equal(dialog.okButtonProps.loading, true)
  dialog.onCancel(); assert.equal(dialog.destroyed, false)
  pending.resolve(); await settle()
  const request = h.requests.find(item => item.method === 'delete')
  assert.equal(request.path, '/repositories/repo-a'); assert.equal(request.options.headers['X-EDO-Project-ID'], 'project-a')
  assert.deepEqual(h.state.repositories.value.map(row => row.id), ['repo-other'])
  assert.equal(dialog.destroyed, true); assert.equal(h.state.resourceMutationID.value, '')
  assert.equal(h.notifications.filter(item => item.kind === 'success').length, 1)
  await submit(dialog); assert.equal(attempts, 2)
})

test('代码仓库删除确认取消、撤权、项目失配或目标已移除后，旧回调不能发出删除请求', async t => {
  for (const change of ['cancel', 'permission', 'project', 'removed']) {
    const h = await harness({ section: 'repositories' }); t.after(h.stop)
    h.state.confirmDeleteRepository(h.state.repositories.value[0]); const dialog = h.confirmations[0]
    if (change === 'cancel') dialog.onCancel()
    else if (change === 'permission') h.auth.user.permissions = ['repository.read', 'repository.update']
    else if (change === 'project') h.storage.project = 'project-b'
    else h.state.repositories.value = []
    await settle(); await submit(dialog)
    assert.equal(h.requests.filter(item => item.method === 'delete').length, 0, change)
    assert.equal(dialog.destroyed, change !== 'cancel', change)
    assert.equal(h.notifications.length, 0)
  }
})

test('代码仓库删除中切换项目、撤权或离开页面时中止请求，迟到结果不污染新范围', async t => {
  for (const change of ['project', 'permission', 'unmount']) {
    const pending = deferred(), h = await harness({ section: 'repositories', remove: () => pending.promise }); t.after(h.stop)
    h.state.confirmDeleteRepository(h.state.repositories.value[0]); const dialog = h.confirmations[0]
    await submit(dialog)
    const request = h.requests.find(item => item.method === 'delete')
    if (change === 'project') {
      h.rows.repositories = [{ id: 'repo-b', name: '新项目仓库', is_active: true }]
      h.storage.project = 'project-b'; h.auth.user.project_id = 'project-b'; h.state.syncPlanExecutionProject()
    } else if (change === 'permission') h.auth.user.permissions = ['repository.read']
    else h.stop()
    await settle(); const requestCount = h.requests.length
    assert.equal(request.options.signal.aborted, true, change); assert.equal(dialog.destroyed, true, change)
    if (change === 'unmount') pending.reject(new Error('已离开的旧错误'))
    else pending.resolve()
    await settle()
    assert.equal(h.requests.length, requestCount, change); assert.deepEqual(h.notifications, [], change)
    if (change === 'project') assert.deepEqual(h.state.repositories.value.map(row => row.id), ['repo-b'])
  }
})

test('代码仓库删除成功立即关闭确认，慢刷新不占用操作且旧读取不能恢复已删除仓库', async t => {
  const stale = deferred(), fresh = deferred(); let reads = 0
  const h = await harness({ section: 'repositories', get: path => {
    if (path !== '/repositories') return
    if (++reads === 2) return stale.promise
    if (reads === 3) return fresh.promise
  } }); t.after(h.stop)
  const oldRead = h.state.resourceReaders.repositories()
  const oldRequest = h.requests.filter(item => item.path === '/repositories').at(-1)
  h.state.confirmDeleteRepository(h.state.repositories.value[0]); const dialog = h.confirmations[0]
  await submit(dialog)
  assert.equal(oldRequest.options.signal.aborted, true)
  assert.equal(dialog.destroyed, true); assert.equal(h.state.resourceMutationID.value, '')
  assert.equal(h.state.resourcePending.value.repositories, true); assert.deepEqual(h.state.repositories.value, [])
  stale.resolve({ data: { repositories: [{ id: 'repo-a', name: '旧仓库', is_active: true }] } }); await oldRead; await settle()
  assert.deepEqual(h.state.repositories.value, [])
  fresh.resolve({ data: { repositories: [{ id: 'repo-new', name: '新仓库', is_active: true }] } }); await settle()
  assert.deepEqual(h.state.repositories.value.map(row => row.id), ['repo-new'])
})

test('代码仓库删除入口只出现在行更多菜单，删除权限独立于修改权限且提交中禁用', () => {
  const { descriptor } = parse(readFileSync(new URL('../src/views/DevOpsView.vue', import.meta.url), 'utf8'))
  const controls = []; const visit = (node, parents = []) => { if (node.type === 1 && node.props?.some(prop => prop.type === 7 && prop.name === 'on' && prop.arg?.content === 'click' && prop.exp?.content.startsWith('confirmDeleteRepository('))) controls.push({ node, parents }); for (const child of node.children || []) visit(child, [...parents, node]) }; visit(descriptor.template.ast)
  assert.equal(controls.length, 1)
  const { node, parents } = controls[0], actions = parents.find(item => item.tag === 'ResourceRowActions')
  assert.ok(actions); assert.ok(actions.props.some(prop => prop.type === 7 && prop.name === 'bind' && prop.arg?.content === 'more' && prop.exp?.content === 'canUpdate||canDelete'))
  assert.ok(parents.some(item => item.props?.some(prop => prop.type === 7 && prop.name === 'slot' && prop.arg?.content === 'more')))
  assert.ok(node.props.some(prop => prop.type === 7 && prop.name === 'if' && prop.exp?.content === 'canDelete'))
  assert.ok(node.props.some(prop => prop.type === 6 && prop.name === 'danger'))
  assert.ok(node.props.some(prop => prop.type === 7 && prop.name === 'bind' && prop.arg?.content === 'disabled' && prop.exp?.content === 'Boolean(resourceMutationID)'))
})

test('应用及无 project_id 的真实仓库 DTO 均可确认启停，准确 PATCH 且不重复提交', async t => {
  for (const section of ['applications', 'repositories']) {
    const pending = deferred(), h = await harness({ section, patch: () => pending.promise }); t.after(h.stop)
    const row = h.state[section].value[0]; h.state.confirmResourceStatus(row)
    assert.equal(h.confirmations.length, 1)
    const dialog = h.confirmations[0], first = submit(dialog), second = submit(dialog)
    assert.equal(dialog.cancelButtonProps.disabled, true); assert.equal(dialog.keyboard, false)
    assert.equal(writes(h).length, 1); assert.deepEqual(writes(h)[0].body, { active: false })
    assert.equal(writes(h)[0].path, `/${section}/${row.id}/status`)
    assert.equal(writes(h)[0].options.headers['X-EDO-Project-ID'], 'project-a')
    h.rows[section][0].is_active = false
    h.state[section].value[0].is_active = false // 状态事件可能先于 PATCH 回执到达。
    pending.resolve({ status: 204 }); await Promise.all([first, second])
    assert.equal(h.state[section].value[0].is_active, false); assert.equal(h.notifications.filter(item => item.kind === 'success').length, 1)
    await submit(dialog); assert.equal(writes(h).length, 1, '已成功的旧确认不可重复执行')
    h.state.confirmResourceStatus(h.state[section].value[0]); assert.equal(h.confirmations.length, 2)
    assert.match(h.confirmations[1].title, /delivery.enable/)
    h.rows[section][0].is_active = true; await submit(h.confirmations[1])
    assert.deepEqual(writes(h)[1].body, { active: true }); assert.equal(h.state[section].value[0].is_active, true)
  }
})

test('取消、项目未派发事件但已失配、或确认后状态改变均不能提交旧动作', async t => {
  const h = await harness(); t.after(h.stop)
  h.state.confirmResourceStatus(h.state.applications.value[0]); h.confirmations[0].onCancel()
  await submit(h.confirmations[0])
  assert.deepEqual(writes(h), [])
  h.storage.project = 'project-b'; h.state.confirmResourceStatus(h.state.applications.value[0]); assert.equal(h.confirmations.length, 1)
  h.storage.project = 'project-a'; h.state.confirmResourceStatus(h.state.applications.value[0]); const dialog = h.confirmations[1]
  h.state.applications.value[0].is_active = false; await submit(dialog); assert.deepEqual(writes(h), []); assert.equal(dialog.destroyed, true)
})

test('新读取完成后旧范围列表不能覆盖当前对象或恢复旧状态操作', async t => {
  const pending = deferred(); let reads = 0
  const h = await harness({ get: path => path === '/applications' && ++reads === 2 ? pending.promise : undefined }); t.after(h.stop)
  const old = h.state.refresh(); h.storage.project = 'project-b'; h.state.syncPlanExecutionProject(); h.auth.user.project_id = 'project-b'; await settle()
  h.rows.applications = [{ id: 'app-b', name: '应用乙', is_active: true, workflows: [] }]; await h.state.refresh()
  pending.resolve({ data: { applications: [{ id: 'old', name: '旧对象', is_active: true, workflows: [] }] } }); await old
  assert.deepEqual(h.state.applications.value.map(item => item.id), ['app-b'])
})

test('状态保存失败保留确认框、提示和原状态，可正常重试且不向 Ant 返回拒绝 Promise', async t => {
  let attempts = 0
  const h = await harness({ patch: async () => { if (++attempts === 1) throw new Error('failed'); h.rows.applications[0].is_active = false; return { status: 204 } } }); t.after(h.stop)
  h.state.confirmResourceStatus(h.state.applications.value[0]); const dialog = h.confirmations[0]
  await submit(dialog); assert.equal(dialog.destroyed, false); assert.equal(h.state.applications.value[0].is_active, true)
  assert.deepEqual(h.notifications, [{ kind: 'error', value: '操作失败，请稍后重试' }])
  assert.equal(dialog.cancelButtonProps.disabled, false); assert.equal(dialog.keyboard, true)
  await submit(dialog); assert.equal(writes(h).length, 2); assert.equal(h.state.applications.value[0].is_active, false)
})

test('只读角色没有启停权限，撤权后旧确认不可继续执行', async t => {
  const h = await harness(); t.after(h.stop); const row = h.state.applications.value[0]
  h.auth.user.permissions = ['application.read', 'repository.read']; await settle(); h.state.confirmResourceStatus(row)
  assert.equal(h.confirmations.length, 0); assert.deepEqual(writes(h), [])
  h.auth.user.permissions = [...codes]; await h.state.refresh(); h.state.confirmResourceStatus(h.state.applications.value[0])
  const dialog = h.confirmations[0]; h.auth.user.permissions = ['application.read']; await settle(); await submit(dialog)
  assert.equal(dialog.destroyed, true); assert.deepEqual(writes(h), [])
})

test('切换项目中止旧提交，迟到成功不提示、不刷新或覆盖新范围', async t => {
  const pending = deferred(), h = await harness({ patch: () => pending.promise }); t.after(h.stop)
  h.state.confirmResourceStatus(h.state.applications.value[0]); const saving = submit(h.confirmations[0]), request = writes(h)[0]
  h.rows.applications = [{ id: 'app-b', name: '应用乙', is_active: true, workflows: [] }]
  h.storage.project = 'project-b'; h.state.syncPlanExecutionProject(); h.auth.user.project_id = 'project-b'; await settle()
  const count = h.requests.length; pending.resolve({ status: 204 }); await saving
  assert.equal(request.options.signal.aborted, true); assert.equal(h.confirmations[0].destroyed, true)
  assert.equal(h.requests.length, count); assert.equal(h.notifications.length, 0)
  assert.equal(h.state.applications.value.some(row => row.id === 'app-a'), false)
  assert.deepEqual(h.state.applications.value.map(row => row.id), ['app-b'])
})

test('应用与仓库的更多菜单均提供受修改权限和忙碌状态保护的启停入口', () => {
  const { descriptor } = parse(readFileSync(new URL('../src/views/DevOpsView.vue', import.meta.url), 'utf8'))
  const controls = []; const visit = (node, parents = []) => { if (node.type === 1 && node.props?.some(prop => prop.type === 7 && prop.name === 'on' && prop.arg?.content === 'click' && prop.exp?.content.startsWith('confirmResourceStatus('))) controls.push({ node, parents }); for (const child of node.children || []) visit(child, [...parents, node]) }; visit(descriptor.template.ast)
  const action = node => node.props.find(prop => prop.type === 7 && prop.name === 'on' && prop.arg?.content === 'click').exp.content
  assert.equal(controls.filter(({node}) => action(node) === 'confirmResourceStatus(card.application)').length, 1, '应用更多菜单缺少或重复提供启停入口')
  assert.equal(controls.filter(({node}) => action(node).startsWith('confirmResourceStatus(row')).length, 1, '仓库更多菜单缺少或重复提供启停入口')
  for (const { node, parents } of controls) {
    assert.ok(parents.some(item => item.tag === 'ResourceRowActions'), '启停入口应归属当前资源行')
    assert.ok(parents.some(item => item.props?.some(prop => prop.type === 7 && prop.name === 'slot' && prop.arg?.content === 'more')), '启停入口应放在更多菜单中')
    assert.ok([...parents, node].some(item => item.props?.some(prop => prop.type === 7 && prop.name === 'if' && prop.exp?.content.includes('canUpdate'))))
    assert.ok(node.props.some(prop => prop.type === 7 && prop.name === 'bind' && prop.arg?.content === 'disabled' && prop.exp?.content.includes('resourceMutationID')))
  }
})

test('构建方案撤权再恢复后自动重读当前范围，删除入口无需手动刷新', async t => {
  const h = await harness({ section: 'build-plans' }); t.after(h.stop)
  const reads = () => h.requests.filter(x => x.method === 'get' && x.path === '/build-plans')
  h.auth.authorizationReady = false; h.auth.user.permissions = ['build_plan.read']; await settle()
  const waiting = reads().length; assert.equal(waiting, 1)
  h.auth.authorizationReady = true; await settle()
  assert.equal(reads().length, waiting + 1)
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 0)
  h.auth.authorizationReady = false; h.auth.user.permissions = ['build_plan.read', 'build_plan.delete']; await settle()
  const beforeRestore = reads().length
  h.auth.authorizationReady = true; await settle()
  assert.equal(reads().length, beforeRestore + 1)
  assert.equal(reads().at(-1).options.headers['X-EDO-Project-ID'], 'project-a')
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 1)
  assert.match(h.confirmations[0].title, /构建甲/)
})

for (const section of ['applications', 'repositories']) test(`${section} 修改权限恢复后重新取得当前范围，仓库不依赖应用权限`, async t => {
  const h = await harness({ section }); t.after(h.stop)
  const code = section === 'applications' ? 'application' : 'repository'
  h.auth.authorizationReady = false; h.auth.user.permissions = [`${code}.read`]; await settle()
  h.auth.authorizationReady = true; await settle()
  const before = h.requests.filter(x => x.method === 'get' && x.path === `/${section}`).length
  h.auth.authorizationReady = false; h.auth.user.permissions = [`${code}.read`, `${code}.update`]; await settle()
  h.auth.authorizationReady = true; await settle()
  assert.equal(h.requests.filter(x => x.method === 'get' && x.path === `/${section}`).length, before + 1)
  h.state.confirmResourceStatus(h.state[section].value[0]); assert.equal(h.confirmations.length, 1)
})

test('同身份同权限校准恢复不重复读取业务列表，也不使已加载删除入口失效', async t => {
  const h = await harness({ section: 'build-plans' }); t.after(h.stop)
  const before = h.requests.length
  for (let i = 0; i < 3; i++) { h.auth.authorizationReady = false; await settle(); h.auth.authorizationReady = true; await settle() }
  assert.equal(h.requests.length, before)
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 1)
})

test('校准期间空读取不能冒充当前范围已加载，恢复后须重新取得真实列表', async t => {
  const h = await harness({ section: 'build-plans' }); t.after(h.stop)
  h.auth.authorizationReady = false; await h.state.refresh(); await settle()
  assert.deepEqual(h.state.buildPlans.value, [])
  const before = h.requests.length
  h.auth.authorizationReady = true; await settle()
  assert(h.requests.length > before)
  assert.deepEqual(h.state.buildPlans.value.map(x => x.id), ['build-a'])
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 1)
})

test('同一新范围已有显式读取在途时，授权恢复不再重复发出业务读取', async t => {
  const pending = deferred(); let delay = false, reads = 0
  const h = await harness({ section: 'build-plans', get(path) { if (path === '/build-plans' && delay) { reads++; return pending.promise } } }); t.after(h.stop)
  h.auth.authorizationReady = false; h.auth.user.permissions.push('monitor.read'); await settle()
  delay = true; h.auth.authorizationReady = true; const explicit = h.state.refresh(); await settle()
  assert.equal(reads, 1)
  pending.resolve({ data: { build_plans: structuredClone(h.rows.build_plans) } }); await explicit; await settle()
  assert.equal(reads, 1)
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 1)
})

test('checking空读取结算前同步恢复Ready，须补一次真实读取且不能形成重试循环', async t => {
  const h = await harness({ section: 'build-plans' }); t.after(h.stop)
  const reads = () => h.requests.filter(x => x.method === 'get' && x.path === '/build-plans').length
  const before = reads()
  h.auth.authorizationReady = false; const empty = h.state.refresh(); h.auth.authorizationReady = true
  await empty; await settle(); await settle()
  assert.equal(reads(), before + 1)
  assert.deepEqual(h.state.buildPlans.value.map(x => x.id), ['build-a'])
  await settle(); assert.equal(reads(), before + 1)
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 1)
})

test('镜像仓库授权恢复自动取得当前列表，不依赖应用权限', async t => {
  const h = await harness({ section: 'image-registries' }); t.after(h.stop)
  h.auth.authorizationReady = false; h.auth.user.permissions = ['build_plan.read']; await settle()
  h.auth.authorizationReady = true; await settle()
  const before = h.requests.filter(x => x.method === 'get' && x.path === '/image-registries').length
  h.auth.authorizationReady = false; h.auth.user.permissions = ['image_registry.read']; await settle()
  h.auth.authorizationReady = true; await settle()
  assert.equal(h.requests.filter(x => x.method === 'get' && x.path === '/image-registries').length, before + 1)
  assert.deepEqual(h.state.registries.value, h.rows.image_registries)
})

test('独立发布计划流程不被通用资源授权恢复额外读取', async t => {
  const h = await harness({ section: 'release-plans' }); t.after(h.stop)
  const before = h.requests.length
  h.auth.authorizationReady = false; h.auth.user.permissions.push('release_plan.read'); await settle()
  h.auth.authorizationReady = true; await settle()
  assert.equal(h.requests.length, before)
})

test('权限已变但项目上下文尚未一致时不能自动读取旧项目', async t => {
  const h = await harness({ section: 'build-plans' }); t.after(h.stop)
  const before = h.requests.length
  h.auth.authorizationReady = false; h.auth.user.project_id = 'project-b'; h.auth.user.permissions.push('monitor.read'); await settle()
  h.auth.authorizationReady = true; await settle()
  assert.equal(h.requests.length, before)
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 0)
})

test('恢复授权触发的旧范围读取迟到时不能覆盖新项目', async t => {
  const pending = deferred(); let delayOld = false, pendingReads = 0
  const h = await harness({ section: 'build-plans', get(path, options) {
    if (path !== '/build-plans') return
    const project = options.headers['X-EDO-Project-ID']
    if (project === 'project-a' && delayOld) { pendingReads++; return pending.promise }
    if (project === 'project-b') return { data: { build_plans: [{ id: 'build-b', name: '构建乙', kind: 'dockerfile', is_active: true }] } }
  } }); t.after(h.stop)
  delayOld = true; h.auth.authorizationReady = false; h.auth.user.permissions.push('monitor.read'); await settle()
  h.auth.authorizationReady = true; await settle(); assert.equal(pendingReads, 1)
  h.auth.authorizationReady = false; h.storage.project = 'project-b'; h.auth.user.project_id = 'project-b'; h.state.syncPlanExecutionProject(); await settle()
  h.auth.authorizationReady = true; await settle()
  assert.deepEqual(h.state.buildPlans.value.map(x => x.id), ['build-b'])
  pending.resolve({ data: { build_plans: [{ id: 'stale-build', name: '迟到构建', kind: 'dockerfile', is_active: true }] } }); await settle()
  assert.deepEqual(h.state.buildPlans.value.map(x => x.id), ['build-b'])
  h.state.confirmDeleteBuildPlan(h.state.buildPlans.value[0]); assert.equal(h.confirmations.length, 1)
})
