import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse, compileScript, compileTemplate, compileStyle } from '@vue/compiler-sfc'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'
import { createHostsPreviewData, createHostsPreviewAdapter, hostPreviewScenarios } from './fixtures/hosts-preview-data.mjs'

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
const request = (adapter, url, extra = {}) => adapter({ method: 'get', url, ...extra })

function hostView(scenario = 'ready', query = {}, references) {
  const data = createHostsPreviewData(scenario), calls = [], adapter = createHostsPreviewAdapter(data, calls)
  if(references!==undefined)data.permissions.push('workflow.read')
  const get = (url, config = {}) => url==='/hosts/workflows'&&references!==undefined ? (references instanceof Error?Promise.reject(references):Promise.resolve({data:{host_workflows:references}})) : request(adapter, url, config)
  const infrastructure = loadFrontend('../src/api/infrastructure.ts', { '@/api/client': { __esModule: true, default: { get } } })
  const bandwidth = loadFrontend('../src/api/hostBandwidth.ts', {
    '@/api/client': { __esModule: true, default: { get, post: (url, data, config) => adapter({ method: 'post', url, data, ...config }) } },
  })
  const auth = vue.reactive({
    authorizationState: 'ready', user: { id: 'operator', department_id: 'department-a', permissions: data.permissions },
    canAny: codes => codes.some(code => auth.user.permissions.includes(code)),
  })
  const access = scenario.startsWith('bandwidth') ? {
    '@/stores/auth': { useAuthStore: () => auth },
    '@/composables/useHostEvents': { subscribeHostEvents: () => () => {} },
  } : {}
  const list = loadFrontend('../src/utils/resourceList.ts', { vue, 'vue-i18n': { useI18n: () => ({ t: key => key }) } })
  const h = componentHarness('../src/views/HostView.vue', { codes: data.permissions, query, api: { get }, globals:{localStorage:{getItem:()=> 'host-preview'}}, modules: { ...access, '@/api/hostBandwidth': bandwidth, '@/api/infrastructure': infrastructure, '@/utils/hostGroups': loadFrontend('../src/utils/hostGroups.ts'), '@/utils/resourceList': list, '@/utils/infrastructureRelations': loadFrontend('../src/utils/infrastructureRelations.ts'), '@/utils/time': loadFrontend('../src/utils/time.ts') } })
  return { ...h, bandwidth, list, auth: scenario.startsWith('bandwidth') ? auth : h.auth, data, calls }
}

async function addFromGraph(t, h, id) {
  const { state: s, bandwidth, list } = h
  s.openBandwidthManager(id)
  const modules = {
    '@/api/hostBandwidth': bandwidth, '@/utils/resourceList': list,
    '@/utils/deliveryEvents': { subscribeDeliveryEvents(sub) { sub.initial(); return () => {} } },
  }
  const drawer = componentHarness('../src/components/HostBandwidthDrawer.vue', { props: { poolId: id, disabled: false }, modules })
  t.after(drawer.stop)
  await new Promise(resolve => setImmediate(resolve))
  const graph = drawer.state
  assert.equal(graph.adding.value, false)
  graph.assign()
  assert.equal(graph.adding.value, true)
  assert.equal(s.bandwidthOpen.value, true)
  const picker = componentHarness('../src/components/HostBandwidthPicker.vue', {
    props: { pool: graph.snapshot.value, groups: s.bandwidthGroups.value, busy: false, disabled: false }, modules,
  })
  t.after(picker.stop)
  await new Promise(resolve => setImmediate(resolve))
  return { graph, select: picker.state, async confirm() {
    picker.state.add()
    assert.equal(picker.events[0].name, 'add')
    await graph.addMembers(picker.events[0].args[0])
    assert.equal(graph.adding.value, false)
    assert.deepEqual(drawer.events, [{ name: 'changed', args: [] }])
    await s.refreshBandwidthPools()
    assert.equal(s.bandwidthOpen.value, true)
  } }
}

