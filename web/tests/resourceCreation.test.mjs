import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const registry = { id:'registry-a', name:'构建仓库', project_id:'project-a', is_active:true, namespace:'images' }

function picker(t, options = {}) {
  const props = vue.reactive({ resource:'image-registries', context:'task-a', ...options })
  const project = vue.ref('project-a'), restricted = vue.ref(false)
  const auth = vue.reactive({
    authorizationReady:true,
    user:{ id:'actor', department_id:'dept', project_id:'project-a', permissions:['image_registry.read','image_registry.create'] },
    canAny(codes) { return codes.some(code => this.user.permissions.includes(code)) },
  })
  const h = componentHarness('../src/components/ResourceCreateButton.vue', {
    props,
    modules:{
      '@/stores/auth': { useAuthStore:()=>auth },
      '@/composables/useApplicationOperationResources': { useApplicationOperationResources:()=>({restricts:()=>restricted.value}) },
    },
    globals:{ localStorage:{getItem:key=>key==='edo.project'?project.value:null} },
  })
  t.after(h.stop)
  return { ...h, props, project, restricted, auth }
}

test('有读写权限可添加推送仓库，成功只回填一次且不传递凭据', t => {
  const { state, events } = picker(t)
  state.create()
  assert.equal(state.open.value, true)
  state.created({ ...registry, credential:'not-for-parent' })
  state.created(registry)
  assert.equal(state.open.value, false)
  assert.equal(events.length, 1)
  assert.equal(events[0].name, 'created')
  assert.deepEqual(JSON.parse(JSON.stringify(events[0].args[0])),registry)
})

test('取消创建后不回填，原有选择由上层保留', t => {
  const { state, events } = picker(t)
  state.create()
  state.close()
  state.created(registry)
  assert.deepEqual(events, [])
})

test('没有创建权限隐藏入口，撤权关闭已开表单', t => {
  const { auth, state, events } = picker(t)
  state.create()
  auth.user.permissions = ['image_registry.read']
  assert.equal(state.allowed.value, false)
  assert.equal(state.open.value, false)
  state.created(registry)
  assert.deepEqual(events, [])
})

test('只读选择器不允许创建', t => {
  const { state } = picker(t, { disabled:true })
  state.create()
  assert.equal(state.allowed.value, false)
  assert.equal(state.open.value, false)
})

test('应用仅能访问已授权资源时不能创建并补入候选', t => {
  const { state, restricted } = picker(t)
  restricted.value = true
  state.create()
  assert.equal(state.allowed.value, false)
  assert.equal(state.open.value, false)
})

test('创建期间切换项目，丢弃旧项目的迟到回执', t => {
  const { state, project, events } = picker(t)
  state.create()
  project.value = 'project-b'
  state.created(registry)
  assert.equal(state.open.value, false)
  assert.deepEqual(events, [])
})

test('切换任务后不把新建仓库选入其他任务', t => {
  const { props, state, events } = picker(t)
  state.create()
  props.context = 'task-b'
  state.created(registry)
  assert.deepEqual(events, [])
})

test('拒绝回填其他项目返回的仓库', t => {
  const { state, events, notifications } = picker(t)
  state.create()
  state.created({ ...registry, project_id:'project-b' })
  assert.deepEqual(events, [])
  assert.equal(notifications.length, 1)
})

test('构建方案使用仓库创建回执，不修改原方案中的其他字段', t => {
  const plan = {kind:'dockerfile',image_registry_id:'previous',context_path:'./server'}
  const h = componentHarness('../src/components/BuildPlanFields.vue', {props:{plan, registries:[], disabled:false}})
  t.after(h.stop)
  h.state.registryCreated(registry)
  assert.deepEqual(h.events.map(event=>event.name),['registry-created','change'])
  assert.deepEqual(h.events[1].args,[{image_registry_id:registry.id}])
  assert.equal(plan.image_registry_id,'previous')
})
