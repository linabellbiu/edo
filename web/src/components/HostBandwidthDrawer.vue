<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowReactive, watch } from 'vue'
import { isAxiosError } from 'axios'
import { message } from 'ant-design-vue'
import { ChevronDown, Network, Plus, RefreshCw, Search, Trash2 } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import {
  changeBandwidthMembers, createBandwidthPool, deleteBandwidthPool, getBandwidthNetwork, listBandwidthPools,
  poolSettings, saveBandwidthPool, type BandwidthMember, type BandwidthMode, type BandwidthNetwork, type BandwidthPool,
} from '@/api/hostBandwidth'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import EdoPagination from '@/components/EdoPagination.vue'
import HostBandwidthTopology from './HostBandwidthTopology.vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'
import { pageRows } from '@/utils/pagination'
import { useResourceList } from '@/utils/resourceList'
import { formatDateTime } from '@/utils/time'

const props = defineProps<{ disabled: boolean; poolId?: string }>()
const emit = defineEmits<{ close: []; changed: []; assign: [id: string] }>()
const { t, locale } = useI18n()
const text = (key: string) => t(`hostBandwidth.${key}`)
const pools = ref<BandwidthPool[]>()
const selectedID = ref(props.poolId ?? '')
const snapshot = computed(() => pools.value?.find(pool => pool.id === selectedID.value))
const draft = ref<BandwidthPool>()
const networks = ref('')
const creating = ref(false)
const newName = ref(''), newTotal = ref(20)
const reading = ref(false), saving = ref(false)
const readError = ref(''), saveError = ref(''), mustReload = ref(false)
type Action = 'create' | 'enable' | 'save' | 'disable' | 'delete' | 'remove'
const confirmation = ref<'enable' | 'disable' | 'delete' | 'remove'>()
const modes = computed(() => ['none', 'manual', 'dynamic'].map(value => ({ value, label: text(value) })))
const active = computed(() => !!snapshot.value && snapshot.value.mode !== 'none')
const removing = computed(() => snapshot.value?.state === 'removing')
const dynamic = computed(() => draft.value?.mode === 'dynamic')
const limited = computed(() => !!draft.value && draft.value.mode !== 'none')
const legacy = computed(() => !!snapshot.value?.legacy)
const busy = computed(() => props.disabled || saving.value || reading.value)
const blocked = computed(() => busy.value || mustReload.value || !!readError.value || !pools.value)
const locked = computed(() => blocked.value || !!confirmation.value || removing.value || legacy.value)
const topologyLocked = computed(() => locked.value || active.value)
const live = computed(() => new Map(snapshot.value?.members.map(member => [member.host_id, member])))
const reducedDefaults = computed(() => !limited.value && draft.value && draft.value.members.some(m => m.max_mbps > draft.value!.total_mbps))
const edited = computed(() => {
  const row = draft.value
  if (!row) return
  // 已停用的带宽保留上次的上限。缩小总带宽时同步缩小超出范围的默认值。
  return {
    ...row,
    members: reducedDefaults.value ? row.members.map(m => ({ ...m, max_mbps: Math.min(m.max_mbps, row.total_mbps) })) : row.members,
    exclude_cidrs: networks.value.split(/[\s,，]+/).filter(Boolean),
  }
})
const modified = computed(() => !!snapshot.value && !!edited.value &&
  JSON.stringify(poolSettings(edited.value)) !== JSON.stringify(poolSettings(snapshot.value)))
const canAssign = computed(() => !topologyLocked.value && !!draft.value && !modified.value)
const validName = (s: string) => !!s.trim() && [...s.trim()].length <= 64 && !/\p{Cc}/u.test(s)
const validTotal = (n: number) => Number.isInteger(n) && n >= 1 && n <= 100000
const validCap = (n: number) => Number.isInteger(n) && n >= 0 && n <= (draft.value?.total_mbps ?? 0)
const validDevice = (name: string) => !name || name !== 'lo' && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$/.test(name)
function validNetwork(value: string) {
  const [ip, prefix, extra] = value.split('/')
  if (!ip || !prefix || extra !== undefined || !/^[1-9]\d{0,2}$/.test(prefix)) return false
  if (!ip.includes(':')) return Number(prefix) <= 32 && /^\d{1,3}(\.\d{1,3}){3}$/.test(ip) && ip.split('.').every(part => Number(part) <= 255)
  try { return Number(prefix) <= 128 && !!new URL('http://[' + ip + ']').hostname } catch { return false }
}