test('只有带宽权限时专用目录不取常规主机和集群，拓扑内添加后更新归属', async t => {
  const h = hostView('bandwidth-only', { view: 'clusters' })
  t.after(h.stop)
  const s = h.state
  s.connectHostEvents()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(s.bandwidthOnly.value, true)
  assert.equal(s.activeWorkspace.value, 'hosts')
  assert.equal(s.canReadHosts.value, false)
  assert.equal(s.canReadClusters.value, false)
  assert.deepEqual(s.hostEventScope.value, {})
  assert.deepEqual(s.hosts.value, [])
  assert.deepEqual(s.assignmentColumns.value.map(c => c.key), ['host', 'address', 'pool'])
  assert.equal(s.assignmentHosts.value.length, 100)
  assert.deepEqual(Object.keys(s.assignmentHosts.value[0]).sort(), ['address', 'id', 'name', 'primary_id', 'transport'])
  assert.deepEqual(h.calls.map(c => c.path).sort(), ['/hosts/bandwidth', '/hosts/bandwidth/pools'])
  const [pool] = s.bandwidthPools.value
  const { select, confirm } = await addFromGraph(t, h, pool.id)
  assert.equal(select.available.value.size, 99)
  select.select([select.page.value[0], select.page.value[3]], true)
  assert.deepEqual([...select.selected.value], ['preview-local'])
  select.changePage({ current: 2 })
  const item = select.page.value[0]
  select.select([item], true)
  select.query.value = '192.0.2.140'
  await vue.nextTick()
  assert.equal(select.pagination.value.current, 1)
  select.select(select.matches.value, true)
  assert.deepEqual([...select.selected.value], ['preview-local', item.id, 'preview-batch-100'])
  await confirm()
  assert.equal(s.assignmentHosts.value.find(host => host.id === item.id).primary_id, pool.id)
  h.auth.user.department_id = 'another-department'
  h.auth.user.project_id = 'another-project'
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(s.assignmentHosts.value.length, 100)
  assert.equal(s.poolByHost.value.get(item.id).id, pool.id)
  assert.ok(h.calls.every(c => c.path.startsWith('/hosts/bandwidth')))
})

test('带宽目录不混入详情、资源、终端或常规订阅，操作期间保留主机页筛选', async t => {
  const h = hostView('bandwidth-partial')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  s.searchQuery.value = '生产应用'
  assert.equal(s.hosts.value.length, 3)
  assert.equal(h.calls.some(c => c.path === '/hosts/bandwidth'), false)
  const scope = structuredClone(s.hostEventScope.value)
  const [pool] = s.bandwidthPools.value
  const { select, confirm } = await addFromGraph(t, h, pool.id)
  assert.equal(select.hosts.value.length, 100)
  assert.equal(s.hosts.value.length, 3)
  assert.deepEqual(s.hostEventScope.value, scope)
  select.query.value = '业务主机-100'
  const [host] = select.matches.value
  assert.equal(host.id, 'preview-batch-100')
  s.openDetails(host)
  s.openRuntime(host, 'docker')
  s.openHostTerminal(host)
  assert.equal(s.detailOpen.value, false)
  assert.equal(s.drawerOpen.value, false)
  assert.deepEqual(h.replacements, [])
  select.select([host], true)
  await confirm()
  assert.equal(s.poolByHost.value.get(host.id).id, pool.id)
  assert.equal(s.hosts.value.some(m => m.id === host.id), false)
  assert.deepEqual(s.assignmentHosts.value, [])
  assert.equal(s.searchQuery.value, '生产应用')
  assert.deepEqual(s.filteredHosts.value.map(m => m.id), ['preview-edge'])
})

test('带宽权限失效时卸载抽屉并丢弃请求，重新授权后恢复，只读主机无带宽权限', async t => {
  const h = hostView('bandwidth-partial')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  s.openBandwidthManager()
  const pending = s.refreshBandwidthPools()
  h.auth.authorizationState = 'checking'
  await pending
  assert.equal(s.bandwidthOpen.value, false)
  assert.deepEqual(s.bandwidthPools.value, [])
  h.auth.authorizationState = 'ready'
  await new Promise(resolve => setImmediate(resolve))
  const { select } = await addFromGraph(t, h, s.bandwidthPools.value[0].id)
  assert.equal(select.available.value.size, 99)
  h.auth.user.permissions = ['cluster.read', 'cluster.update', 'cluster.execute']
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(s.bandwidthOpen.value, false)
  assert.equal(s.canManageBandwidth.value, false)
  assert.equal(s.hosts.value.length, 3)
})

