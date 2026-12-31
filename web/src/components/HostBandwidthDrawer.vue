<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowReactive, watch } from 'vue'
import { isAxiosError } from 'axios'
import { message } from 'ant-design-vue'
import { ChevronDown, Globe, Network, Pencil, Plus, RefreshCw, Search, Server, Trash2 } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import {
  changeBandwidthMembers, createBandwidthPool, defaultMinimumKbps, deleteBandwidthPool, getBandwidthNetwork, listBandwidthPools,
  poolSettings, saveBandwidthPool, type BandwidthMember, type BandwidthMode, type BandwidthNetwork, type BandwidthPool,
} from '@/api/hostBandwidth'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import EdoPagination from '@/components/EdoPagination.vue'
import HostBandwidthPicker from './HostBandwidthPicker.vue'
import HostBandwidthTopology from './HostBandwidthTopology.vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'
import { pageRows } from '@/utils/pagination'
import { useResourceList } from '@/utils/resourceList'
import { formatDateTime } from '@/utils/time'

const props = defineProps<{ disabled: boolean; poolId?: string; groups?: { id: string; name: string; hostIds: string[] }[] }>()
const emit = defineEmits<{ close: []; changed: [] }>()
const { t, locale } = useI18n()
const text = (key: string) => t(`hostBandwidth.${key}`)
const pools = ref<BandwidthPool[]>()
const selectedID = ref(props.poolId ?? '')
const snapshot = computed(() => pools.value?.find(pool => pool.id === selectedID.value))
const draft = ref<BandwidthPool>()
const networks = ref('')
const creating = ref(false), editing = ref(false)
const previousID = ref('')
const compact = computed(() => !pools.value?.some(p => p.members.length))
const poolOptions = computed(() => pools.value?.map(p => ({ value: p.id, label: p.name, total: p.total_mbps })))
const newName = ref(''), newTotal = ref(20)
const reading = ref(false), saving = ref(false)
const readError = ref(''), saveError = ref(''), mustReload = ref(false)
const adding = ref(false), batching = ref(false)
const removeID = ref('')
type Action = 'add' | 'create' | 'enable' | 'save' | 'disable' | 'delete' | 'remove'
const confirmation = ref<'enable' | 'disable' | 'delete' | 'remove'>()
const modes = computed(() => ['none', 'manual', 'dynamic'].map(value => ({ value, label: text(value) })))
const active = computed(() => !!snapshot.value && snapshot.value.mode !== 'none')
const removing = computed(() => snapshot.value?.state === 'removing')
const dynamic = computed(() => draft.value?.mode === 'dynamic')
const limited = computed(() => !!draft.value && draft.value.mode !== 'none')
const legacy = computed(() => !!snapshot.value?.legacy)
const busy = computed(() => props.disabled || saving.value || reading.value)
const blocked = computed(() => busy.value || mustReload.value || !!readError.value || !pools.value)
const locked = computed(() => blocked.value || adding.value || !!confirmation.value || removing.value || legacy.value)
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
const canAssign = computed(() => !locked.value && !!draft.value)
const pendingSettings = computed(() => editing.value || modified.value)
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
    const others = row.members.filter(m => !m.priority)
    if (!others.length || others.length === row.members.length) return text('missingDynamic')
    let minimumTotal = 0
    for (const m of others) {
      const minimum = m.min_kbps ?? defaultMinimumKbps
      if (!Number.isInteger(minimum) || minimum < defaultMinimumKbps || minimum > (m.max_mbps || row.total_mbps) * 1000) {
        return t('hostBandwidth.invalidMinimum', { name: m.name })
      }
      minimumTotal += minimum
    }
    if (minimumTotal > row.total_mbps * 1000) return text('insufficient')
  } else if (!row.members.some(m => m.max_mbps > 0)) return text('missingManual')
  return ''
})
const canSave = computed(() => !blocked.value && !removing.value && !legacy.value && !!edited.value && !validation.value &&
  (modified.value || active.value && snapshot.value?.state === 'degraded'))
const canCreate = computed(() => !blocked.value && creating.value && validName(newName.value) && validTotal(newTotal.value))

