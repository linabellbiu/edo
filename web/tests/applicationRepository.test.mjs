import * as applicationProject from '../src/utils/applicationProject.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse, compileScript } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'

// 编译真实组件的脚本，仅隔离路由、网络和页面生命周期，不复制表单业务逻辑。
const filename = new URL('../src/views/DevOpsView.vue', import.meta.url)
const { descriptor } = parse(readFileSync(filename, 'utf8'), { filename: filename.pathname })
const compiled = compileScript(descriptor, { id: 'application-repository-test' })
const { outputText } = ts.transpileModule(compiled.content, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
})

function formHarness({ section = 'applications', repositoryCreate = true, credentialCreate = true } = {}) {
  const requests = []
  const navigation = []
  const notifications = []
  const dialogs = []
  let failure
  const saved = { id: 'new-repository', name: 'new_repo', is_active: true, default_branch: 'main' }
  const client = {
    async delete(path, options) {
      requests.push({ method: 'delete', path, options })
    },
    async post(path, payload) {
      requests.push({ method: 'post', path, payload })
      if (failure) throw failure
      if (path === '/repositories/test') return { data: { branches: [], tags: [] } }
      return { data: { repository: saved } }
    },
    async put(path, payload) {
      requests.push({ method: 'put', path, payload })
      return { data: { repository: saved } }
    },
  }
  const modules = {
    '@/composables/usePageSizePreference': { usePageSizePreference() {} },
    '@/utils/applicationProject': applicationProject,
    vue: { ...vue, onMounted() {}, onBeforeUnmount() {}, watch() {} },
    'vue-router': { useRoute: () => ({ query: {} }), useRouter: () => ({ push: path => navigation.push(path) }) },
    'vue-i18n': { useI18n: () => ({ t: key => key, locale: vue.ref('zh-CN') }) },
    'ant-design-vue': { Modal: { confirm: options => dialogs.push(options) }, message: { success: value => notifications.push(value), error: value => notifications.push(value) } },
    '@/stores/auth': { useAuthStore: () => ({ user: { id: 'operator', department_id: 'department-a', project_id: 'project-a' }, canAny: permissions => permissions.some(permission => permission === 'repository.create' ? repositoryCreate : permission === 'credential.create' ? credentialCreate : true) }) },
    '@/api/client': { __esModule: true, default: client },
    '@/api/resources': { apiErrorMessage: () => '请求失败', isMutationAcknowledged: () => false },
  }
  const module = { exports: {} }
  new Function('require', 'module', 'exports', 'localStorage', outputText)(name => modules[name] || {}, module, module.exports, { getItem: () => 'project-a' })
  const state = module.exports.default.setup({ section }, { expose() {} })
  state.formOpen.value = true
  return { state, requests, notifications, dialogs, saved, client, navigation, fail: error => { failure = error } }
}

test('从应用打开及取消创建仓库，保留全部应用草稿', () => {
  const { state } = formHarness()
  Object.assign(state.appForm, { name: 'draft_app', description: '应用说明', repository_id: 'old-repo', workflow_template_id: 'flow', poll_interval_seconds: 10 })
  const draft = { ...state.appForm }
  state.formOpen.value = true
  state.createApplicationRepository()
  assert.equal(state.formSection.value, 'repositories')
  state.repoForm.name = 'new_repo'
  state.closeForm()
  assert.equal(state.formSection.value, 'applications')
  assert.equal(state.formOpen.value, true)
  assert.deepEqual({ ...state.appForm }, draft)
})

test('编辑应用时创建仓库必须 POST 新仓库，不能把应用 ID 当仓库 ID', async () => {
  const { state, requests, saved } = formHarness()
  state.applications.value = [{ id:'existing-application', project_id:'project-a' }]
  state.editingID.value = 'existing-application'
  state.formOpen.value = true
  Object.assign(state.appForm, { name: 'draft_app', description: '未保存的说明', repository_id: 'old-repo' })
  state.createApplicationRepository()
  state.repoForm.name = saved.name
  state.repoForm.clone_url = 'https://example.com/team/repo.git'
  await state.save()
  assert.equal(requests.length, 1)
  assert.equal(requests[0].method, 'post')
  assert.equal(requests[0].path, '/repositories')
  assert.equal(state.editingID.value, 'existing-application')
  assert.equal(state.appForm.repository_id, saved.id)
  assert.equal(state.appForm.name, 'draft_app')
  assert.equal(state.appForm.description, '未保存的说明')
  assert.equal(state.repositoryOptions.value[0].value, saved.id)
  assert.equal(state.formSection.value, 'applications')
  assert.equal(state.formOpen.value, true)
})