const readOnly = shallowReactive(new Set<string>())
const detected = shallowReactive(new Map<string, string>())
const validation = computed(() => {
  const row = edited.value
  if (!row || legacy.value) return ''
  if (!validName(row.name)) return text('invalidName')
  if (!validTotal(row.total_mbps)) return text('invalidRate')
  if (row.members.some(m => !validDevice(m.interface))) return text('invalidInterface')
  if (row.exclude_cidrs.length > 16 || !row.exclude_cidrs.every(validNetwork)) return text('invalidCIDR')
  if (row.members.some(m => !validCap(m.max_mbps))) return text('invalidMax')
  if (!limited.value) return ''
  const preview = row.members.find(m => readOnly.has(m.host_id) && (dynamic.value || m.max_mbps > 0))
  if (preview) return t('hostBandwidth.readOnly', { name: preview.name })
  if (dynamic.value) {
    const others = row.members.filter(m => !m.priority).length
    if (!others || others === row.members.length) return text('missingDynamic')
    if (others > row.total_mbps * 10) return text('insufficient')
  } else if (!row.members.some(m => m.max_mbps > 0)) return text('missingManual')
  return ''
})
const canSave = computed(() => !blocked.value && !removing.value && !legacy.value && !!edited.value && !validation.value &&
  (modified.value || active.value && snapshot.value?.state === 'degraded'))
const canCreate = computed(() => !blocked.value && creating.value && validName(newName.value) && validTotal(newTotal.value))

// 选择跨页保留。只改变草稿中的配额，解除关联单独确认后才发送。
const query = ref(''), checked = ref(new Set<string>()), bulk = ref(0)
const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return (draft.value?.members ?? []).filter(m => !q || m.name.toLowerCase().includes(q) || m.address?.toLowerCase().includes(q))
    .map(member => ({ id: member.host_id, member }))
})
const { pagination, changePage } = useResourceList(() => filtered.value, undefined, 'host-bandwidth-members')
const page = computed(() => pageRows(filtered.value, pagination.value).map(item => item.member))
const selected = computed(() => draft.value?.members.filter(m => checked.value.has(m.host_id)) ?? [])
const selectedPage = computed(() => page.value.filter(m => checked.value.has(m.host_id)).length)
const selectedLimited = computed(() => selected.value.filter(m => !dynamic.value || !m.priority))
const expanded = ref('')
watch(query, () => changePage({ current: 1 }))
watch(page, rows => { if (!rows.some(m => m.host_id === expanded.value)) expanded.value = '' })
function selectRows(rows: BandwidthMember[], on: boolean) {
  if (locked.value) return
  for (const row of rows) {
    if (on) checked.value.add(row.host_id)
    else checked.value.delete(row.host_id)
  }
}
function togglePage() { selectRows(page.value, selectedPage.value !== page.value.length) }
function selectFiltered() { selectRows(filtered.value.map(item => item.member), true) }
function setBulkCap() {
  if (locked.value || !limited.value || !validCap(bulk.value)) return
  for (const m of selectedLimited.value) m.max_mbps = bulk.value
}
function setPriority(rows: BandwidthMember[], value: boolean) {
  if (topologyLocked.value || !dynamic.value) return
  for (const m of rows) {
    m.priority = value
    if (value) m.max_mbps = 0
  }
}
function changeMode(mode: BandwidthMode) {
  if (!draft.value || topologyLocked.value || mode === draft.value.mode) return
  draft.value.mode = mode
  if (mode === 'none' && snapshot.value) {
    const { name, total_mbps } = draft.value
    resetDraft()
    Object.assign(draft.value, { name, total_mbps })
  } else if (mode === 'manual') {
    for (const m of draft.value.members) m.priority = false
  }
  saveError.value = ''
}

