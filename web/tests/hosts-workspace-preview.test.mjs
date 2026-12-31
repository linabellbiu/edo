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
  return { ...h, auth: scenario.startsWith('bandwidth') ? auth : h.auth, data, calls }
}

test('只有带宽权限时直接展示关联清单，允许搜索、跨页选择和关联，不读取常规主机和集群', async t => {
  const h = hostView('bandwidth-only', { view: 'clusters' })
  t.after(h.stop)
  const s = h.state
  s.connectHostEvents()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(s.useAssignmentList.value, true)
  assert.equal(s.activeWorkspace.value, 'hosts')
  assert.equal(s.canReadHosts.value, false)
  assert.equal(s.canReadClusters.value, false)
  assert.deepEqual(s.hostEventScope.value, {})
  assert.deepEqual(s.hosts.value, [])
  assert.deepEqual(s.assignmentColumns.value.map(c => c.key), ['host', 'address', 'pool'])
  assert.equal(s.assignmentHosts.value.length, 100)
  assert.equal(s.eligibleHostIDs.value.size, 99)
  assert.deepEqual(Object.keys(s.assignmentHosts.value[0]).sort(), ['address', 'id', 'name', 'primary_id', 'transport'])
  assert.deepEqual(h.calls.map(c => c.path).sort(), ['/hosts/bandwidth', '/hosts/bandwidth/pools'])
  const [pool] = s.idlePools.value
  s.openBandwidthManager()
  await s.startAssignment(pool.id)
  s.checkHosts([s.pagedAssignmentHosts.value[0].id, 'preview-batch-4', '不存在'])
  assert.deepEqual(s.checkedHostIDs.value, ['preview-local'])
  s.changeAssignmentPage({ current: 2 })
  const item = s.pagedAssignmentHosts.value[0]
  s.checkHosts([...s.checkedHostIDs.value, item.id])
  s.assignmentSearch.value = '192.0.2.140'
  await vue.nextTick()
  assert.equal(s.assignmentPage.value.current, 1)
  s.selectFilteredHosts()
  assert.deepEqual(s.checkedHostIDs.value, ['preview-local', item.id, 'preview-batch-100'])
  await s.assignBandwidth()
  assert.equal(s.bandwidthOpen.value, true)
  assert.equal(s.bandwidthPoolID.value, pool.id)
  assert.equal(s.useAssignmentList.value, true)
  assert.equal(s.eligibleHostIDs.value.size, 96)
  await s.refresh()
  assert.equal(s.assignmentHosts.value.find(host => host.id === item.id).primary_id, pool.id)
  h.auth.user.department_id = 'another-department'
  h.auth.user.project_id = 'another-project'
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(s.assignmentHosts.value.length, 100)
  assert.equal(s.poolByHost.value.get(item.id).id, pool.id)
  assert.ok(h.calls.every(c => c.path.startsWith('/hosts/bandwidth')))
})