test('仓库创建失败保留仓库输入和应用草稿，允许返回应用', async () => {
  const { state, fail } = formHarness()
  state.appForm.name = 'draft_app'
  state.createApplicationRepository()
  state.repoForm.name = 'new_repo'
  fail(new Error('test failure'))
  await state.save()
  assert.equal(state.formSection.value, 'repositories')
  assert.equal(state.repoForm.name, 'new_repo')
  assert.equal(state.appForm.name, 'draft_app')
  assert.equal(state.saving.value, false)
  state.closeForm()
  assert.equal(state.formSection.value, 'applications')
})

test('缺少仓库创建权限时不能进入或提交仓库子表单', async () => {
  const { state, requests } = formHarness({ repositoryCreate: false })
  state.createApplicationRepository()
  assert.equal(state.creatingApplicationRepository.value, false)
  state.creatingApplicationRepository.value = true
  assert.equal(state.canSaveCurrent.value, false)
  await state.save()
  assert.equal(requests.length, 0)
})

test('Git 凭据加号继承仓库平台和认证类型，保存后只回填 Git 凭据', () => {
  const { state } = formHarness()
  state.appForm.name = 'draft_app'
  state.createApplicationRepository()
  Object.assign(state.repoForm, { name: 'repo_draft', provider: 'gitlab', auth_type: 'ssh_key', clone_url: 'git@example.com:team/app.git', api_credential_id: 'existing-api' })
  state.createRepositoryCredential('git')
  assert.deepEqual({ ...state.credentialCreation }, { open: true, target: 'git', provider: 'gitlab', authType: 'ssh_key' })
  state.repositoryCredentialSaved({ id: 'ssh-credential', name: 'ssh', provider: 'gitlab', auth_type: 'ssh_key', secret_hint: 'configured' })
  assert.equal(state.repoForm.credential_id, 'ssh-credential')
  assert.equal(state.repoForm.api_credential_id, 'existing-api')
  assert.equal(state.cloneCredentialOptions.value[0].value, 'ssh-credential')
  assert.equal(state.repoForm.name, 'repo_draft')
  assert.equal(state.appForm.name, 'draft_app')
})

test('平台 API 加号仅创建 Token，保存后不替换 Git SSH 凭据', () => {
  const { state } = formHarness({ section: 'repositories' })
  Object.assign(state.repoForm, { provider: 'gitea', auth_type: 'ssh_key', credential_id: 'existing-ssh' })
  state.createRepositoryCredential('api')
  assert.equal(state.credentialCreation.authType, 'token')
  state.repositoryCredentialSaved({ id: 'api-token', name: 'api', provider: 'gitea', auth_type: 'token', secret_hint: 'configured' })
  assert.equal(state.repoForm.api_credential_id, 'api-token')
  assert.equal(state.repoForm.credential_id, 'existing-ssh')
  assert.equal(state.apiCredentialOptions.value[0].value, 'api-token')
})

test('取消凭据创建不改变仓库选择，仓库上下文变化后不回填过时凭据', () => {
  const { state } = formHarness({ section: 'repositories' })
  Object.assign(state.repoForm, { auth_type: 'token', credential_id: 'original' })
  state.createRepositoryCredential('git')
  state.closeForm()
  assert.equal(state.credentialCreation.open, false)
  assert.equal(state.repoForm.credential_id, 'original')
  state.createRepositoryCredential('git')
  state.repoForm.provider = 'gitlab'
  state.repositoryCredentialSaved({ id: 'old-context', name: 'api', provider: 'github', auth_type: 'token', secret_hint: '' })
  assert.equal(state.repoForm.credential_id, 'original')
})