test('内置主机始终展示识别地址，旧凭据不再影响地址和编辑入口', async t => {
  const h = hostView('bandwidth-single')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  const [host, remote] = s.hosts.value
  assert.equal(s.hostAddress(host), '192.0.2.40')
  assert.equal(s.hostAddress({ ...host, address: '' }), '本地')
  assert.equal(s.hostAddress({ ...host, credential_configured: true, ssh_port: 2202 }), '192.0.2.40')
  assert.equal(s.hostAddress({ ...remote, ssh_port: 2202 }), '192.0.2.41:2202')
  assert.equal(s.poolByHost.value.get(host.id).members[0].transport, 'local')
  s.openBandwidthManager(s.poolByHost.value.get(host.id).id)
  assert.equal(s.bandwidthOpen.value, true)
  assert.equal(s.drawerOpen.value, false)
  assert.doesNotMatch(read('../src/views/HostView.vue'), /configureBandwidthSSH|configure-bandwidth/)
  await s.hostSaved()
  assert.equal(h.calls.filter(call => call.path === '/hosts/bandwidth/pools').length, 2)
})

test('添加入口只在带宽拓扑，跨页勾选 100 台提交到选定带宽，不依赖普通主机 SSH 字段', async t => {
  const h = hostView('bandwidth-100')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  const [first, second] = s.bandwidthPools.value
  assert.equal(s.poolByHost.value.size, 0)
  assert.doesNotMatch(read('../src/views/HostView.vue'), /:row-selection|host-bandwidth-assign/)
  const target = s.hosts.value[1]
  delete target.ssh_host_key_fingerprint
  const { graph, select, confirm } = await addFromGraph(t, h, second.id)
  assert.ok(select.available.value.has(target.id))
  assert.equal(target.ssh_host_key_fingerprint, undefined)
  select.group.value = 'preview-production'
  select.query.value = '业务主机'
  assert.equal(select.matches.value.length, 49)
  select.group.value = select.query.value = ''
  select.select(select.matches.value, true)
  assert.equal(select.selected.value.size, 100)
  await confirm()
  assert.equal(graph.snapshot.value.id, second.id)
  assert.equal(graph.page.value.length, 10)
  assert.equal(s.poolByHost.value.size, 100)
  assert.equal(s.poolByHost.value.get(target.id).name, second.name)
  assert.equal(s.bandwidthPools.value.find(p => p.id === first.id).members.length, 0)
  assert.deepEqual(h.calls.filter(call => call.method !== 'get').map(call => call.path), ['/hosts/bandwidth/pools/' + second.id + '/members'])
})

test('可直接向生效带宽添加主机，仅允许未关联且启用的主机', async t => {
  const h = hostView('bandwidth')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  assert.equal(s.poolByHost.value.size, 4)
  const { graph, select } = await addFromGraph(t, h, s.bandwidthPools.value[0].id)
  assert.equal(graph.active.value, true)
  select.select(select.hosts.value, true)
  assert.deepEqual([...select.selected.value], ['preview-member-2', 'preview-member-3'])
  assert.ok(h.calls.every(call => call.method === 'get'))
  h.auth.authorizationState = 'checking'
  assert.equal(s.bandwidthOpen.value, false)
  assert.equal(s.poolByHost.value.size, 0)
})

test('未创建带宽或主机全部占用时不可提交，只读用户不加载带宽', async t => {
  const empty = hostView('bandwidth-empty'), full = hostView('bandwidth-full'), readonly = hostView('readonly')
  for (const h of [empty, full, readonly]) {
    t.after(h.stop)
    await h.state.refresh()
  }
  assert.equal(empty.state.bandwidthReady.value, true)
  assert.deepEqual(empty.state.bandwidthPools.value, [])
  assert.equal(full.state.poolByHost.value.size, 100)
  const { select } = await addFromGraph(t, full, full.state.bandwidthPools.value[0].id)
  select.select(select.hosts.value, true)
  assert.equal(select.selected.value.size, 0)
  assert.equal(select.canAdd.value, false)
  assert.equal(readonly.calls.some(call => call.path.includes('bandwidth')), false)
  for (const h of [empty, full, readonly]) assert.ok(h.calls.every(call => call.method === 'get'))
})