// 仅在用户展开某台主机时识别网卡。网卡名留空代表自动，预览结果不回填表单。
const network = ref<BandwidthNetwork>()
const networkError = ref('')
const detecting = ref(false), retry = ref(0)
const bypass = ref<string[]>([])
const expandedMember = computed(() => page.value.find(m => m.host_id === expanded.value))
function toggleNetwork(id: string) {
  if (!blocked.value && !confirmation.value) expanded.value = expanded.value === id ? '' : id
}
watch([expanded, () => expandedMember.value?.interface, retry, () => props.disabled], ([id, device, attempt, disabled], previous, cleanup) => {
  network.value = undefined
  networkError.value = ''
  detecting.value = false
  if (disabled || !id || device === undefined || !validDevice(device)) return
  if (!device) detected.delete(id)
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  cleanup(() => { clearTimeout(timer); controller.abort() })
  detecting.value = true
  async function inspect() {
    try {
      const result = await getBandwidthNetwork(id, device!, controller.signal)
      if (controller.signal.aborted) return
      if (!result?.interface || result.transport !== expandedMember.value?.transport) {
        networkError.value = text('networkUnavailable')
        return
      }
      network.value = result
      if (!device) detected.set(id, result.interface)
      bypass.value = result.bypass_cidrs ?? []
      if (result.read_only) {
        readOnly.add(id)
        if (confirmation.value === 'enable') confirmation.value = undefined
      } else readOnly.delete(id)
    } catch (error) {
      if (!controller.signal.aborted) networkError.value = apiErrorMessage(error)
    } finally {
      if (!controller.signal.aborted) detecting.value = false
    }
  }
  if (previous[0] === id && previous[2] === attempt && device) timer = setTimeout(inspect, 450)
  else void inspect()
}, { flush: 'sync' })

function editable(pool: BandwidthPool): BandwidthPool {
  return { ...pool, exclude_cidrs: [...(pool.exclude_cidrs ?? [])], members: pool.members.map(m => ({ ...m })) }
}
function resetDraft() {
  draft.value = snapshot.value ? editable(snapshot.value) : undefined
  networks.value = draft.value?.exclude_cidrs.join('\n') ?? ''
  confirmation.value = undefined
  saveError.value = ''
  mustReload.value = false
}
function resetList() {
  expanded.value = query.value = ''
  detected.clear()
  bypass.value = []
  checked.value.clear()
  bulk.value = 0
  changePage({ current: 1 })
}
function selectPool(id: string) {
  if (busy.value || confirmation.value || modified.value || mustReload.value || !pools.value?.some(p => p.id === id)) return
  selectedID.value = id
  creating.value = false
  resetList()
  resetDraft()
}
function startCreate() {
  if (blocked.value || modified.value || confirmation.value) return
  selectedID.value = ''
  creating.value = true
  resetList()
  resetDraft()
}
function assign() {
  if (canAssign.value && selectedID.value) emit('assign', selectedID.value)
}

let reader: AbortController | undefined, writer: AbortController | undefined, refreshPending = false
function accept(rows: BandwidthPool[], reset: boolean) {
  const dirty = modified.value || !!confirmation.value || mustReload.value
  const old = snapshot.value
  pools.value = rows
  if (creating.value && !reset) return
  if (!snapshot.value) {
    selectedID.value = rows[0]?.id ?? ''
    creating.value = !selectedID.value
    resetList()
    resetDraft()
    return
  }
  if (!reset && draft.value && dirty) {
    if (draft.value.version !== snapshot.value.version) {
      mustReload.value = true
      saveError.value = text('stale')
      confirmation.value = undefined
    }
    return
  }
  if (old?.version !== snapshot.value.version || reset) {
    expanded.value = ''
    checked.value.clear()
  }
  resetDraft()
}
async function load(manual = false, reset = false) {
  if (props.disabled) return
  if (saving.value || (reader && !manual)) { refreshPending = true; return }
  reader?.abort()
  const controller = reader = new AbortController()
  reading.value = manual
  try {
    const rows = await listBandwidthPools(controller.signal)
    if (controller.signal.aborted) return
    readError.value = ''
    accept(rows ?? [], reset)
  } catch (error) {
    if (!controller.signal.aborted) {
      confirmation.value = undefined
      readError.value = apiErrorMessage(error)
    }
  } finally {
    if (reader === controller) {
      reader = undefined
      reading.value = false
      if (refreshPending && !controller.signal.aborted) void load()
      refreshPending = false
    }
  }
}

