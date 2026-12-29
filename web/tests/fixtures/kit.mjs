import 'ant-design-vue/dist/reset.css'
import '/src/styles/vben.css'
import '/src/styles/resource-list.css'
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import { MotionPlugin } from '@vueuse/motion'
import client from '/src/api/client'
import i18n from '/src/locales'
import { findNavigationItem } from '/src/router/navigation'
import { useAuthStore } from '/src/stores/auth'
import App from '/src/App.vue'
import AppLayout from '/src/layouts/AppLayout.vue'
import DevOpsView from '/src/views/DevOpsView.vue'
import SettingsView from '/src/views/SettingsView.vue'

// 浏览器验收入口 /tests/fixtures/kit.html，可组合 ?issue&dark&en、?denied、?offline、?unconfigured、?offline&readonly。
const options = new URLSearchParams(location.search)
const en = options.has('en'), failed = options.has('issue'), denied = options.has('denied')
const readonly = options.has('readonly')
const enabled = !options.has('offline'), configured = enabled && !options.has('unconfigured')
const settings = {
  enabled, base_url: 'https://model.example/v1', model: configured ? 'kit-demo' : '',
  has_api_key: configured, max_steps: 12, timeout_seconds: 90, version: 1,
}
const ready = () => Boolean(settings.has_api_key && settings.model && settings.base_url)
const project = { id: 'kit-preview', name: en ? 'Delivery sandbox' : '交付演示项目', is_active: true, direct_access: true }
const user = {
  id: 'kit-user', username: 'preview', nickname: en ? 'Alex' : '林舟', project_id: project.id,
  department_id: 'kit-team', is_superuser: !denied && !readonly,
  permissions: ['application.read', 'repository.read', 'pipeline_run.read', 'workflow.read',
    ...(!denied && readonly ? ['assistant.read', 'assistant.execute'] : [])],
}
localStorage.setItem('edo.project', project.id)
localStorage.setItem('edo.theme', options.has('dark') ? 'dark' : 'light')
localStorage.setItem('edo.locale', en ? 'en-US' : 'zh-CN')
if (!enabled && !localStorage.getItem('edo.kit.enabled.' + user.id)) localStorage.setItem('edo.kit.enabled.' + user.id, 'on')

const created = new Date(Date.now() - 300_000).toISOString()
const repository = { id: 'repo', name: 'demo-web', default_branch: 'main', is_active: true, provider: 'github' }
const flow = {
  id: 'flow', name: en ? 'Build and deploy' : '构建并部署', is_active: true,
  source: { id: 'source', type: 'trigger', config: { events: ['push'], branch: 'main' } }, stages: [],
}
const application = {
  id: 'app', project_id: project.id, name: 'demo-web', description: en ? 'Customer portal' : '客户门户',
  repository_id: repository.id, repository, is_active: true, workflows: [flow], poll_interval_seconds: 60,
  sync_status: 'synced', last_checked_at: created, created_at: created, updated_at: created,
}
const run = {
  id: 'eb7ccbac-5975-441f-b9fb-50c8fad399f0', project_id: project.id, application_id: application.id,
  workflow_id: flow.id, status: failed ? 'failed' : 'succeeded',
  stage: 'building', trigger: 'webhook', ref: 'refs/heads/main', commit_sha: '3f9c2ab', commit_author: user.nickname,
  commit_message: en ? 'Update the login form' : '更新登录表单', created_at: created, finished_at: created,
}
const conversations = new Map()
const emptyDirectory = name => ({ files: 0, bytes: 0, path: '/preview/' + name })
const catalog = {
  '/auth/me': { user }, '/projects': { projects: [project] },
  '/settings/github-logo': { enabled: false, version: 1 },
  '/settings/delivery-controls-menu': { enabled: false, version: 1 },
  '/settings/login-lockout': { enabled: false, version: 0, max_failures: 5, window_seconds: 300 },
  '/settings/runtime-logging': { level: 'info', http_access_enabled: false, version: 0 },
  '/settings/log-retention': { enabled: false, pipeline_log_days: 30, audit_log_days: 90, version: 0 },
  '/settings/runtime-directories': {
    version: 0, artifact_max_bytes: 1048576,
    workspace_usage: emptyDirectory('workspace'), build_usage: emptyDirectory('build'),
    cache_usage: emptyDirectory('cache'), artifact_usage: emptyDirectory('artifacts'),
  },
  '/settings/assistant': settings,
  '/applications': { applications: [application] },
  '/applications/app/instance-environments': { revision: 0, environments: [] },
  '/repositories': { repositories: [repository] },
  '/git-credentials': { credentials: [] }, '/build-plans': { build_plans: [] },
  '/image-registries': { image_registries: [] }, '/deployment-plans': { deployment_plans: [] },
  '/pipeline-runs/latest-by-workflow': { pipeline_runs: [run] },
  [`/pipeline-runs/${run.id}`]: { pipeline_run: run },
  '/release-plans': { release_plans: [] }, '/deployments/locations': { deployments: [] },
  '/hosts': { hosts: [] }, '/kubernetes/clusters': { clusters: [] },
  '/workflow-templates': { workflow_templates: [] }, '/artifacts': { artifacts: [] },
  get '/assistant/status'() { return { enabled: settings.enabled, configured: ready() } },
  '/assistant/capabilities': { capabilities: [{ id: 'project_health', name: en ? 'Project health' : '项目健康检查', available: true, supported: true }] },
}