test('带宽选择场景含两条空带宽，修改其中一条的名称和总带宽只影响当前记录，关联主机使用新版本', async () => {
  const adapter = createHostsPreviewAdapter(createHostsPreviewData('bandwidth-100'))
  const path = '/hosts/bandwidth/pools'
  const list = async () => (await request(adapter, path)).data.pools
  const [first, second] = await list()
  assert.deepEqual([first, second].map(p => [p.total_mbps, p.members.length]), [[20, 0], [100, 0]])
  const url = path + '/' + second.id
  const edit = { version: second.version, name: '备用共享带宽', total_mbps: 30, mode: 'none', exclude_cidrs: [], members: [] }
  const { data: { pool } } = await request(adapter, url, { method: 'put', data: edit })
  assert.deepEqual(await list(), [first, { ...second, name: '备用共享带宽', total_mbps: 30, version: pool.version }])
  assert.notEqual(pool.version, second.version)
  await assert.rejects(request(adapter, url, { method: 'put', data: edit }), /变更/)
  const add = { version: pool.version, action: 'add', host_ids: ['preview-local'] }
  const assigned = (await request(adapter, url + '/members', { method: 'post', data: add })).data.pool
  assert.equal(assigned.total_mbps, 30)
  assert.equal(assigned.members.length, 1)
  assert.equal(assigned.mode, 'none')
})

test('仅交互带宽夹具允许内存写入，校验版本和占用，刷新重置', async () => {
  const data = createHostsPreviewData('bandwidth-empty'), adapter = createHostsPreviewAdapter(data)
  const path = '/hosts/bandwidth/pools'
  const post = (url, data) => request(adapter, url, { method: 'post', data: JSON.stringify(data) })
  await assert.rejects(post('/hosts', {}), /不提交主机/)
  await assert.rejects(post('https://example.com' + path, {}), /不连接外部/)
  await assert.rejects(request(createHostsPreviewAdapter(createHostsPreviewData('bandwidth')), path, { method: 'post' }), /不提交主机/)
  const first = (await post(path, { name: '共享', total_mbps: 20 })).data.pool
  const second = (await post(path, { name: '专用', total_mbps: 4 })).data.pool
  const change = { action: 'add', host_ids: ['preview-local'], version: first.version }
  const poolPath = path + '/' + first.id
  const updated = (await post(poolPath + '/members', change)).data.pool
  assert.equal(updated.members[0].host_id, 'preview-local')
  await assert.rejects(post(poolPath + '/members', change), /变更/)
  await assert.rejects(post(path + '/' + second.id + '/members', { ...change, version: second.version }), /已关联/)
  assert.equal((await request(createHostsPreviewAdapter(data), path)).data.pools.length, 0)
})

test('主机夹具独立使用测试地址和关联ID，容量保留二进制字节及未知值', async () => {
  const data = createHostsPreviewData('ready', Date.parse('2026-10-28T03:00:00Z'))
  assert.equal(data.hosts.length, 3)
  assert.ok(data.hosts.filter(host => host.mode === 'ssh').every(host => host.address.startsWith('192.0.2.')))
  assert.equal(data.resources['preview-local'].memory_total_bytes, 16 * 1024 ** 3)
  assert.equal(data.resources['preview-edge'].disk_total_bytes, null)
  assert.equal(data.resources['preview-offline'].state, 'unavailable')
  assert.equal(data.resources['preview-offline'].cpu_cores, null)
  const adapter = createHostsPreviewAdapter(data)
  const { data: response } = await request(adapter, '/hosts/preview-edge/resources')
  assert.deepEqual(response.resources, data.resources['preview-edge'])
  assert.equal(data.hosts[1].capabilities.find(capability => capability.kind === 'kubernetes').runtime_id, data.clusters[0].id)
  assert.equal(data.clusters[0].hosts[0].id, data.hosts[1].id)
  assert.deepEqual(data.topology.hosts[0].node_uids, [data.topology.nodes[0].node.metadata.uid])
  assert.equal('password' in data.hosts[1], false)
})

test('搜索多级主机组临时展开祖先，清空搜索恢复展开范围且不改变列表选择', async t => {
  const h = hostView('groups'); t.after(h.stop)
  const { state } = h
  await state.refresh()
  await vue.nextTick()
  assert.deepEqual(state.groupTree.value.map(node => node.title), ['生产环境', '测试', '未分组'])
  assert.ok(state.expandedGroups.value.includes('preview-east'))
  state.expandedGroupKeys.value = ['preview-production']
  state.selectGroup('preview-testing')
  state.groupQuery.value = '  裁判  '
  assert.deepEqual(state.groupTree.value, [{
    key: 'preview-production', title: '生产环境', children: [{
      key: 'preview-east', title: '华东', children: [
        { key: 'preview-judge', title: '裁判服务与构建任务专用节点', children: [] },
      ],
    }],
  }])
  assert.ok(state.expandedGroups.value.includes('preview-production'))
  assert.ok(state.expandedGroups.value.includes('preview-east'))
  assert.equal(state.selectedGroupKey.value, 'preview-testing')
  assert.deepEqual(state.filteredHosts.value.map(host => host.id), ['preview-local'])
  state.groupQuery.value = '没有对应的分组'
  assert.deepEqual(state.groupTree.value, [])
  state.groupQuery.value = ''
  assert.deepEqual(state.expandedGroups.value, ['preview-production'])
  assert.equal(state.selectedGroupKey.value, 'preview-testing')
})

