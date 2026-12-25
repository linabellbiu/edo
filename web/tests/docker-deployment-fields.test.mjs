import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import {componentHarness, loadFrontend} from './acceptanceHarness.mjs'

const settle = () => new Promise(resolve => setImmediate(resolve))
const config = {
  network: 'bridge', restart_policy: 'unless-stopped', command: ['serve'],
  environment_variables: {MODE: 'test'},
  port_mappings: [{host_ip: '127.0.0.1', host_port: 8080, container_port: 80, protocol: 'tcp'}],
  volume_mounts: [{type: 'volume', source: 'cache', target: '/cache', read_only: true}],
  health_check: {enabled: true, command: ['curl', '/health'], interval_seconds: 25, timeout_seconds: 5, retries: 3, start_period_seconds: 0},
}
const host = (id, extra = {}) => ({
  id, name: id, is_active: true, mode: 'ssh', environment_ids: ['group'],
  capabilities: [{kind: 'docker', status: 'ready', runtime_id: 'runtime-' + id}], ...extra,
})
const options = {
  environments: [{id: 'group', is_active: true}],
  hosts: [
    host('first'), host('second'), host('missing'), host('mismatch'), host('inactive'),
    host('builtin', {mode: 'local', is_builtin: true}),
    host('shell', {capabilities: [{kind: 'ssh', status: 'ready'}]}),
  ],
  endpoints: ['first', 'second', 'mismatch', 'inactive'].map(id => ({
    id: 'runtime-' + id, host_id: id === 'mismatch' ? 'other' : id, is_active: id !== 'inactive',
  })),
}
async function harness(t, {source = 'plan', disabled = false, assigned = false} = {}) {
  const props = vue.reactive({
    node: {id: 'task', type: 'deploy', name: '发布服务', config: {
      deployment_source: source, deployment_plan_id: source === 'plan' ? 'reusable' : undefined,
      inline_deployment_plan: {
        kind: 'docker', name: '单容器', timeout_seconds: 600,
        docker_config: structuredClone(config),
        deployment_target: {platform: 'docker', environment_id: ''},
        execution_config: {deployment_registry_id: 'registry'},
      },
    }},
    disabled, applicationID: 'app', buildNodes: [],
  })
  const resources = {
    snapshot: vue.ref({}), loading: vue.ref(false), restricts: () => true,
    rows: key => ({hosts: [host('first'), host('second')], environments: options.environments, docker_endpoints: [options.endpoints[0]]})[key] || [],
  }
  const h = componentHarness('../src/components/PipelineDeployFields.vue', {
    props, codes: ['workflow.read', 'workflow.update', 'deployment.read', 'cluster.read'],
    api: {get: async path => { assert.equal(path, '/deployment-plans/infrastructure-options'); return {data: options} }},
    modules: {
      vue: {...vue, useId: () => 'test', onBeforeUnmount() {}},
      '@/api/infrastructure': {environmentIDsOf: host => host.environment_ids || []},
      '@/utils/deploymentExecution': loadFrontend('../src/utils/deploymentExecution.ts'),
      '@/composables/useApplicationOperationResources': loadFrontend('../src/composables/useApplicationOperationResources.ts', {
        vue: {...vue, inject: () => assigned ? resources : undefined},
      }),
    },
    globals: {localStorage: {getItem: () => 'project'}, setTimeout: () => 1, clearTimeout() {}},
  })
  t.after(h.stop)
  await settle()
  const changes = () => h.events.filter(event => event.name === 'change').map(event => event.args[0])
  async function applyLastChange() {
    const patch = changes().at(-1)
    assert.deepEqual(Object.keys(patch), ['inline_deployment_plan'])
    Object.assign(props.node.config, patch)
    await vue.nextTick()
    return props.node.config.inline_deployment_plan
  }
  return {...h, props, changes, applyLastChange}
}

