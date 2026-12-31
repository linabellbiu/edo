<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { RefreshCw, Search } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { defaultMinimumKbps, listBandwidthHosts, type BandwidthHost, type BandwidthPool } from '@/api/hostBandwidth'
import { apiErrorMessage } from '@/api/resources'
import EdoPagination from '@/components/EdoPagination.vue'
import PageToolbar from '@/components/PageToolbar.vue'
import { pageRows } from '@/utils/pagination'
import { useResourceList } from '@/utils/resourceList'

const props = defineProps<{
  pool: BandwidthPool
  enabling?: boolean
  groups?: { id: string; name: string; hostIds: string[] }[]
  busy: boolean
  disabled: boolean
  error?: string
}>()
const emit = defineEmits<{ add: [ids: string[]]; cancel: [] }>()
const { t } = useI18n()
const text = (key: string) => t(`hostBandwidth.${key}`)
const hosts = shallowRef<BandwidthHost[]>([])
const query = ref(''), group = ref('')
const selected = ref(new Set<string>())
const reading = ref(false), readError = ref(''), selectionError = ref('')
const pending = computed(() => props.busy || props.disabled || reading.value)
const locked = computed(() => pending.value || !!readError.value)
let request: AbortController | undefined

async function refresh() {
  if (pending.value) return
  const controller = new AbortController()
  request = controller
  reading.value = true
  readError.value = selectionError.value = ''
  try {
    const rows = await listBandwidthHosts(controller.signal)
    if (!controller.signal.aborted) hosts.value = rows
  } catch (error) {
    if (!controller.signal.aborted) readError.value = apiErrorMessage(error)
  } finally {
    if (!controller.signal.aborted) reading.value = false
  }
}
onScopeDispose(() => request?.abort())
void refresh()

// 主机组只过滤目录。可选资格以带宽专属目录和目标带宽的最新成员为准。
const available = computed(() => {
  const members = new Set(props.pool.members.map(m => m.host_id))
  return new Set(hosts.value.filter(h => !h.primary_id && !members.has(h.id)).map(h => h.id))
})
watch(available, ids => {
  for (const id of selected.value) {
    if (ids.has(id)) continue
    selected.value.delete(id)
    selectionError.value = text('selectionChanged')
  }
}, { flush: 'sync' })
const groupOptions = computed(() => [
  { label: text('allGroups'), value: '' },
  ...(props.groups ?? []).map(g => ({ label: g.name, value: g.id })),
])
watch(groupOptions, options => {
  if (!options.some(o => o.value === group.value)) group.value = ''
})
const filtered = computed(() => {
  const search = query.value.trim().toLocaleLowerCase()
  const scope = group.value ? new Set(props.groups?.find(g => g.id === group.value)?.hostIds) : undefined
  return hosts.value.filter(h => (!scope || scope.has(h.id)) &&
    (!search || h.name.toLocaleLowerCase().includes(search) || h.address?.toLocaleLowerCase().includes(search)))
})
const { pagination, changePage } = useResourceList(() => filtered.value, undefined, 'host-bandwidth-assignment')
const page = computed(() => pageRows(filtered.value, pagination.value))
const matches = computed(() => filtered.value.filter(h => available.value.has(h.id)))
const selectablePage = computed(() => page.value.filter(h => available.value.has(h.id)))
const checkedPage = computed(() => selectablePage.value.filter(h => selected.value.has(h.id)).length)
const list = ref<HTMLElement>()
watch([query, group], () => changePage({ current: 1 }))
watch([pagination, filtered], () => { if (list.value) list.value.scrollTop = 0 })

const minimumUsed = computed(() => props.pool.members.reduce((sum, m) =>
  m.priority ? sum : sum + (m.min_kbps ?? defaultMinimumKbps), 0))
function capacityError(count: number) {
  const { members, mode, total_mbps } = props.pool
  if (members.length + count > 500) return text('poolLimitExceeded')
  if (mode === 'dynamic' && minimumUsed.value + count * defaultMinimumKbps > total_mbps * 1000) return text('insufficient')
  return ''
}
const limit = computed(() => capacityError(selected.value.size))
const canAdd = computed(() => !locked.value && selected.value.size > 0 && !limit.value)
function select(rows: BandwidthHost[], checked: boolean) {
  if (locked.value) return
  const next = new Set(selected.value)
  for (const h of rows) {
    if (!available.value.has(h.id)) continue
    if (checked) next.add(h.id)
    else next.delete(h.id)
  }
  selectionError.value = checked ? capacityError(next.size) : ''
  if (!selectionError.value) selected.value = next
}
function clear() {
  if (locked.value) return
  selected.value.clear()
  selectionError.value = ''
}
function add() {
  if (canAdd.value) emit('add', [...selected.value])
}
function cancel() {
  if (!props.busy) emit('cancel')
}
</script>