client.defaults.adapter = async config => {
  const path = config.url.split('?')[0]
  if (denied && path.startsWith('/assistant/')) throw new Error('无助手权限')
  if (!user.is_superuser && path.startsWith('/settings/assistant')) throw new Error('无模型设置权限')
  let data
  if (config.method === 'post' && path === '/settings/assistant/api-key/reveal') {
    const input = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
    if (!settings.has_api_key || input.expected_version !== settings.version) throw new Error('模拟模型密钥不可用')
    data = { api_key: 'preview-only-synthetic-key-for-checking-the-responsive-layout-00000000' }
  } else if ((config.method === 'put' && path === '/settings/assistant') ||
      (config.method === 'post' && path === '/settings/assistant/test')) {
    // 测试只校验必填项。仅保存合成字段和密钥有无，不连接模型或回显密钥。
    const input = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
    delete config.data
    const { enabled, base_url, model, max_steps, timeout_seconds } = input
    const has_api_key = !input.clear_api_key && Boolean(input.api_key || settings.has_api_key)
    if (config.method === 'post') {
      const success = Boolean(base_url && model && has_api_key)
      data = { success, model, message: success ? (en ? 'Mock connection succeeded' : '模拟连接成功') : (en ? 'Incomplete settings' : '设置不完整') }
    } else {
      if (input.expected_version !== settings.version) throw new Error('模拟模型设置版本冲突')
      Object.assign(settings, { enabled, base_url, model, max_steps, timeout_seconds, has_api_key, version: settings.version + 1 })
      data = settings
    }
  } else if (config.method === 'post' && path === '/assistant/conversations' && settings.enabled && ready()) {
    const conversation = { id: String(conversations.size + 1), title: '' }
    conversations.set(conversation.id, { conversation, messages: [], actions: [] })
    data = { conversation }
  } else if (config.method === 'get') {
    if (path === '/assistant/conversations') data = { conversations: [...conversations.values()].reverse().map(item => item.conversation) }
    else if (path.startsWith('/assistant/conversations/')) data = conversations.get(path.split('/').pop())
    else if (path === '/pipeline-runs') {
      const runs = config.params?.status_group === 'active' || (config.params?.status && config.params.status !== run.status) ? [] : [run]
      data = { pipeline_runs: runs, total: runs.length }
    } else data = catalog[path]
  }
  if (!data) throw new Error('本地预览拒绝接口 ' + config.method + ' ' + path)
  return { data: structuredClone(data), status: 200, statusText: 'OK', headers: {}, config }
}

// 使用真实的客户端 SSE 解析、取消和会话回读逻辑。只允许合成项目中的模拟对话。
window.fetch = async (url, init) => {
  const match = String(url).match(/^\/api\/v1\/assistant\/conversations\/(\d+)\/messages$/)
  const thread = match && conversations.get(match[1])
  if (!thread || !settings.enabled || !ready() || denied || init.method !== 'POST' || init.headers['X-EDO-Project-ID'] !== project.id) {
    throw new Error('本地预览拒绝外发请求')
  }
  const { content } = JSON.parse(init.body)
  const response = failed
    ? (en ? 'The latest demo-web build failed. Open [Runs](/release-plans?view=runs) to check the build log.' : 'demo-web 最近一次构建失败。打开[运行记录](/release-plans?view=runs)，查看构建步骤的日志。')
    : (en ? 'The latest demo-web build succeeded. See [Applications](/applications) for details.' : 'demo-web 最近一次构建成功。可以在[应用](/applications)查看详情。')
  thread.conversation.title ||= content.slice(0, 32)
  thread.messages.push({ id: crypto.randomUUID(), role: 'user', content, status: 'completed' })
  const message = { id: crypto.randomUUID(), role: 'assistant', content: response, status: 'completed' }
  const events = [
    { type: 'start' }, { type: 'tool_start', tool_name: 'project_health' }, { type: 'tool_end', tool_name: 'project_health' },
    { type: 'delta', text: response.slice(0, 12) }, { type: 'delta', text: response.slice(12) }, { type: 'done', message },
  ]
  const encoder = new TextEncoder()
  const stream = new ReadableStream({
    async pull(controller) {
      const event = events.shift()
      await new Promise(resolve => setTimeout(resolve, event.type === 'tool_end' ? 850 : 120))
      if (init.signal.aborted) { controller.error(init.signal.reason); return }
      if (event.type === 'done') thread.messages.push(message)
      controller.enqueue(encoder.encode('data: ' + JSON.stringify(event) + '\n\n'))
      if (!events.length) controller.close()
    },
  })
  return new Response(stream, { headers: { 'Content-Type': 'text/event-stream' } })
}
window.XMLHttpRequest = class { open() { throw new Error('本地预览拒绝外发请求') } }
window.WebSocket = class extends EventTarget {
  static CONNECTING = 0
  static OPEN = 1
  readyState = 0
  constructor(url, protocol) {
    super()
    queueMicrotask(() => {
      if (this.readyState === 3) return
      this.readyState = 1
      this.onopen?.()
      if (protocol === 'edo-auth-v1') this.onmessage?.({ data: '{"type":"resync"}' })
      this.timer = setInterval(() => this.onmessage?.({ data: '{"type":"heartbeat"}' }), 25000)
    })
  }
  close() { clearInterval(this.timer); this.readyState = 3 }
}

const pinia = createPinia()
await useAuthStore(pinia).ensureLoaded()
const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/', component: AppLayout, children: [
    ...['applications', 'repositories', 'release-plans', 'build-plans'].map(section => ({
      path: section, name: section, component: DevOpsView, props: { section },
    })),
    { path: 'settings', name: 'settings', component: SettingsView },
    { path: ':pathMatch(.*)*', redirect: '/applications' },
  ] }],
})
router.beforeEach(to => { to.meta.title = findNavigationItem(to.fullPath)?.label })
await router.push(options.has('settings') ? '/settings?section=assistant' : '/applications')
createApp(App).use(pinia).use(router).use(i18n).use(MotionPlugin).mount('#root')