test('主机组单选切换限制列表范围，父组汇总孙组，未分组及全部主机可独立选择', async t => {
  const h = hostView('groups'); t.after(h.stop)
  const { state } = h
  await state.refresh()
  const visible = () => state.filteredHosts.value.map(host => host.id)
  assert.equal(state.ungroupedHostCount.value, 1)
  state.selectGroup('preview-production')
  assert.deepEqual(visible(), ['preview-local', 'preview-edge'])
  state.selectGroup('preview-judge')
  assert.deepEqual(visible(), ['preview-edge'])
  state.selectGroup('preview-testing')
  assert.deepEqual(visible(), ['preview-local'])
  state.selectGroup('ungrouped')
  assert.deepEqual(visible(), ['preview-offline'])
  state.selectGroup('all')
  assert.deepEqual(visible(), ['preview-local', 'preview-edge', 'preview-offline'])
  assert.ok(h.calls.every(call => call.method === 'get'))
})

test('未分组目录包含本地和远程主机，搜索状态筛选联动，刷新及移组不隐藏主机', async t => {
  const h = hostView('ungrouped'); t.after(h.stop)
  await h.state.refresh()
  h.state.selectGroup('ungrouped')
  assert.equal(h.state.selectedGroupTitle.value, '未分组')
  assert.deepEqual(h.state.filteredHosts.value.map(host => host.id), ['preview-local', 'preview-offline'])
  assert.equal(h.state.ungroupedHostCount.value, 2)
  h.state.searchQuery.value = '归档'
  assert.deepEqual(h.state.filteredHosts.value.map(host => host.id), ['preview-offline'])
  assert.equal(h.state.ungroupedHostCount.value, 1)
  h.state.searchQuery.value = ''
  h.state.statusFilter.value = 'inactive'
  assert.deepEqual(h.state.filteredHosts.value.map(host => host.id), ['preview-offline'])
  h.state.statusFilter.value = 'all'
  h.data.hosts[0].environment_ids = ['preview-testing']
  await h.state.refresh()
  assert.equal(h.state.selectedGroupKey.value, 'ungrouped')
  assert.deepEqual(h.state.filteredHosts.value.map(host => host.id), ['preview-offline'])
  h.state.selectGroup('all')
  assert.equal(h.state.filteredHosts.value.length, 3)
  h.state.selectGroup('preview-testing')
  assert.ok(h.state.filteredHosts.value.some(host => host.id === 'preview-local'))
  assert.equal(h.requests.some(request => request.method !== 'get'), false)
})

test('旧版本地环境不占用用户分组，未知分组关联不误判为未分组', async t => {
  const h = hostView('ungrouped'); t.after(h.stop)
  h.data.hosts[0].environment_ids = ['edo-local-environment']
  h.data.hosts[2].environment_ids = ['inaccessible-group']
  await h.state.refresh()
  h.state.selectGroup('ungrouped')
  assert.deepEqual(h.state.filteredHosts.value.map(host => host.id), ['preview-local'])
  h.state.groupQuery.value = '未分组'
  assert.deepEqual(h.state.groupTree.value.map(node => node.title), ['未分组'])
})

test('预览适配器只读且不透传未知路径、外部接口或取消的请求；返回副本不污染其他场景', async () => {
  const data = createHostsPreviewData(), requests = [], adapter = createHostsPreviewAdapter(data, requests)
  for (const method of ['post', 'put', 'patch', 'delete']) await assert.rejects(request(adapter, '/hosts', { method }), /不提交主机或运行资源变更/)
  await assert.rejects(request(adapter, '/unknown'), /未登记此只读接口/)
  await assert.rejects(request(adapter, 'https://192.0.2.41/hosts'), /不连接外部接口/)
  await assert.rejects(request(adapter, '/hosts/unknown/resources'), /预览主机不存在/)
  await assert.rejects(request(adapter, '/docker/endpoints/unknown/containers'), /运行时不存在/)
  const controller = new AbortController(); controller.abort()
  const count = requests.length
  await assert.rejects(request(adapter, '/hosts', { signal: controller.signal }), { name: 'AbortError' })
  assert.equal(requests.length, count)
  const response = await request(adapter, '/hosts')
  response.data.hosts[0].name = '不得污染原始夹具'
  assert.equal(data.hosts[0].name, '本地')
  assert.equal(createHostsPreviewData().hosts[0].name, '本地')
})

