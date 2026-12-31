<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { message } from 'ant-design-vue'
import { Network, RefreshCw, Trash2 } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import {
  getBandwidth, listBandwidthHosts, policyFrom, saveBandwidth,
  type BandwidthHost, type BandwidthMode, type BandwidthPolicy, type BandwidthSnapshot,
} from '@/api/hostBandwidth'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import HostBandwidthTopology from './HostBandwidthTopology.vue'
import { observeChanges } from '@/utils/deliveryEvents'
import { formatDateTime } from '@/utils/time'

const props = defineProps<{ disabled: boolean }>()
const emit = defineEmits<{ close: []; configure: [id: string] }>()
const { t, locale } = useI18n()
const text = (key: string) => t(`hostBandwidth.${key}`)
const hosts = ref<BandwidthHost[]>()
const targetID = ref('')
const snapshot = ref<BandwidthSnapshot>()
const draft = ref<BandwidthPolicy>()
const networks = ref('')
const reading = ref(false), saving = ref(false)
const readError = ref(''), saveError = ref(''), mustReload = ref(false)
const confirmation = ref<'enable' | 'disable'>()
const budgetKeys = ['total_mbps', 'reserve_mbps', 'margin_mbps'] as const
const modes = computed(() => ['shared', 'fixed'].map(value => ({ value, label: text(value) })))
let reader: AbortController | undefined, writer: AbortController | undefined, refreshPending = false

const current = computed(() => !!snapshot.value?.enabled)
const removing = computed(() => snapshot.value?.state === 'removing')
const fixed = computed(() => draft.value?.mode === 'fixed')
const cannotWrite = computed(() => props.disabled || reading.value || saving.value || !snapshot.value || mustReload.value || !!readError.value)
const locked = computed(() => cannotWrite.value || !!confirmation.value || removing.value)
const topologyLocked = computed(() => locked.value || current.value)
const names = computed(() => new Map(snapshot.value?.candidates?.map(host => [host.id, host.name])))
const nameOf = (id: string) => names.value.get(id) || text('unavailable')
const rates = computed(() => new Map(snapshot.value?.members?.map(member => [member.host_id, member])))
const selectedIDs = computed(() => new Set(draft.value?.members.map(member => member.host_id)))
const setupHosts = computed(() => {
  const selected = new Set([targetID.value, ...selectedIDs.value])
  return snapshot.value?.candidates.filter(h => selected.has(h.id) &&
    (h.setup_required ?? hosts.value?.find(item => item.id === h.id)?.setup_required)) ?? []
})
watch(setupHosts, missing => {
  if (missing.length && confirmation.value === 'enable') confirmation.value = undefined
})
function configure(id: string) {
  if (!cannotWrite.value && !confirmation.value && setupHosts.value.some(host => host.id === id)) emit('configure', id)
}
const targets = computed(() => {
  const rows = hosts.value ?? []
  const directory = new Map(rows.map(h => [h.id, h.name]))
  const groups = new Set(rows.filter(h => h.primary_id && h.primary_id !== h.id).map(h => h.primary_id))
  return rows.map(({ id, name, primary_id }) => ({
    value: id, label: name,
    role: !primary_id ? text('free') : primary_id === id ? text(groups.has(id) ? 'group' : 'single')
      : t('hostBandwidth.memberOf', { name: directory.get(primary_id) }),
  }))
})
const options = computed(() => [...names.value]
  .filter(([id]) => id !== targetID.value && !selectedIDs.value.has(id))
  .map(([value, label]) => ({ value, label })))
const edited = computed(() => draft.value && {
  ...policyFrom(draft.value),
  exclude_cidrs: networks.value.split(/[\s,，]+/).filter(Boolean),
})
const modified = computed(() => !!snapshot.value && JSON.stringify(edited.value) !== JSON.stringify(policyFrom(snapshot.value)))
const available = computed(() => draft.value ? draft.value.total_mbps - draft.value.reserve_mbps - draft.value.margin_mbps : 0)
const validation = computed(() => {
  const row = edited.value
  if (!row) return ''
  if (fixed.value) {
    if (!Number.isInteger(row.total_mbps) || row.total_mbps < 1 || row.total_mbps > 100000) return text('invalidRate')
  } else if (!budgetKeys.every(key => Number.isInteger(row[key])) || row.total_mbps < 2 || row.total_mbps > 100000 ||
      row.reserve_mbps < 1 || row.margin_mbps < 0 || available.value < 1 || available.value * 10 < row.members.length) return text('invalidBudget')
  if (row.members.some(m => !Number.isInteger(m.max_mbps) || m.max_mbps < 1 || m.max_mbps > row.total_mbps)) return text('invalidMax')
  if ([row.interface, ...row.members.map(m => m.interface)].some(n => n === 'lo' || n && !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$/.test(n))) return text('invalidInterface')
  if (row.exclude_cidrs.length > 16 || !row.exclude_cidrs.every(validNetwork)) return text('invalidCIDR')
  if (row.members.some(m => !names.value.has(m.host_id) || m.host_id === targetID.value) || selectedIDs.value.size !== row.members.length) return text('unavailable')
  return ''
})
const canSubmit = computed(() => !cannotWrite.value && !removing.value && !setupHosts.value.length && !validation.value &&
  (fixed.value || !!draft.value?.members.length && draft.value.members.length <= 16) &&
  (!current.value || modified.value || snapshot.value?.state === 'degraded'))