function allowed(action: Action) {
  if (blocked.value || (confirmation.value && confirmation.value !== action)) return false
  if (action === 'create') return canCreate.value
  if (!snapshot.value || !draft.value) return false
  if (action === 'disable') return active.value || removing.value || legacy.value
  if (legacy.value || removing.value) return false
  if (action === 'delete') return !active.value && !modified.value && !snapshot.value.members.length
  if (action === 'remove') return !active.value && !modified.value && selected.value.length > 0
  return canSave.value && (action === 'enable' ? !active.value && limited.value : active.value || !limited.value)
}

async function submit(action: Action) {
  if (!allowed(action)) return
  if (action !== 'save' && action !== 'create' && confirmation.value !== action) {
    confirmation.value = action
    return
  }
  const controller = writer = new AbortController()
  const { signal } = controller
  reader?.abort()
  reader = undefined
  saving.value = true
  saveError.value = ''
  try {
    const before = snapshot.value
    let result: BandwidthPool | undefined
    if (action === 'create') result = await createBandwidthPool(newName.value.trim(), newTotal.value, signal)
    else if (before && edited.value) {
      if (action === 'delete') await deleteBandwidthPool(before.id, before.version, signal)
      else if (action === 'remove') result = await changeBandwidthMembers(before.id, before.version, selected.value.map(m => m.host_id), 'remove', signal)
      // 撤销必须保留原始版本和主机顺序，不能把草稿写入运行中的策略。
      else result = await saveBandwidthPool(action === 'disable' ? { ...before, mode: 'none' } : edited.value, signal)
    }
    if (signal.aborted) return
    if (action !== 'delete' && (!result || !result.id || (before && result.id !== before.id))) {
      mustReload.value = true
      saveError.value = text('unknown')
      return
    }
    const rows = [...(pools.value ?? [])]
    if (action === 'create' && result) {
      rows.unshift(result)
      selectedID.value = result.id
      creating.value = false
      newName.value = ''
      newTotal.value = 20
    } else if (before) {
      const index = rows.findIndex(row => row.id === before.id)
      if (action === 'delete') rows.splice(index, 1)
      else if (result) rows[index] = result
    }
    resetList()
    accept(rows, true)
    emit('changed')
    message.success(text(({ create: 'created', delete: 'deleted', remove: 'removed', disable: 'stopping', save: 'saved', enable: 'saved' })[action]))
  } catch (error) {
    if (signal.aborted) return
    if (isMutationAcknowledged(error)) {
      message.warning(apiErrorMessage(error))
      emit('changed')
      emit('close')
      return
    }
    const unknown = isAxiosError(error) && !error.response
    mustReload.value = unknown || (isAxiosError(error) && error.response?.data?.code === 'host_bandwidth_version')
    saveError.value = unknown ? text('unknown') : apiErrorMessage(error)
  } finally {
    if (writer === controller) {
      writer = undefined
      saving.value = false
      confirmation.value = undefined
      if (refreshPending && !signal.aborted) void load()
      refreshPending = false
    }
  }
}