test('Docker 默认只返回运行中，全部模式包含已停止和重启中；空数据与失败保持不同', async () => {
  const adapter = createHostsPreviewAdapter()
  const running = await request(adapter, '/docker/endpoints/preview-docker-local/containers')
  assert.equal(running.data.containers.length, 2)
  assert.ok(running.data.containers.every(container => container.state === 'running'))
  const all = await request(adapter, '/docker/endpoints/preview-docker-local/containers?all=true')
  assert.deepEqual(all.data.containers.map(container => container.state), ['running', 'running', 'exited', 'restarting'])
  const query = await request(adapter, '/docker/endpoints/preview-docker-local/containers', { params: { all: true } })
  assert.equal(query.data.containers.length, 4)
  const empty = await request(createHostsPreviewAdapter(createHostsPreviewData('docker-empty')), '/docker/endpoints/preview-docker-local/containers')
  assert.deepEqual(empty.data.containers, [])
  await assert.rejects(request(createHostsPreviewAdapter(createHostsPreviewData('docker-error')), '/docker/endpoints/preview-docker-local/containers'), /容器加载失败/)
})

test('空、失败、只读与无资源权限是独立验收场景，不用管理员模拟权限', async () => {
  assert.ok(hostPreviewScenarios.includes('metadata-error'))
  const empty = createHostsPreviewData('empty')
  for (const key of ['hosts', 'environments', 'clusters', 'endpoints', 'containers']) assert.deepEqual(empty[key], [])
  const failed = createHostsPreviewAdapter(createHostsPreviewData('error'))
  await assert.rejects(request(failed, '/hosts'), /主机列表暂不可用/)
  assert.equal((await request(failed, '/kubernetes/clusters')).data.clusters.length, 1)
  const metadata = createHostsPreviewAdapter(createHostsPreviewData('metadata-error'))
  await assert.rejects(request(metadata, '/docker/endpoints'), /运行时列表暂不可用/)
  const readonly = createHostsPreviewData('readonly')
  assert.ok(readonly.permissions.includes('cluster.read'))
  assert.ok(readonly.permissions.every(code => !/\.(create|update|delete|execute|open)$/.test(code)))
  assert.equal(createHostsPreviewData('no-resources').permissions.includes('cluster.read'), false)
  assert.equal(createHostsPreviewData('unknown').scenario, 'ready')
})

test('夹具使用真实HostView而不是复制页面，不注册生产路由且所有原生网络通道受限', () => {
  const entry = read('./fixtures/hosts-workspace.mjs')
  assert.match(entry, /import HostView from '\/src\/views\/HostView.vue'/)
  assert.match(entry, /component: HostView/)
  assert.match(entry, /client.defaults.adapter = createHostsPreviewAdapter\(data\)/)
  assert.match(entry, /url.origin !== location.origin \|\| url.pathname.startsWith\('\/api\/'\)/)
  assert.match(entry, /window.WebSocket = class PreviewWebSocket/)
  assert.match(entry, /不连接真实日志或终端/)
  assert.match(entry, /is_superuser: false/)
  assert.doesNotMatch(read('../src/router/index.ts'), /hosts-workspace|HostWorkspacePreview|hosts-preview-data/)
  assert.doesNotMatch(read('../vite.config.ts'), /hosts-workspace|HostWorkspacePreview/)
  const html = read('./fixtures/hosts-workspace.html')
  assert.match(html, /width=device-width, initial-scale=1/)
  assert.match(html, /本地预览/)
})

test('主机预览外壳可独立编译，提供浅深主题、场景选择及375px可收缩布局', () => {
  const { descriptor, errors } = parse(read('./fixtures/HostWorkspacePreview.vue'))
  assert.deepEqual(errors, [])
  compileScript(descriptor, { id: 'hosts-preview-test' })
  assert.deepEqual(compileTemplate({ id: 'hosts-preview-test', source: descriptor.template.content }).errors, [])
  assert.deepEqual(compileStyle({ id: 'hosts-preview-test', source: descriptor.styles[0].content, scoped: true }).errors, [])
  assert.match(descriptor.template.content, /theme.darkAlgorithm : theme.defaultAlgorithm/)
  assert.match(descriptor.template.content, /验收场景<select/)
  assert.match(descriptor.styles[0].content, /@media\(max-width:640px\)/)
  assert.match(descriptor.styles[0].content, /min-width:0/)
})

