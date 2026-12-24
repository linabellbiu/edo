import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import axios from 'axios'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'
const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const deferred = () => { let resolve; const promise = new Promise(yes => { resolve = yes }); return { promise, resolve } }
const item = (overrides = {}) => ({ kind: 'application', id: 'app-a', name: '订单应用', owner_project_id: 'default-project', association: 'owned', revision: 'revision-a', can_change: true, ...overrides })
const snapshot = (overrides = {}) => ({ project_id: 'default-project', kinds: [{ kind: 'application', label: '应用', count: 1 }], resources: [item()], total: 1, page: 1, page_size: 10, ...overrides })
async function harness(t, { get, put, superuser = false, selected = 'default-project', translate = key => key } = {}) {
 const requests = [], events = [], notifications = [], unmounts = [], window = new EventTarget(), storage = { project: selected }
 const auth = vue.reactive({ authorizationState: 'ready', user: { id: 'operator', department_id: 'department-a', project_id: selected, is_superuser: superuser, permissions: ['project.resource.read'] }, canAny(codes) { return this.user?.is_superuser || codes.some(code => this.user.permissions.includes(code)) } })
 const props = vue.reactive({ project: { id: 'default-project', name: '默认项目' } })
 const client = {
  async get(path, options) { requests.push({ method: 'get', path, options }); return get ? get(path, options) : { data: snapshot() } },
  async put(path, body, options) { requests.push({ method: 'put', path, body: structuredClone(body), options }); return put ? put(path, body, options) : { data: { resource: item() } } },
 }
 const component = loadFrontend('../src/components/projects/ProjectResourcesPanel.vue', {
  vue: { ...vue, onBeforeUnmount: fn => unmounts.push(fn) }, axios,
  'vue-i18n': { useI18n: () => ({ t: (key, args) => args ? `${key}:${JSON.stringify(args)}` : translate(key), te: key => translate(key) !== key }) },
  'ant-design-vue': { message: { success: value => notifications.push(value) } }, '@/api/client': { __esModule: true, default: client },
  '@/api/resources': loadFrontend('../src/api/resources.ts', { axios, '@/api/client': { __esModule: true, default: client } }), '@/stores/auth': { useAuthStore: () => auth },
 }, { window, localStorage: { getItem: () => storage.project } }).default
 let exposed
 const scope = vue.effectScope(), state = scope.run(() => component.setup(props, { expose(value) { exposed = value }, emit(name, value) { events.push({ name, value }) } }))
 let stopped = false
 const stop = () => { if (stopped) return; stopped = true; unmounts.forEach(fn => fn()); scope.stop() }
 t.after(stop); await settle()
 return { state, exposed, props, auth, requests, events, notifications, storage, window, stop }
}
const writes = h => h.requests.filter(request => request.method === 'put')
test('切到其他项目后不得读取默认项目资源，超管也需要切换项目', async t => {
 const h = await harness(t, { superuser: true, selected:'other' })
 await h.state.load()
 assert.deepEqual(h.requests, [])
 assert.deepEqual(h.state.rows.value, [])
})
test('默认项目按当前身份读取并取消关联，不迁移或删除资源', async t => {
 const h = await harness(t)
 assert.equal(h.requests[0].path, '/projects/default-project/resources'); assert.equal(h.requests.length, 1)
 h.state.requestAssociation(h.state.rows.value[0]); assert.equal(h.state.confirmation.value.projectName, '默认项目'); assert.equal(writes(h).length, 0)
 await h.state.saveAssociation()
 assert.equal(writes(h)[0].path, '/projects/default-project/resources/application/app-a/association')
 assert.equal(h.requests[0].options.headers['X-EDO-Project-ID'], 'default-project')
 assert.equal(writes(h)[0].options.headers['X-EDO-Project-ID'], 'default-project')
 assert.deepEqual(writes(h)[0].body, { associated: false, revision: 'revision-a' }); assert.equal(h.auth.user.project_id, 'default-project'); assert.equal(h.storage.project, 'default-project')
 assert.deepEqual(h.notifications, ['projectResources.removedSuccess']); assert.deepEqual(h.events.find(x => x.name === 'changed'), { name: 'changed', value: 'default-project' })
})
test('恢复和取消额外分配都固定准确关联，服务端无修改权限的行不能发请求', async t => {
 for (const association of ['removed', 'assigned']) {
  const h = await harness(t, { get: async () => ({ data: snapshot({ resources: [item({ association })] }) }) })
  h.state.requestAssociation(h.state.rows.value[0]); await h.state.saveAssociation(); assert.equal(writes(h)[0].body.associated, association === 'removed')
 }
 const h = await harness(t, { superuser: true, get: async () => ({ data: snapshot({ resources: [item({ can_change: false })] }) }) })
 h.state.requestAssociation(h.state.rows.value[0]); await h.state.saveAssociation(); assert.equal(h.state.confirmation.value, undefined); assert.equal(writes(h).length, 0)
 h.state.requestAssociation(item({ id: 'not-listed' })); assert.equal(h.state.confirmation.value, undefined)
})
test('受控确认防止双击及提交时关闭，保留失败目标并正确区分冲突与网络重试', async t => {
 const pending = deferred(), h = await harness(t, { put: () => pending.promise })
 h.state.requestAssociation(h.state.rows.value[0]); const a = h.state.saveAssociation(), b = h.state.saveAssociation(); h.state.cancelConfirmation()
 assert.equal(writes(h).length, 1); assert.equal(h.exposed.saving.value, true); assert.ok(h.state.confirmation.value)
 pending.resolve({ data: {} }); await Promise.all([a,b]); assert.equal(h.state.confirmation.value, undefined); assert.equal(h.state.saving.value, false)
 for (const status of [409,503]) {
  const failed = await harness(t, { put: async () => { throw new axios.AxiosError('失败', undefined, undefined, undefined, { status, data: { message: '关联更新失败' } }) } })
  failed.state.requestAssociation(failed.state.rows.value[0]); await failed.state.saveAssociation(); assert.equal(failed.state.confirmationError.value, '关联更新失败'); assert.equal(failed.state.reloadRequired.value, status === 409)
  await failed.state.saveAssociation(); assert.equal(writes(failed).length, status === 409 ? 1 : 2)
  assert.equal(failed.state.confirmation.value.item.id, 'app-a')
 }
})
test('筛选和服务器分页准确传参，加载保留原列表且自动读取不转圈', async t => {
 const pending = deferred(), h = await harness(t, { get: async (_path, options) => options.params.kind ? pending.promise : { data: snapshot() } })
 h.state.changeKind('application'); await settle(); assert.equal(h.state.rows.value.length, 1); assert.equal(h.state.loading.value, true); assert.equal(h.state.refreshing.value, false)
 pending.resolve({ data: snapshot() }); await settle()
 h.state.query.value = ' 订单 '; h.state.searchResources(); h.state.changeRemoved(true); h.state.changePage(2,20); await settle()
 assert.deepEqual(h.requests.at(-1).options.params, { kind: 'application', q: '订单', page: 1, page_size: 20, include_removed: true })
})
test('身份、目标项目、全局范围、撤权和离开页签取消旧读写，迟到结果不回填', async t => {
 for (const phase of ['read','write']) for (const change of ['identity','project','storage','revoke','unmount']) {
  const pending = deferred(), h = await harness(t, { get: phase === 'read' ? () => pending.promise : undefined, put: () => pending.promise })
  let operation
  if (phase === 'write') { h.state.requestAssociation(h.state.rows.value[0]); operation = h.state.saveAssociation() }
  const request = h.requests.at(-1)
  if (change === 'identity') h.auth.user.is_superuser = true
  else if (change === 'project') h.props.project = { id: 'other', name: '其他' }
  else if (change === 'storage') { h.storage.project = 'other'; h.window.dispatchEvent(new Event('edo:projects-changed')) }
  else if (change === 'revoke') h.auth.user.permissions = []
  else h.stop()
  await settle(); assert.equal(request.options.signal.aborted, true, `${phase}/${change}`)
  assert.equal(h.events.some(event => event.name === 'dismiss'), change !== 'unmount')
  pending.resolve({ data: snapshot() }); await operation; await settle(); assert.equal(h.state.rows.value.length, 0); assert.equal(h.state.confirmation.value, undefined); assert.deepEqual(h.notifications, [])
 }
})
test('等价身份同步不清理确认，响应项目不匹配时不显示其他项目数据', async t => {
 const h = await harness(t); h.state.requestAssociation(h.state.rows.value[0]); const before = h.requests.length
 h.auth.user = { ...h.auth.user, permissions: [...h.auth.user.permissions] }; h.window.dispatchEvent(new Event('edo:projects-changed')); await settle()
 assert.deepEqual(h.events,[]); assert.ok(h.state.confirmation.value); assert.equal(h.requests.length,before)
 const invalid = await harness(t, { get: async () => ({ data: snapshot({ project_id: 'wrong' }) }) }); assert.equal(invalid.state.rows.value.length,0); assert.equal(invalid.state.error.value,'projectResources.contextChanged')
})
test('资源面板内嵌项目详情，提交时锁定详情关闭和页签，确认说明和中英文键一致', () => {
 const page = readFileSync(new URL('../src/views/ProjectsView.vue', import.meta.url),'utf8'), panel = readFileSync(new URL('../src/components/projects/ProjectResourcesPanel.vue', import.meta.url),'utf8')
 const locales = loadFrontend('../src/locales/projectResources.ts')
 assert.match(page,/<ResourceDetailDrawer[^>]*:mask-closable="!resourcesSaving"[^>]*:keyboard="!resourcesSaving"[\s\S]*<ProjectResourcesPanel[\s\S]*<\/ResourceDetailDrawer>/)
 assert.match(page,/<a-segmented[^>]*:disabled="resourcesSaving/); assert.doesNotMatch(panel,/<a-drawer/)
 assert.match(panel,/:loading="saving"/); assert.match(panel,/:mask-closable="false"/); assert.match(locales.projectResourcesZh.removeHint,/不删除资源/)
 assert.deepEqual(Object.keys(locales.projectResourcesZh).sort(),Object.keys(locales.projectResourcesEn).sort())
})

test('英文类型标签使用本地翻译且不改变请求kind，未知类型回退服务端名称',async t=>{
 const {projectResourcesEn}=loadFrontend('../src/locales/projectResources.ts')
 const h=await harness(t,{translate:key=>key.startsWith('projectResources.kinds.')?projectResourcesEn.kinds[key.slice('projectResources.kinds.'.length)]||key:key,get:async()=>({data:snapshot({kinds:[{kind:'application',label:'应用',count:1},{kind:'future_kind',label:'Future resource',count:2}]})})})
 assert.equal(h.state.kindLabel('application'),'Applications');assert.equal(h.state.kindOptions.value[1].label,'Applications (1)');assert.equal(h.state.kindLabel('future_kind'),'Future resource')
 h.state.changeKind('application');await settle();assert.equal(h.requests.at(-1).options.params.kind,'application')
 assert.deepEqual(Object.keys(loadFrontend('../src/locales/projectResources.ts').projectResourcesZh.kinds).sort(),Object.keys(projectResourcesEn.kinds).sort())
})