watch(() => props.poolId, id => {
  if (!id || id === selectedID.value) return
  writer?.abort()
  reader?.abort()
  reader = writer = undefined
  saving.value = reading.value = refreshPending = false
  selectedID.value = id
  creating.value = false
  resetList()
  resetDraft()
  void load()
}, { flush: 'sync' })
watch(() => props.disabled, (disabled, _, cleanup) => {
  confirmation.value = undefined
  if (disabled) return
  const sync = () => { void load() }
  const stop = subscribeDeliveryEvents({
    scope: () => ({ host_bandwidth: selectedID.value ? [selectedID.value] : [] }),
    state() {}, initial: sync, event: sync,
  })
  cleanup(() => {
    stop()
    reader?.abort()
    reader = undefined
    reading.value = refreshPending = false
  })
}, { immediate: true, flush: 'sync' })
onScopeDispose(() => { reader?.abort(); writer?.abort() })

function rate(row?: BandwidthMember) {
  if (!row || row.state !== 'active') return '—'
  if (row.priority && row.sampled_kbps != null) return text('sending') + ' ' + row.sampled_kbps / 1000 + ' Mbps'
  if (!row.applied_kbps) return '—'
  return row.applied_kbps >= 1000 ? row.applied_kbps / 1000 + ' Mbps' : row.applied_kbps + ' Kbps'
}
</script>