test('Docker 只要求就绪且授权的 Docker 能力，主机多选、换序和清空联动实际端点', async t => {
  const h = await harness(t)
  assert.equal(h.requests.length, 1)
  assert.deepEqual(h.state.availableHosts.value.map(item => item.id), ['first', 'second', 'builtin'])
  assert.deepEqual(Object.keys(h.state.hostIssues.value), ['missing', 'mismatch', 'inactive', 'shell'])
  assert.deepEqual(h.changes(), [])
  h.state.selectHosts(['first', 'second'], 'group')
  const first = await h.applyLastChange()
  assert.deepEqual(first.deployment_target, {platform: 'docker', environment_id: 'group', host_ids: ['first', 'second'], host_id: 'first', runtime_id: 'runtime-first'})
  h.state.selectHosts(['second'])
  const second = await h.applyLastChange()
  assert.equal(second.deployment_target.runtime_id, 'runtime-second')
  assert.equal(second.deployment_target.environment_id, 'group')
  h.state.selectHosts([], '')
  const cleared = await h.applyLastChange()
  assert.equal(cleared.deployment_target.runtime_id, undefined)
  assert.equal(cleared.deployment_target.host_id, undefined)
  assert.deepEqual(cleared.deployment_target.host_ids, [])
})

test('受限应用只使用关联主机、端点，禁用编辑时不回写任何字段', async t => {
  const h = await harness(t, {disabled: true, assigned: true})
  assert.deepEqual(h.requests, [])
  assert.deepEqual(h.state.availableHosts.value.map(item => item.id), ['first'])
  h.state.selectHosts(['first'])
  h.state.updateContainerName('new')
  h.state.dockerDraft.value.docker_environment_variables[0].value = 'changed'
  await settle()
  assert.deepEqual(h.changes(), [])
  assert.deepEqual(h.props.node.config.inline_deployment_plan.docker_config, config)
})

test('Docker 草稿、执行主机和部署参数错误分别修复，期间保留未填完的端口', async t => {
  const h = await harness(t)
  const latestIssues = () => h.events.filter(event => event.name === 'validation-change').at(-1).args[1]
  const port = h.state.dockerDraft.value.docker_port_mappings[0]
  h.state.hostValidationError.value = '原主机不可用'
  h.state.executionFieldIssues.value = ['请选择部署镜像仓库']
  port.host_port = undefined
  await vue.nextTick()
  assert.equal(latestIssues().length, 3)
  assert.match(latestIssues().join(' '), /端口映射/)
  h.state.updateContainerName('rename')
  await h.applyLastChange()
  assert.equal(h.state.dockerDraft.value.docker_port_mappings[0], port)
  assert.equal(port.host_port, undefined)
  port.host_port = 8081
  await vue.nextTick()
  assert.deepEqual(latestIssues(), ['请选择部署镜像仓库', '原主机不可用'])
  const changed = await h.applyLastChange()
  assert.equal(changed.deployment_target.workload_name, 'rename')
  assert.equal(changed.docker_config.port_mappings[0].host_port, 8081)
  h.state.hostValidationError.value = ''
  await vue.nextTick()
  assert.deepEqual(latestIssues(), ['请选择部署镜像仓库'])
})

for (const source of ['inline', 'plan']) test('Docker 任务保留来源和未完成的参数，完成后才覆盖配置 ' + source, async t => {
  const h = await harness(t, {source})
  const draft = h.state.dockerDraft.value
  const invalid = () => h.events.filter(event => event.name === 'invalid').at(-1)?.args[0]
  draft.docker_port_mappings.push({host_ip: '0.0.0.0', host_port: 3000, protocol: 'udp'})
  await vue.nextTick()
  assert.match(invalid(), /端口映射/)
  assert.equal(h.changes().length, 0)
  assert.deepEqual(h.props.node.config.inline_deployment_plan.docker_config, config)
  draft.docker_port_mappings[1].container_port = 3001
  await vue.nextTick()
  const changed = await h.applyLastChange()
  assert.equal(invalid(), '')
  assert.equal(changed.name, source === 'plan' ? '单容器' : '发布服务')
  assert.equal(changed.docker_config.port_mappings[1].protocol, 'udp')
  assert.equal(h.state.dockerDraft.value, draft, '回显当前修改时保留编辑中的输入行')
  draft.docker_environment_variables.push({name: 'MODE', value: 'prod'})
  await vue.nextTick()
  assert.match(invalid(), /环境变量/)
  assert.equal(h.changes().length, 1)
  draft.docker_environment_variables[1].name = 'PROFILE'
  await vue.nextTick()
  const next = await h.applyLastChange()
  assert.equal(invalid(), '')
  assert.deepEqual(next.docker_config.environment_variables, {MODE: 'test', PROFILE: 'prod'})
  assert.deepEqual(next.docker_config.volume_mounts, config.volume_mounts)
  assert.deepEqual(next.docker_config.command, config.command)
  assert.deepEqual(next.docker_config.health_check, config.health_check)
  assert.equal(next.execution_config.deployment_registry_id, 'registry')
  h.state.updateContainerName('app')
  const renamed = await h.applyLastChange()
  assert.equal(renamed.service_name, 'app')
  assert.equal(renamed.deployment_target.workload_name, 'app')
  h.state.updateContainerName('')
  const cleared = await h.applyLastChange()
  assert.equal(cleared.service_name, '')
  assert.equal(cleared.deployment_target.workload_name, '')
  assert.equal(h.props.node.config.deployment_source, source)
  assert.equal(h.props.node.config.deployment_plan_id, source === 'plan' ? 'reusable' : undefined)
})

