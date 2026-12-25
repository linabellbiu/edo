<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Button, ConfigProvider, Form, FormItem, Input, InputPassword, Modal, Select, theme } from 'ant-design-vue'

type Field = 'department' | 'roles'
type Row = { sequence: number; at_ms: number; kind: string; field?: Field; open?: boolean; requested?: boolean; event?: KeyboardEvent; prevented_at_record?: boolean; target_id?: string }
const variant = new URLSearchParams(location.search).get('lifecycle') || 'retained'
if (!['retained', 'destroyed'].includes(variant)) throw new Error('公开夹具模式无效')
const lifecycleProps = variant === 'destroyed' ? { destroyOnClose: true } : {}
const dark = ref(false), userFormOpen = ref(false)
const userSelectOpen = reactive({ department: false, roles: false })
const authorizationReady = ref(true), auth = { user: { is_superuser: true, department_id: 'department-public' } }
const userForm = reactive({ username: '', nickname: '', password: '', department_id: 'department-public', role_ids: [] as string[] })
const departmentOptions = [{ value: 'department-public', label: '默认部门（合成）' }]
const roleOptions = [
  { value: 'project-admin', label: '项目管理员', disabled: true },
  { value: 'project-developer', label: '项目开发者', disabled: true },
  { value: 'project-reader', label: '项目只读', disabled: true },
  { value: 'role-a', label: '验收空角色 A' },
  { value: 'role-b', label: '验收空角色 B' },
]
const antTheme = computed(() => ({
  token: { colorPrimary: '#4f6ef7', borderRadius: 6, borderRadiusLG: 8, colorBgLayout: dark.value ? '#0f1014' : '#f5f6f8', colorBgContainer: dark.value ? '#17181d' : '#ffffff', colorBorderSecondary: dark.value ? '#292b33' : '#e9eaee' },
  algorithm: dark.value ? theme.darkAlgorithm : theme.defaultAlgorithm,
}))
watch(dark, value => { document.documentElement.dataset.theme = value ? 'dark' : 'light'; document.documentElement.style.colorScheme = value ? 'dark' : 'light' }, { immediate: true })
const began = performance.now(), rows: Row[] = []
const traceCapacity = 128, keyCapacity = 12
const causalCapacity = 24, causalRows: Row[] = []
let causalTrigger: Row | undefined
const kindCounts: Record<string, number> = Object.fromEntries([
  'launch', 'modal-or-actor-change', 'dropdown-visible-change', 'visible-handler-return',
  'dom-key-down-capture', 'input-key-down', 'input-handler-return', 'theme-change',
  'modal-after-close', 'synthetic-submit-not-business', 'unregistered',
].map(kind => [kind, 0]))
const keyRows: Record<'Enter' | 'Escape', Row[]> = { Enter: [], Escape: [] }
const pendingInput: Partial<Record<Field, KeyboardEvent>> = {}
let sequence = 0, dropped = 0, cursor = 0
const sampled = ref<Array<Record<string, unknown>>>([]), sampledDropped = ref(0)
function record(kind: string, field?: Field, detail: Partial<Row> = {}) {
  const event = detail.event ?? (kind === 'input-handler-return' && field ? pendingInput[field] : undefined)
  if (kind === 'input-key-down' && field) pendingInput[field] = detail.event
  if (kind === 'input-handler-return' && field) delete pendingInput[field]
  const row: Row = { sequence: ++sequence, at_ms: Math.round(performance.now() - began), kind, field, ...(event ? { event } : {}), ...detail }
  if (causalTrigger && causalRows.length < causalCapacity) causalRows.push(row)
  if (!causalTrigger && dark.value && field === 'roles' && kind === 'input-handler-return' && event?.key === 'Escape' && event.isTrusted === true) causalTrigger = row
  const countKind = Object.prototype.hasOwnProperty.call(kindCounts, kind) ? kind : 'unregistered'
  kindCounts[countKind] = Math.min(1000000, kindCounts[countKind] + 1)
  if (rows.length < traceCapacity) rows.push(row)
  else { rows[cursor] = row; dropped = Math.min(1000000, dropped + 1) }
  cursor = (cursor + 1) % traceCapacity
  if (event?.key === 'Enter' || event?.key === 'Escape') {
    const kept = keyRows[event.key]
    if (kept.length === keyCapacity) kept.shift()
    kept.push(row)
  }
}
// 控制逻辑照当前 AccessView；记录器不驱动响应式渲染，不调用库内 ref 或状态。
function changeUserSelectOpen(field: Field, open: boolean) {
  userSelectOpen[field] = Boolean(open && userFormOpen.value && authorizationReady.value && (field !== 'department' || auth.user?.is_superuser))
}
function userSelectKeydown(field: Field, event: KeyboardEvent) {
  if (event.key === 'Escape' && userSelectOpen[field]) {
    event.stopPropagation()
    event.preventDefault()
    userSelectOpen[field] = false
  }
}
watch([userFormOpen, () => auth.user?.is_superuser], ([open, superuser]) => {
  if (!open) userSelectOpen.department = userSelectOpen.roles = false
  else if (!superuser) userSelectOpen.department = false
  record('modal-or-actor-change', undefined, { open })
}, { flush: 'sync' })
function visible(field: Field, open: boolean) {
  record('dropdown-visible-change', field, { requested: open, open: userSelectOpen[field] })
  changeUserSelectOpen(field, open)
  record('visible-handler-return', field, { open: userSelectOpen[field] })
}
function inputKey(field: Field, event: KeyboardEvent) {
  record('input-key-down', field, { event, open: userSelectOpen[field], prevented_at_record: event.defaultPrevented, target_id: (event.target as HTMLElement | null)?.id })
  userSelectKeydown(field, event)
  record('input-handler-return', field, { open: userSelectOpen[field], prevented_at_record: event.defaultPrevented })
}
function capture(event: KeyboardEvent) {
  const id = (event.target as HTMLElement | null)?.id
  const field = id === 'access-user_department_id' ? 'department' : id === 'access-user_role_ids' ? 'roles' : undefined
  if (field) record('dom-key-down-capture', field, { event, prevented_at_record: event.defaultPrevented, target_id: id })
}
function launch() {
  Object.assign(userForm, { username: '', nickname: '', password: '', department_id: 'department-public', role_ids: [] })
  record('launch')
  userFormOpen.value = true
}
function switchTheme() { dark.value = !dark.value; record('theme-change', undefined, { open: dark.value }) }
function readTrace() {
  const keys = new Set(['Escape', 'Enter', 'ArrowDown', 'ArrowUp', 'Tab', 'Backspace'])
  const kept = new Map<number, Row>()
  for (const row of [...rows, ...keyRows.Enter, ...keyRows.Escape, ...causalRows, ...(causalTrigger ? [causalTrigger] : [])]) kept.set(row.sequence, row)
  sampled.value = [{
    sequence: 0, kind: 'sampling-summary', general_capacity: traceCapacity, retained_general: rows.length,
    key_capacity_each: keyCapacity, retained_keys: { Enter: keyRows.Enter.length, Escape: keyRows.Escape.length },
    overwritten_general: dropped, kind_counts: { ...kindCounts },
    causal_window: { capacity: causalCapacity, started: Boolean(causalTrigger), trigger_sequence: causalTrigger?.sequence ?? null, trigger_at_ms: causalTrigger?.at_ms ?? null, retained: causalRows.length, complete: causalRows.length === causalCapacity },
  }, ...[...kept.values()].sort((a, b) => a.sequence - b.sequence).map(({ event, ...row }) => event ? {
    ...row, key: keys.has(event.key) ? event.key : 'other', code: keys.has(event.code) ? event.code : 'other',
    key_code: event.keyCode, which: event.which, is_trusted: event.isTrusted, default_prevented: event.defaultPrevented,
    repeat: event.repeat, composing: event.isComposing, ctrl: event.ctrlKey, alt: event.altKey, shift: event.shiftKey, meta: event.metaKey,
  } : row)]
  sampledDropped.value = dropped
}
function clearTrace() {
  if (!userFormOpen.value) {
    rows.length = 0; keyRows.Enter.length = 0; keyRows.Escape.length = 0
    causalRows.length = 0; causalTrigger = undefined
    sequence = 0; dropped = 0; cursor = 0
    delete pendingInput.department; delete pendingInput.roles
    for (const kind of Object.keys(kindCounts)) kindCounts[kind] = 0
    sampled.value = []; sampledDropped.value = 0
  }
}
</script>