test('从主机详情编辑时仅显示操作抽屉，取消或保存刷新后返回原主机', async t => {
  const { descriptor } = parse(read('../src/views/HostView.vue'))
  assert.match(descriptor.template.content, /<ResourceDetailDrawer\b[^>]*:open="detailVisible"/)
  const h = hostView(); t.after(h.stop)
  const { state, route } = h
  await state.refresh()
  // 先打开添加表单，复现编辑抽屉先于详情挂载的顺序。
  state.create()
  state.drawerOpen.value = false
  state.openDetails(state.hosts.value.find(host => host.id === 'preview-edge'))
  route.query = h.replacements.at(-1).query
  await vue.nextTick()
  assert.equal(state.detailVisible.value, true)
  state.edit(state.selected.value)
  assert.equal(state.editingHost.value.id, 'preview-edge')
  assert.equal(state.drawerOpen.value, true)
  assert.equal(state.detailVisible.value, false)
  state.drawerOpen.value = false
  assert.equal(state.detailVisible.value, true)
  assert.equal(state.selected.value.id, 'preview-edge')

  state.edit(state.selected.value)
  h.data.hosts.find(host => host.id === 'preview-edge').name = '更新后的主机'
  await state.hostSaved()
  assert.equal(state.detailVisible.value, false, '刷新不能让详情盖住仍在关闭的编辑表单')
  state.drawerOpen.value = false
  assert.equal(state.detailVisible.value, true)
  assert.equal(state.selected.value.name, '更新后的主机')
  assert.equal(h.replacements.length, 1)
})

test('关联集群和卸载窗口保留详情上下文，从列表直接编辑结束不弹出详情', async t => {
  const h = hostView('ready', { host: 'preview-edge' }); t.after(h.stop)
  const { state } = h
  await state.refresh()
  state.editHostCluster(state.selected.value)
  assert.equal(state.relationOpen.value, true)
  assert.equal(state.detailVisible.value, false)
  state.relationOpen.value = false
  assert.equal(state.detailVisible.value, true)
  h.auth.permissions.add('kubernetes.k3s.uninstall')
  h.auth.user.project_id = 'host-preview'
  state.openK3sUninstall(state.selected.value)
  assert.equal(state.k3sUninstallOpen.value, true)
  assert.equal(state.detailVisible.value, false)
  state.k3sUninstallOpen.value = false
  assert.equal(state.detailVisible.value, true)
  state.closeDetails()
  state.handleHostAction(state.hosts.value[0], 'edit')
  assert.equal(state.drawerOpen.value, true)
  state.drawerOpen.value = false
  assert.equal(state.detailVisible.value, false)
})

test('真实HostView的Docker入口直接选择该主机运行时，不再要求先查看详情；离线目标不触发', async t => {
  const h = hostView(); t.after(h.stop)
  await h.state.refresh()
  const local = h.state.hosts.value.find(host => host.id === 'preview-local')
  h.state.openRuntime(local, 'docker')
  assert.equal(h.state.detailOpen.value, true)
  assert.equal(h.state.detailTab.value, 'resources')
  assert.equal(h.state.resourceHostID.value, local.id)
  assert.equal(h.state.resourceNode.value, 'docker:preview-docker-local')
  assert.deepEqual(h.replacements.at(-1), { path: '/hosts', query: { host: local.id, view: 'resources', node: 'docker:preview-docker-local' } })
  const count = h.replacements.length
  h.state.openRuntime(h.state.hosts.value.find(host => host.id === 'preview-offline'), 'docker')
  h.state.openRuntime({ ...local, id: 'missing-host' }, 'docker')
  assert.equal(h.replacements.length, count)
  assert.ok(h.calls.every(call => call.method === 'get'))
})