for (const source of ['plan', 'inline']) test(source+' 单容器默认强制更新，更新前命令与启动配置分开回填', async t => {
  const h = await harness(t, {source})
  const draft = h.state.dockerDraft.value
  const {dockerDeploymentDraft, validateDockerConfig} = loadFrontend('../src/utils/dockerDeployment.ts')
  assert.equal(draft.docker_force_update, true)
  assert.equal(draft.docker_update_script, '')
  draft.docker_force_update = false
  draft.docker_update_script = 'docker stop --timeout 20 "${EDO_CONTAINER_ID}"'
  await vue.nextTick()
  const {docker_config: saved} = await h.applyLastChange()
  assert.equal(saved.force_update, false)
  assert.equal(saved.update_script, draft.docker_update_script)
  assert.equal(saved.deployment_script, '')
  assert.deepEqual(saved.command, ['serve'])
  const reloaded = dockerDeploymentDraft(saved)
  assert.equal(reloaded.docker_force_update, false)
  assert.equal(reloaded.docker_update_script, saved.update_script)
  reloaded.docker_update_script = 'docker run ${EDO_IMAGE}'
  assert.match(validateDockerConfig(reloaded), /部署前/)
  draft.docker_update_script = ''
  await vue.nextTick()
  assert.equal((await h.applyLastChange()).docker_config.update_script, '')
})

test('自定义 Docker 任务保存时完整保留串联命令、特权、主机网络和两种挂载', async t => {
  const h = await harness(t, {source: 'inline'})
  const script = [
    'echo ready && docker run -d --name ${EDO_CONTAINER_NAME} --privileged --network host -v /srv/files:/files:ro --mount type=volume,source=cache,target=/cache ${EDO_IMAGE} || exit 1',
    'echo deployed; echo done',
  ].join('\n')
  Object.assign(h.state.dockerDraft.value, {
    docker_port_mappings: [], docker_environment_variables: [], docker_volume_mounts: [],
    docker_health_enabled: false, docker_deployment_script: script,
  })
  await vue.nextTick()
  const plan = await h.applyLastChange()
  assert.equal(plan.docker_config.deployment_script, script)
  assert.deepEqual(plan.docker_config.volume_mounts, [])
  assert.deepEqual(plan.docker_config.command, [])
  assert.equal(plan.execution_config.deployment_registry_id, 'registry')
})

test('共享 Docker 表单校验命名卷、健康检查和自定义命令冲突', () => {
  const {dockerDeploymentDraft, validateDockerConfig, dockerConfigPayload} = loadFrontend('../src/utils/dockerDeployment.ts')
  const draft = dockerDeploymentDraft(config)
  draft.docker_volume_mounts[0].target = 'relative'
  assert.match(validateDockerConfig(draft), /命名卷/)
  draft.docker_volume_mounts[0].target = '/cache'
  draft.docker_health_timeout = draft.docker_health_interval
  assert.match(validateDockerConfig(draft), /健康检查/)
  draft.docker_health_timeout = 5
  draft.docker_deployment_script = 'docker run ${EDO_IMAGE}'
  assert.match(validateDockerConfig(draft), /替代容器参数/)
  draft.docker_environment_variables = []
  draft.docker_volume_mounts = []
  draft.docker_port_mappings = []
  draft.docker_health_enabled = false
  assert.equal(validateDockerConfig(draft), '')
  assert.deepEqual(dockerConfigPayload(draft).command, [])
})