<template>
  <a-drawer :open="true" width="min(840px, 100vw)" :closable="!saving" :keyboard="!saving" :mask-closable="false" @close="!saving && emit('close')">
    <template #title>
      <span class="edo-meta">{{ text('title') }}
        <span v-if="snapshot" class="edo-tag" :data-tone="snapshot.state === 'active' ? 'success' : snapshot.state === 'degraded' ? 'danger' : snapshot.state === 'disabled' ? undefined : 'warning'">
          {{ text('state.' + snapshot.state) }}
        </span>
      </span>
    </template>
    <template #extra>
      <a-button type="text" size="small" :class="{ 'is-busy': reading }" :aria-busy="reading" :disabled="disabled || reading || saving || !!confirmation"
        :title="text('refresh')" :aria-label="text('refresh')" @click="load(true)">
        <RefreshCw :size="15" aria-hidden="true" />
      </a-button>
    </template>
    <div class="bandwidth">
      <div v-if="pools?.length" class="bar">
        <a-select data-kit-id="host-bandwidth-target" class="grow" :value="selectedID || undefined"
          show-search option-filter-prop="label" :aria-label="text('assignTo')" :placeholder="text('assignTo')"
          :options="pools.map(p => ({ value: p.id, label: p.name + ' (' + p.total_mbps + ' Mbps)' }))"
          :disabled="busy || !!confirmation || modified || mustReload" @select="selectPool" />
        <a-button v-if="!creating" :disabled="blocked || modified || !!confirmation" @click="startCreate">
          <Plus :size="14" /> {{ text('add') }}
        </a-button>
      </div>
      <a-alert v-if="readError" type="error" :message="readError" show-icon>
        <template #action><a-button size="small" :disabled="busy" @click="load(true)">{{ text('retry') }}</a-button></template>
      </a-alert>
      <small v-else-if="!pools">{{ text('loading') }}</small>
      <template v-if="creating">
        <strong>{{ text('create') }}</strong>
        <small>{{ text('first') }}</small>
        <div class="fields">
          <label>{{ text('name') }}<a-input v-model:value="newName" :maxlength="64" :placeholder="text('example')" :disabled="blocked" /></label>
          <label>{{ text('total') }}<a-input-number v-model:value="newTotal" :min="1" :max="100000" addon-after="Mbps" :disabled="blocked" /></label>
        </div>
        <small v-if="newName && !validName(newName)" class="issue">{{ text('invalidName') }}</small>
        <small v-if="!validTotal(newTotal)" class="issue">{{ text('invalidRate') }}</small>
      </template>
      <template v-else-if="draft && snapshot">
        <a-alert v-if="legacy" type="warning" :message="text('legacy')" :description="text('legacyHelp')" show-icon />
        <div v-else class="fields">
          <label>{{ text('name') }}<a-input v-model:value="draft.name" :maxlength="64" :disabled="locked" /></label>
          <label>{{ text('total') }}<a-input-number v-model:value="draft.total_mbps" :min="1" :max="100000" addon-after="Mbps" :disabled="locked" /></label>
        </div>
        <a-alert v-if="snapshot.message" :type="snapshot.state === 'degraded' ? 'warning' : 'info'" :message="snapshot.message" show-icon />
        <template v-if="draft.members.length">
          <template v-if="!legacy">
            <div class="bar">
              <strong>{{ text('mode') }}</strong>
              <a-segmented data-kit-id="host-bandwidth-mode" :value="draft.mode" :options="modes" :disabled="topologyLocked" @change="changeMode" />
            </div>
            <small>{{ text('hint.' + draft.mode) }}</small>
            <small v-if="reducedDefaults">{{ text('reducedDefaults') }}</small>
          </template>
          <HostBandwidthTopology :pool="draft" :snapshot="snapshot" />
          <small v-if="snapshot.sampled_at">{{ text('sampledAt') }} {{ formatDateTime(snapshot.sampled_at, locale) }}</small>
          <small v-if="active && !legacy">{{ text('locked') }}</small>
          <div v-if="!legacy" class="bar">
            <strong data-kit-id="host-bandwidth-members">{{ text('members') }} <span class="edo-tag">{{ t('hostBandwidth.hostsCount', { count: draft.members.length }) }}</span></strong>
            <a-input v-model:value="query" class="grow" allow-clear :placeholder="text('search')" :aria-label="text('search')" :disabled="!!confirmation">
              <template #prefix><Search :size="14" /></template>
            </a-input>
            <a-button v-if="!active" :disabled="!canAssign" @click="assign">{{ text('goAssign') }}</a-button>
          </div>
          <small v-if="modified && !active">{{ text('saveBeforeAssign') }}</small>
          <div v-if="checked.size" class="bar tools">
            <strong>{{ t('hostBandwidth.selectedCount', { count: checked.size }) }}</strong>
            <a-button size="small" :disabled="locked" @click="checked.clear()">{{ text('clearSelection') }}</a-button>
            <a-button v-if="filtered.length > page.length" size="small" :disabled="locked" @click="selectFiltered">{{ t('hostBandwidth.selectFiltered', { count: filtered.length }) }}</a-button>
            <a-button v-if="!active" size="small" danger :disabled="!allowed('remove') || locked" @click="submit('remove')">{{ text('remove') }}</a-button>
            <template v-if="dynamic && !active">
              <a-button size="small" :disabled="locked" @click="setPriority(selected, true)">{{ text('setPriority') }}</a-button>
              <a-button size="small" :disabled="locked" @click="setPriority(selected, false)">{{ text('unsetPriority') }}</a-button>
            </template>
            <template v-if="limited && selectedLimited.length">
              <label class="bar">{{ text('bulk') }}<a-input-number v-model:value="bulk" size="small" :min="0" :max="draft.total_mbps" addon-after="Mbps" :disabled="locked" /></label>
              <a-button size="small" :disabled="locked || !validCap(bulk)" @click="setBulkCap">{{ text('applyBulk') }}</a-button>
            </template>
          </div>
          <div v-if="!legacy" class="rows" :class="{ dynamic, limited }">
            <div class="line headings">
              <a-checkbox :checked="!!page.length && selectedPage === page.length" :indeterminate="!!selectedPage && selectedPage < page.length"
                :disabled="locked || !page.length" :aria-label="text('selectPage')" @change="togglePage"/>
              <span>{{ text('host') }}</span>
              <span v-if="dynamic">{{ text('priority') }}</span>
              <span v-if="limited">{{ text('cap') }} (Mbps)</span>
              <span v-if="limited">{{ text(dynamic ? 'activity' : 'applied') }}</span>
              <span>{{ text('device') }}</span>
            </div>
            <a-empty v-if="!page.length" />
            <section v-for="m in page" :key="m.host_id">
              <div class="line">
                <a-checkbox :checked="checked.has(m.host_id)" :disabled="locked" :aria-label="t('hostBandwidth.selectHost', { name: m.name })" @change="selectRows([m], !checked.has(m.host_id))" />
                <div class="identity"><strong>{{ m.name }}</strong><small>{{ m.address || '—' }} <span class="edo-tag">{{ text('transport.' + m.transport) }}</span></small></div>
                <a-checkbox v-if="dynamic" :checked="m.priority" :disabled="topologyLocked" :aria-label="m.name + ' ' + text('priority')" @change="setPriority([m], !m.priority)">
                  <span class="compact">{{ text('priority') }}</span>
                </a-checkbox>
                <span v-if="dynamic && m.priority">{{ text('uncapped') }}</span>
                <label v-else-if="limited" class="cap">
                  <small class="compact">{{ text('cap') }} (Mbps)</small>
                  <a-input-number v-model:value="m.max_mbps" :min="0" :max="draft.total_mbps" :disabled="locked" :aria-label="m.name + ' ' + text('cap')" />
                </label>
                <span v-if="limited" class="applied">
                  <small class="compact">{{ text(dynamic ? 'activity' : 'applied') }} </small>
                  {{ rate(live.get(m.host_id)) }}
                </span>
                <a-button type="text" size="small" :disabled="blocked || !!confirmation" :aria-expanded="expanded === m.host_id"
                  :aria-label="m.name + ' ' + text('device')" @click="toggleNetwork(m.host_id)">
                  <Network :size="13" /> <span class="device">{{ m.interface || detected.get(m.host_id) || text('auto') }}</span> <ChevronDown :size="13" />
                </a-button>
              </div>
              <small v-if="live.get(m.host_id)?.message" class="issue">{{ live.get(m.host_id)?.message }}</small>
              <div v-if="expanded === m.host_id" class="network">
                <div class="bar">
                  <label class="bar">{{ text('device') }}<a-input v-model:value="m.interface" :maxlength="15" :placeholder="text('auto')" :disabled="topologyLocked" allow-clear /></label>
                  <small v-if="!validDevice(m.interface)" class="issue">{{ text('invalidInterface') }}</small>
                  <small v-else-if="detecting">{{ text('detecting') }}</small>
                  <span v-else-if="network"><b>{{ network.interface }}</b> IPv4 {{ network.address || text('noAddress') }}</span>
                  <small v-else-if="networkError" class="issue">{{ networkError }}</small>
                  <a-button size="small" :disabled="detecting || blocked || !validDevice(m.interface)" @click="retry++">{{ text('retry') }}</a-button>
                </div>
                <small>{{ text('networkHelp') }}</small>
                <small v-if="network?.read_only && (!limited || !dynamic && !m.max_mbps)" class="issue">{{ t('hostBandwidth.readOnly', { name: m.name }) }}</small>
              </div>
            </section>
            <EdoPagination :current="pagination.current" :page-size="pagination.pageSize" :total="filtered.length" :disabled="!!confirmation" @change="(current,pageSize) => changePage({ current, pageSize })" />
          </div>
          <details v-if="!legacy">
            <summary>{{ text('bypass') }}</summary>
            <small>{{ text('cidrHelp') }}</small>
            <small>{{ text('defaults') }} {{ bypass.join(locale.startsWith('zh') ? '、' : ', ') || text('detectFirst') }}</small>
            <label>{{ text('cidrs') }}<a-textarea v-model:value="networks" :rows="2" :disabled="topologyLocked || !limited" :placeholder="text('cidrPlaceholder')" /></label>
          </details>
        </template>
        <a-empty v-else-if="!legacy" :description="text('empty')">
          <a-button type="primary" :disabled="!canAssign" @click="assign">{{ text('goAssign') }}</a-button>
        </a-empty>
      </template>
    </div>
    <template #footer>
      <div class="footer">
        <small v-if="saveError || (validation && !confirmation)" class="issue" role="alert">{{ saveError || validation }}</small>
        <div v-if="confirmation && snapshot" role="alert">{{ t('hostBandwidth.warning.' + confirmation, { name: snapshot.name, mode: text(draft?.mode || 'none'), count: checked.size }) }}</div>
        <div class="bar end">
          <a-button v-if="mustReload" :disabled="busy" @click="load(true, true)">{{ text('reload') }}</a-button>
          <template v-else-if="confirmation">
            <a-button :disabled="saving" @click="confirmation = undefined">{{ text('cancel') }}</a-button>
            <a-button type="primary" :danger="confirmation !== 'enable'" :loading="saving" :disabled="!allowed(confirmation)" @click="submit(confirmation)">{{ text('confirm') }}</a-button>
          </template>
          <a-button v-else-if="creating" data-kit-id="host-bandwidth-create" type="primary" :disabled="!canCreate" :loading="saving" @click="submit('create')">{{ text('create') }}</a-button>
          <template v-else-if="draft">
            <a-button v-if="active || removing || legacy" danger :disabled="!allowed('disable')" @click="submit('disable')">{{ text(removing ? 'retryRemoval' : 'disable') }}</a-button>
            <a-button v-else-if="!draft.members.length" danger :disabled="!allowed('delete')" @click="submit('delete')"><Trash2 :size="14" /> {{ text('delete') }}</a-button>
            <a-button v-if="modified" :disabled="busy" @click="resetDraft">{{ text('reset') }}</a-button>
            <a-button v-if="!legacy && !removing" type="primary" data-kit-id="host-bandwidth-save" :loading="saving" :disabled="!canSave"
              @click="submit(limited && !active ? 'enable' : 'save')">
              {{ text(!limited ? 'saveName' : !active ? 'enable' : !modified && snapshot?.state === 'degraded' ? 'retryApply' : 'save') }}
            </a-button>
          </template>
        </div>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.bandwidth, .footer, .network, .fields > label, details > label { display: grid; gap: 10px; min-width: 0; overflow-wrap: anywhere; }