<template>
  <ConfigProvider :theme="antTheme">
    <main class="select-lifecycle-fixture">
      <h1>EDO Select Modal 生命周期对照</h1>
      <p>本地合成夹具 · 无 API / 认证 / 业务写入</p>
      <p>Modal：{{ variant === 'destroyed' ? '公开 destroyOnClose=true' : '原默认保留子树（未传 destroyOnClose）' }}</p>
      <div class="fixture-actions">
        <Button @click="launch">打开创建表单</Button>
        <Button :disabled="userFormOpen" @click="switchTheme">切换{{ dark ? '浅色' : '深色' }}</Button>
        <Button :disabled="userFormOpen" @click="readTrace">读取已结束采样</Button>
        <Button :disabled="userFormOpen" @click="clearTrace">清空采样</Button>
      </div>
      <p aria-label="夹具公开受控状态" :data-department-open="String(userSelectOpen.department)" :data-roles-open="String(userSelectOpen.roles)" :data-modal-open="String(userFormOpen)">
        主题 {{ dark ? 'dark' : 'light' }}；Modal {{ userFormOpen ? '开' : '关' }}；部门 {{ userSelectOpen.department ? '开' : '关' }}；角色 {{ userSelectOpen.roles ? '开' : '关' }}
      </p>
      <ol aria-label="公开回调采样"><li v-for="row in sampled" :key="String(row.sequence)">{{ JSON.stringify(row) }}</li></ol>
      <p>采样丢弃：{{ sampledDropped }}</p>
      <Modal v-model:open="userFormOpen" v-bind="lifecycleProps" wrap-class-name="access-user-modal" title="创建用户" :confirm-loading="false" ok-text="创建" cancel-text="取消" @ok="record('synthetic-submit-not-business')" @after-close="record('modal-after-close')">
        <Form :model="userForm" name="access-user" layout="vertical" @keydown.capture.passive="capture">
          <FormItem name="username" label="用户名" required><Input v-model:value="userForm.username" :maxlength="32" /></FormItem>
          <FormItem name="nickname" label="昵称"><Input v-model:value="userForm.nickname" :maxlength="64" /></FormItem>
          <FormItem name="department_id" label="所属部门" required>
            <Select v-model:value="userForm.department_id" placeholder="请选择部门" :disabled="!auth.user.is_superuser" :options="departmentOptions" :open="userSelectOpen.department" @dropdown-visible-change="(open: boolean) => visible('department', open)" @input-key-down="(event: KeyboardEvent) => inputKey('department', event)" />
            <small class="field-hint">普通管理员只能在自己的部门创建用户。</small>
          </FormItem>
          <FormItem name="password" label="初始密码" required><InputPassword v-model:value="userForm.password" minlength="12" :maxlength="128" /></FormItem>
          <FormItem name="role_ids" label="平台角色">
            <Select v-model:value="userForm.role_ids" mode="multiple" placeholder="可选择多个角色" :options="roleOptions" :open="userSelectOpen.roles" @dropdown-visible-change="(open: boolean) => visible('roles', open)" @input-key-down="(event: KeyboardEvent) => inputKey('roles', event)" />
            <small class="field-hint">平台角色不授予项目业务权限。</small>
          </FormItem>
        </Form>
      </Modal>
    </main>
  </ConfigProvider>
