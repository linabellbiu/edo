<script setup lang="ts" generic="I extends { workflow_id?: string }, W extends { bindings: { id: string; name: string }[]; attempt?: I }">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { isAxiosError } from 'axios'
import { Pencil, Plus, Trash2 } from 'lucide-vue-next'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import type { Workflow } from '@/types/pipeline'
import PageToolbar from './PageToolbar.vue'

interface Environment { name: string; workflow_ids: string[] }
interface Settings { revision: number; environments: Environment[] }
const props = defineProps<{
  applicationID: string
  projectID: string
  workflows: Workflow[]
  editable: boolean
  instances: I[]
  waiting: W[]
  history: I[]
  ready: boolean
}>()
const { t, locale } = useI18n()
const settings = ref<Settings>()
const loading = ref(false), saving = ref(false), error = ref(''), stale = ref(false)
const selected = ref<string | number>(''), original = ref(''), editor = ref<'create' | 'edit' | 'remove'>()
const name = ref(''), chosen = ref<string[]>([])
const environments = computed(() => settings.value?.environments ?? [])
const assigned = computed(() => new Map(environments.value.flatMap(env => env.workflow_ids.map(id => [id, env.name] as const))))
// 空字符串表示全部，使用数字区分未分配和同名自定义环境。
const unassigned = -1
const environmentFor = (id?: string) => assigned.value.get(id ?? '') ?? unassigned
const environmentName = (id?: string) => environments.value.length ? assigned.value.get(id ?? '') || t('instanceEnvironments.unassigned') : ''
// 环境名保留用户原文，切换界面语言时预设环境保持相同配色。
function environmentTone(id?: string) {
  const name = assigned.value.get(id ?? '')?.toLowerCase()
  if (!name) return 'unassigned'
  if (['生产', 'production', 'prod'].includes(name)) return 'production'
  if (['测试', 'test'].includes(name)) return 'test'
  if (['开发', 'development', 'dev'].includes(name)) return 'development'
  return 'custom'
}
const active = computed(() => environments.value.find(env => env.name === selected.value))
const filters = computed(() => {
  const counts = new Map<string | number, number>()
  for (const row of props.instances) {
    const key = environmentFor(row.workflow_id)
    counts.set(key, (counts.get(key) ?? 0) + 1)
  }
  const item = (value: string | number, label: string, count = counts.get(value) ?? 0) => ({
    value, label: label + ' (' + (props.ready ? count : '—') + ')',
  })
  return [
    item('', t('instanceEnvironments.all'), props.instances.length),
    ...environments.value.map(env => item(env.name, env.name)),
    item(unassigned, t('instanceEnvironments.unassigned')),
  ]
})
const matches = (id?: string) => !selected.value || environmentFor(id) === selected.value
defineExpose({ matches, selected })
const instances = computed(() => props.instances.filter(item => matches(item.workflow_id)))
const history = computed(() => props.history.filter(item => matches(item.workflow_id)))
const waiting = computed(() => props.waiting.flatMap(item => {
  // 一个待部署目标可由多条流水线引用。只展示当前筛选范围内的任务和实际尝试。
  const bindings = item.bindings.filter(binding => matches(binding.id))
  if (!bindings.length) return []
  return [{ ...item, bindings, attempt: matches(item.attempt?.workflow_id) ? item.attempt : undefined }]
}))
const options = computed(() => {
  const candidates = props.workflows.filter(flow => flow.id &&
    (!flow.application_id || flow.application_id === props.applicationID) &&
    (!flow.project_id || flow.project_id === props.projectID) &&
    flow.stages?.some(stage => stage.tasks?.some(task => task.type === 'deploy' && !task.disabled)))
  const counts = new Map<string, number>()
  const entries = candidates.map(flow => {
    const label = [flow.name || flow.workflow_template?.name || flow.id, flow.source?.config.branch].filter(Boolean).join(' / ')
    counts.set(label, (counts.get(label) || 0) + 1)
    return { value: flow.id, label }
  })
  return entries.map(({ value, label }) => ({
    value, label: [label, (counts.get(label) || 0) > 1 ? value.slice(0, 8) : '', assigned.value.get(value)].filter(Boolean).join(' / '),
  }))
})
const presets = computed(() => ['production', 'test', 'development'].map(key => t('instanceEnvironments.' + key)))
const transfers = computed(() => environments.value.filter(env => env.name !== original.value &&
  env.workflow_ids.some(id => chosen.value.includes(id))).map(env => env.name))