.bandwidth { gap: 14px; container-type: inline-size; }
.bandwidth > *, .fields > *, .line > * { min-width: 0; }
.bar { display: flex; align-items: center; gap: 9px; flex-wrap: wrap; }
.end { justify-content: flex-end; }
.grow { flex: 1 1 165px; min-width: 0; }
.fields { display: grid; grid-template-columns: minmax(0, 1fr) 210px; gap: 14px; }
.fields :deep(.ant-input-number-group-wrapper), .fields :deep(.ant-input-number) { width: 100%; max-width: none; }
.line :deep(.ant-checkbox-wrapper) { display: inline-flex; align-items: center; justify-self: start; margin: 0; }
.line :deep(.ant-checkbox) { top: auto; }
.line :deep(.ant-btn) { max-width: 100%; }
.device { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
small, .headings { color: var(--edo-muted); font-size: 12px; line-height: 1.55; }
small { display: block; }
.line { display: grid; align-items: center; grid-template-columns: 20px minmax(0,1fr) 155px; gap: 8px; padding: 8px 0; font-size: 13px; }
.limited .line { grid-template-columns: 20px minmax(0,1fr) 108px 107px 155px; }
.dynamic .line { grid-template-columns: 20px minmax(0,1fr) 62px 108px 107px 155px; }
section { border-top: 1px solid var(--edo-border); }
.headings > :last-child { text-align: center; }
.tools, .network { padding: 10px; border-radius: 8px; background: var(--edo-surface-soft); }
.network :deep(.ant-input-affix-wrapper) { width: 155px; }
.issue { color: var(--edo-button-danger-text); }
summary { cursor: pointer; }
details > * + *, .rows > nav { margin-top: 8px; }
.compact { display: none; }
@container (max-width: 630px) {
  .fields { grid-template-columns: minmax(0,1fr); }
  .line, .limited .line, .dynamic .line { display: flex; flex-wrap: wrap; gap: 8px 12px; }
  .identity { flex: 1 1 calc(100% - 40px); }
  .compact { display: inline; }
  label.cap { display: flex; align-items: center; flex-wrap: wrap; }
  .headings > span:not(:nth-child(2)):not(:first-child) { display: none; }
}
</style>