function validNetwork(value: string) {
  const [ip, prefix, extra] = value.split('/')
  if (!ip || !prefix || extra !== undefined || !/^[1-9]\d{0,2}$/.test(prefix)) return false
  if (!ip.includes(':')) return Number(prefix) <= 32 && /^\d{1,3}(\.\d{1,3}){3}$/.test(ip) && ip.split('.').every(part => Number(part) <= 255)
  try { return Number(prefix) <= 128 && !!new URL('http://[' + ip + ']').hostname } catch { return false }
}
function addMember(id: string) {
  const row = draft.value
  if (!row || fixed.value || topologyLocked.value || row.members.length >= 16 || !options.value.some(item => item.value === id)) return
  row.members.push({ host_id: id, interface: '', max_mbps: Math.max(1, Math.min(2, row.total_mbps)) })
}

// 草稿只在本次抽屉会话中保留。切回主机仍要读取最新版本，再决定能否提交。
const drafts = new Map<string, { policy: BandwidthPolicy; alternate?: BandwidthPolicy; reloadError: string }>()
let alternate: BandwidthPolicy | undefined
function changeMode(mode: BandwidthMode) {
  const row = edited.value
  if (!row || topologyLocked.value || row.mode === mode) return
  const next = alternate ?? (mode === 'fixed' ? policyFrom({ ...row, mode }) :
    { ...row, mode, total_mbps: 20, reserve_mbps: 10, margin_mbps: 1, members: [] })
  alternate = row
  draft.value = { ...next, interface: row.interface }
  saveError.value = ''
}

function selectTarget(id: string) {
  if (saving.value || confirmation.value || props.disabled) return
  const host = hosts.value?.find(h => h.id === id)
  const next = host?.primary_id || host?.id || ''
  if (next === targetID.value) return
  if (edited.value && (modified.value || mustReload.value || alternate)) {
    drafts.set(targetID.value, { policy: edited.value, alternate, reloadError: mustReload.value ? saveError.value : '' })
  }
  snapshot.value = draft.value = alternate = undefined
  networks.value = readError.value = saveError.value = ''
  mustReload.value = false
  targetID.value = next
}

function accept(result: BandwidthSnapshot, reset: boolean) {
  if (!result || result.primary_id !== targetID.value) {
    readError.value = text('unavailable')
    confirmation.value = undefined
    return
  }
  const cached = drafts.get(result.primary_id)
  drafts.delete(result.primary_id)
  if (reset || !draft.value || !modified.value && !confirmation.value && !mustReload.value && !alternate) {
    const restored = reset ? undefined : cached
    const single = !result.version && !result.enabled && result.candidates.length === 1
    draft.value = restored?.policy ?? policyFrom(single ? { ...result, mode: 'fixed' } : result)
    alternate = restored?.alternate
    networks.value = draft.value.exclude_cidrs.join('\n')
    saveError.value = restored?.reloadError ?? ''
    mustReload.value = !!saveError.value
    confirmation.value = undefined
  }
  if (draft.value.version !== result.version) {
    mustReload.value = true
    saveError.value = text('stale')
    confirmation.value = undefined
  }
  // 更新当前策略的归属，撤销完成后成员重新成为可单独配置的主机。
  const bound = new Set(result.enabled || result.state === 'removing' ? [result.primary_id, ...result.members.map(m => m.host_id)] : [])
  for (const host of hosts.value ?? []) {
    if (bound.has(host.id)) host.primary_id = result.primary_id
    else if (host.primary_id === result.primary_id) host.primary_id = ''
  }
  snapshot.value = result
}