test('没有凭据创建权限时不能打开加号表单', () => {
  const { state } = formHarness({ section: 'repositories', credentialCreate: false })
  state.repoForm.auth_type = 'token'
  state.createRepositoryCredential('git')
  assert.equal(state.credentialCreation.open, false)
  state.createRepositoryCredential('api')
  assert.equal(state.credentialCreation.open, false)
})

test('HTTP 仓库必须提供带风险提示的显式勾选，HTTPS 和 SSH 不显示', () => {
  const elements = []
  function visit(node, parents = []) {
    if (node.type === 1) elements.push({ node, parents })
    for (const child of node.children || []) visit(child, [...parents, node])
  }
  visit(descriptor.template.ast)
  const model = (node, field, argument) => node.props?.some(prop => prop.type === 7 && prop.name === 'model' && prop.arg?.content === argument && prop.exp?.content === field)
  const controls = elements.filter(({ node }) => node.tag === 'a-checkbox' && model(node, 'repoForm.allow_insecure_http', 'checked'))
  assert.equal(controls.length, 1, '实际模板必须有绑定 HTTP 许可的 Ant Checkbox')
  const control = controls[0]
  const guard = [...control.parents, control.node].find(node => node.props?.some(prop => prop.type === 7 && prop.name === 'if' && prop.exp?.content === 'repositoryUsesHTTP'))
  assert.ok(guard, '许可控件必须由真实 HTTP 地址条件控制')
  assert.match(control.node.loc.source, /t\(['"]repositoryForm\.allowHttp['"]\)/)
  assert.match(guard.loc.source, /t\(['"]repositoryForm\.httpWarning['"]\)/)
  const address = elements.find(({ node }) => model(node, 'repoForm.clone_url', 'value'))
  assert.ok(control.parents.some(node => node.tag === 'div' && address.parents.includes(node)), '许可控件与仓库地址属于同一表单区域')

  const { state } = formHarness({ section: 'repositories' })
  for (const [url, visible] of [['http://example.com/team/repo.git', true], ['  http://example.com/team/repo.git  ', true], ['https://example.com/team/repo.git', false], ['ssh://git@example.com/team/repo.git', false], ['git@example.com:team/repo.git', false], ['', false]]) {
    state.repoForm.clone_url = url
    assert.equal(state.repositoryUsesHTTP.value, visible, url)
    assert.equal(state.repoForm.allow_insecure_http, false, '填写 HTTP 地址不能自动授予许可')
  }
})

test('Gitee 的 SSH 地址与访问令牌冲突时不发送请求，用户确认切换平台后重新选择凭据', async () => {
  const { state, requests } = formHarness({ section: 'repositories' })
  Object.assign(state.repoForm, {
    name: 'demo', provider: 'gitea', clone_url: 'git@gitee.com:team/demo.git',
    auth_type: 'token', credential_id: 'original', api_credential_id: 'original-api',
  })
  assert.equal(state.repositoryAuthError.value, 'repositoryForm.tokenOnSSH')
  assert.equal(state.suggestedRepositoryPlatform.value.label, 'Gitee')
  assert.equal(state.repoForm.provider, 'gitea')
  await state.testRepository()
  await state.save()
  assert.equal(requests.length, 0)
  state.useSuggestedRepositoryPlatform()
  assert.equal(state.repoForm.provider, 'gitee')
  assert.equal(state.repoForm.credential_id, '')
  assert.equal(state.repoForm.api_credential_id, '')
  assert.equal(state.repoForm.clone_url, 'git@gitee.com:team/demo.git')
  state.repoForm.clone_url = 'https://gitee.com/team/demo.git'
  state.repoForm.credential_id = 'replacement'
  assert.equal(state.repositoryAuthError.value, '')
  assert.equal(state.suggestedRepositoryPlatform.value, undefined)
  await state.testRepository()
  assert.equal(requests.length, 1)
  assert.equal(requests[0].payload.credential_id, 'replacement')
  assert.equal(requests[0].payload.provider, 'gitee')
})

test('应用内新建仓库拒绝 HTTPS 搭配私钥，使用 SSH 后允许独立的平台 API 令牌', async () => {
  const { state, requests } = formHarness()
  state.createApplicationRepository()
  Object.assign(state.repoForm, {
    name: 'demo', provider: 'gitea', auth_type: 'ssh_key', credential_id: 'ssh', api_credential_id: 'api',
    clone_url: 'https://gitee.com.example.org/team/demo.git',
  })
  assert.equal(state.suggestedRepositoryPlatform.value, undefined)
  assert.equal(state.repositoryAuthError.value, 'repositoryForm.keyOnHTTP')
  await state.testRepository()
  await state.save()
  assert.equal(requests.length, 0)
  state.repoForm.clone_url = 'ssh://git@gitee.com.example.org:2222/team/demo.git'
  assert.equal(state.repositoryAuthError.value, '')
  await state.save()
  assert.equal(requests.length, 1)
  assert.equal(requests[0].payload.auth_type, 'ssh_key')
  assert.equal(requests[0].payload.api_credential_id, 'api')
})

test('编辑仓库替换凭据后，连接测试和保存均按新凭据读取账号', async () => {
  const { state, requests } = formHarness({ section: 'repositories' })
  state.edit({ id: 'repo', name: 'demo', provider: 'gitee', auth_type: 'token', username: 'old-user', credential_id: 'old',
    clone_url: 'https://example.com/team/demo.git', default_branch: 'main', allow_insecure_http: false })
  await state.testRepository()
  assert.equal(requests[0].path, '/repositories/repo/test')
  state.repoForm.credential_id = 'replacement'
  await state.testRepository()
  await state.save()
  assert.equal(requests[1].path, '/repositories/test')
  assert.equal(requests[1].payload.credential_id, 'replacement')
  assert.equal(requests[1].payload.username, '')
  assert.equal(requests[2].path, '/repositories/repo')
  assert.deepEqual(requests[1].payload, { ...requests[2].payload, credential: null })
})

test('仓库切换至匿名访问后，连接测试不得使用原仓库的凭据', async () => {
  const { state, requests } = formHarness({ section: 'repositories' })
  state.edit({ id: 'repo', name: 'demo', provider: 'gitee', auth_type: 'token', username: 'old-user', credential_id: 'old',
    clone_url: 'https://example.com/team/demo.git', default_branch: 'main' })
  state.repoForm.auth_type = 'none'
  await state.testRepository()
  assert.equal(requests[0].path, '/repositories/test')
  assert.equal(requests[0].payload.auth_type, 'none')
  assert.equal(requests[0].payload.credential_id, null)
  assert.equal(requests[0].payload.username, '')
})

test('修改仓库地址后不携带旧的 Git 和平台凭据进行连接测试', async () => {
  const { state, requests } = formHarness({ section: 'repositories' })
  state.edit({ id: 'repo', name: 'demo', provider: 'gitee', auth_type: 'token', credential_id: 'old', api_credential_id: 'api-old',
    clone_url: 'https://example.com/team/demo.git', default_branch: 'main' })
  state.repoForm.clone_url = 'https://another.example.com/team/demo.git'
  state.repositoryAddressChanged()
  await state.testRepository()
  assert.equal(requests[0].path, '/repositories/test')
  assert.equal(requests[0].payload.clone_url, state.repoForm.clone_url)
  assert.equal(requests[0].payload.credential_id, null)
  assert.equal(requests[0].payload.api_credential_id, '')
})

test('HTTP 仓库默认不许可，连接测试与保存均不得自动开启', async () => {
  const { state, requests } = formHarness()
  state.createApplicationRepository()
  Object.assign(state.repoForm, { name: 'new_repo', clone_url: 'http://example.com/team/repo.git' })
  assert.equal(state.repoForm.allow_insecure_http, false)
  await state.testRepository()
  await state.save()
  assert.deepEqual(requests.map(({ path, payload }) => ({ path, allow_insecure_http: payload.allow_insecure_http })), [
    { path: '/repositories/test', allow_insecure_http: false },
    { path: '/repositories', allow_insecure_http: false },
  ])
  assert.equal(state.repoForm.allow_insecure_http, false)
})

test('显式 HTTP 许可随测试和保存提交，重新新建仓库时重置', async () => {
  const { state, requests } = formHarness()
  state.createApplicationRepository()
  Object.assign(state.repoForm, { name: 'new_repo', clone_url: 'http://example.com/team/repo.git', allow_insecure_http: true })
  await state.testRepository()
  await state.save()
  assert.deepEqual(requests.map(({ path, payload }) => ({ path, allow_insecure_http: payload.allow_insecure_http })), [
    { path: '/repositories/test', allow_insecure_http: true },
    { path: '/repositories', allow_insecure_http: true },
  ])
  state.createApplicationRepository()
  assert.equal(state.repoForm.allow_insecure_http, false)
  const repositories = formHarness({ section: 'repositories' }).state
  repositories.repoForm.allow_insecure_http = true
  repositories.create()
  assert.equal(repositories.repoForm.allow_insecure_http, false)
})

test('仓库新建、编辑及应用内建表单共用的抽屉宽度不得超出视口', () => {
  const elements = []
  function visit(node) {
    if (node.type === 1) elements.push(node)
    for (const child of node.children || []) visit(child)
  }
  visit(descriptor.template.ast)
  const directive = (node, name, argument) => node.props?.find(prop => prop.type === 7 && prop.name === name && prop.arg?.content === argument)?.exp?.content
  const drawers = elements.filter(node => node.tag === 'a-drawer' && directive(node, 'bind', 'open') === 'formOpen')
  assert.equal(drawers.length, 1)
  const drawer = drawers[0]
  assert.equal(drawer.props.find(prop => prop.type === 6 && prop.name === 'width')?.value?.content, 'min(700px, 100vw)')
  assert.match(directive(drawer, 'bind', 'title'), /creatingApplicationRepository/)
  assert.match(directive(drawer, 'bind', 'title'), /editingID/)
  assert.match(drawer.loc.source, /formSection==='repositories'/)
  assert.equal(directive(drawer, 'on', 'close'), 'closeForm')
  for (const name of ['closable', 'mask-closable', 'keyboard']) assert.equal(directive(drawer, 'bind', name), '!saving&&!testing')
  const save = elements.find(node => node.tag === 'a-button' && directive(node, 'on', 'click') === 'save')
  assert.ok(save && save.loc.start.offset > drawer.loc.start.offset && save.loc.end.offset < drawer.loc.end.offset)
  assert.equal(directive(save, 'if'), 'canSaveCurrent')
  assert.equal(directive(save, 'bind', 'loading'), 'saving')
  assert.match(directive(save, 'bind', 'disabled'), /testing/)
  assert.doesNotMatch(directive(save, 'bind', 'disabled'), /registryTested|canExecute/)
})


function applicationDraftForm() {
  const h = formHarness()
  const app = { id: 'app', project_id: 'project-a', name: 'orders', repository_id: 'repo', is_active: true, workflows: [] }
  const draft = { presetKey: 'docker-compose', presetName: 'Docker Compose', name: '订单发布' }
  Object.assign(h.state.appForm, { name: app.name, repository_id: app.repository_id, description: '保留说明' })
  h.client.get = async () => ({ data: { applications: [app] } })
  h.client.put = h.client.post = async (path, payload, options) => {
    h.requests.push({ path, payload, project: options.headers['X-EDO-Project-ID'] })
    return path.endsWith('/workflows')
      ? { data: { workflow: { id: 'created', application_id: app.id, project_id: app.project_id } } }
      : { data: { application: app } }
  }
  return { ...h, app, draft }
}

test('新建应用时加号回填流水线，保存后用真实应用 ID 创建草稿再打开编辑器', async () => {
  const { state, requests, navigation, draft } = applicationDraftForm()
  assert.equal(state.canDraftWorkflow.value, true)
  state.workflowDraftOpen.value = true
  state.stageApplicationWorkflow(draft)
  assert.equal(state.workflowChoices.value[0].value, state.applicationWorkflowChoice.value)
  assert.deepEqual(requests, [])
  await state.save()
  assert.deepEqual(requests.map(r => r.path), ['/applications', '/applications/app/workflows'])
  assert.equal(requests[0].payload.description, '保留说明')
  assert.equal(requests[0].payload.empty_workflow, true)
  assert.equal(requests[0].payload.workflow_template_id, '')
  assert.deepEqual(requests[1].payload, { preset_key: 'docker-compose', name: '订单发布', draft: true })
  assert.equal(requests[1].project, 'project-a')
  assert.deepEqual(navigation, ['/pipeline-plans/editor?application=app&workflow=created'])
  assert.equal(state.deliveryOpen.value, false)
})

test('编辑应用无可选项时仍可新增，取消添加后保存只修改应用', async () => {
  const { state, requests, app, draft } = applicationDraftForm()
  state.applications.value = [app]
  state.edit(app)
  state.openWorkflowPicker()
  assert.equal(state.workflowChoices.value.length, 0)
  assert.equal(state.canDraftWorkflow.value, true)
  state.workflowDraftOpen.value = true
  state.stageApplicationWorkflow(draft)
  state.cancelWorkflowPicker()
  assert.equal(state.applicationWorkflowChoice.value, undefined)
  await state.save()
  assert.deepEqual(requests.map(r => r.path), ['/applications/app'])
})

test('应用保存后创建流水线失败时关闭已提交的表单，避免重复创建应用', async () => {
  const { state, requests, client, notifications, draft } = applicationDraftForm()
  state.workflowDraftOpen.value = true
  state.stageApplicationWorkflow(draft)
  const post = client.post
  client.post = (path, ...args) => path.endsWith('/workflows') ? Promise.reject(new Error('流水线名称冲突')) : post(path, ...args)
  await state.save()
  assert.equal(state.formOpen.value, false)
  assert.deepEqual(notifications, ['applicationForm.draftFailed'])
  await state.save()
  assert.deepEqual(requests.map(r => r.path), ['/applications'])
})

test('应用保存返回其他项目时不提交待创建的流水线', async () => {
  const { state, app, requests, draft, navigation } = applicationDraftForm()
  state.workflowDraftOpen.value = true
  state.stageApplicationWorkflow(draft)
  app.project_id = 'project-b'
  await state.save()
  assert.deepEqual(requests.map(r => r.path), ['/applications'])
  assert.deepEqual(navigation, [])
})

test('应用已关联流水线与添加草稿分离，取消添加不改动现有关联',()=>{
 const {state,requests}=formHarness()
 const app={id:'app',project_id:'project-a',name:'orders',repository_id:'repo',poll_interval_seconds:60,workflows:[{id:'flow',name:'已有发布',is_active:true}]}
 state.applications.value=[app];state.edit(app)
 assert.equal(state.workflowPickerOpen.value,false)
 assert.equal(state.selectedWorkflowTemplateID.value,'')
 state.openWorkflowPicker();assert.equal(state.workflowPickerOpen.value,true)
 state.selectedWorkflowTemplateID.value='shared'
 state.cancelWorkflowPicker()
 assert.equal(state.workflowPickerOpen.value,false);assert.equal(state.selectedWorkflowTemplateID.value,'')
 assert.deepEqual(state.editingApplication.value.workflows.map(item=>item.id),['flow']);assert.deepEqual(requests,[])
})

test('重新编辑应用时不带入另一应用的添加面板和待选流水线',()=>{
 const {state,requests}=formHarness()
 const app={id:'app',project_id:'project-a',name:'orders',repository_id:'repo',workflows:[]},next={...app,id:'another',name:'another'}
 state.applications.value=[app,next];state.edit(app);state.openWorkflowPicker();state.selectedWorkflowTemplateID.value='shared'
 state.edit(next)
 assert.equal(state.workflowPickerOpen.value,false);assert.equal(state.selectedWorkflowTemplateID.value,'')
 assert.equal(state.editingID.value,'another');assert.deepEqual(requests,[])
})

test('关联已有流水线按定义版本提交，解除时复核原应用和对应关联', async () => {
  const { state, requests, dialogs } = formHarness()
  const link = { id: 'binding', workflow_template_id: 'definition', revision: 1, name: '发布' }
  const app = { id: 'one', project_id: 'project-a', name: 'orders', repository_id: 'repo', poll_interval_seconds: 60, workflows: [link] }
  const other = { ...app, id: 'two', name: 'inventory', workflows: [] }
  state.workflowTemplates.value = [{ id: 'definition', revision: 2, name: '发布', is_active: true }]
  state.applications.value = [app, other]
  state.edit(app)
  state.removeApplicationWorkflow(link)
  assert.equal(dialogs[0].okText, '解除关联')
  state.edit(other)
  await dialogs[0].onOk()
  assert.equal(requests.length, 0)
  state.selectedWorkflowTemplateID.value = 'definition'
  await state.save()
  const written = requests.find(item => item.method === 'post')
  assert.equal(written.path, '/workflows/definition/applications')
  assert.equal(written.payload.revision, 2)
  assert.deepEqual(written.payload.application_ids, ['two'])
  state.edit(app)
  state.removeApplicationWorkflow(link)
  await dialogs[1].onOk()
  const removed = requests.find(item => item.method === 'delete')
  assert.equal(removed.path, '/applications/one/workflows/binding')
  assert.equal(removed.options.headers['X-EDO-Project-ID'], 'project-a')
})

test('新建和编辑应用都能复用其他应用中启用的流水线，排除外部项目及已关联项',async()=>{
 const {state,requests}=formHarness()
 const app={id:'one',project_id:'project-a',name:'orders',repository_id:'repo',poll_interval_seconds:60,workflows:[{id:'linked',workflow_template_id:'existing'}]}
 const flow={id:'publish',name:'发布',revision:8,is_active:true,stages:[]}
 const source={...app,id:'two',name:'inventory',workflows:[flow,{...flow,id:'draft',is_active:false}]}
 state.workflowTemplates.value=[{...flow,id:'existing'}]
 state.applications.value=[app,source,{...source,id:'outside',project_id:'project-b'}]
 state.edit(app)
 assert.equal(state.workflowChoices.value.length,1)
 state.selectedWorkflowTemplateID.value=state.workflowChoices.value[0].value
 await state.save()
 const written=requests.find(item=>item.method==='post')
 assert.equal(written.path,'/workflows/publish/applications')
 assert.deepEqual(written.payload,{source_application_id:'two',revision:8,application_ids:['one']})
 const next=formHarness()
 next.state.applications.value=[source]
 Object.assign(next.state.appForm,{name:'new_app',repository_id:'repo',workflow_template_id:next.state.workflowChoices.value[0].value})
 await next.state.save()
 assert.deepEqual(next.requests[0].payload.source_workflow,{id:'publish',application_id:'two',revision:8})
 assert.equal(next.requests[0].payload.empty_workflow,false)
})

test('Git 和平台 API 选择器区分同名个人与项目令牌，隔离跨项目迟到结果', () => {
  const { state } = formHarness({ section: 'repositories' })
  Object.assign(state.repoForm, { provider: 'github', auth_type: 'token' })
  const base = { name: 'same', provider: 'github', auth_type: 'token', secret_hint: '••••test' }
  const other = { ...base, id: 'other', scope: 'project', project_id: 'project-b' }
  state.credentials.value = [
    { ...base, id: 'personal', scope: 'personal' },
    { ...base, id: 'project', scope: 'project', project_id: 'project-a' },
    { ...base, id: 'ssh', scope: 'project', project_id: 'project-a', auth_type: 'ssh_key' },
    other,
  ]
  for (const options of [state.cloneCredentialOptions, state.apiCredentialOptions]) {
    assert.deepEqual(options.value.map(item => item.value), ['personal', 'project'])
    assert.deepEqual(options.value.map(item => item.label), ['same', 'same'])
    assert.match(options.value[0].scope, /gitCredential.personal/)
    assert.match(options.value[1].scope, /gitCredential.project/)
    assert.match(options.value[0].search, /same .*gitCredential.personal/)
    assert.match(options.value[1].search, /same .*gitCredential.project/)
  }
  state.createRepositoryCredential('git')
  state.repositoryCredentialSaved(other)
  assert.equal(state.repoForm.credential_id, '')
  state.repoForm.auth_type = 'ssh_key'
  assert.deepEqual(state.cloneCredentialOptions.value.map(item => item.value), ['ssh'])
})