test('真实HostView支持资源深链，失效运行时不换目标，无资源权限不开放Docker入口', async t => {
  const direct = hostView('ready', { host: 'preview-local', view: 'resources', node: 'docker:preview-docker-local' }); t.after(direct.stop)
  await direct.state.refresh()
  assert.equal(direct.state.selectedID.value, 'preview-local')
  assert.equal(direct.state.resourceNode.value, 'docker:preview-docker-local')
  assert.equal(direct.state.detailTab.value, 'resources')
  const invalid = hostView('ready', { host: 'preview-local', view: 'resources', node: 'docker:missing-runtime' }); t.after(invalid.stop)
  await invalid.state.refresh()
  assert.equal(invalid.state.selectedID.value, '')
  assert.equal(invalid.state.resourceHostID.value, 'preview-local')
  assert.equal(invalid.state.resourceNode.value, 'docker:missing-runtime')
  assert.equal(invalid.replacements.length, 0)
  const restricted = hostView('no-resources'); t.after(restricted.stop)
  await restricted.state.refresh()
  restricted.state.openRuntime(restricted.state.hosts.value[0], 'docker')
  assert.equal(restricted.state.detailOpen.value, false)
  assert.equal(restricted.replacements.length, 0)
  assert.equal(restricted.calls.some(call => call.path === '/docker/endpoints'), false)
})

test('指定主机的深链不因错绑或主机缺失退化为全部运行时，其他主机真实存在的endpoint也不能打开', async t => {
  for (const query of [
    { host: 'preview-local', view: 'resources', node: 'docker:preview-docker-edge' },
    { host: 'preview-missing-host', view: 'resources', node: 'docker:preview-docker-local' },
  ]) {
    const h = hostView('ready', query); t.after(h.stop)
    await h.state.refresh()
    assert.equal(h.state.selectedID.value, '')
    assert.equal(h.state.resourceHostID.value, query.host)
    assert.equal(h.state.resourceNode.value, query.node)
    assert.equal(h.replacements.length, 0)
    assert.equal(h.route.query.host, query.host)
    const panel = componentHarness('../src/components/RuntimeResourcePanel.vue', { codes: ['cluster.read'], props: { hosts: h.state.hosts.value, hostId: h.state.resourceHostID.value, node: h.state.resourceNode.value }, modules: { '@/utils/runtimeResources': loadFrontend('../src/utils/runtimeResources.ts') } }); t.after(panel.stop)
    panel.state.dockerEndpoints.value = h.data.endpoints
    panel.state.kubernetesClusters.value = h.data.clusters
    assert.ok(panel.state.allRuntimeOptions.value.some(runtime => runtime.key === query.node))
    assert.equal(panel.state.selectedRuntime.value, undefined)
    assert.equal(panel.state.visibleRuntimeOptions.value.some(runtime => runtime.key === query.node), false)
    await panel.state.loadRuntime()
    assert.equal(panel.requests.length, 0)
    assert.deepEqual(panel.state.containers.value, [])
    assert.equal(panel.events.length, 0)
  }
})

test('真实HostView读取失败清空列表并保留可重试错误，不把失败状态展示为空数据成功', async t => {
  const failed = hostView('error'); t.after(failed.stop)
  await failed.state.refresh()
  assert.deepEqual(failed.state.hosts.value, [])
  assert.match(failed.state.hostLoadError.value, /主机列表暂不可用/)
  assert.equal(failed.state.clusters.value.length, 1)
  const empty = hostView('empty'); t.after(empty.stop)
  await empty.state.refresh()
  assert.deepEqual(empty.state.hosts.value, [])
  assert.equal(empty.state.hostLoadError.value, '')
})


test('主机列表展示准确关联、可跳转，读取失败与无权不冒充未关联',async t=>{
 const flow={id:'flow',name:'发布 API',application_id:'app',application_name:'演示应用',is_active:false}
 const h=hostView('ready',{}, {'preview-edge':[flow]});t.after(h.stop)
 await h.state.refresh()
 assert.deepEqual(h.state.hostWorkflows.value['preview-edge'],[flow])
 assert.deepEqual(h.state.workflowLink(flow),{path:'/pipeline-plans/editor',query:{application:'app',workflow:'flow'}})
 assert.ok(h.state.tableColumns.some(column=>column.key==='workflows'&&column.title==='关联流水线'))
 const failed=hostView('ready',{},new Error('关联接口失败'));t.after(failed.stop)
 await failed.state.refresh()
 assert.equal(failed.state.workflowLoadError.value,'关联接口失败')
 assert.equal(failed.state.hosts.value.length,3,'关联失败不能阻止主机列表')
 const denied=hostView('readonly');t.after(denied.stop);await denied.state.refresh()
 assert.equal(denied.state.canReadWorkflows.value,false)
 assert.equal(denied.calls.some(call=>call.path==='/hosts/workflows'),false)
})