async function load(manual = false, reset = false) {
  if (props.disabled) return
  if (saving.value || reading.value && !manual) { refreshPending = true; return }
  reader?.abort()
  const controller = reader = new AbortController()
  reading.value = manual
  try {
    if (manual || !targetID.value) {
      const directory = await listBandwidthHosts(controller.signal)
      if (controller.signal.aborted) return
      hosts.value = directory
      const target = directory.find(h => h.id === targetID.value) ?? directory.find(h => h.primary_id === h.id) ?? directory[0]
      if (!target || targetID.value !== (target.primary_id || target.id)) {
        reading.value = false
        readError.value = ''
        selectTarget(target?.id ?? '')
        return
      }
    }
    const result = await getBandwidth(targetID.value, controller.signal)
    if (controller.signal.aborted) return
    readError.value = ''
    accept(result, reset)
  } catch (error) {
    if (!controller.signal.aborted) {
      confirmation.value = undefined
      readError.value = apiErrorMessage(error)
    }
  } finally {
    if (reader === controller) {
      reading.value = false
      if (refreshPending && !controller.signal.aborted) void load()
      refreshPending = false
    }
  }
}

// 编辑主机保存后重新核对连接状态，保留当前速率及成员草稿。
function refresh() { return load(true) }
defineExpose({ refresh })

// 停用始终提交已生效的原配置，避免把尚未确认的编辑带入撤销操作。
async function submit(enable: boolean) {
  const row = snapshot.value
  if (!row || !edited.value || cannotWrite.value || (enable ? !canSubmit.value : !row.enabled && !removing.value)) return
  if ((!enable || !row.enabled) && confirmation.value !== (enable ? 'enable' : 'disable')) {
    confirmation.value = enable ? 'enable' : 'disable'
    return
  }
  const controller = writer = new AbortController()
  reader?.abort()
  reading.value = false
  saving.value = true
  saveError.value = ''
  try {
    const result = await saveBandwidth(targetID.value, { ...(enable ? edited.value : policyFrom(row)), enabled: enable }, controller.signal)
    if (controller.signal.aborted) return
    accept(result, true)
    if (!readError.value) message.success(text(enable ? 'saved' : 'stopping'))
  } catch (error) {
    if (controller.signal.aborted) return
    if (isMutationAcknowledged(error)) {
      message.success(text(enable ? 'saved' : 'stopping'))
      emit('close')
      return
    }
    const unknown = isAxiosError(error) && !error.response
    mustReload.value = unknown || (isAxiosError(error) && error.response?.data?.code === 'host_bandwidth_version')
    saveError.value = unknown ? text('unknown') : apiErrorMessage(error)
  } finally {
    if (writer === controller) {
      saving.value = false
      confirmation.value = undefined
      if (refreshPending && !controller.signal.aborted) void load()
      refreshPending = false
    }
  }
}

watch(targetID, (id, _, cleanup) => {
  if (!id) return
  const stop = observeChanges(['host_bandwidth'], () => load(), id)
  cleanup(() => { stop(); reader?.abort(); reading.value = refreshPending = false })
}, { flush: 'sync' })

watch(() => props.disabled, disabled => {
  if (!disabled) void load(!!targetID.value)
  else {
    confirmation.value = undefined
    reader?.abort()
    reading.value = false
  }
}, { immediate: true, flush: 'sync' })
onScopeDispose(() => { reader?.abort(); writer?.abort() })
</script>