<template>
  <a-modal :open="true" :width="660" centered :closable="!busy" :keyboard="!busy" :mask-closable="false" @cancel="cancel">
    <template #title>
      <span class="edo-meta picker-title">{{ text('goAssign') }} <span class="edo-tag" :title="pool.name">{{ pool.name }}</span></span>
    </template>
    <section class="picker" data-kit-id="host-bandwidth-hosts" :aria-busy="reading">
      <PageToolbar class="picker-toolbar">
        <template #filters>
          <a-input v-model:value="query" class="search" allow-clear :placeholder="text('search')" :aria-label="text('search')" :disabled="busy">
            <template #prefix><Search :size="15" aria-hidden="true" /></template>
          </a-input>
          <a-select v-if="groups?.length" v-model:value="group" class="groups" :options="groupOptions" :disabled="busy"
            show-search option-filter-prop="label" :aria-label="text('allGroups')" />
        </template>
        <a-button :aria-label="text('refreshHosts')" :title="text('refreshHosts')" :disabled="pending"
          :class="{ 'is-busy': reading }" :aria-busy="reading" @click="refresh">
          <template #icon><RefreshCw :size="15" aria-hidden="true" /></template>
        </a-button>
      </PageToolbar>
      <div class="selection">
        <a-checkbox :checked="!!checkedPage && checkedPage === selectablePage.length" :disabled="locked || !selectablePage.length"
          :indeterminate="!!checkedPage && checkedPage < selectablePage.length" @change="select(selectablePage, checkedPage !== selectablePage.length)">
          {{ text('selectPage') }}
        </a-checkbox>
        <a-button type="link" size="small" :disabled="locked || !matches.length" @click="select(matches, true)">
          {{ t('hostBandwidth.selectFiltered', { count: matches.length }) }}
        </a-button>
        <strong aria-live="polite">{{ t('hostBandwidth.selectedCount', { count: selected.size }) }}</strong>
        <a-button type="link" size="small" :disabled="locked || !selected.size" @click="clear">{{ text('clearSelection') }}</a-button>
      </div>
      <div ref="list" class="host-list">
        <a-empty v-if="!reading && !readError && !page.length" />
        <a-checkbox v-for="h in page" :key="h.id" class="host" :checked="selected.has(h.id)" :disabled="locked || !available.has(h.id)"
          :aria-label="t('hostBandwidth.selectHost', { name: h.name })" @change="select([h], !selected.has(h.id))">
          <span class="details">
            <strong>{{ h.name }}</strong>
            <span class="address">{{ h.address || '—' }}</span>
            <span class="edo-tag">{{ text('transport.' + h.transport) }}</span>
            <span v-if="!available.has(h.id)" class="occupied">{{ text('occupied') }}</span>
          </span>
        </a-checkbox>
      </div>
      <EdoPagination :current="pagination.current" :page-size="pagination.pageSize" :total="filtered.length" :disabled="pending"
        @change="(current, pageSize) => changePage({ current, pageSize })" />
      <div v-if="readError || error || selectionError || limit" role="alert" class="error">
        {{ readError || selectionError || limit || error }}
        <a-button v-if="readError" size="small" :disabled="pending" @click="refresh">{{ text('retry') }}</a-button>
      </div>
      <div class="impact">{{ text('assignmentNote.' + (enabling ? 'draft' : pool.mode)) }}</div>
    </section>
    <template #footer>
      <a-button :disabled="busy" @click="cancel">{{ text('cancel') }}</a-button>
      <a-button data-kit-id="host-bandwidth-assign" type="primary" :loading="busy" :disabled="!canAdd" @click="add">
        {{ t('hostBandwidth.assignSelected', { count: selected.size }) }}
      </a-button>
    </template>
  </a-modal>
</template>

<style scoped>
.picker-title { max-width: calc(100% - 32px); }
.picker-title .edo-tag { min-width: 0; display: inline-block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.picker { color: var(--edo-text); max-height: calc(100dvh - 180px); overflow: auto; }
.picker-toolbar { border: 0; margin: 0 0 10px; padding: 0; min-height: 0; gap: 8px; }
.search { flex: 1 1 190px; min-width: 0; }
.groups { flex: 1 1 135px; max-width: 100%; min-width: 0; }
.selection, .details, .error { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 10px; font-size: 13px; }
.selection { padding: 7px 10px; background: var(--edo-surface-soft); border-radius: 6px 6px 0 0; }
.selection strong { margin-inline-start: auto; }
.host-list { max-height: min(420px, 46dvh); overflow: auto; }
.host { display: flex; width: 100%; margin: 0; align-items: center; padding: 9px 10px; border-bottom: 1px solid var(--edo-border); }
.host:has(:checked) { background: var(--edo-primary-soft); }
.host :deep(.ant-checkbox + span) { min-width: 0; flex: 1; padding-inline-end: 0; }
.details { overflow-wrap: anywhere; }
.address, .occupied, .impact { color: var(--edo-muted); font-size: 12px; }
.occupied { margin-inline-start: auto; }
.error { color: var(--edo-button-danger-text); }
.error, .impact { margin-top: 8px; }
</style>