// 选择跨页保留。只改变草稿中的配额，解除关联单独确认后才发送。
const query = ref(''), checked = ref(new Set<string>()), bulk = ref(0)
const bulkField = ref<'cap' | 'minimum'>('cap')
const bulkMinimum = ref(defaultMinimumKbps / 1000)
const settingMinimum = computed(() => dynamic.value && bulkField.value === 'minimum')
const validBulk = computed(() => settingMinimum.value
  ? bulkMinimum.value >= defaultMinimumKbps / 1000 && bulkMinimum.value <= (draft.value?.total_mbps ?? 0)
  : validCap(bulk.value))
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
const removal = computed(() => batching.value ? selected.value : draft.value?.members.filter(m => m.host_id === removeID.value) ?? [])
const removalEffect = computed(() => {
  if (!active.value || !snapshot.value) return ''
  const ids = new Set(removal.value.map(m => m.host_id))
  const rest = snapshot.value.members.filter(m => !ids.has(m.host_id))
  if (dynamic.value && rest.some(m => !m.priority) && !rest.some(m => m.priority)) return 'lastPriority'
  if (!rest.some(m => dynamic.value ? !m.priority : m.max_mbps > 0)) return 'lastLimit'
  return dynamic.value ? 'keepShares' : 'keepLimits'
})
const expanded = ref('')
function toggleBatch() {
  if (locked.value) return
  checked.value.clear()
  batching.value = !batching.value
}
function removeHost(id: string) {
  if (locked.value || batching.value) return
  removeID.value = id
  void submit('remove')
}
watch(query, () => changePage({ current: 1 }), { flush: 'sync' })
watch(page, rows => { if (!rows.some(m => m.host_id === expanded.value)) expanded.value = '' })
function selectRows(rows: BandwidthMember[], on: boolean) {
  if (!batching.value || locked.value) return
  for (const row of rows) {
    if (on) checked.value.add(row.host_id)
    else checked.value.delete(row.host_id)
  }
}
function togglePage() { selectRows(page.value, selectedPage.value !== page.value.length) }
function selectFiltered() { selectRows(filtered.value.map(item => item.member), true) }
function setMinimum(m: BandwidthMember, mbps: number | string | null) {
  m.min_kbps = Math.round(Number(mbps) * 1000)
}
function setBulkCap() {
  if (locked.value || !limited.value || !validBulk.value) return
  for (const m of selectedLimited.value) {
    if (settingMinimum.value) setMinimum(m, bulkMinimum.value)
    else m.max_mbps = bulk.value
  }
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
    const keepEditing = editing.value
    resetDraft()
    editing.value = keepEditing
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
  editing.value = false
  draft.value = snapshot.value ? editable(snapshot.value) : undefined
  networks.value = draft.value?.exclude_cidrs.join('\n') ?? ''
  confirmation.value = undefined
  saveError.value = ''
  mustReload.value = false
}
function resetList() {
  adding.value = batching.value = false
  removeID.value = expanded.value = query.value = ''
  detected.clear()
  bypass.value = []
  checked.value.clear()
  bulk.value = 0
  bulkField.value = 'cap'
  bulkMinimum.value = defaultMinimumKbps / 1000
  changePage({ current: 1 })
}
function selectPool(id: string) {
  if (busy.value || confirmation.value || modified.value || mustReload.value || !pools.value?.some(p => p.id === id)) return
  selectedID.value = id
  creating.value = false
  resetList()
  resetDraft()
}
function startEdit() {
  if (locked.value || !draft.value || creating.value) return
  editing.value = true
}
function cancelEdit() {
  if (busy.value || confirmation.value || !editing.value || !draft.value || !snapshot.value) return
  // 收起基本信息只还原名称与总带宽，保留尚未提交的主机配额。
  draft.value.name = snapshot.value.name
  draft.value.total_mbps = snapshot.value.total_mbps
  editing.value = false
  if (!mustReload.value) saveError.value = ''
}
function cancelCreate() {
  if (busy.value || !creating.value) return
  if (!pools.value?.length) {
    emit('close')
    return
  }
  newName.value = ''
  newTotal.value = 20
  selectPool(pools.value.find(p => p.id === previousID.value)?.id ?? pools.value[0].id)
}
function startCreate() {
  if (blocked.value || modified.value || editing.value || confirmation.value) return
  previousID.value = selectedID.value
  selectedID.value = ''
  creating.value = true
  resetList()
  resetDraft()
}
function assign() {
  if (!canAssign.value || !selectedID.value) return
  saveError.value = ''
  adding.value = true
}

let reader: AbortController | undefined, writer: AbortController | undefined, refreshPending = false
function accept(rows: BandwidthPool[], reset: boolean) {
  const dirty = adding.value || editing.value || modified.value || !!confirmation.value || mustReload.value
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
      adding.value = false
      saveError.value = text('stale')
      confirmation.value = undefined
    }
    return
  }
  if (old?.version !== snapshot.value.version || reset) {
    expanded.value = ''
    batching.value = false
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
  if (adding.value && action !== 'add') return false
  if (action === 'create') return canCreate.value
  if (!snapshot.value || !draft.value) return false
  if (action === 'disable') return active.value || removing.value || legacy.value
  if (legacy.value || removing.value) return false
  if (action === 'delete') return !active.value && !modified.value && !snapshot.value.members.length
  if (action === 'add') return adding.value
  if (action === 'remove') return !pendingSettings.value && removal.value.length > 0
  return canSave.value && (action === 'enable' ? !active.value && limited.value : active.value || !limited.value)
}

