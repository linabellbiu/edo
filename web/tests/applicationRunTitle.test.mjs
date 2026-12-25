import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import * as i18n from 'vue-i18n'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
const transpile = source => ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true } }).outputText
const localeCache = new Map()
function loadLocale(filename) {
  if (localeCache.has(filename)) return localeCache.get(filename)
  const module = { exports: {} }
  localeCache.set(filename, module.exports)
  new Function('require', 'module', 'exports', transpile(readFileSync(filename, 'utf8')))(name => {
    if (name === 'vue-i18n') return i18n
    assert.ok(name.startsWith('./'), `未登记的翻译依赖 ${name}`)
    return loadLocale(resolve(dirname(filename), name + '.ts'))
  }, module, module.exports)
  localeCache.set(filename, module.exports)
  return module.exports
}
const { messages } = loadLocale(fileURLToPath(new URL('../src/locales/index.ts', import.meta.url)))
const source = read('../src/views/DevOpsView.vue')
const tables = []
function visit(node) {
  if (node.type === 1 && node.tag === 'a-table' && node.props.some(prop => prop.type === 6 && prop.name === 'class' && prop.value?.content.split(' ').includes('apps-table'))) tables.push(node)
  for (const child of node.children || []) visit(child)
}
visit(parse(source).descriptor.template.ast)
assert.equal(tables.length, 1, '必须渲染真实应用表格 bodyCell 和标题回调')
const hostSource = `<script setup lang="ts">
import {computed} from 'vue'
import {ArrowUpRight,Workflow} from 'lucide-vue-next'
const props=defineProps<{state:any}>()
const visibleApplicationCards=computed(()=>props.state.applicationCards.value)
const applicationColumns=[{key:'run'}], applicationPagination={current:1,pageSize:10}
const applicationTableRow=(card:any)=>({id:'application-'+card.application.id})
const applicationTableRowClass=()=>'', changeApplicationPage=()=>{}
const t=props.state.t
const {applicationDetailsOpen,applicationDetailTab,toggleApplicationDetails}=props.state
const formatApplicationTime=props.state.formatApplicationTime,runReferenceLabel=props.state.runReferenceLabel
</script><template>${tables[0].loc.source}</template>`
const compiled = transpile(compileScript(parse(hostSource).descriptor, { id: 'application-run-title', inlineTemplate: true }).content)
const pass = tag => ({ inheritAttrs: false, setup: (_, { attrs, slots }) => () => vue.h(tag, attrs, slots.default?.()) })
const module = { exports: {} }
new Function('require', 'module', 'exports', compiled)(name => {
  if (name === 'vue') return vue
  assert.equal(name, 'lucide-vue-next')
  return { ArrowUpRight: pass('i'), Workflow: pass('i') }
}, module, module.exports)
const Host = module.exports.default
// 用真实最近运行、阶段图和计时组件渲染表格。提示内容与常显内容分开断言。
function component(name, modules = {}) {
  const descriptor = parse(read('../src/components/' + name + '.vue')).descriptor
  const code = transpile(compileScript(descriptor, { id: name, inlineTemplate: true }).content)
  const mod = { exports: {} }
  new Function('require', 'module', 'exports', code)(key => {
    if (key === 'vue') return vue
    if (key === 'vue-i18n') return i18n
    if (key === 'lucide-vue-next') return new Proxy({}, { get: () => pass('i') })
    if (key === '@/directives/copyFullText') return { vCopyFullText: {} }
    if (key.startsWith('@/utils/')) return loadFrontend('../src/' + key.slice(2) + '.ts')
    assert.ok(modules[key], key)
    return modules[key]
  }, mod, mod.exports)
  return mod.exports
}
const stages = component('PipelineRunStages', { './PipelineStageDurations.vue': component('PipelineStageDurations') })
const latest = component('ApplicationLatestRun', { './PipelineRunStages.vue': stages }).default
const element = (tag, text = '') => ({ tag, text, props: {}, children: [], parent: null })
const renderer = vue.createRenderer({
  createElement: tag => element(tag), createText: text => element('#text', text), createComment: () => element('#comment'),
  setText: (node, text) => { node.text = text }, setElementText: (node, text) => { node.text = text; node.children = [] },
  patchProp: (node, key, _old, value) => { node.props[key] = value }, parentNode: node => node.parent,
  nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
  insert(node, parent, anchor) {
    if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1)
    node.parent = parent
    const index = anchor ? parent.children.indexOf(anchor) : -1
    parent.children.splice(index < 0 ? parent.children.length : index, 0, node)
  },
  remove(node) { if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1); node.parent = null },
})
const walk = node => [node, ...node.children.flatMap(walk)]
const text = node => node.tag === '#comment' ? '' : node.text + node.children.map(text).join('')
function mount(t, locale, run, options = {}) {
  const translations = i18n.createI18n({ legacy: false, locale, fallbackLocale: 'zh-CN', messages })
  const h = componentHarness('../src/views/DevOpsView.vue', {
    props: { section: 'applications' }, codes: ['application.read', 'pipeline_run.read'],
    modules: {
      'vue-i18n': { useI18n: () => translations.global },
      '@/utils/deploymentInstances': loadFrontend('../src/utils/deploymentInstances.ts'),
      '@/utils/gitReference': loadFrontend('../src/utils/gitReference.ts'),
    }, globals: { localStorage: { getItem: () => 'project-a' }, document: { hidden: true } },
  })
  t.after(h.stop)
  h.state.applications.value = [{ id: 'app-current', project_id: 'project-a', name: '应用', workflows: [{ id: 'flow-current', name: '准确流水线', source: { type: 'trigger', config: { branch: 'main', events: ['manual'] } }, stages: [], is_active: true }], is_active: true, sync_status: 'synced' }]
  const application = h.state.applications.value[0]
  if (options.multiple) application.workflows.unshift({ ...application.workflows[0], id: 'flow-other', name: '另一条流水线' })
  if (options.unlinked) application.workflows = []
  if (options.assigned) application.project_id = 'another-project'
  h.state.runs.value = run ? [{ id: 'older', application_id: 'app-current', created_at: '2026-10-01T00:00:00Z', status: 'failed', commit_message: '旧运行不能被选中' }, run] : []
  const root = element('root'), app = renderer.createApp(Host, { state: h.state })
  app.component('a-table', { props: ['columns', 'dataSource'], setup: (p, { slots }) => () => vue.h('table', p.dataSource.map(record => vue.h('tr', { 'data-application': record.application.id }, p.columns.map(column => vue.h('td', slots.bodyCell({ column, record })))))) })
  app.use(translations)
  app.directive('copy-full-text', {})
  app.component('ApplicationLatestRun', latest)
  app.component('a-tooltip', { inheritAttrs: false, setup: (_, { slots }) => () => vue.h('div', [slots.default?.(), vue.h('aside', slots.title?.())]) })
  for (const name of ['a-button', 'a-menu-item', 'Boxes', 'GitBranch', 'Power', 'ResourceRowActions', 'ApplicationDomainSummary', 'Settings2', 'Globe2', 'Trash2', 'FolderInput']) app.component(name, pass(name === 'a-button' || name === 'a-menu-item' ? 'button' : 'span'))
  app.mount(root); t.after(() => app.unmount())
  const nodes = walk(root)
  const more = nodes.find(node => node.props.class === 'apps-run-more')
  assert.equal(Boolean(more), Boolean(options.multiple && !options.assigned), '仅本项目关联多条流水线时显示更多')
  assert.ok(!nodes.some(node => node !== more && (node.tag === 'button' || node.tag === 'a' || node.props.onClick)), '除更多外，最近运行只读，不能跳转')
  assert.deepEqual(h.replacements, [])
  return {
    more, state: h.state, navigation: h.replacements,
    workflowName: () => text(walk(root).find(node => node.props.class === 'apps-run-name') || element('span')),
    stepsDom: () => walk(root).filter(n => n.tag === 'li'),
    async refresh(next) {
      h.state.runs.value = [next]
      await vue.nextTick()
    },
    hint: text(nodes.find(n => n.tag === 'aside') || element('aside')),
    meta: text(nodes.find(n => n.props.class === 'run-meta') || element('div')),
    steps: nodes.filter(n => n.tag === 'li').map(text),
    cell: text(root),
  }
}
const run = extra => ({
  id: 'run-exact', application_id: 'app-current', workflow_id: 'flow-current', created_at: '2026-11-01T00:00:00Z',
  status: 'succeeded', trigger: 'retry', ref: 'refs/tags/v1', commit_sha: '1234567890abcdef',
  execution_graph: {
    source: { id: 'git', type: 'trigger', name: '代码源' },
    stages: [
      { id: 'build', name: '构建', tasks: [], timing: { state: 'succeeded', duration_ms: 42053 } },
      { id: 'deploy', name: '部署', tasks: [], timing: { state: 'succeeded', duration_ms: 20932 } },
    ],
  }, ...extra,
})
test('最近运行仅向正在执行的节点流动，刷新复用原节点，结束后停住', async t => {
  const inProgress = run({ status: 'running', current_node_id: 'deploy' })
  inProgress.execution_graph.stages[1].timing = { state: 'running', running: true, duration_ms: 18000 }
  const h = mount(t, 'zh-CN', inProgress)
  const [trigger, build, deploy] = h.stepsDom()
  const links = step => walk(step).filter(n => n.props.class?.includes('is-flowing'))
  assert.equal(links(trigger).length, 0)
  assert.equal(links(build).length, 1)
  assert.equal(links(deploy).length, 1)
  assert.equal(deploy.props['aria-current'], 'step')
  const dot = step => walk(step).find(n => n.props.class?.includes('pipeline-stage-dot'))
  const first = dot(trigger), live = dot(deploy)
  await h.refresh(structuredClone(inProgress))
  assert.equal(dot(h.stepsDom()[0]) === first, true)
  assert.equal(dot(h.stepsDom()[2]) === live, true)
  await h.refresh(run({}))
  assert.equal(dot(h.stepsDom()[0]) === first, true)
  assert.equal(h.stepsDom().flatMap(links).length, 0)
  assert.equal(h.stepsDom().some(step => dot(step).props.class.includes('is-live')), false)
  await h.refresh(run({ id: 'next' }))
  assert.equal(dot(h.stepsDom()[0]) === first, false)
})
test('跨项目分配的应用不显示流水线名称、更多或运行', t => {
  const h = mount(t, 'zh-CN', run({}), { multiple: true, assigned: true })
  assert.equal(h.cell, '—')
})
test('历史流水线已解除关联时不冒用其他流水线的名称', t => {
  const h = mount(t, 'zh-CN', run({ workflow_id: 'previous-flow' }), { multiple: true })
  assert.equal(h.workflowName(), '流水线 previous')
  assert.doesNotMatch(h.cell, /准确流水线|另一条流水线/)
})
for (const [locale, empty, missing] of [['zh-CN', '还没有流水线运行', '未记录提交说明'], ['en-US', 'No pipeline runs yet', 'No commit message recorded']]) {
  test(locale + ' 无运行显示只读空态，不生成进度', t => {
    const h = mount(t, locale, undefined, { unlinked: true })
    assert.equal(h.cell, empty)
    assert.deepEqual(h.steps, [])
    const linked = mount(t, locale, undefined, { multiple: true })
    assert.equal(linked.workflowName(), '另一条流水线')
    assert.ok(linked.cell.includes(empty))
    assert.deepEqual(linked.steps, [])
  })
  test(locale + ' 只展示当前流水线，更多原地打开本应用全部流水线，刷新后名称随运行变化', async t => {
    const h = mount(t, locale, run({}), { multiple: true })
    assert.equal(h.workflowName(), '准确流水线')
    assert.doesNotMatch(h.cell, /另一条流水线/)
    assert.equal(text(h.more), locale === 'zh-CN' ? '更多' : 'More')
    assert.match(h.more.props['aria-label'], /2/)
    assert.equal(h.more.props['aria-expanded'], false)
    h.more.props.onClick()
    await vue.nextTick()
    assert.equal(h.state.applicationDrawerCard.value.application.id, 'app-current')
    assert.equal(h.state.applicationDrawerTab.value, 'workflows')
    assert.equal(h.state.applicationDrawerCard.value.workflowSummaries.length, 2)
    assert.equal(h.more.props['aria-expanded'], true)
    assert.equal(h.more.props['aria-controls'], 'application-details-app-current')
    assert.deepEqual(h.navigation, [])
    await h.refresh(run({ workflow_id: 'flow-other', id: 'run-other' }))
    assert.equal(h.workflowName(), '另一条流水线')
  })
  for (const [name, value] of [['缺失', {}], ['空', { commit_message: '' }], ['空白', { commit_message: ' \t\n ' }]]) test(locale + ' ' + name + '说明只影响提示，不影响进度', t => {
    const h = mount(t, locale, run(value))
    assert.ok(h.hint.includes(missing))
    assert.match(h.hint, /准确流水线/)
    assert.equal(h.steps.length, 3)
  })
  test(locale + ' 直接展示最新运行和触发，不把 Git 提交信息当作标题', t => {
    const h = mount(t, locale, run({ commit_message: 'create 流水线.yml' }))
    assert.equal(h.workflowName(), '准确流水线')
    assert.match(h.hint, /create 流水线.yml/)
    assert.equal(h.cell.replace(h.hint, '').includes('create 流水线.yml'), false)
    assert.doesNotMatch(h.cell, /旧运行不能被选中/)
    assert.match(h.meta, /v1.*12345678/)
    assert.deepEqual(h.steps, locale === 'zh-CN' ? ['触发重新执行', '构建42 秒', '部署20 秒'] : ['TriggerRetry', '构建42s', '部署20s'])
  })
  test(locale + ' 制品运行保留版本和来源，提交说明缺失不冒充无运行', t => {
    const h = mount(t, locale, run({ artifact_id: 'artifact-selected', selected_artifact: { id: 'artifact-selected', name: 'public:artifact', kind: 'oci_image', digest: 'sha256:public' } }))
    assert.ok(h.hint.includes(missing))
    assert.match(h.meta, /public:artifact/)
    assert.match(h.hint, /v1/)
    assert.equal(h.steps.length, 3)
  })
}