test('普通清单范围较小时，带宽关联目录不混入详情、资源、终端或常规订阅，退出后恢复原筛选', async t => {
  const h = hostView('bandwidth-partial')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  s.searchQuery.value = '生产应用'
  assert.equal(s.useAssignmentList.value, false)
  assert.equal(s.hosts.value.length, 3)
  assert.equal(h.calls.some(c => c.path === '/hosts/bandwidth'), false)
  const scope = structuredClone(s.hostEventScope.value)
  const [pool] = s.idlePools.value
  s.openBandwidthManager()
  await s.startAssignment(pool.id)
  assert.ok(s.useAssignmentList.value)
  assert.equal(s.assignmentHosts.value.length, 100)
  assert.equal(s.hosts.value.length, 3)
  assert.deepEqual(s.hostEventScope.value, scope)
  s.assignmentSearch.value = '业务主机-100'
  const [host] = s.filteredAssignmentHosts.value
  assert.equal(host.id, 'preview-batch-100')
  s.openDetails(host)
  s.openRuntime(host, 'docker')
  s.openHostTerminal(host)
  assert.equal(s.detailOpen.value, false)
  assert.equal(s.drawerOpen.value, false)
  assert.deepEqual(h.replacements, [])
  s.selectFilteredHosts()
  assert.deepEqual(s.checkedHostIDs.value, [host.id])
  s.clearAssignment()
  assert.equal(s.useAssignmentList.value, false)
  assert.deepEqual(s.assignmentHosts.value, [])
  assert.deepEqual(s.checkedHostIDs.value, [])
  assert.equal(s.searchQuery.value, '生产应用')
  assert.deepEqual(s.filteredHosts.value.map(m => m.id), ['preview-edge'])
  s.openBandwidthManager()
  await s.startAssignment(pool.id)
  s.checkHosts([host.id])
  await s.assignBandwidth()
  assert.equal(s.poolByHost.value.get(host.id).id, pool.id)
  assert.equal(s.hosts.value.some(m => m.id === host.id), false)
  assert.equal(s.useAssignmentList.value, false)
  assert.equal(s.bandwidthOpen.value, true)
})

