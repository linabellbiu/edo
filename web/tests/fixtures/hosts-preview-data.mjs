const MiB = 1024 ** 2
const GiB = 1024 ** 3
export const hostPreviewScenarios = ['ready', 'groups', 'bandwidth', 'bandwidth-only', 'bandwidth-partial', 'bandwidth-empty', 'bandwidth-100', 'bandwidth-full', 'bandwidth-single', 'bandwidth-network-error', 'bandwidth-readonly', 'ungrouped', 'empty', 'error', 'readonly', 'no-resources', 'docker-empty', 'docker-error', 'metadata-error']
export const normalizeHostPreviewScenario = value => hostPreviewScenarios.includes(value) ? value : 'ready'

// 仅用于本地 UI 验收；地址使用文档保留网段，不包含真实主机、凭据或业务记录。
export function createHostsPreviewData(scenario = 'ready', now = Date.now()) {
  scenario = normalizeHostPreviewScenario(scenario)
  const at = minutes => new Date(now - minutes * 60_000).toISOString()
  const base = { ssh_port: 22, ssh_username: 'operator', ssh_auth_type: 'private_key', ssh_host_key_fingerprint: 'SHA256:preview-fingerprint-only', architecture: 'amd64', is_active: true, credential_configured: true, created_at: at(1440), updated_at: at(2) }
  const hosts = [
    { ...base, id: 'preview-local', name: '本地', mode: 'local', address: '', is_builtin: true, environment_ids: ['preview-production'], capabilities: [{ kind: 'docker', runtime_id: 'preview-docker-local', status: 'ready', version: '28.4.0' }, { kind: 'local_exec', runtime_id: '', status: 'ready' }], capability_options: [{ kind: 'docker', available: true, version: '28.4.0' }, { kind: 'local_exec', available: true }] },
    { ...base, id: 'preview-edge', name: '边缘节点-用于验证很长的主机名称与运行资源关联', mode: 'ssh', address: '192.0.2.41', is_builtin: false, environment_ids: ['preview-production', 'preview-testing'], capabilities: [{ kind: 'ssh', runtime_id: '', status: 'ready' }, { kind: 'docker', runtime_id: 'preview-docker-edge', status: 'ready', version: '27.5.1' }, { kind: 'kubernetes', runtime_id: 'preview-k3s', status: 'ready', version: 'v1.34.1+k3s1' }] },
    { ...base, id: 'preview-offline', name: '备用归档主机', mode: 'ssh', address: '192.0.2.42', is_builtin: false, is_active: false, architecture: 'arm64', environment_ids: ['preview-testing'], capabilities: [{ kind: 'ssh', runtime_id: '', status: 'unchecked' }, { kind: 'docker', runtime_id: 'preview-docker-offline', status: 'unreachable' }] },
  ]
  Object.assign(hosts[0], { address: '192.0.2.40', credential_configured: false, use_sudo: false })
  for (const key of ['ssh_username', 'ssh_port', 'ssh_auth_type', 'ssh_host_key_fingerprint']) delete hosts[0][key]
  if (scenario === 'bandwidth-single' || scenario === 'bandwidth-network-error') hosts[1].is_active = false
  if (scenario === 'bandwidth') {
    hosts[1].name = '生产应用节点'
    hosts.push(...['备份节点', '构建节点', '未配置限速的节点', '备用节点'].map((name, i) => ({
      ...base, id: 'preview-member-' + i, name, mode: 'ssh', address: '192.0.2.' + (50 + i),
      is_builtin: false, environment_ids: [], capabilities: [{ kind: 'ssh', runtime_id: '', status: 'ready' }],
    })))
  }
  const directoryPreview = ['bandwidth-only', 'bandwidth-partial'].includes(scenario)
  const batch = directoryPreview || scenario === 'bandwidth-100' || scenario === 'bandwidth-full'
  if (batch) {
    hosts[1].name = '生产应用节点'
    hosts[2].is_active = true
    hosts[2].capabilities[0].status = 'ready'
    for (let i = 4; i <= 100; i++) hosts.push({
      ...base, id: 'preview-batch-' + i, name: '业务主机-' + String(i).padStart(3, '0'), mode: 'ssh',
      address: '192.0.2.' + (i + 40), is_builtin: false, environment_ids: [i % 2 ? 'preview-testing' : 'preview-production'],
      capabilities: [{ kind: 'ssh', runtime_id: '', status: 'ready' }],
    })
  }
  const environments = [
    { id: 'preview-production', name: '生产环境', description: '本地预览分组', is_active: true, hosts: hosts.slice(0, 2) },
    { id: 'preview-testing', name: '测试环境与较长的分组名称', description: '本地预览分组', is_active: true, hosts: hosts.slice(1) },
  ]
  if (scenario === 'ungrouped') {
    hosts[0].environment_ids = []
    hosts[2].environment_ids = []
  }
  if (scenario === 'groups') {
    hosts[0].environment_ids = ['preview-production', 'preview-testing']
    hosts[1].environment_ids = ['preview-judge']
    hosts[2].environment_ids = []
    environments[1].name = '测试'
    environments.push(
      { id: 'preview-east', parent_id: 'preview-production', name: '华东', is_active: true },
      { id: 'preview-judge', parent_id: 'preview-east', name: '裁判服务与构建任务专用节点', is_active: true },
    )
  }
  if (batch || scenario === 'ungrouped' || scenario === 'groups') {
    for (const group of environments) group.hosts = hosts.filter(host => host.environment_ids.includes(group.id))
  }
  const clusters = [{ id: 'preview-k3s', name: '预览 K3s 集群', api_server: 'https://192.0.2.41:6443', default_namespace: 'preview', is_active: true, hosts: [hosts[1]], created_at: at(1440), updated_at: at(2) }]
  const endpoints = [
    { id: 'preview-docker-local', name: '本地 Docker', local: true, is_active: true, host_id: hosts[0].id },
    { id: 'preview-docker-edge', name: '边缘 Docker', local: false, host: '192.0.2.41:22', is_active: true, host_id: hosts[1].id },
    { id: 'preview-docker-offline', name: '归档 Docker', local: false, host: '192.0.2.42:22', is_active: false, host_id: hosts[2].id },
  ]
  const containers = [
    { id: 'preview-container-web', names: ['/preview-web'], image: 'registry.example.com/team/web:2026.10.28', image_display: 'registry.example.com/team/web:2026.10.28', state: 'running', status: 'Up 2 hours (healthy)', created: Math.floor(now / 1000) - 7200, ports: [{ IP: '0.0.0.0', PrivatePort: 8080, PublicPort: 18080, Type: 'tcp' }] },
    { id: 'preview-container-worker', names: ['/preview-long-running-worker-with-a-name-that-needs-to-wrap'], image: 'registry.example.com/team/worker:2026.10.28', image_display: 'registry.example.com/team/worker:2026.10.28', state: 'running', status: 'Up 35 minutes', created: Math.floor(now / 1000) - 2100, ports: [] },
    { id: 'preview-container-stopped', names: ['/preview-completed-task'], image: 'alpine:3.21', image_display: 'alpine:3.21', state: 'exited', status: 'Exited (0) 4 hours ago', created: Math.floor(now / 1000) - 14400, ports: [] },
    { id: 'preview-container-restarting', names: ['/preview-restarting'], image: 'registry.example.com/team/retry:1', image_display: 'registry.example.com/team/retry:1', state: 'restarting', status: 'Restarting (1) 12 seconds ago', created: Math.floor(now / 1000) - 600, ports: [] },
  ]
  const resources = {
    'preview-local': { state: 'ok', source: 'local', scope: 'current_environment', cpu_cores: 8, memory_total_bytes: 16 * GiB, disk_total_bytes: 512 * GiB, disk_mount: '/', os: 'Ubuntu 24.04 LTS', collected_at: at(0) },
    'preview-edge': { state: 'ok', source: 'ssh', scope: 'current_environment', cpu_cores: 4, memory_total_bytes: 8 * GiB, disk_total_bytes: null, disk_mount: '/', os: 'Debian GNU/Linux 12', collected_at: at(0) },
    'preview-offline': { state: 'unavailable', source: 'ssh', scope: 'current_environment', cpu_cores: null, memory_total_bytes: null, disk_total_bytes: null, disk_mount: '/', os: '', collected_at: at(0) },
  }
  for (const host of hosts) resources[host.id] ??= { ...resources['preview-edge'] }
  const topology = { cluster_id: clusters[0].id, nodes: [{ node: { apiVersion: 'v1', kind: 'Node', metadata: { uid: 'preview-node', name: 'edge-worker', labels: { 'node-role.kubernetes.io/control-plane': 'true' } }, status: { addresses: [{ type: 'InternalIP', address: hosts[1].address }], conditions: [{ type: 'Ready', status: 'True' }] } }, roles: ['control-plane', 'worker'], cpu: { capacity: 4, allocatable: 3.8, used: .2 }, memory: { capacity: 8 * GiB, allocatable: 7.5 * GiB, used: 768 * MiB }, pods: { count: 4, capacity: 110, state: 'ok' }, hosts: [hosts[1]], metrics_timestamp: at(0) }], hosts: [{ ...hosts[1], state: 'matched', node_uids: ['preview-node'], roles: ['control-plane', 'worker'] }], hosts_state: 'ok', metrics_state: 'ok', collected_at: at(0) }
  const permissions = scenario === 'bandwidth-only' ? ['host_bandwidth.manage']
    : scenario === 'bandwidth-partial' ? ['host_bandwidth.manage', 'cluster.read']
    : scenario === 'readonly' ? ['cluster.read', 'deployment.read', 'kubernetes.node.read'] : scenario === 'no-resources' ? ['deployment.read'] : ['host_bandwidth.manage', 'workflow.read', 'cluster.read', 'cluster.create', 'cluster.update', 'cluster.delete', 'cluster.execute', 'deployment.read', 'deployment.create', 'deployment.update', 'deployment.delete', 'terminal.open', ...['node', 'workload', 'config', 'storage', 'network'].map(kind => `kubernetes.${kind}.read`)]
  const visibleHosts = scenario === 'empty' || scenario === 'bandwidth-only' ? [] : scenario === 'bandwidth-partial' ? hosts.slice(0, 3) : hosts
  return { scenario, hosts: visibleHosts, bandwidthHosts: directoryPreview ? hosts : visibleHosts, environments: scenario === 'empty' ? [] : environments, clusters: scenario === 'empty' ? [] : clusters, endpoints: scenario === 'empty' ? [] : endpoints, containers: scenario === 'docker-empty' || scenario === 'empty' ? [] : containers, resources, topology, permissions }
}