</template>

<style scoped>
.select-lifecycle-fixture{min-height:100dvh;padding:16px;background:var(--edo-bg);color:var(--edo-text)}h1{font-size:18px;margin:0 0 8px}.fixture-actions{display:flex;flex-wrap:wrap;gap:8px;margin:12px 0}p,li{font-size:12px}ol{max-height:40dvh;overflow:auto;padding-left:24px;overflow-wrap:anywhere}.field-hint{display:block;color:var(--edo-muted);font-size:11px}
:global(.access-user-modal .ant-select-selection-placeholder){color:var(--edo-muted)}
:global(.access-user-modal .ant-select-single.ant-select-open .ant-select-selection-item){color:var(--edo-muted)}
:global(.access-user-modal .ant-modal-footer .ant-btn-primary:not(:disabled)){--access-user-action-bg:color-mix(in srgb,var(--edo-primary) 84%,var(--edo-text));color:var(--edo-surface);background:var(--access-user-action-bg);border-color:var(--access-user-action-bg)}
:global(.access-user-modal .ant-modal-footer .ant-btn-primary:not(:disabled):hover){--access-user-action-bg:color-mix(in srgb,var(--edo-primary) 76%,var(--edo-text))}
:global(.access-user-modal .ant-modal-footer .ant-btn-primary:not(:disabled):active){--access-user-action-bg:color-mix(in srgb,var(--edo-primary) 70%,var(--edo-text))}
</style>