test('关联清单读取时权限失效会丢弃响应，重新授权后可恢复，只读主机不附带带宽权限', async t => {
  const h = hostView('bandwidth-partial')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  s.openBandwidthManager()
  const pending = s.startAssignment(s.idlePools.value[0].id)
  h.auth.authorizationState = 'checking'
  await pending
  assert.deepEqual(s.assignmentHosts.value, [])
  assert.equal(s.assignmentTarget.value, undefined)
  assert.equal(s.useAssignmentList.value, false)
  h.auth.authorizationState = 'ready'
  await new Promise(resolve => setImmediate(resolve))
  s.openBandwidthManager()
  await s.startAssignment(s.idlePools.value[0].id)
  s.selectFilteredHosts()
  assert.equal(s.checkedHostIDs.value.length, 99)
  h.auth.user.permissions = ['cluster.read', 'cluster.update', 'cluster.execute']
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(s.assignmentHosts.value, [])
  assert.deepEqual(s.checkedHostIDs.value, [])
  assert.equal(s.canManageBandwidth.value, false)
  assert.equal(s.hostRowSelection.value, undefined)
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

test('从带宽管理回到主机列表，跨页勾选、按组或地址全选、批量关联 100 台并打开配额', async t => {
  const h = hostView('bandwidth-100')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  const [first, second] = s.idlePools.value
  assert.equal(s.eligibleHostIDs.value.size, 100)
  assert.equal(s.poolByHost.value.size, 0)
  s.openBandwidthManager()
  await s.startAssignment(first.id)
  assert.equal(s.bandwidthOpen.value, false)
  assert.equal(s.assignmentTarget.value, first.id)
  assert.equal(s.useAssignmentList.value, false)
  const initial = s.pagedHosts.value[0].id
  assert.equal(s.hostRowSelection.value.preserveSelectedRowKeys, true)
  s.hostRowSelection.value.onChange([initial])
  s.changeHostPage({ current: 2 })
  const next = s.pagedHosts.value[0].id
  assert.notEqual(initial, next)
  s.hostRowSelection.value.onChange([...s.hostRowSelection.value.selectedRowKeys, next])
  assert.deepEqual(s.checkedHostIDs.value, [initial, next])
  s.selectGroup('preview-production')
  s.searchQuery.value = '业务主机'
  assert.equal(s.filteredEligibleIDs.value.length, 49)
  s.selectFilteredHosts()
  assert.equal(s.checkedHostIDs.value.length, 51)
  s.clearAssignment()
  s.selectGroup('all')
  s.searchQuery.value = '192.0.2.140'
  s.selectFilteredHosts()
  assert.deepEqual(s.checkedHostIDs.value, ['preview-batch-100'])
  s.searchQuery.value = ''
  s.selectFilteredHosts()
  assert.equal(s.checkedHostIDs.value.length, 100)
  s.assignmentTarget.value = second.id
  await s.assignBandwidth()
  assert.equal(s.bandwidthOpen.value, true)
  assert.equal(s.bandwidthPoolID.value, second.id)
  assert.equal(s.checkedHostIDs.value.length, 0)
  assert.equal(s.poolByHost.value.size, 100)
  assert.equal(s.poolByHost.value.get(initial).name, second.name)
  assert.equal(s.hostRowSelection.value.getCheckboxProps(s.hosts.value[0]).disabled, true)
  s.checkHosts([initial, next])
  assert.deepEqual(s.checkedHostIDs.value, [])
  await s.refresh()
  assert.equal(s.poolByHost.value.size, 100)
  assert.deepEqual(h.calls.filter(call => call.method !== 'get').map(call => call.path), ['/hosts/bandwidth/pools/' + second.id + '/members'])
})

test('复用普通清单时，关联资格取自带宽目录，普通主机不需要提供登录字段', async t => {
  const h = hostView('bandwidth-100')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  const target = s.hosts.value[1]
  delete target.ssh_host_key_fingerprint
  assert.equal(s.eligibleHostIDs.value.has(target.id), false)
  s.openBandwidthManager()
  await s.startAssignment(s.idlePools.value[0].id)
  assert.equal(s.useAssignmentList.value, false)
  assert.equal(s.eligibleHostIDs.value.has(target.id), true)
  assert.equal(target.ssh_host_key_fingerprint, undefined)
  s.clearAssignment()
  assert.equal(s.eligibleHostIDs.value.has(target.id), false)
})

test('已启用带宽和已被占用、停用的主机不可选，权限失效时清空勾选、归属与抽屉', async t => {
  const h = hostView('bandwidth')
  t.after(h.stop)
  const s = h.state
  await s.refresh()
  assert.equal(s.poolByHost.value.size, 4)
  assert.equal(s.idlePools.value.length, 2)
  assert.ok(s.idlePools.value.every(pool => pool.mode === 'none' && pool.state === 'disabled'))
  s.checkHosts([...s.hosts.value.map(h => h.id), 'nonexistent'])
  assert.deepEqual(s.checkedHostIDs.value, ['preview-member-2', 'preview-member-3'])
  s.assignmentTarget.value = s.bandwidthPools.value[0].id
  await s.assignBandwidth()
  assert.ok(h.calls.every(call => call.method === 'get'))
  s.openBandwidthManager()
  h.auth.authorizationState = 'checking'
  assert.equal(s.bandwidthOpen.value, false)
  assert.equal(s.poolByHost.value.size, 0)
  assert.deepEqual(s.checkedHostIDs.value, [])
  s.selectFilteredHosts()
  assert.deepEqual(s.checkedHostIDs.value, [])
})

test('没有带宽时不能提交关联，全部已关联时不能重复选择，查看者不加载带宽', async t => {
  const empty = hostView('bandwidth-empty'), full = hostView('bandwidth-full'), readonly = hostView('readonly')
  for (const h of [empty, full, readonly]) {
    t.after(h.stop)
    await h.state.refresh()
    h.state.selectFilteredHosts()
    await h.state.assignBandwidth()
    assert.ok(h.calls.every(call => call.method === 'get'))
  }
  assert.equal(empty.state.bandwidthReady.value, true)
  assert.deepEqual(empty.state.idlePools.value, [])
  assert.equal(empty.state.checkedHostIDs.value.length, 2)
  assert.equal(full.state.poolByHost.value.size, 100)
  assert.equal(full.state.checkedHostIDs.value.length, 0)
  assert.equal(readonly.state.hostRowSelection.value, undefined)
  assert.equal(readonly.calls.some(call => call.path.includes('bandwidth')), false)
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