function previewError(message, config, status = 503) {
  return Object.assign(new Error(message), { isAxiosError: true, config, response: { status, data: { message } } })
}

// 各次打开预览均重新构造带宽和版本。仅指定交互场景允许在内存中模拟带宽写入。
export const editableBandwidthScenarios = ['bandwidth-empty', 'bandwidth-100', 'bandwidth-full', 'bandwidth-only', 'bandwidth-partial']
function previewBandwidth(data) {
  const directory = data.bandwidthHosts.filter(host => host.is_active)
  function member(host) {
    return {
      host_id: host.id, name: host.name, address: host.address, transport: host.mode,
      interface: '', priority: false, max_mbps: 0, applied_kbps: 0, state: 'disabled', message: '',
    }
  }
  let serial = 0
  const pools = []
  function create(name, total_mbps, hosts = []) {
    const pool = {
      id: 'preview-pool-' + ++serial, version: 'v1', name, total_mbps, mode: 'none', state: 'disabled',
      message: '', exclude_cidrs: [], members: hosts.map(member),
    }
    pools.push(pool)
    return pool
  }
  if (data.scenario === 'bandwidth') {
    const shared = create('生产共享带宽', 20, directory.slice(0, 3))
    Object.assign(shared, { mode: 'dynamic', state: 'active', sampled_at: data.resources['preview-edge'].collected_at })
    shared.members.forEach((m, i) => Object.assign(m, {
      interface: m.transport === 'local' ? 'eth0' : 'ens3', state: 'active', priority: i === 1,
      max_mbps: [6, 0, 4][i], applied_kbps: [3290, 0, 2209][i], sampled_kbps: [3000, 13500, 2000][i],
    }))
    create('构建机带宽', 4, [directory[3]])
    create('测试带宽', 10)
  } else if (['bandwidth-single', 'bandwidth-network-error', 'bandwidth-readonly'].includes(data.scenario)) {
    create('本机带宽', 20, [directory[0]])
  } else if (['bandwidth-only', 'bandwidth-partial'].includes(data.scenario)) {
    create('生产共享带宽', 20)
    create('备用带宽', 100, [directory[3]])
  } else if (data.scenario === 'bandwidth-100') {
    create('生产共享带宽', 20)
    create('测试带宽', 100)
  } else if (data.scenario === 'bandwidth-full') {
    create('生产共享带宽', 200, directory)
  }

  return function simulate(config, url, method, id, members) {
    if (url.pathname === '/hosts/bandwidth' && method === 'get') {
      const byHost = new Map(pools.flatMap(pool => pool.members.map(m => [m.host_id, pool.id])))
      return { hosts: directory.map(({ id, name, address, mode }) => ({
        id, name, address, transport: mode, primary_id: byHost.get(id) || '',
      })) }
    }
    if (!id && method === 'get') return { pools }
    if (!editableBandwidthScenarios.includes(data.scenario)) throw previewError('本地预览不提交主机或运行资源变更', config, 405)
    const input = typeof config.data === 'string' ? JSON.parse(config.data) : config.data || {}
    if (!id && method === 'post') {
      if (!input.name?.trim() || pools.some(p => p.name === input.name.trim())) throw previewError('请填写不重复的带宽名称', config, 400)
      return { pool: create(input.name.trim(), input.total_mbps) }
    }
    const pool = pools.find(value => value.id === id)
    if (!pool) throw previewError('预览带宽不存在', config, 404)
    const version = method === 'delete' ? config.params?.version || url.searchParams.get('version') : input.version
    if (version !== pool.version) throw previewError('带宽有变更，请刷新后重试', config, 409)
    if (members && method === 'post') {
      if (pool.legacy || pool.state === 'removing') throw previewError('当前无法更改主机关联', config, 409)
      const ids = new Set(input.host_ids)
      if (!ids.size || ids.size !== input.host_ids.length) throw previewError('请选择主机', config, 400)
      if (input.action === 'add') {
        const hosts = directory.filter(host => ids.has(host.id))
        if (hosts.length !== ids.size || pool.members.length + ids.size > 500 ||
            pools.some(item => item.members.some(m => ids.has(m.host_id)))) throw previewError('主机不可用或已关联带宽', config, 409)
        pool.members.push(...hosts.map(member))
      } else if (input.action === 'remove' && pool.members.filter(m => ids.has(m.host_id)).length === ids.size) {
        const remaining = pool.members.filter(m => !ids.has(m.host_id))
        if (pool.mode === 'dynamic' && remaining.length && !remaining.some(m => m.priority)) throw previewError('请至少保留一台优先主机', config, 409)
        if (!remaining.some(m => pool.mode === 'dynamic' ? !m.priority : m.max_mbps > 0)) {
          Object.assign(pool, { mode: 'none', state: 'disabled' })
          remaining.forEach(m => Object.assign(m, { state: 'disabled', priority: false, applied_kbps: 0 }))
        }
        pool.members = remaining
      } else throw previewError('请检查主机关联方式', config, 400)
    } else if (!members && method === 'delete') {
      if (pool.members.length || pool.mode !== 'none') throw previewError('请先移除所有主机', config, 409)
      pools.splice(pools.indexOf(pool), 1)
      return null
    } else if (!members && method === 'put') {
      const updates = new Map(input.members.map(m => [m.host_id, m]))
      if (updates.size !== pool.members.length || pool.members.some(m => !updates.has(m.host_id))) throw previewError('主机列表已变更', config, 409)
      const { name, total_mbps, mode, exclude_cidrs } = input
      const state = mode === 'none' ? 'disabled' : 'active'
      Object.assign(pool, { name, total_mbps, mode, exclude_cidrs, state })
      for (const m of pool.members) {
        const { interface: device, max_mbps, min_kbps, priority } = updates.get(m.host_id)
        Object.assign(m, { interface: device, max_mbps, min_kbps, priority: mode === 'dynamic' && priority, state,
          applied_kbps: state === 'disabled' || mode === 'dynamic' && priority ? 0 : max_mbps * 1000 })
      }
    } else throw previewError('本地预览未登记此带宽操作', config, 405)
    pool.version = 'v' + (Number(pool.version.slice(1)) + 1)
    return { pool }
  }
}

