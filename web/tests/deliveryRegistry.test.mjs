import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)) }
const permissions = ['image_registry.read', 'image_registry.execute']
const registries = [
  { id: 'push', project_id: 'project', name: '构建仓库', is_active: true },
  { id: 'pull', project_id: 'project', name: '部署仓库', is_active: true },
  { id: 'foreign', project_id: 'other', name: '其他项目', is_active: true },
  { id: 'disabled', project_id: 'project', name: '停用仓库', is_active: false },
]

async function delivery(t, { kind = 'docker', codes = permissions, lookup, applicationId = 'app' } = {}) {
  const data = {
    '/build-plans': { build_plans: ['push', 'pull', 'disabled', ''].map(id => ({
      id: id || 'local', name: id, kind: 'dockerfile', image_registry_id: id, is_active: true, platform: 'linux/amd64',
    })) },
    '/deployment-plans': { deployment_plans: [
      { id: 'saved', kind, is_active: true, execution_config: { deployment_registry_id: 'pull' } },
      { id: 'removed', kind, is_active: true, execution_config: { deployment_registry_id: 'disabled' } },
    ] },
    '/workflow-templates': { workflow_templates: [] },
    '/image-registries': { image_registries: registries },
    '/applications': { applications: [{ id: 'app', project_id: 'project', name: 'web_app' }, {id:'assigned', project_id:'other', access_project_id:'project', owner_project_id:'other', is_shared:true}] },
    '/deployment-plans/infrastructure-options': {
      hosts: [{ id: 'docker', is_active: true, capabilities: [{ kind: 'docker', status: 'ready', runtime_id: 'runtime' }] }],
      environments: [], clusters: [{ id: 'cluster', is_active: true }],
    },
  }
  const h = componentHarness('../src/components/DeliveryWorkflowDrawer.vue', {
    codes,
    props: { open: true, applicationId, applicationName: applicationId ? 'web_app' : undefined, initialKind: kind, initialCluster: 'cluster' },
    modules: {
      '@/api/delivery': { deliveryKinds: ['docker', 'kubernetes', 'compose', 'script'], getDeliveryDefaults: async () => [] },
      '@/utils/composeDelivery': { newComposeDeliveryForm: () => ({}) },
    },
    globals: { localStorage: { getItem: () => 'project' } },
    api: { get: path => path === '/image-registries' && lookup ? lookup() : { data: data[path] } },
  })
  t.after(h.stop)
  h.auth.user.project_id = 'project'
  await h.state.load()
  await settle()
  Object.assign(h.state.form, { build: 'push', host: 'docker' })
  return { ...h, posts: () => h.requests.filter(req => req.method === 'post') }
}

test('Docker 与 Compose 仅预填已授权的构建仓库，提交时明确保存独立部署仓库', async t => {
  for (const kind of ['docker', 'compose']) {
    const { state: s, requests, posts } = await delivery(t, { kind })
    assert.deepEqual(s.registryOptions.value.map(option => option.value), ['push', 'pull'])
    assert.equal(s.deploymentRegistry.value, 'push')
    assert.equal(s.buildHint.value, '构建仓库')
    assert.equal(s.selectedBuild.value.platform, 'linux/amd64')
    s.form.plan = 'removed'
    assert.equal(s.deploymentRegistry.value, undefined)
    s.form.plan = 'saved'
    assert.equal(s.deploymentRegistry.value, 'pull')
    s.deploymentRegistry.value = 'push'
    s.form.build = 'pull'
    s.plans.value.push({ id: 'fixed', kind, is_active: true, execution_config: {
      deployment_registry_id: 'pull', deployment_inputs: [{ kind: 'registry', registry_id: 'push', image: 'shared/tool', tag: 'v1' }],
    } })
    s.form.plan = 'fixed'
    assert.equal(s.deploymentRegistry.value, 'pull')
    s.form.plan = 'saved'
    assert.equal(s.deploymentRegistry.value, 'push')
    await s.create()
    assert.equal(posts()[0].body.build_plan_id, 'pull')
    assert.equal(posts()[0].body.deployment_registry_id, 'push')
    assert.equal(posts()[0].body.deployment_image, undefined)
    const reads = requests.filter(r => r.path === '/image-registries')
    assert.equal(reads.length, 1)
    assert.equal(reads[0].body.headers['X-EDO-Project-ID'], 'project')
  }
})

test('Kubernetes 从零创建时显示应用镜像与版本变量，仓库由用户选择或部署方案指定', async t => {
  for (const applicationId of ['app', '']) {
    const { state: s, posts } = await delivery(t, { kind: 'kubernetes', applicationId })
    if (!applicationId) { s.form.application = 'app'; await settle() }
    assert.equal(s.form.workload, 'web-app')
    assert.equal(s.form.container, 'web-app')
    assert.equal(s.templateDeployment.value, true)
    assert.equal(s.deploymentRegistry.value, undefined)
    assert.equal(s.deploymentImage.value, 'web_app')
    assert.equal(s.deploymentTag.value, '${EDO_IMAGE_TAG}')
    await s.create()
    assert.equal(posts().length, 0)
    s.form.plan = 'saved'
    assert.equal(s.templateDeployment.value, false)
    assert.equal(s.deploymentRegistry.value, 'pull')
    s.form.plan = ''
    s.deploymentRegistry.value = 'push'
    s.deploymentImage.value = 'other/image'
    s.deploymentTag.value = 'v2'
    s.form.build = 'pull'
    await s.create()
    const { body } = posts()[0]
    assert.equal(body.deployment_registry_id, 'push')
    assert.equal(body.deployment_image, 'other/image')
    assert.equal(body.deployment_tag, 'v2')
    assert.equal(body.target.workload_name, 'web-app')
    assert.equal(body.target.container_name, 'web-app')
  }
})

test('缺少查看或使用权限时不读取仓库，停用或跨项目仓库无法提交', async t => {
  for (const code of permissions) {
    const h = await delivery(t, { codes: [code] })
    assert.equal(h.requests.some(r => r.path === '/image-registries'), false)
    assert.equal(h.state.registryIssue.value, 'delivery.registryDenied')
    h.state.deploymentRegistry.value = 'push'
    await h.state.create()
    assert.equal(h.posts().length, 0)
  }
  const h = await delivery(t)
  for (const id of ['disabled', 'foreign']) {
    h.state.deploymentRegistry.value = id
    await h.state.create()
    assert.equal(h.posts().length, 0)
  }
  h.state.form.build = 'disabled'
  assert.equal(h.state.registryIssue.value, 'delivery.buildUnavailable')
  h.state.form.build = 'local'
  assert.equal(h.state.deploymentRegistry.value, undefined)
  assert.match(h.state.buildHint.value, /delivery.localBuild/)
})

test('仓库读取失败可原地重试，切换到脚本不依赖仓库响应', async t => {
  let resolveRegistry
  let attempts = 0
  const h = await delivery(t, { lookup: async () => {
    if (!attempts++) throw new Error('读取失败')
    return new Promise(resolve => { resolveRegistry = resolve })
  } })
  assert.equal(h.state.registryIssue.value, '读取失败')
  const retry = h.state.loadRegistries()
  h.state.form.kind = 'script'
  assert.equal(h.state.registryIssue.value, '')
  h.state.reset()
  resolveRegistry({ data: { image_registries: registries } })
  await retry
  assert.deepEqual(h.state.registryOptions.value, [])
})
