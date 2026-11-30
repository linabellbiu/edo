import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import { Tag } from 'ant-design-vue'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const descriptor = parse(readFileSync(new URL('../src/views/OrganizationView.vue', import.meta.url), 'utf8')).descriptor
const roleDivs = []
function visit(node) {
  if (node.tag === 'div' && node.props.some(prop => prop.type === 6 && prop.name === 'class' && prop.value?.content === 'directory-role-tags')) roleDivs.push(node)
  for (const child of node.children || []) visit(child)
}
visit(descriptor.template.ast)
assert.equal(roleDivs.length, 1, '只编译 OrganizationView 成员角色列的真实分支')
const roleBranch = roleDivs[0].loc.source.replace(/v-else-if="column\.key==='roles'"/, '')
const template = compileTemplate({ source: `<div><section v-for="record in filteredMembers" :key="record.id">${roleBranch}</section></div>`, filename: 'OrganizationView.vue', id: 'org-role-names', compilerOptions: { expressionPlugins: ['typescript'] } })
assert.deepEqual(template.errors, [])
const rendered = { exports: {} }
new Function('require', 'exports', ts.transpileModule(template.code, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText)(name => { assert.equal(name, 'vue'); return vue }, rendered.exports)

const user = (id, roleIDs, roleNames = {}) => ({ id, username: id, nickname: '成员', department_id: 'department-a', department_name: '研发', is_superuser: false, is_active: true, role_ids: roleIDs, role_names: roleNames, permission_overrides: { allow: [], deny: [] }, effective_permissions: [] })
function harness(t, items) {
  const h = componentHarness('../src/views/OrganizationView.vue', {
    codes: ['user.read'],
    modules: { 'vue-i18n': { useI18n: () => ({ t: key => key === 'workspace.unknownRole' ? '未知角色' : key }) } },
    api: { get: async path => { assert.equal(path, '/users'); return { data: { users: items } } } },
  })
  t.after(h.stop)
  return h
}
async function actualRoles(h) {
  const app = vue.createSSRApp({ setup: () => ({ ...h.state, t: key => key === 'workspace.unknownRole' ? '未知角色' : key }), render: rendered.exports.render })
  app.component('a-tag', Tag)
  return renderToString(app)
}

test('只读用户使用绑定名称渲染真实角色标签，不读取完整角色及权限目录', async t => {
  const id = 'ef6f94cd-67f3-4a54-b508-07a34b4833e6'
  const h = harness(t, [user('member', [id], { [id]: '发布审核员' })])
  await h.state.load()
  assert.deepEqual(h.requests.map(item => item.path), ['/users'])
  assert.deepEqual(h.state.roles.value, [])
  const html = await actualRoles(h)
  assert.match(html, /发布审核员/)
  assert.doesNotMatch(html, new RegExp(id))
  assert.equal(h.state.canManageUserAccess(h.state.members.value[0]), false)
  assert.deepEqual(h.state.delegableRoleOptions.value, [])
})

test('角色搜索和筛选只使用当前可见用户的绑定名称，缺失名称不回显 UUID', async t => {
  const h = harness(t, [user('first', ['r1'], { r1: '发布审核员', unbound: '不能展示' }), user('second', ['r2'], { r2: '研发成员' }), user('missing', ['r3'])])
  await h.state.load()
  assert.deepEqual(h.state.userRoleOptions.value, [{ value: 'r1', label: '发布审核员' }, { value: 'r2', label: '研发成员' }, { value: 'r3', label: '未知角色' }])
  h.state.memberQuery.value = '审核'
  assert.deepEqual(h.state.filteredMembers.value.map(item => item.id), ['first'])
  h.state.userRoleID.value = 'r2'
  assert.equal(h.state.filteredMembers.value.length, 0)
  h.state.memberQuery.value = ''
  assert.deepEqual(h.state.filteredMembers.value.map(item => item.id), ['second'])
  h.state.userRoleID.value = 'r3'
  const html = await actualRoles(h)
  assert.match(html, /未知角色/)
  assert.doesNotMatch(html, /r3|不能展示/)
})

test('列表刷新同步更新名称和筛选选项，名称摘要不作为可委派权限来源', async t => {
  const h = harness(t, [user('first', ['r1'], { r1: '旧名称' }), user('second', ['r1'], { r1: '旧名称' })])
  await h.state.load()
  assert.deepEqual(h.state.userRoleOptions.value, [{ value: 'r1', label: '旧名称' }])
  assert.match(await actualRoles(h), /旧名称/)
  h.state.members.value = [user('first', ['r1'], { r1: '新名称' })]
  h.state.memberQuery.value = '新名称'
  assert.equal(h.state.filteredMembers.value.length, 1)
  assert.deepEqual(h.state.userRoleOptions.value, [{ value: 'r1', label: '新名称' }])
  h.auth.permissions.add('user.update')
  assert.equal(h.state.canManageUserAccess(h.state.members.value[0]), false)
  assert.deepEqual(h.state.delegableRoleOptions.value, [])
  h.state.members.value = []
  assert.deepEqual(h.state.userRoleOptions.value, [])
})