export function createHostsPreviewAdapter(data = createHostsPreviewData(), requests = []) {
  let failNetwork = data.scenario === 'bandwidth-network-error'
  const bandwidth = previewBandwidth(data)
  const directory = data.bandwidthHosts.filter(h => h.is_active).map(({ id, mode }) => ({ id, transport: mode }))
  return async config => {
    config.signal?.throwIfAborted()
    const method = String(config.method || 'get').toLowerCase()
    const url = new URL(config.url, 'http://preview.invalid')
    requests.push({ method, path: url.pathname, search: url.search })
    if (url.origin !== 'http://preview.invalid') throw previewError('本地预览不连接外部接口', config, 400)
    const path = url.pathname
    const poolPath = /^\/hosts\/bandwidth\/pools(?:\/([^/]+)(\/members)?)?$/.exec(path)
    let response
    if (path === '/hosts/bandwidth' && method === 'get') response = bandwidth(config, url, method)
    else if (poolPath) response = bandwidth(config, url, method, poolPath[1], poolPath[2])
    else if (method !== 'get') throw previewError('本地预览不提交主机或运行资源变更', config, 405)
    else if (path === '/hosts' || path === '/hosts/statuses') {
      if (data.scenario === 'error') throw previewError('预览场景：主机列表暂不可用，请重试', config)
      response = { hosts: path.endsWith('/statuses') ? data.hosts.map(({ id, is_active, capabilities }) => ({ id, is_active, capabilities })) : data.hosts }
    } else if (path === '/environments') response = { environments: data.environments }
    else if (path === '/hosts/workflows') response={host_workflows:{'preview-local':[{id:'preview-flow',name:'主机发布',application_id:'preview-app',application_name:'演示应用',is_active:true}],'preview-edge':[{id:'preview-flow2',name:'API 发布',application_id:'preview-app2',application_name:'演示 API',is_active:true}]}}
    else if (path === '/kubernetes/clusters') response = { clusters: data.clusters }
    else if (path === '/docker/endpoints') {
      if (data.scenario === 'metadata-error') throw previewError('预览场景：Docker 运行时列表暂不可用', config)
      response = { endpoints: data.endpoints }
    } else if (/^\/hosts\/[^/]+\/resources$/.test(path)) {
      const id = decodeURIComponent(path.split('/')[2])
      if (!data.hosts.some(host => host.id === id)) throw previewError('预览主机不存在', config, 404)
      response = { resources: data.resources[id] }
    } else if (/^\/hosts\/[^/]+\/bandwidth\/network$/.test(path)) {
      const id = decodeURIComponent(path.split('/')[2])
      const host = directory.find(h => h.id === id)
      if (!host) throw previewError('预览主机不可用', config, 404)
      if (failNetwork) {
        failNetwork = false
        throw previewError('暂时无法识别出口网卡，请重试', config)
      }
      const device = config.params?.interface || url.searchParams.get('interface') || (host.transport === 'local' ? 'eth0' : 'ens3')
      const address = host.transport === 'local' ? '192.0.2.40' : data.bandwidthHosts.find(h => h.id === id).address
      response = { network: {
        interface: device, address: device === 'eth1' ? '' : address, transport: host.transport,
        read_only: data.scenario === 'bandwidth-readonly' && host.transport === 'local',
        bypass_cidrs: ['0.0.0.0/8', '10.0.0.0/8', '100.64.0.0/10', '127.0.0.0/8', '169.254.0.0/16',
          '172.16.0.0/12', '192.168.0.0/16', '224.0.0.0/4', '255.255.255.255/32', '::/128', '::1/128', 'fc00::/7', 'fe80::/10', 'ff00::/8'],
      } }
    } else if (/^\/docker\/endpoints\/[^/]+\/containers$/.test(path)) {
      if (!data.endpoints.some(endpoint => endpoint.id === decodeURIComponent(path.split('/')[3]))) throw previewError('预览 Docker 运行时不存在', config, 404)
      if (data.scenario === 'docker-error') throw previewError('预览场景：容器加载失败，请重试', config)
      response = { containers: url.searchParams.get('all') === 'true' || config.params?.all === true || config.params?.all === 'true' ? data.containers : data.containers.filter(container => container.state === 'running') }
    } else if (path === '/kubernetes/clusters/preview-k3s/topology') response = data.topology
    else if (path === '/kubernetes/clusters/preview-k3s/pods') response = { pods: [{ name: 'preview-web', namespace: 'preview', phase: 'Running', containers: ['web'] }, { name: 'preview-pending', namespace: 'preview', phase: 'Pending', containers: ['worker'] }] }
    else throw previewError('本地预览未登记此只读接口', config, 404)
    return { data: structuredClone(response), status: method === 'delete' ? 204 : 200, statusText: 'OK', headers: {}, config }
  }
}