const invalid = computed(() => {
  if (editor.value === 'remove') return ''
  const value = name.value.trim()
  if (!value || [...value].length > 32 || /\p{Cc}/u.test(value)) return t('instanceEnvironments.invalid')
  if (environments.value.some(env => env.name !== original.value && env.name.toLowerCase() === value.toLowerCase())) return t('instanceEnvironments.duplicate')
  if (chosen.value.some(id => !options.value.some(option => option.value === id))) return t('instanceEnvironments.changed')
  return ''
})
const allowCreate = computed(() => environments.value.length < 32)
const endpoint = computed(() => '/applications/' + encodeURIComponent(props.applicationID) + '/instance-environments')
const headers = () => ({ 'X-EDO-Project-ID': props.projectID })
let request: AbortController | undefined

async function load(background = false) {
  if (saving.value) return
  request?.abort()
  const controller = request = new AbortController()
  loading.value = !background
  if (!background) error.value = ''
  try {
    const { data } = await client.get<Settings>(endpoint.value, { headers: headers(), signal: controller.signal })
    if (controller.signal.aborted) return
    settings.value = data
    error.value = ''
    if (!active.value && (selected.value !== unassigned || !environments.value.length)) selected.value = ''
    stale.value = false
    editor.value = undefined
  } catch (reason) {
    if (!controller.signal.aborted) error.value = apiErrorMessage(reason)
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

function open(mode: 'create' | 'edit' | 'remove') {
  if (!props.editable || !settings.value || loading.value || saving.value || stale.value) return
  const env = mode === 'create' ? undefined : active.value
  if (mode === 'create' ? !allowCreate.value : !env) return
  request?.abort()
  original.value = name.value = env?.name ?? ''
  chosen.value = [...(env?.workflow_ids ?? [])]
  editor.value = mode
  error.value = ''
}

async function save() {
  if (!props.editable || !editor.value || !settings.value || saving.value || stale.value || loading.value || invalid.value) return
  const next = { name: name.value.trim(), workflow_ids: [...chosen.value] }
  const remove = editor.value === 'remove'
  const updated = environments.value.flatMap(env => {
    if (env.name === original.value) return remove ? [] : [next]
    if (remove) return [env]
    return [{ ...env, workflow_ids: env.workflow_ids.filter(id => !chosen.value.includes(id)) }]
  })
  if (editor.value === 'create') updated.push(next)
  const controller = request = new AbortController()
  saving.value = true
  error.value = ''
  try {
    const { data } = await client.put<Settings>(endpoint.value, { revision: settings.value.revision, environments: updated },
      { headers: headers(), signal: controller.signal })
    if (controller.signal.aborted) return
    settings.value = data
    selected.value = remove ? '' : next.name
    editor.value = undefined
    message.success(t('instanceEnvironments.saved'))
  } catch (reason) {
    if (controller.signal.aborted) return
    error.value = apiErrorMessage(reason)
    stale.value = isMutationAcknowledged(reason) || (isAxiosError(reason) && reason.response?.status === 409)
  } finally {
    if (!controller.signal.aborted) saving.value = false
  }
}

watch(() => [props.projectID, props.applicationID], () => {
  request?.abort()
  settings.value = undefined
  editor.value = undefined
  selected.value = ''
  saving.value = stale.value = false
  void load()
}, { immediate: true })
watch(() => props.editable, editable => { if (!editable) editor.value = undefined })
// 刷新应用时同步其他成员的分组变更，编辑期间则使用打开时的版本检测冲突。
watch(() => props.workflows, () => {
  if (settings.value && !editor.value && !saving.value && !stale.value && !loading.value) void load(true)
})
onBeforeUnmount(() => request?.abort())
</script>

<template>
  <PageToolbar v-if="editable || environments.length || error" class="instance-environments">
    <template #filters>
      <a-segmented v-if="environments.length" v-model:value="selected" :options="filters" size="small"
        :aria-label="t('instanceEnvironments.filter')" />
      <span v-else-if="!error" class="environment-label">{{ t('instanceEnvironments.filter') }}</span>
      <span v-if="error && !editor" class="environment-error" role="alert">{{ error }}</span>
      <a-button v-if="(error || stale) && !editor" size="small" :loading="loading" @click="load()">{{ t('instanceEnvironments.retry') }}</a-button>
    </template>
    <template v-if="editable" #default>
      <a-button v-if="active" size="small" :disabled="loading || stale" @click="open('edit')">
        <Pencil :size="13" aria-hidden="true" />{{ t('instanceEnvironments.edit') }}
      </a-button>
      <a-button size="small" :disabled="!settings || stale || loading || !allowCreate" :title="allowCreate ? '' : t('instanceEnvironments.limit')" @click="open('create')">
        <Plus :size="14" aria-hidden="true" />{{ t('instanceEnvironments.create') }}
      </a-button>
    </template>
  </PageToolbar>
  <slot :instances="instances" :history="history" :waiting="waiting" :environmentName="environmentName" :environmentTone="environmentTone" />
  <a-modal :open="!!editor" :width="500" :title="t('instanceEnvironments.' + (editor || 'create'))"
    :closable="!saving" :keyboard="!saving" :mask-closable="false" @cancel="editor = undefined">
    <p v-if="editor === 'remove'">{{ t('instanceEnvironments.removeConfirm', { name: original }) }}</p>
    <a-form v-else layout="vertical" :disabled="saving || loading || stale">
      <a-form-item :label="t('instanceEnvironments.name')" required :help="name && invalid"
        :validate-status="name && invalid ? 'error' : undefined">
        <a-input v-model:value="name" :aria-label="t('instanceEnvironments.name')" :placeholder="t('instanceEnvironments.placeholder')" />
        <div class="presets">
          <a-button v-for="preset in presets" :key="preset" size="small" @click="name = preset">{{ preset }}</a-button>
        </div>
      </a-form-item>
      <a-form-item :label="t('instanceEnvironments.workflows')">
        <a-select v-model:value="chosen" mode="multiple" show-search option-filter-prop="label" :options="options"
          :placeholder="t('instanceEnvironments.choose')" :aria-label="t('instanceEnvironments.workflows')" :not-found-content="t('instanceEnvironments.empty')" />
      </a-form-item>
      <p class="environment-label">{{ t('instanceEnvironments.independent') }}</p>
      <p v-if="transfers.length">{{ t('instanceEnvironments.transfer', { names: transfers.join(locale === 'zh-CN' ? '、' : ', ') }) }}</p>
    </a-form>
    <p v-if="error" class="environment-error" role="alert">{{ error }}</p>
    <template #footer>
      <div class="editor-actions">
        <a-button v-if="editor === 'edit'" size="small" danger type="text" :disabled="loading || saving || stale" @click="open('remove')">
          <Trash2 :size="14" aria-hidden="true" />{{ t('instanceEnvironments.remove') }}
        </a-button>
        <div class="submit-actions">
          <a-button :disabled="saving" @click="editor = undefined">{{ t('instanceEnvironments.cancel') }}</a-button>
          <a-button v-if="stale" :loading="loading" @click="load()">{{ t('instanceEnvironments.retry') }}</a-button>
          <a-button v-else type="primary" :danger="editor === 'remove'" :disabled="!!invalid || loading" :loading="saving" @click="save">
            {{ t(editor === 'remove' ? 'instanceEnvironments.remove' : 'instanceEnvironments.save') }}
          </a-button>
        </div>
      </div>
    </template>
  </a-modal>
</template>

<style scoped>
.instance-environments { margin:0; border:0; border-bottom:1px solid var(--edo-border); border-radius:0; gap:6px 12px }
.instance-environments :deep(.ant-segmented) { max-width:100%; overflow-x:auto }
.environment-label { color:var(--edo-muted); font-size:12px }
.environment-error { color:var(--apps-danger, #b42318); overflow-wrap:anywhere }
:global([data-theme='dark'] .environment-error) { color:#ff8490 }
.presets, .editor-actions { display:flex; align-items:center; gap:8px; flex-wrap:wrap }
.presets { margin-top:6px }
.editor-actions { justify-content:flex-end }
.submit-actions { display:flex; gap:8px; align-items:center }
.submit-actions :deep(.ant-btn + .ant-btn) { margin-inline-start:0 }
.editor-actions .ant-btn-text { margin-inline-end:auto }
</style>
