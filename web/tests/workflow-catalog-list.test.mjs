import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'
const settle = async () => {
  await vue.nextTick()
  await new Promise((r) => setImmediate(r))
  await vue.nextTick()
}
const resourceList = loadFrontend('../src/utils/resourceList.ts', {
  vue,
  'vue-i18n': { useI18n: () => ({ t: (k) => k }) },
})
const template = {
  id: 'same-id',
  kind: 'template',
  project_id: 'a',
  schema_version: 1,
  name: '共用草稿',
  description: '其他成员创建',
  revision: 1,
  is_active: false,
  source: { id: 'source', name: '代码源', type: 'trigger', config: {} },
  stages: [],
  application_count: 0,
  updated_at: '2026-11-05T00:00:00Z',
}
const application = {
  ...template,
  kind: 'application',
  name: '应用发布',
  application_id: 'app',
  application_name: '业务应用',
  application_count: 1,
  is_active: true,
  stages: [
    { id: 'build', name: '并行构建', tasks: [] },
    { id: 'deploy', name: '部署', tasks: [] },
  ],
}
function harness({
  get,
  codes = [
    'workflow.read',
    'workflow.update',
    'workflow.delete',
    'workflow.create',
  ],
} = {}) {
  const requests = [],
    events = [],
    notices = [],
    dialogs = [],
    unmounts = [],
    mounted = []
  const auth = vue.reactive({
    authorizationReady: true,
    user: {
      id: 'operator',
      department_id: 'department',
      project_id: 'a',
      is_superuser: false,
      permissions: codes,
    },
    canAny(required) {
      return required.some((x) => this.user.permissions.includes(x))
    },
  })
  const storage = { project: 'a' },
    window = new EventTarget(),
    document = new EventTarget()
  let subscriber
  document.hidden = false
  const client = {
    get: async (path, options) => {
      requests.push({ method: 'get', path, options })
      return get
        ? get(path, options)
        : {
            data: {
              workflows: [
                structuredClone(template),
                structuredClone(application),
              ],
            },
          }
    },
    ...Object.fromEntries(
      ['put', 'post', 'delete'].map((method) => [
        method,
        async (path, body, options) => {
          requests.push({
            method,
            path,
            body,
            options: method === 'delete' ? body : options,
          })
          return { data: { workflow_template: { id: 'copy' } } }
        },
      ]),
    ),
  }
  const modules = {
    vue: {
      ...vue,
      onMounted: (fn) => mounted.push(fn),
      onBeforeUnmount: (fn) => unmounts.push(fn),
    },
    'vue-router': {
      useRoute: () => ({ query: {} }),
      useRouter: () => ({
        push: (target) => events.push(target),
        replace: (target) => events.push(target),
      }),
    },
    'vue-i18n': { useI18n: () => ({ t: (k) => k }) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/client': { __esModule: true, default: client },
    '@/api/resources': { apiErrorMessage: () => '读取失败' },
    '@/api/delivery': { oneDeliveryTask: () => true },
    '@/utils/resourceList': resourceList,
    '@/utils/deliveryEvents': { subscribeDeliveryEvents: listener => {
      subscriber = listener
      listener.initial()
      return () => { subscriber = undefined }
    } },
    'ant-design-vue': {
      message: Object.fromEntries(
        ['success', 'error'].map((key) => [
          key,
          (value) => notices.push(value),
        ]),
      ),
      Modal: {
        confirm: (value) => {
          const dialog = {
            ...value,
            destroy() {
              this.destroyed = true
            },
          }
          dialogs.push(dialog)
          return dialog
        },
      },
    },
  }
  const scope = vue.effectScope(),
    component = loadFrontend('../src/views/PipelinePlanListView.vue', modules, {
      localStorage: { getItem: () => storage.project },
      window,
      document,
    }).default
  const state = scope.run(() => component.setup({}, { expose() {} }))
  return {
    state,
    auth,
    storage,
    window,
    requests,
    events,
    notices,
    dialogs,
    mounted,
    document,
    get subscriber() { return subscriber },
    stop() {
      unmounts.forEach((fn) => fn())
      scope.stop()
    },
  }
}
test('流水线按分页后真实 ID 订阅，合并多应用，切页、搜索和撤权不保留旧范围', async t => {
  const workflows = Array.from({length: 100}, (_, i) => ({
    ...application, id: 'flow-' + i, application_id: 'app-' + i, application_name: '应用-' + i,
  }))
  workflows.push(template, {...application, id:'bound-1', workflow_template_id:template.id},
    {...application, id:'bound-2', application_id:'app2', workflow_template_id:template.id})
  const h = harness({codes: ['workflow.read', 'application.read', 'pipeline_run.read'],
    get: path => ({data: path === '/workflows' ? {workflows} : {pipeline_runs:[]}})})
  t.after(h.stop)
  await h.mounted[0](); await settle()
  const {scope} = h.subscriber
  assert.deepEqual(scope().workflows, workflows.slice(0, 10).map(item => item.id))
  assert.deepEqual(scope().applications, workflows.slice(0, 10).map(item => item.application_id))
  h.state.changePage({current:2}); await vue.nextTick()
  assert.deepEqual(scope().pipeline_runs, workflows.slice(10, 20).map(item => 'workflow:' + item.id))
  h.state.openDetails(h.state.pagedRows.value[0])
  h.state.changePage({current:11}); await vue.nextTick()
  assert.deepEqual(scope().workflows,['bound-1','bound-2','flow-10'])
  h.state.detailOpen.value=false
  assert.deepEqual(scope().workflow_templates,[template.id])
  assert.deepEqual(scope().pipeline_runs,['workflow:bound-1','workflow:bound-2'])
  h.state.search.value='应用-75';await vue.nextTick()
  assert.deepEqual(scope().workflows,['flow-75'])
  h.state.search.value='未匹配';await vue.nextTick()
  assert.deepEqual(scope(),{workflows:[],workflow_templates:[],applications:[]})
  h.auth.user.permissions=[];await settle()
  assert.equal(h.subscriber,undefined)
})

test('流水线目录首屏只读一次，后台运行变化只补读提交信息', async t => {
  const h = harness({codes: ['workflow.read', 'pipeline_run.read']})
  t.after(h.stop)
  await h.mounted[0](); await settle()
  h.subscriber.state('connected')
  h.document.dispatchEvent(new Event('visibilitychange'))
  await settle()
  assert.deepEqual(h.requests.map(r => r.path).sort(), ['/pipeline-runs/latest-by-workflow', '/workflows'])
  h.document.hidden = true
  for (let i = 0; i < 3; i++) h.subscriber.event({type:'changed',resources:['pipeline_runs']})
  await settle()
  assert.equal(h.requests.length, 2)
  h.document.hidden = false
  h.document.dispatchEvent(new Event('visibilitychange'))
  await settle()
  assert.deepEqual(h.requests.slice(2).map(r => r.path), ['/pipeline-runs/latest-by-workflow'])
})
test('默认列出所有可见模板及应用流水线，仅调用流水线查看接口，筛选可恢复全部', async (t) => {
  const h = harness({ codes: ['workflow.read'] })
  t.after(h.stop)
  await h.state.refresh()
  assert.deepEqual(
    h.requests.map((r) => r.path),
    ['/workflows'],
  )
  assert.equal(h.state.filteredRows.value.length, 2)
  assert.notEqual(h.state.rows.value[0].id, h.state.rows.value[1].id)
  assert.equal(h.state.canUpdate.value, false)
  assert.equal(h.state.columns.some(column => column.key === 'kind'), false)
  assert.equal(h.state.columns.some(column => column.key === 'revision'), false)
  assert.deepEqual(h.state.visibleApplications(h.state.rows.value[0].applications), [])
  assert.deepEqual(h.state.visibleApplications(h.state.rows.value[1].applications), [['app', '业务应用']])
  h.state.search.value = '业务应用'
  assert.equal(h.state.filteredRows.value.length, 1)
  assert.equal(h.state.filteredRows.value[0].application_name, '业务应用')
  h.state.search.value = '不存在'
  assert.equal(h.state.filteredRows.value.length, 0)
  h.state.search.value = ''
  assert.equal(h.state.filteredRows.value.length, 2)
  assert.ok(h.state.filteredRows.value.some((row) => !row.is_active))
  assert.ok(
    h.requests.every((r) => r.options.headers['X-EDO-Project-ID'] === 'a'),
  )
})
test('超管在当前项目只看到本项目流水线，外项目关联记录不进入应用列表', async t => {
  const h = harness({get: () => ({data: {workflows: [
    template,
    {...template, project_id: 'b', id: 'foreign'},
    {...application, project_id: 'b', id: 'foreign-linked', workflow_template_id: template.id},
  ]}})})
  t.after(h.stop)
  h.auth.user.is_superuser = true
  await h.state.refresh()
  assert.deepEqual(h.state.rows.value.map(row => row.resource_id), [template.id])
  assert.equal(h.state.rows.value[0].applications.size, 0)
})
test('同一流水线按标识聚合多个应用，按第二个应用搜索仍然编辑同一份定义', async t => {
  const h = harness()
  t.after(h.stop)
  const link = { ...application, id: 'one', workflow_template_id: template.id }
  const other = { ...link, id: 'two', application_id: 'two', application_name: '独立站' }
  h.state.entries.value = [link, other, { ...link, id: 'duplicate' }, template, { ...application, name: template.name }]
  assert.equal(h.state.rows.value.length, 2)
  assert.deepEqual(h.state.visibleApplications(h.state.rows.value[0].applications), [['app', '业务应用'], ['two', '独立站']])
  h.state.search.value = '独立站'
  assert.equal(h.state.filteredRows.value.length, 1)
  const [group] = h.state.filteredRows.value
  assert.deepEqual([...group.applications.values()], ['业务应用', '独立站'])
  h.state.edit(group)
  assert.deepEqual(h.events[0].query, { template: template.id })
  h.state.entries.value = [link]
  h.state.search.value = ''
  assert.equal(h.state.rows.value[0].resource_id, 'one')
})
test('多应用按标识显示，窄屏仍有多个名称，搜索可见折叠项且不改变关联', t => {
  const h = harness()
  t.after(h.stop)
  const names = ['前台', '后台', '服务', '服务', 'Business-API', 'Business-Web']
  h.state.entries.value = [template, ...names.map((name, index) => ({
    ...application, id: `link-${index}`, workflow_template_id: template.id,
    application_id: `app-${index}`, application_name: name,
  }))]
  const visible = () => h.state.visibleApplications(h.state.filteredRows.value[0].applications)
  assert.deepEqual(visible().map(([id]) => id), ['app-0', 'app-1', 'app-2', 'app-3'])
  h.state.compact.value = true
  assert.deepEqual(visible().map(([, name]) => name), ['前台', '后台'])
  h.state.search.value = ' business '
  assert.deepEqual(visible().map(([, name]) => name), ['Business-API', 'Business-Web'])
  assert.deepEqual([...h.state.filteredRows.value[0].applications.values()], names)
  h.state.search.value = ''
  assert.deepEqual(visible().map(([, name]) => name), ['前台', '后台'])
})
test('批量关联只提交同项目未关联应用，保留原始版本，切换身份后拒绝提交', async t => {
  const h = harness({ codes: ['workflow.read','workflow.create','workflow.update','application.read'], get: async path => {
    if (path === '/workflows') return { data: { workflows: [application] } }
    return { data: { applications: [
      { id: 'app', project_id: 'a' }, { id: 'other', project_id: 'b' },
      { id: 'assigned', project_id: 'a', owner_project_id: 'b', is_shared: true },
      { id: 'stale', project_id:'a', access_project_id:'b' },
      { id: 'second', project_id: 'a' }, { id: 'third', project_id: 'a' },
    ] } }
  } })
  t.after(h.stop)
  await h.state.refresh()
  await h.state.openLink(h.state.rows.value[0])
  assert.deepEqual(h.state.linkChoices.value.map(item=>item.id),['second','third'])
  h.state.linkTargets.value = ['second','second','third']
  await h.state.associate()
  const written = h.requests.find(item=>item.method==='post')
  assert.equal(written.path,'/workflows/same-id/applications')
  assert.deepEqual(written.body,{revision:1,source_application_id:'app',application_ids:['second','third']})
  assert.equal(written.options.headers['X-EDO-Project-ID'],'a')
  await h.state.openLink(h.state.rows.value[0])
  h.state.linkTargets.value=['third']
  h.auth.user.permissions=['workflow.read']
  await h.state.associate()
  assert.equal(h.state.linking.value,undefined)
  assert.equal(h.requests.filter(item=>item.method==='post').length,1)
})
test('应用流水线编辑与停用使用准确应用和流水线ID，共用方案走独立接口', async (t) => {
  const h = harness()
  t.after(h.stop)
  await h.state.refresh()
  let row = h.state.rows.value.find((x) => x.kind === 'application')
  h.state.edit(row)
  assert.deepEqual(h.events[0], {
    path: '/pipeline-plans/editor',
    query: { application: 'app', workflow: 'same-id' },
  })
  await h.state.setActive(row, false)
  assert.equal(
    h.requests.find((r) => r.method === 'put').path,
    '/applications/app/workflows/same-id',
  )
  const common = h.state.rows.value.find((x) => x.kind === 'template')
  h.state.edit(common)
  assert.equal(h.events[1].query.template, 'same-id')
  await h.state.setActive(common, true)
  assert.equal(
    h.requests.filter((r) => r.method === 'put')[1].path,
    '/workflow-templates/same-id',
  )
  h.state.entries.value = [
    { ...application, workflow_template_id: 'bound-template' },
  ]
  await h.state.setActive(h.state.rows.value[0], false)
  assert.equal(h.requests.filter((r) => r.method === 'put').length, 2)
})
test('项目切换取消旧读取，迟到结果不污染列表，撤权关闭详情和旧确认', async (t) => {
  let resolve
  const pending = new Promise((yes) => (resolve = yes)),
    h = harness({ get: () => pending })
  t.after(h.stop)
  const reading = h.state.refresh(),
    old = h.requests[0]
  h.auth.user.project_id = 'b'
  h.storage.project = 'b'
  h.window.dispatchEvent(new Event('edo:projects-changed'))
  await settle()
  assert.equal(old.options.signal.aborted, true)
  resolve({ data: { workflows: [template, application] } })
  await reading
  assert.deepEqual(h.state.entries.value, [])
  h.auth.user.project_id = 'a'
  h.storage.project = 'a'
  h.state.reset()
  h.state.entries.value = [template, application]
  h.state.openDetails(h.state.rows.value[1])
  assert.equal(h.state.detailOpen.value, true)
  h.state.remove(h.state.rows.value[1])
  const dialog = h.dialogs[0]
  h.auth.user.permissions = []
  await settle()
  await dialog.onOk()
  assert.equal(dialog.destroyed, true)
  assert.equal(h.state.detailOpen.value, false)
  assert.deepEqual(h.state.entries.value, [])
  assert.equal(
    h.requests.some((r) => r.method === 'delete'),
    false,
  )
})
test('缺少权限或项目不匹配不读取，关联权限不影响主列表', async (t) => {
  for (const mode of ['denied', 'mismatch']) {
    const h = harness({ codes: mode === 'denied' ? [] : ['workflow.read'] })
    t.after(h.stop)
    if (mode === 'mismatch') h.storage.project = 'b'
    await h.state.refresh()
    assert.deepEqual(h.requests, [])
  }
  const h = harness({ codes: ['workflow.read'] })
  t.after(h.stop)
  await h.state.refresh()
  h.state.openDetails(h.state.rows.value[1])
  assert.equal(h.state.selected.value.resource_id, 'same-id')
  assert.equal(
    h.requests.some((r) => r.path === '/applications'),
    false,
  )
})

test('流水线目录独立读取最近执行说明，同名应用、多应用和迟到响应按权限与项目隔离', async t => {
  let finish
  const h = harness({
    codes: ['workflow.read', 'pipeline_run.read'],
    get: path => path === '/workflows' ? { data: { workflows: [
      template, { ...application, id: 'pipeline-a', workflow_template_id: template.id },
      { ...application, id: 'pipeline-b', application_id: 'second', workflow_template_id: template.id },
    ] } } : new Promise(resolve => { finish = resolve }),
  })
  t.after(h.stop)
  await h.state.refresh()
  assert.equal(h.state.rows.value.length, 1)
  assert.equal(h.state.loading.value, false)
  assert.equal(h.state.rows.value[0].latest, undefined)
  assert.equal(h.requests.find(r => r.path === '/pipeline-runs/latest-by-workflow').options.params.view, 'commits')
  const latest = { project_id: 'a', application_id: 'second', workflow_id: 'pipeline-b', row_id: 30, commit_message: '实际执行的提交' }
  const data = { pipeline_runs: [
    latest,
    { ...latest, project_id: 'b', row_id: 50, commit_message: '其他项目' },
    { ...latest, application_id: 'app', row_id: 40, commit_message: '错误关联' },
    { ...latest, application_id: 'app', workflow_id: 'pipeline-a', row_id: 10, commit_message: '较早的提交' },
  ] }
  finish({ data })
  await settle()
  assert.deepEqual(h.state.rows.value[0].latest, latest)
  await h.state.refresh()
  h.auth.user.permissions = ['workflow.read']
  finish({ data })
  await settle()
  await h.state.refresh()
  assert.equal(h.state.rows.value[0].latest, undefined)
  assert.equal(h.requests.filter(r => r.path === '/pipeline-runs/latest-by-workflow').length, 2)
})