function addMembers(ids: string[]) {
  if (ids.length && (snapshot.value?.members.length ?? 0) + ids.length <= 500) return submit('add', ids)
}

// 添加只保存关联。沿用服务端的新版本、成员顺序和运行状态，按主机 ID 保留未提交的设置。
function acceptAddition(pool: BandwidthPool, firstID: string) {
  const current = draft.value!
  const next = editable(pool)
  const previous = new Map(current.members.map(m => [m.host_id, m]))
  for (const m of next.members) {
    const prior = previous.get(m.host_id)
    if (!prior) continue
    m.max_mbps = prior.max_mbps
    m.min_kbps = prior.min_kbps
    m.priority = prior.priority
    m.interface = prior.interface
  }
  draft.value = { ...next, name: current.name, total_mbps: current.total_mbps, mode: current.mode }
  adding.value = false
  query.value = ''
  const first = next.members.findIndex(m => m.host_id === firstID)
  if (first >= 0) changePage({ current: Math.floor(first / pagination.value.pageSize) + 1 })
}

async function submit(action: Action, ids: string[] = []) {
  if (!allowed(action)) return
  if (action === 'add' && !ids.length) return
  if (action === 'remove' && confirmation.value === 'remove' && removalEffect.value === 'lastPriority') return
  if (action !== 'save' && action !== 'create' && action !== 'add' && confirmation.value !== action) {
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
      else if (action === 'remove' || action === 'add') {
        const hostIDs = action === 'remove' ? removal.value.map(m => m.host_id) : ids
        result = await changeBandwidthMembers(before.id, before.version, hostIDs, action, signal)
      }
      // 撤销必须保留原始版本和主机顺序，不能把草稿写入运行中的策略。
      else result = await saveBandwidthPool(action === 'disable' ? { ...before, mode: 'none' } : edited.value, signal)
    }
    if (signal.aborted) return
    if (action !== 'delete' && (!result || !result.id || (before && result.id !== before.id))) {
      adding.value = false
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
    if (action === 'add' && result) {
      pools.value = rows
      acceptAddition(result, ids[0])
    } else {
      if (action === 'save' || action === 'remove') {
        batching.value = false
        if (!result?.members.length) query.value = ''
      } else resetList()
      accept(rows, true)
    }
    emit('changed')
    if (action === 'add') message.success(t('hostBandwidth.assignedCount', { count: ids.length }))
    else message.success(text(action === 'save' && !limited.value ? 'updated' : ({ create: 'created', delete: 'deleted', remove: 'removed', disable: 'stopping', save: 'saved', enable: 'saved' })[action]))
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
    if (mustReload.value) adding.value = false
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
  adding.value = false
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
  if (row?.state === 'disabled' && !row.max_mbps && !dynamic.value) return text('uncapped')
  if (!row || row.state !== 'active') return '—'
  if (row.priority && row.sampled_kbps != null) return text('sending') + ' ' + row.sampled_kbps / 1000 + ' Mbps'
  if (!row.applied_kbps) return '—'
  return row.applied_kbps >= 1000 ? row.applied_kbps / 1000 + ' Mbps' : row.applied_kbps + ' Kbps'
}
</script>

<template>
  <a-drawer :open="true" :width="creating || compact ? 'min(580px, 100vw)' : 'min(840px, 100vw)'" :closable="!saving" :keyboard="!saving && !adding" :mask-closable="false" @close="!saving && emit('close')">
    <template #title>
      {{ text(creating ? 'create' : 'title') }}
    </template>
    <template #extra>
      <div v-if="!creating" class="bar">
        <a-button type="text" class="refresh" :class="{ 'is-busy': reading }" :aria-busy="reading" :disabled="disabled || reading || saving || !!confirmation"
          :title="text('refresh')" :aria-label="text('refresh')" @click="load(true)">
          <RefreshCw :size="15" aria-hidden="true" />
        </a-button>
        <a-button v-if="pools?.length && !editing" :disabled="blocked || modified || !!confirmation" @click="startCreate">
          <Plus :size="15" aria-hidden="true" />{{ text('add') }}
        </a-button>
      </div>
    </template>
    <div class="bandwidth">
      <a-alert v-if="readError" type="error" :message="readError" show-icon>
        <template #action><a-button size="small" :disabled="busy" @click="load(true)">{{ text('retry') }}</a-button></template>
      </a-alert>
      <small v-else-if="!pools">{{ text('loading') }}</small>
      <template v-if="creating">
        <div class="pool-form">
          <div class="form-caption"><Network :size="17" aria-hidden="true" />{{ text('basics') }}</div>
          <div class="fields">
            <label>{{ text('name') }}<a-input v-model:value="newName" :aria-label="text('name')" :maxlength="64" :placeholder="text('example')" :disabled="blocked" /></label>
            <label>{{ text('total') }}<a-input-number v-model:value="newTotal" :aria-label="text('total')" :min="1" :max="100000" addon-after="Mbps" :disabled="blocked" /></label>
          </div>
          <small>{{ text('first') }}</small>
        </div>
        <small v-if="newName && !validName(newName)" class="issue">{{ text('invalidName') }}</small>
        <small v-if="!validTotal(newTotal)" class="issue">{{ text('invalidRate') }}</small>
      </template>
      <template v-else-if="draft && snapshot">
        <div v-if="editing" class="pool-form">
          <div class="form-caption"><Pencil :size="16" aria-hidden="true" />{{ text('editPool') }}</div>
          <div class="fields">
            <label>{{ text('name') }}<a-input v-model:value="draft.name" :aria-label="text('name')" :maxlength="64" :disabled="locked" /></label>
            <label>{{ text('total') }}<a-input-number v-model:value="draft.total_mbps" :aria-label="text('total')" :min="1" :max="100000" addon-after="Mbps" :disabled="locked" /></label>
          </div>
        </div>
        <div v-else class="pool-summary">
          <div data-kit-id="host-bandwidth-target" class="pool-title">
            <span class="pool-icon"><Network :size="19" aria-hidden="true" /></span>
            <div v-if="pools && pools.length > 1" class="pool-picker" @keydown.esc.stop>
              <span aria-hidden="true">{{ snapshot.name }}</span>
              <a-select :value="selectedID" :bordered="false" show-search option-filter-prop="label"
                :aria-label="text('assignTo')" :title="snapshot.name" :options="poolOptions"
                :dropdown-match-select-width="false" :dropdown-style="{ minWidth: 'min(270px, 82vw)', maxWidth: '85vw' }"
                :disabled="busy || !!confirmation || modified || mustReload" @select="selectPool">
                <template #suffixIcon><ChevronDown :size="16" aria-hidden="true" /></template>
                <template #option="{ label, total }">
                  <div class="pool-option"><span>{{ label }}</span><small>{{ total }} Mbps</small></div>
                </template>
              </a-select>
            </div>
            <strong v-else class="single-name" :title="snapshot.name">{{ snapshot.name }}</strong>
            <span class="edo-tag" :data-tone="snapshot.state === 'active' ? 'success' : snapshot.state === 'degraded' ? 'danger' : snapshot.state === 'disabled' ? undefined : 'warning'">
              {{ text('state.' + snapshot.state) }}
            </span>
          </div>
          <a-button v-if="!legacy" type="text" class="edit-pool" :aria-label="text('editPool')" :title="text('editPool')" :disabled="locked" @click="startEdit">
            <Pencil :size="15" aria-hidden="true" /><span>{{ text('editPool') }}</span>
          </a-button>
        </div>
        <a-alert v-if="legacy" type="warning" :message="text('legacy')" :description="text('legacyHelp')" show-icon />
        <a-alert v-if="snapshot.message" :type="snapshot.state === 'degraded' ? 'warning' : 'info'" :message="snapshot.message" show-icon />
        <template v-if="draft.members.length || !legacy">
          <template v-if="draft.members.length && !legacy">
            <div class="mode-section">
              <div class="bar">
                <strong>{{ text('mode') }}</strong>
                <a-segmented data-kit-id="host-bandwidth-mode" :value="draft.mode" :options="modes" :disabled="topologyLocked" @change="changeMode" />
              </div>
              <small>{{ text(dynamic && snapshot.has_unassigned_share ? 'retainedShares' : 'hint.' + draft.mode) }}</small>
            </div>
            <small v-if="reducedDefaults">{{ text('reducedDefaults') }}</small>
          </template>
          <HostBandwidthTopology :pool="draft" :snapshot="snapshot" :page="page" data-kit-id="host-bandwidth-members">
            <template v-if="!legacy" #toolbar>
              <div :class="draft.members.length ? 'bar graph-actions' : 'empty-members'">
                <template v-if="!draft.members.length">
                  <div class="empty-map">
                    <div class="empty-gateway">
                      <Globe :size="22" aria-hidden="true" />
                      <span>{{ text('total') }}</span><b>{{ snapshot.total_mbps }}</b><span>Mbps</span>
                    </div>
                    <div class="empty-branches" aria-hidden="true">
                      <span v-for="i in 3" :key="i"><Server :size="20" /></span>
                    </div>
                  </div>
                  <h3>{{ text('emptyTitle') }}</h3>
                  <p>{{ text('empty') }}</p>
                </template>
                <a-input v-else-if="draft.members.length > 5 || query" v-model:value="query" class="grow" allow-clear
                  :placeholder="text('search')" :aria-label="text('search')" :disabled="!!confirmation">
                  <template #prefix><Search :size="14" /></template>
                </a-input>
                <a-button v-if="draft.members.length > 1" :disabled="locked" @click="toggleBatch">
                  {{ text(batching ? 'endBatch' : 'batch') }}
                </a-button>
                <a-button v-if="!batching" data-kit-id="host-bandwidth-add" type="primary" :disabled="!canAssign" @click="assign">
                  <Plus :size="15" aria-hidden="true" />{{ text('goAssign') }}
                </a-button>
              </div>
              <div v-if="batching" class="bar tools">
                <a-checkbox :checked="!!page.length && selectedPage === page.length" :indeterminate="!!selectedPage && selectedPage < page.length"
                  :disabled="locked || !page.length" @change="togglePage">{{ text('selectPage') }}</a-checkbox>
                <strong>{{ t('hostBandwidth.selectedCount', { count: checked.size }) }}</strong>
                <a-button v-if="checked.size" size="small" :disabled="locked" @click="checked.clear()">{{ text('clearSelection') }}</a-button>
                <a-button v-if="filtered.length > page.length" size="small" :disabled="locked" @click="selectFiltered">{{ t('hostBandwidth.selectFiltered', { count: filtered.length }) }}</a-button>
                <a-button size="small" danger :disabled="!allowed('remove') || locked" :title="pendingSettings ? text('saveBeforeRemove') : undefined" @click="submit('remove')">{{ text('remove') }}</a-button>
                <template v-if="dynamic && !active">
                  <a-button size="small" :disabled="locked || !checked.size" @click="setPriority(selected, true)">{{ text('setPriority') }}</a-button>
                  <a-button size="small" :disabled="locked || !checked.size" @click="setPriority(selected, false)">{{ text('unsetPriority') }}</a-button>
                </template>
                <template v-if="limited">
                  <a-select v-if="dynamic" v-model:value="bulkField" size="small" :disabled="locked" :aria-label="text('batch')"
                    :options="[{ value: 'cap', label: text('bulk') }, { value: 'minimum', label: text('bulkMinimum') }]" />
                  <span v-else>{{ text('bulk') }}</span>
                  <a-input-number v-if="settingMinimum" v-model:value="bulkMinimum" size="small" :aria-label="text('bulkMinimum')"
                    :min="defaultMinimumKbps / 1000" :step="0.1" :max="draft.total_mbps" addon-after="Mbps" :disabled="locked" />
                  <a-input-number v-else v-model:value="bulk" size="small" :aria-label="text('bulk')" :min="0" :max="draft.total_mbps" addon-after="Mbps" :disabled="locked" />
                  <a-button size="small" :disabled="locked || !selectedLimited.length || !validBulk" @click="setBulkCap">{{ text('applyBulk') }}</a-button>
                </template>
              </div>
            </template>
            <template v-if="batching" #select="{ member: m }">
              <a-checkbox :checked="checked.has(m.host_id)" :disabled="locked" :aria-label="t('hostBandwidth.selectHost', { name: m.name })"
                @change="selectRows([m], !checked.has(m.host_id))" />
            </template>
            <template #actions="{ member: m }">
              <a-button v-if="!legacy && !batching" type="text" danger size="small" class="remove-host" :disabled="locked || pendingSettings"
                :title="pendingSettings ? text('saveBeforeRemove') : undefined"
                :aria-label="t('hostBandwidth.removeHost', { name: m.name })" @click="removeHost(m.host_id)">
                {{ text('remove') }}
              </a-button>
            </template>
            <template #controls="{ member: m }">
              <div class="bar node-info">
                <span>{{ m.address || '—' }}</span>
                <a-button type="text" size="small" :disabled="blocked || !!confirmation" :aria-expanded="expanded === m.host_id"
                  :aria-label="m.name + ' ' + text('device')" @click="toggleNetwork(m.host_id)">
                  <Network :size="14" aria-hidden="true" />{{ text('network') }}
                  <span class="device">{{ m.interface || detected.get(m.host_id) || text('auto') }}</span>
                  <ChevronDown :size="13" :class="{ flipped: expanded === m.host_id }" aria-hidden="true" />
                </a-button>
              </div>
              <div v-if="limited" class="bar quota">
                <a-checkbox v-if="dynamic && !active" :checked="m.priority" :disabled="locked" :aria-label="m.name + ' ' + text('priority')"
                  @change="setPriority([m], !m.priority)">{{ text('priority') }}</a-checkbox>
                <span v-if="dynamic && m.priority" class="edo-tag">{{ text('priorityHosts') }}</span>
                <template v-else>
                  <label v-if="dynamic" class="bar cap">{{ text('minimum') }}
                    <a-input-number :value="(m.min_kbps ?? defaultMinimumKbps) / 1000" size="small" :min="defaultMinimumKbps / 1000"
                      :step="0.1" :max="draft.total_mbps" :disabled="locked" :aria-label="m.name + ' ' + text('minimum')"
                      @update:value="setMinimum(m, $event)" /> Mbps
                  </label>
                  <label class="bar cap">{{ text('cap') }}
                    <a-input-number v-model:value="m.max_mbps" size="small" :min="0" :max="draft.total_mbps" :disabled="locked"
                      :aria-label="m.name + ' ' + text('cap')" /> Mbps
                  </label>
                </template>
                <span v-if="active" class="rate">
                  {{ dynamic && m.priority ? '' : text('applied') }} <b>{{ rate(live.get(m.host_id)) }}</b>
                </span>
              </div>
              <small v-if="live.get(m.host_id)?.message" class="issue">{{ live.get(m.host_id)?.message }}</small>
              <div v-if="expanded === m.host_id" class="network">
                <div class="bar">
                  <label v-if="!active" class="bar">{{ text('device') }}<a-input v-model:value="m.interface" :maxlength="15" :placeholder="text('auto')" :disabled="topologyLocked" allow-clear /></label>
                  <small v-if="!validDevice(m.interface)" class="issue">{{ text('invalidInterface') }}</small>
                  <small v-else-if="detecting">{{ text('detecting') }}</small>
                  <span v-else-if="network"><b>{{ network.interface }}</b> IPv4 {{ network.address || text('noAddress') }}</span>
                  <small v-else-if="networkError" class="issue">{{ networkError }}</small>
                  <a-button size="small" :disabled="detecting || blocked || !validDevice(m.interface)" @click="retry++">{{ text(networkError ? 'retry' : 'refresh') }}</a-button>
                </div>
                <small v-if="!active">{{ text('networkHelp') }}</small>
                <small v-else-if="network?.bypass_cidrs?.length">{{ text('defaults') }} {{ network.bypass_cidrs.join(locale.startsWith('zh') ? '、' : ', ') }}</small>
                <small v-if="network?.read_only && (!limited || !dynamic && !m.max_mbps)" class="issue">{{ t('hostBandwidth.readOnly', { name: m.name }) }}</small>
              </div>
            </template>
            <template #empty><a-empty :description="text('noMatch')" /></template>
            <template v-if="draft.members.length > 10" #pagination>
              <EdoPagination :current="pagination.current" :page-size="pagination.pageSize" :total="filtered.length" :disabled="!!confirmation" @change="(current,pageSize) => changePage({ current, pageSize })" />
            </template>
          </HostBandwidthTopology>
          <small v-if="draft.members.length && snapshot.sampled_at">{{ text('sampledAt') }} {{ formatDateTime(snapshot.sampled_at, locale) }}</small>
          <details v-if="draft.members.length && !legacy">
            <summary>{{ text('bypass') }}</summary>
            <small>{{ text('cidrHelp') }}</small>
            <small>{{ text('defaults') }} {{ bypass.join(locale.startsWith('zh') ? '、' : ', ') || text('detectFirst') }}</small>
            <label>{{ text('cidrs') }}<a-textarea v-model:value="networks" :rows="2" :disabled="topologyLocked || !limited" :placeholder="text('cidrPlaceholder')" /></label>
          </details>
        </template>
      </template>
    </div>
    <template v-if="creating || editing || modified || active || removing || legacy || confirmation || saveError || mustReload" #footer>
      <div class="footer">
        <small v-if="saveError || (validation && !confirmation)" class="issue" role="alert">{{ saveError || validation }}</small>
        <div v-if="confirmation === 'remove' && snapshot" role="alert">
          {{ t('hostBandwidth.warning.remove', { name: snapshot.name, hosts: removal.length === 1 ? removal[0].name : t('hostBandwidth.hostsCount', { count: removal.length }) }) }}
          <span v-if="removalEffect" :class="{ issue: removalEffect === 'lastPriority' }">{{ text(removalEffect) }}</span>
        </div>
        <div v-else-if="confirmation && snapshot" role="alert">{{ t('hostBandwidth.warning.' + confirmation, { name: snapshot.name, mode: text(draft?.mode || 'none') }) }}</div>
        <div class="bar end">
          <a-button v-if="mustReload" :disabled="busy" @click="load(true, true)">{{ text('reload') }}</a-button>
          <template v-else-if="confirmation">
            <a-button :disabled="saving" @click="confirmation = undefined">{{ text('cancel') }}</a-button>
            <a-button type="primary" :danger="confirmation !== 'enable'" :loading="saving" :disabled="!allowed(confirmation) || (confirmation === 'remove' && removalEffect === 'lastPriority')" @click="submit(confirmation)">{{ text('confirm') }}</a-button>
          </template>
          <template v-else-if="creating">
            <a-button :disabled="busy" @click="cancelCreate">{{ text('cancel') }}</a-button>
            <a-button data-kit-id="host-bandwidth-create" type="primary" :disabled="!canCreate" :loading="saving" @click="submit('create')">{{ text('create') }}</a-button>
          </template>
          <template v-else-if="draft">
            <a-button v-if="active || removing || legacy" danger :disabled="!allowed('disable')" @click="submit('disable')">{{ text(removing ? 'retryRemoval' : 'disable') }}</a-button>
            <a-button v-else-if="editing && !draft.members.length" type="text" class="delete-pool" danger :disabled="!allowed('delete')" @click="submit('delete')"><Trash2 :size="14" /> {{ text('delete') }}</a-button>
            <a-button v-if="editing" :disabled="busy" @click="cancelEdit">{{ text('cancel') }}</a-button>
            <a-button v-else-if="modified" :disabled="busy" @click="resetDraft">{{ text('reset') }}</a-button>
            <a-button v-if="!legacy && !removing" type="primary" data-kit-id="host-bandwidth-save" :loading="saving" :disabled="!canSave"
              @click="submit(limited && !active ? 'enable' : 'save')">
              {{ text(!limited ? 'saveName' : !active ? 'enable' : !modified && snapshot?.state === 'degraded' ? 'retryApply' : 'save') }}
            </a-button>
          </template>
        </div>
      </div>
    </template>
    <HostBandwidthPicker v-if="adding && snapshot" :key="snapshot.id" :pool="snapshot" :groups="groups" :busy="saving" :enabling="limited && !active"
      :disabled="blocked || removing || legacy" :error="saveError || readError"
      @add="addMembers" @cancel="adding = false; saveError = ''" />
  </a-drawer>
</template>

<style scoped>
.bandwidth, .footer, .network, .fields > label, details > label { display: grid; gap: 10px; min-width: 0; overflow-wrap: anywhere; }
.bandwidth { gap: 16px; container-type: inline-size; color: var(--edo-text); }
.bandwidth > *, .fields > * { min-width: 0; }
.bar { display: flex; align-items: center; gap: 9px; flex-wrap: wrap; }
.end { justify-content: flex-end; }
.grow { flex: 1 1 165px; min-width: 0; }
.refresh { width: 32px; padding: 0; }
.pool-summary, .pool-title, .pool-option, .form-caption { display: flex; align-items: center; min-width: 0; gap: 10px; }
.pool-summary {
  justify-content: space-between;
  border-bottom: 1px solid var(--edo-border);
  padding-bottom: 16px;
}
.pool-title, .form-caption { font-weight: 600; }
.pool-title { font-size: 17px; }
.pool-title .edo-tag, .pool-icon, .edit-pool { flex: none; }
.pool-icon {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  color: var(--edo-nav-selected-color);
  background: var(--edo-primary-soft);
  border-radius: 9px;
}
.single-name, .pool-option > span { min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.pool-picker { position: relative; min-width: 0; max-width: 100%; }
.pool-picker > span { font-size: 16px; display: block; visibility: hidden; height: 32px; overflow: hidden; white-space: nowrap; padding-right: 34px; }
.pool-picker :deep(.ant-select) { position: absolute; inset: 0; min-width: 0; font-size: inherit; font-weight: inherit; }
.pool-picker :deep(.ant-select .ant-select-selector) { padding-inline: 3px 0; border-radius: 6px; }
.pool-picker :deep(.ant-select .ant-select-selection-search) { inset-inline: 3px 28px; }
.pool-picker :deep(.ant-select .ant-select-arrow) { inset-inline-end: 7px; width: 16px; height: 16px; margin-top: -8px; color: var(--edo-muted); }
.pool-picker :deep(.ant-select .ant-select-selection-item) { font-size: 16px; font-weight: 600; padding-inline-end: 26px; color: var(--edo-text); }
.pool-picker :deep(.ant-select:hover .ant-select-selector) { background: var(--edo-surface-soft); }
.pool-picker :deep(.ant-select-focused .ant-select-selector) { outline: 2px solid var(--edo-primary); }
.pool-option { justify-content: space-between; max-width: min(355px, 74vw); }
.pool-option small { flex: none; font-variant-numeric: tabular-nums; }
.pool-form { display: grid; gap: 12px; }
.form-caption {
  padding: 10px 16px;
  margin: -16px -16px 2px;
  background: var(--edo-surface-soft);
  border-block: 1px solid var(--edo-border);
}
.form-caption svg { color: var(--edo-nav-selected-color); }
.fields { display: grid; grid-template-columns: minmax(0, 1fr) 170px; gap: 16px; }
.fields > label { gap: 6px; font-size: 13px; }
.delete-pool { margin-inline-end: auto; }
.mode-section { display: grid; min-width: 0; gap: 8px; }
.mode-section .bar { gap: 12px; }
.graph-actions { justify-content: flex-end; margin-bottom: 8px; }
.graph-actions .grow { margin-inline-end: auto; max-width: 260px; }
.empty-members {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding-block: clamp(8px, 9vh, 104px) 32px;
  text-align: center;
}
.empty-map {
  position: relative;
  display: grid;
  justify-items: center;
  gap: 44px;
  isolation: isolate;
  padding-block: 24px;
  width: min(100%, 388px);
}
.empty-map::before {
  content: '';
  position: absolute;
  z-index: -1;
  inset: -12px 0;
  background: radial-gradient(color-mix(in srgb, var(--edo-primary) 23%, transparent) 1px, transparent 1px) center / 14px 14px;
  mask-image: radial-gradient(ellipse, black 25%, transparent 72%);
}
.empty-gateway, .empty-branches span {
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--edo-surface);
  border: 1px solid var(--edo-border);
  border-radius: 10px;
  color: var(--edo-muted);
}
.empty-gateway {
  position: relative;
  gap: 5px;
  height: 54px;
  padding-inline: 18px;
  font-size: 13px;
  border-color: color-mix(in srgb, var(--edo-primary) 29%, var(--edo-border));
  box-shadow: 0 4px 12px color-mix(in srgb, var(--edo-primary) 9%, transparent);
}
.empty-gateway b { font-size: 22px; color: var(--edo-text); margin-inline-start: 6px; font-variant-numeric: tabular-nums; }
.empty-gateway svg { color: var(--edo-nav-selected-color); margin-inline-end: 4px; }
.empty-branches {
  --wire: color-mix(in srgb, var(--edo-primary) 37%, var(--edo-border));
  position: relative;
  display: flex;
  justify-content: space-between;
  width: min(232px, 90%);
}
.empty-branches::before, .empty-branches::after { content: ''; position: absolute; z-index: -1; }
.empty-branches::before { inset: -22px 21px 50%; border: 1.5px solid var(--wire); border-bottom: 0; border-radius: 10px 10px 0 0; }
.empty-branches::after { left: 50%; top: -44px; height: 44px; border-left: 1.5px solid var(--wire); }
.empty-branches span { width: 42px; height: 42px; color: color-mix(in srgb, var(--edo-muted) 75%, var(--edo-primary)); }
.empty-members h3 { margin: 6px 0 0; font-size: 17px; font-weight: 600; color: var(--edo-text); }
.empty-members p { color: var(--edo-muted); max-width: 32em; line-height: 1.7; margin: 8px 0 20px; font-size: 13px; text-wrap: balance; }
.empty-members .ant-btn { height: 36px; padding-inline: 18px; }
.fields :deep(.ant-input-number-group-wrapper), .fields :deep(.ant-input-number) { width: 100%; max-width: none; }
.remove-host { margin-inline-start: auto; }
.node-info { color: var(--edo-muted); justify-content: space-between; gap: 3px 8px; }
.node-info .ant-btn { max-width: 100%; color: var(--edo-nav-selected-color); font-size: 12px; padding-inline: 4px; }
.node-info svg { flex: none; }
.flipped { transform: rotate(180deg); }
.device { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
small { display: block; color: var(--edo-muted); font-size: 12px; line-height: 1.55; }
.quota { border-top: 1px solid var(--edo-border); padding-top: 8px; gap: 6px 14px; }
.cap { gap: 6px; }
.cap :deep(.ant-input-number) { width: 80px; }
.rate { color: var(--edo-muted); margin-inline-start: auto; }
.rate b { color: var(--edo-text); font-weight: 600; }
.tools { margin-bottom: 10px; padding: 8px; border-radius: 6px; background: var(--edo-surface); }
.tools :deep(.ant-input-number-group-wrapper) { width: 150px; }
.network { border-top: 1px solid var(--edo-border); padding-top: 10px; }
.network :deep(.ant-input-affix-wrapper) { width: 145px; max-width: 100%; }
.issue { color: var(--edo-button-danger-text); }
summary { cursor: pointer; }
details > * + * { margin-top: 8px; }
@container (max-width: 490px) {
  .graph-actions .grow { flex-basis: 100%; max-width: none; }
  .rate { margin-inline-start: 0; }
}
@container (max-width: 460px) {
  .fields { grid-template-columns: minmax(0,1fr); gap: 12px; }
  .fields > label:last-child { max-width: 185px; }
  .pool-summary, .pool-title { gap: 6px; }
  .pool-title { font-size: 16px; }
  .edit-pool { padding-inline: 8px; }
  .edit-pool span { display: none; }
  .empty-members { padding-block-start: 5vh; }
  .empty-members p { max-width: 23em; }
}
@media (max-height: 530px) {
  .empty-members { padding-block: 0 8px; }
  .empty-map { gap: 28px; padding-block: 4px; }
  .empty-gateway { height: 42px; }
  .empty-branches span { height: 32px; }
  .empty-members h3 { font-size: 15px; }
  .empty-branches::before { top: -14px; }
  .empty-branches::after { top: -28px; height: 28px; }
  .empty-members p { margin: 4px 0 10px; }
}
@media (pointer: coarse) {
  .refresh, .edit-pool, .empty-members .ant-btn, .footer .ant-btn { min-height: 44px; min-width: 44px; }
}
</style>