<template>
  <a-drawer :open="true" width="min(772px, 100vw)" :closable="!saving" :keyboard="!saving" :mask-closable="false" @close="!saving && emit('close')">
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
      <div v-if="hosts?.length" class="selection">
        <label>{{ text(fixed || !draft ? 'host' : 'primary') }}
          <a-select data-kit-id="host-bandwidth-target" show-search option-filter-prop="label"
            :value="targetID" :options="targets" :disabled="disabled || saving || !!confirmation || reading"
            :aria-label="text('target')" :placeholder="text('target')" @select="selectTarget">
            <template #option="{ label, role }">
              <div class="choice"><span>{{ label }}</span><small>{{ role }}</small></div>
            </template>
          </a-select>
        </label>
        <div v-if="draft" class="mode">
          {{ text('mode') }}
          <a-segmented data-kit-id="host-bandwidth-mode" block :value="draft.mode" :options="modes"
            :aria-label="text('mode')" :disabled="topologyLocked" @change="changeMode" />
        </div>
      </div>
      <div v-if="readError" role="alert" class="issue">
        <span>{{ readError }}</span><a-button size="small" :disabled="disabled || reading" @click="load(true)">{{ text('retry') }}</a-button>
      </div>
      <a-empty v-else-if="hosts && !hosts.length" :description="text('empty')" />
      <p v-else-if="!snapshot || !draft" role="status">{{ text('loading') }}</p>
      <template v-if="snapshot && draft && edited">
        <p v-if="snapshot.message" role="status" :class="{ error: snapshot.state === 'degraded' }">{{ snapshot.message }}</p>
        <a-alert v-for="host in setupHosts" :key="host.id" type="warning" show-icon class="setup" :message="t('hostBandwidth.setup', { name: host.name })">
          <template #action>
            <a-button size="small" :disabled="cannotWrite || !!confirmation" @click="configure(host.id)">{{ text('configureSSH') }}</a-button>
          </template>
        </a-alert>
        <div class="parameters">
          <label v-if="fixed">
            {{ text('fixedRate') }}
            <a-input-number v-model:value="draft.total_mbps" :aria-label="text('fixedRate')" :disabled="locked" :min="1" :max="100000" addon-after="Mbps" />
          </label>
          <template v-else>
            <label v-for="key in budgetKeys" :key="key">
              {{ text(key) }}
              <a-input-number v-model:value="draft[key]" :aria-label="text(key)" :disabled="locked" :min="key === 'margin_mbps' ? 0 : key === 'total_mbps' ? 2 : 1" :max="100000" addon-after="Mbps" />
            </label>
          </template>
        </div>
        <p v-if="!fixed">{{ text('summary') }}</p>
        <div class="graph">
          <HostBandwidthTopology :policy="edited" :snapshot="snapshot" :primary-name="nameOf(targetID)" :names="names" />
          <small v-if="snapshot.sampled_at">{{ text('sampledAt') }} {{ formatDateTime(snapshot.sampled_at, locale) }}</small>
        </div>
        <template v-if="!fixed">
          <h3 class="edo-drawer-section-heading" data-kit-id="host-bandwidth-members">
            {{ text('members') }} <span class="edo-tag">{{ draft.members.length }} / 16</span>
          </h3>
          <a-select v-if="!current && !removing && draft.members.length < 16 && options.length" class="picker"
            show-search option-filter-prop="label" :value="null" :options="options" :disabled="topologyLocked" :aria-label="text('add')" :placeholder="text('add')" @select="addMember" />
          <p v-if="!draft.members.length">{{ text(options.length ? 'pick' : 'noCandidates') }}</p>
          <div v-else class="members" :class="{ running: current || removing }">
            <div class="line headings" aria-hidden="true">
              <span>{{ text('host') }}</span><span>{{ text('device') }}</span><span>{{ text('max') }}</span>
            </div>
            <div v-for="(member, index) in draft.members" :key="member.host_id" class="member">
              <div class="line">
                <strong class="name">{{ nameOf(member.host_id) }}</strong>
                <label><span>{{ text('device') }}</span>
                  <a-input v-model:value="member.interface" :aria-label="nameOf(member.host_id) + ' ' + text('device')" :disabled="topologyLocked" :placeholder="text('auto')" :maxlength="15" />
                </label>
                <label><span>{{ text('max') }}</span>
                  <a-input-number v-model:value="member.max_mbps" :aria-label="nameOf(member.host_id) + ' ' + text('max')" :disabled="locked" :min="1" :max="100000" addon-after="Mbps" />
                </label>
                <a-button v-if="!current && !removing" type="text" size="small" danger :disabled="topologyLocked" :aria-label="t('hostBandwidth.remove', { name: nameOf(member.host_id) })" @click="draft.members.splice(index, 1)">
                  <Trash2 :size="14" aria-hidden="true" />
                </a-button>
              </div>
              <small v-if="rates.get(member.host_id)?.message" :class="{ error: rates.get(member.host_id)?.state === 'degraded' }">{{ rates.get(member.host_id)?.message }}</small>
            </div>
          </div>
        </template>
        <p v-if="current || removing">{{ text('locked') }}</p>
        <h3 class="edo-drawer-section-heading"><Network :size="15" aria-hidden="true" />{{ text('network') }}</h3>
        <div class="networks">
          <label>{{ text(fixed ? 'device' : 'primaryDevice') }}
            <a-input v-model:value="draft.interface" :aria-label="text(fixed ? 'device' : 'primaryDevice')" :maxlength="15" :placeholder="text('auto')" :disabled="topologyLocked" />
          </label>
          <label>{{ text('cidrs') }}
            <a-textarea v-model:value="networks" :aria-label="text('cidrs')" :placeholder="text('cidrPlaceholder')" :auto-size="{ minRows: 1, maxRows: 4 }" :disabled="topologyLocked" />
          </label>
        </div>
        <p>{{ text('networkHelp') }} {{ fixed ? '' : text('sampleHelp') }}</p>
      </template>
    </div>
    <template #footer>
      <div v-if="saveError || validation && confirmation !== 'disable'" class="issue" role="alert">
        <span>{{ saveError || validation }}</span>
        <a-button v-if="mustReload" size="small" :disabled="disabled || reading" @click="load(true, true)">{{ text('reload') }}</a-button>
      </div>
      <p v-if="confirmation" class="confirmation" role="alert">{{ confirmation === 'enable' && fixed ? t('hostBandwidth.fixedHint', { name: nameOf(targetID), rate: draft?.total_mbps }) : text(confirmation + 'Hint') }}</p>
      <div class="edo-drawer-actions">
        <a-button v-if="(current || removing) && !confirmation" danger class="stop" :disabled="!!cannotWrite" @click="submit(false)">{{ text(removing ? 'retryRemoval' : 'disable') }}</a-button>
        <a-button :disabled="saving" @click="confirmation ? confirmation = undefined : emit('close')">{{ text(confirmation ? 'cancel' : 'close') }}</a-button>
        <a-button v-if="snapshot && (!removing || confirmation)" type="primary" data-kit-id="host-bandwidth-save" :loading="saving" :danger="confirmation === 'disable'"
          :disabled="confirmation === 'disable' ? !!cannotWrite : !canSubmit" @click="submit(confirmation !== 'disable')">
          {{ text(confirmation === 'disable' ? 'confirmDisable' : confirmation ? 'confirmEnable' : current ? 'save' : 'enable') }}
        </a-button>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.bandwidth { min-width: 0; font-size: 13px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.issue, .choice, .edo-drawer-section-heading { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.issue, .choice { justify-content: space-between; }
.choice { flex-wrap: nowrap; }
.choice span, .choice small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.choice small { max-width: 50%; flex-shrink: 0; font-weight: normal; }
p, small, .headings { color: var(--edo-muted); font-size: 12px; }
p { margin: 9px 0 0; line-height: 1.65; }
.edo-drawer-section-heading { margin: 18px 0 12px; }
.selection, .parameters, .networks, .line { display: grid; gap: 12px; }
.selection { grid-template-columns: minmax(0, 1fr) minmax(235px, 38%); align-items: end; }
.parameters { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.parameters, .graph, .setup, .selection + .issue { margin-top: 14px; }
.setup :deep(.ant-alert-message) { overflow-wrap: anywhere; }
.graph small { display: block; margin-top: 5px; text-align: right; }
.networks { grid-template-columns: minmax(0, 2fr) minmax(0, 3fr); align-items: start; }
label, .mode { display: grid; min-width: 0; gap: 6px; }
.mode :deep(.ant-segmented-item-label) { overflow: hidden; text-overflow: ellipsis; }
.picker, label :deep(.ant-input-number-group-wrapper), label :deep(.ant-input-number), label :deep(.ant-select) { width: 100%; max-width: 100%; min-width: 0; }
label :deep(.ant-input-number-group-addon) { padding-inline: 7px; color: var(--edo-muted); font-size: 12px; }
.picker + .members { margin-top: 12px; }
.line { grid-template-columns: minmax(0, 1fr) 140px 164px 28px; align-items: center; }
.running .line { grid-template-columns: minmax(0, 1fr) 140px 164px; }
.member { border-top: 1px solid var(--edo-border); padding: 10px 0; }
.member:last-child { padding-bottom: 0; }
.member small { display: block; margin-top: 5px; }
.name { font-weight: 500; }
.headings { margin-bottom: 7px; }
.line label > span:first-child { display: none; }
.error, .issue { color: var(--edo-button-danger-text); }
.issue, .confirmation { margin: 0 0 10px; font-size: 13px; overflow-wrap: anywhere; }
.confirmation { color: var(--edo-text); }
.stop { margin-inline-end: auto; }
@media (max-width: 590px) {
  .setup { flex-wrap: wrap; row-gap: 8px; }
  .setup :deep(.ant-alert-content) { flex-basis: calc(100% - 32px); }
  .setup :deep(.ant-alert-action) { margin-inline-start: auto; }
  .members .line { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 8px 12px; }
  .members .headings { display: none; }
  .line .name { grid-column: 1; }
  .running .line .name { grid-column: 1 / -1; }
  .line > button { grid-column: 2; grid-row: 1; justify-self: end; }
  .line label > span:first-child { display: inline; color: var(--edo-muted); font-size: 12px; }
  .parameters { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .parameters > :first-child { grid-column: 1 / -1; }
  .selection, .networks { grid-template-columns: minmax(0, 1fr); }
}
</style>
