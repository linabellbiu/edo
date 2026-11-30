import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import { Button, Form, FormItem, Input, Select, Textarea } from 'ant-design-vue'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const descriptor = parse(readFileSync(new URL('../src/views/OrganizationView.vue', import.meta.url), 'utf8')).descriptor
const drawers = []
function visit(node) {
  if (node.tag === 'a-drawer' && node.props.some(prop => prop.type === 7 && prop.name === 'model' && prop.exp?.content === 'departmentOpen')) drawers.push(node)
  for (const child of node.children || []) visit(child)
}
visit(descriptor.template.ast)
assert.equal(drawers.length, 1, '只编译 OrganizationView 部门创建和编辑共用的真实抽屉分支')
const template = compileTemplate({ source: drawers[0].loc.source, filename: 'OrganizationView.vue', id: 'org-department-a11y', compilerOptions: { expressionPlugins: ['typescript'] } })
assert.deepEqual(template.errors, [])
const rendered = { exports: {} }
new Function('require', 'exports', ts.transpileModule(template.code, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText)(name => { assert.equal(name, 'vue'); return vue }, rendered.exports)
const drawer = { props: ['open'], inheritAttrs: false, setup: (props, { slots }) => () => props.open ? vue.h('section', [slots.default?.(), slots.footer?.()]) : null }

function harness(t, api = {}) {
  const auth = vue.reactive({
    user: { id: 'operator', department_id: 'department-a', is_superuser: true, permissions: ['department.read', 'department.create', 'department.update'] },
    permissions: new Set(['department.read', 'department.create', 'department.update']),
    authorizationState: 'ready',
    canAny: () => true,
  })
  const h = componentHarness('../src/views/OrganizationView.vue', { api, modules: { '@/stores/auth': { useAuthStore: () => auth } } })
  t.after(h.stop)
  h.state.edit()
  return { ...h, auth }
}
async function actualForm(h, warnings = [], textareaProps) {
  const app = vue.createSSRApp({ setup: () => ({ ...h.state }), render: rendered.exports.render })
  app.config.warnHandler = value => warnings.push(value)
  const textarea = textareaProps ? { inheritAttrs: false, setup: (_props, { attrs }) => () => { textareaProps.push({ maxlength: attrs.maxlength, rows: attrs.rows }); return vue.h(Textarea, attrs) } } : Textarea
  for (const [name, component] of Object.entries({ 'a-drawer': drawer, 'a-button': Button, 'a-form': Form, 'a-form-item': FormItem, 'a-input': Input, 'a-select': Select, 'a-textarea': textarea })) app.component(name, component)
  return renderToString(app)
}
const attributes = tag => Object.fromEntries([...tag.matchAll(/([\w:-]+)(?:="([^"]*)")?/g)].map(([, key, value]) => [key, value ?? '']))
const controls = html => [...html.matchAll(/<(?:input|textarea)\b[^>]*>/g)].map(([tag]) => attributes(tag))
const draft = { name: '公开测试部门', description: '公开测试说明', parent_id: 'parent-public' }

for (const editing of [false, true]) test(`部门${editing ? '编辑' : '创建'}的真实 Ant 标签各自关联唯一输入，保留已有草稿`, async t => {
  const h = harness(t)
  if (editing) h.state.edit({ id: 'department-public', ...draft })
  else Object.assign(h.state.form, draft)
  const html = await actualForm(h), fields = controls(html)
  const labels = [...html.matchAll(/<label\b([^>]*)>([\s\S]*?)<\/label>/g)].map(([, attrs, text]) => ({ ...attributes(attrs), text: text.replace(/<[^>]+>/g, '').trim() }))
  assert.deepEqual(labels.map(label => label.for), ['org-department_name', 'org-department_parent_id', 'org-department_description'])
  assert.equal(fields.length, 3)
  assert.equal(new Set(fields.map(field => field.id)).size, 3)
  for (const label of labels) assert.equal(fields.filter(field => field.id === label.for).length, 1)
  assert.equal(h.state.form.name, draft.name)
  assert.equal(h.state.form.description, draft.description)
  assert.equal(h.state.form.parent_id, draft.parent_id)
  assert.equal(h.state.form.id, editing ? 'department-public' : '')
})

test('部门真实 Ant 输入使用数字 maxlength，名称64和说明255保持不变且不发类型告警', async t => {
  const h = harness(t), warnings = [], textareaProps = [], fields = controls(await actualForm(h, warnings, textareaProps))
  assert.deepEqual(warnings, [])
  assert.equal(fields.find(field => field.id === 'org-department_name').maxlength, '64')
  assert.deepEqual(textareaProps, [{ maxlength: 255, rows: 3 }])
  assert.equal(fields.find(field => field.id === 'org-department_description').rows, '3')
})

for (const editing of [false, true]) test(`部门${editing ? '编辑' : '创建'}语义修复保留请求字段及 parent_id，失败保稿、成功关闭`, async t => {
  for (const failed of [true, false]) {
    const method = editing ? 'put' : 'post', calls = []
    const h = harness(t, { [method]: async (path, body) => { calls.push({ path, body: { ...body } }); if (failed) throw new Error('公开测试失败'); return { data: { department: { id: editing ? 'department-public' : 'created', ...body } } } } })
    if (editing) h.state.edit({ id: 'department-public', ...draft })
    else Object.assign(h.state.form, draft)
    await h.state.saveDepartment()
    assert.deepEqual(calls, [{ path: editing ? '/departments/department-public' : '/departments', body: { id: editing ? 'department-public' : '', ...draft } }])
    assert.equal(h.state.departmentOpen.value, failed)
    assert.equal(h.state.saving.value, false)
  }
})

test('空名称及授权状态未知时不提交部门请求，不因标签修复放宽原守卫', async t => {
  const calls = [], h = harness(t, { post: async (path, body) => { calls.push({ path, body }); return { data: {} } } })
  h.state.form.name = '   '
  await h.state.saveDepartment()
  assert.equal(calls.length, 0)
  Object.assign(h.state.form, draft)
  h.auth.authorizationState = 'checking'
  await vue.nextTick()
  await h.state.saveDepartment()
  assert.equal(calls.length, 0)
})
