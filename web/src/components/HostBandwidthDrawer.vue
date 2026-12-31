<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { message } from 'ant-design-vue'
import { Gauge, Network, RefreshCw, Server, Trash2 } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { getBandwidth, policyFrom, saveBandwidth, type BandwidthPolicy, type BandwidthSnapshot } from '@/api/hostBandwidth'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { observeChanges } from '@/utils/deliveryEvents'
import { formatDateTime } from '@/utils/time'

const props = defineProps<{ host: { id: string; name: string }; disabled: boolean }>()
const emit = defineEmits<{ close: []; primary: [id: string] }>()
const { t, locale } = useI18n()
const text = (key: string) => t(`hostBandwidth.${key}`)
const snapshot = ref<BandwidthSnapshot>()
const draft = ref<BandwidthPolicy>()
const networks = ref('')
const reading = ref(false), saving = ref(false)
const readError = ref(''), saveError = ref(''), mustReload = ref(false)
const confirmation = ref<'enable' | 'disable'>()
const budgetKeys = ['total_mbps', 'reserve_mbps', 'margin_mbps'] as const
let reader: AbortController | undefined, writer: AbortController | undefined, refreshPending = false

const isMember = computed(() => snapshot.value && snapshot.value.primary_id !== props.host.id)
const current = computed(() => snapshot.value?.enabled)
const removing = computed(() => snapshot.value?.state === 'removing')
const cannotWrite = computed(() => props.disabled || saving.value || !snapshot.value || isMember.value || mustReload.value || !!readError.value)
const locked = computed(() => !!cannotWrite.value || !!confirmation.value || removing.value)
const topologyLocked = computed(() => locked.value || current.value)
const names = computed(() => new Map(snapshot.value?.candidates?.map(host => [host.id, host.name])))
const nameOf = (id: string) => names.value.get(id) || text('unavailable')
const rates = computed(() => new Map(snapshot.value?.members?.map(member => [member.host_id, member])))
const appliedTotal = computed(() => {
  const row = snapshot.value
  if (!row?.enabled || row.state !== 'active' || !row.members.length ||
      row.members.some(member => member.state !== 'active' || !(member.applied_kbps > 0))) return null
  return row.members.reduce((sum, member) => sum + member.applied_kbps, 0)
})
const selectedIDs = computed(() => new Set(draft.value?.members.map(member => member.host_id)))
const options = computed(() => [...names.value]
  .filter(([id]) => id !== props.host.id && !selectedIDs.value.has(id))
  .map(([value, label]) => ({ value, label })))
const edited = computed(() => draft.value && {
  ...policyFrom(draft.value),
  exclude_cidrs: networks.value.split(/[\s,，]+/).filter(Boolean),
})
const modified = computed(() => !!snapshot.value && JSON.stringify(edited.value) !== JSON.stringify(policyFrom(snapshot.value)))
const available = computed(() => draft.value ? draft.value.total_mbps - draft.value.reserve_mbps - draft.value.margin_mbps : 0)
const validBudget = computed(() => {
  const row = draft.value
  return !!row && budgetKeys.every(key => Number.isInteger(row[key])) && row.total_mbps >= 2 && row.total_mbps <= 100000 &&
    row.reserve_mbps >= 1 && row.margin_mbps >= 0 && available.value >= 1 && available.value * 10 >= row.members.length
})
const validation = computed(() => {
  const row = edited.value
  if (!row) return ''
  if (!validBudget.value) return text('invalidBudget')
  if (row.members.some(m => !Number.isInteger(m.max_mbps) || m.max_mbps < 1 || m.max_mbps > row.total_mbps)) return text('invalidMax')
  if ([row.interface, ...row.members.map(m => m.interface)].some(n => n === 'lo' || n && !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$/.test(n))) return text('invalidInterface')
  if (row.exclude_cidrs.length > 16 || !row.exclude_cidrs.every(validNetwork)) return text('invalidCIDR')
  if (row.members.some(m => !names.value.has(m.host_id) || m.host_id === props.host.id) || selectedIDs.value.size !== row.members.length) return text('unavailable')
  return ''
})
const canSubmit = computed(() => !cannotWrite.value && !removing.value && !validation.value && !!draft.value?.members.length &&
  draft.value.members.length <= 16 && (!current.value || modified.value || snapshot.value?.state === 'degraded'))

function validNetwork(value: string) {
  const [ip, prefix, extra] = value.split('/')
  if (!ip || !prefix || extra !== undefined || !/^[1-9]\d{0,2}$/.test(prefix)) return false
  if (!ip.includes(':')) return Number(prefix) <= 32 && /^\d{1,3}(\.\d{1,3}){3}$/.test(ip) && ip.split('.').every(part => Number(part) <= 255)
  try { return Number(prefix) <= 128 && !!new URL('http://[' + ip + ']').hostname } catch { return false }
}
function rate(kbps?: number | null) {
  if (kbps == null) return '—'
  return kbps > 0 && kbps < 1000 ? `${kbps} Kbps` : `${kbps / 1000} Mbps`
}
function addMember(id: string) {
  const row = draft.value
  if (!row || topologyLocked.value || row.members.length >= 16 || !options.value.some(item => item.value === id)) return
  row.members.push({ host_id: id, interface: '', max_mbps: Math.max(1, Math.min(2, row.total_mbps)) })
}

function accept(result: BandwidthSnapshot, reset: boolean) {
  if (!result || result.primary_id !== props.host.id && !result.members?.some(m => m.host_id === props.host.id)) {
    readError.value = text('unavailable')
    return
  }
  if (reset || !draft.value || !modified.value && !confirmation.value && !mustReload.value) {
    draft.value = policyFrom(result)
    networks.value = draft.value.exclude_cidrs.join('\n')
    mustReload.value = false
    saveError.value = ''
    confirmation.value = undefined
  } else if (draft.value.version !== result.version) {
    mustReload.value = true
    saveError.value = text('stale')
    confirmation.value = undefined
  }
  snapshot.value = result
}
async function load(manual = false, reset = false) {
  if (props.disabled || !props.host.id) return
  if (saving.value) { refreshPending = true; return }
  reader?.abort()
  const controller = reader = new AbortController()
  reading.value = manual
  try {
    const result = await getBandwidth(props.host.id, controller.signal)
    if (controller.signal.aborted) return
    readError.value = ''
    accept(result, reset)
  } catch (error) {
    if (!controller.signal.aborted) {
      confirmation.value = undefined
      readError.value = apiErrorMessage(error)
    }
  } finally {
    if (reader === controller) reading.value = false
  }
}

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
    const result = await saveBandwidth(props.host.id, { ...(enable ? edited.value : policyFrom(row)), enabled: enable }, controller.signal)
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

watch([() => props.host.id, () => props.disabled], ([id, disabled], previous, cleanup) => {
  confirmation.value = undefined
  if (id !== previous?.[0]) {
    snapshot.value = draft.value = undefined
    readError.value = saveError.value = ''
    mustReload.value = false
  }
  if (!disabled && id) {
    const stop = observeChanges(['host_bandwidth'], () => load(), id)
    cleanup(() => { stop(); reader?.abort(); reading.value = false })
  }
}, { immediate: true, flush: 'sync' })
watch(() => props.host.id, () => writer?.abort(), { flush: 'sync' })
onScopeDispose(() => writer?.abort())
</script>

<template>
  <a-drawer :open="true" width="min(680px, 100vw)" :closable="!saving" :keyboard="!saving" :mask-closable="false" @close="!saving && emit('close')">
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
    <div v-if="readError" role="alert" class="issue">
      <span>{{ readError }}</span><a-button size="small" :disabled="disabled || reading" @click="load(true)">{{ text('retry') }}</a-button>
    </div>
    <p v-else-if="!snapshot || !draft" role="status">{{ text('loading') }}</p>
    <template v-if="snapshot && draft">
      <div v-if="isMember">
        <span class="edo-tag"><Server :size="13" aria-hidden="true" />{{ host.name }}</span>
        <p>{{ t('hostBandwidth.managed', { name: nameOf(snapshot.primary_id) }) }}</p>
        <a-button :disabled="disabled || !!readError" @click="emit('primary', snapshot.primary_id)">{{ text('openPrimary') }}</a-button>
      </div>
      <div v-else class="bandwidth">
        <div class="status">
          <span class="edo-meta">
            {{ text('primary') }}<span class="edo-tag"><Server :size="13" aria-hidden="true" />{{ host.name }}</span>
          </span>
          <small v-if="snapshot.sampled_at">{{ text('sampledAt') }} {{ formatDateTime(snapshot.sampled_at, locale) }}</small>
        </div>
        <div v-if="current || removing" class="sample">
          <Gauge aria-hidden="true" :size="16" />{{ text('sample') }} <strong>{{ rate(snapshot.primary_kbps) }}</strong>
        </div>
        <p v-if="snapshot.message" role="status" :class="{ error: snapshot.state === 'degraded' }">{{ snapshot.message }}</p>
        <h3 class="edo-drawer-section-heading">{{ text('budget') }}</h3>
        <div class="parameters">
          <label v-for="key in budgetKeys" :key="key">
            {{ text(key) }}
            <a-input-number v-model:value="draft[key]" :aria-label="text(key)" :disabled="locked" :min="key === 'margin_mbps' ? 0 : key === 'total_mbps' ? 2 : 1" :max="100000" addon-after="Mbps" />
          </label>
        </div>
        <div v-if="validBudget" class="allocation">
          <div class="track" aria-hidden="true">
            <span class="reserve" :style="{ flex: draft.reserve_mbps }" />
            <span class="available" :style="{ flex: available }" />
            <span v-if="draft.margin_mbps" class="margin" :style="{ flex: draft.margin_mbps }" />
          </div>
          <div class="legend">
            <span><i class="reserve" />{{ text('reserve') }} {{ draft.reserve_mbps }} Mbps</span>
            <span><i class="available" />{{ text('available') }} {{ available }} Mbps</span>
            <span><i class="margin" />{{ text('margin') }} {{ draft.margin_mbps }} Mbps</span>
          </div>
        </div>
        <p>{{ text('summary') }}</p>
        <h3 class="edo-drawer-section-heading" data-kit-id="host-bandwidth-members">
          {{ text('members') }} <span class="edo-tag">{{ draft.members.length }} / 16</span>
          <span v-if="appliedTotal !== null" class="edo-tag total" data-tone="success">{{ text('appliedTotal') }} {{ rate(appliedTotal) }}</span>
        </h3>
        <a-select v-if="!current && !removing && draft.members.length < 16 && options.length" class="picker"
          show-search option-filter-prop="label" :value="null" :options="options" :disabled="topologyLocked" :aria-label="text('add')" :placeholder="text('add')" @select="addMember" />
        <p v-if="!draft.members.length">{{ text(options.length ? 'pick' : 'noCandidates') }}</p>
        <div v-else class="members" :class="{ fixed: current || removing }">
          <div class="line headings" aria-hidden="true">
            <span>{{ text('host') }}</span><span>{{ text('device') }}</span><span>{{ text('max') }}</span><span v-if="current || removing">{{ text('applied') }}</span>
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
              <span v-if="current || removing" class="applied"><span>{{ text('applied') }}</span> {{ rate(rates.get(member.host_id)?.applied_kbps || null) }}</span>
              <a-button v-else type="text" size="small" danger :disabled="topologyLocked" :aria-label="t('hostBandwidth.remove', { name: nameOf(member.host_id) })" @click="draft.members.splice(index, 1)">
                <Trash2 :size="14" aria-hidden="true" />
              </a-button>
            </div>
            <small v-if="rates.get(member.host_id)?.message" :class="{ error: rates.get(member.host_id)?.state === 'degraded' }">{{ rates.get(member.host_id)?.message }}</small>
          </div>
        </div>
        <p v-if="current || removing">{{ text('locked') }}</p>
        <h3 class="edo-drawer-section-heading"><Network :size="15" aria-hidden="true" />{{ text('network') }}</h3>
        <div class="networks">
          <label>{{ text('primaryDevice') }}
            <a-input v-model:value="draft.interface" :aria-label="text('primaryDevice')" :maxlength="15" :placeholder="text('auto')" :disabled="topologyLocked" />
          </label>
          <label>{{ text('cidrs') }}
            <a-textarea v-model:value="networks" :aria-label="text('cidrs')" :placeholder="text('cidrPlaceholder')" :auto-size="{ minRows: 1, maxRows: 4 }" :disabled="topologyLocked" />
          </label>
        </div>
        <p>{{ text('networkHelp') }}</p>
      </div>
    </template>
    <template #footer>
      <div v-if="saveError || validation && !isMember && confirmation !== 'disable'" class="issue" role="alert">
        <span>{{ saveError || validation }}</span>
        <a-button v-if="mustReload" size="small" :disabled="disabled || reading" @click="load(true, true)">{{ text('reload') }}</a-button>
      </div>
      <p v-if="confirmation" class="confirmation" role="alert">{{ text(confirmation + 'Hint') }}</p>
      <div class="edo-drawer-actions">
        <a-button v-if="(current || removing) && !isMember && !confirmation" danger class="stop" :disabled="!!cannotWrite" @click="submit(false)">{{ text(removing ? 'retryRemoval' : 'disable') }}</a-button>
        <a-button :disabled="saving" @click="confirmation ? confirmation = undefined : emit('close')">{{ text(confirmation ? 'cancel' : 'close') }}</a-button>
        <a-button v-if="snapshot && !isMember && (!removing || confirmation)" type="primary" data-kit-id="host-bandwidth-save" :loading="saving" :danger="confirmation === 'disable'"
          :disabled="confirmation === 'disable' ? !!cannotWrite : !canSubmit" @click="submit(confirmation !== 'disable')">
          {{ text(confirmation === 'disable' ? 'confirmDisable' : confirmation ? 'confirmEnable' : current ? 'save' : 'enable') }}
        </a-button>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.bandwidth { min-width: 0; font-size: 13px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.status, .sample, .legend, .legend span, .issue, .edo-drawer-section-heading { display: flex; align-items: center; gap: 8px; }
.status, .issue { justify-content: space-between; flex-wrap: wrap; }
p, small, .legend, .headings { color: var(--edo-muted); font-size: 12px; }
p { margin: 9px 0 0; line-height: 1.65; }
.sample { margin-top: 10px; }
.sample strong { color: var(--edo-primary); font-size: 16px; }
.edo-drawer-section-heading { margin-top: 18px; margin-bottom: 12px; flex-wrap: wrap; }
.total { margin-inline-start: auto; }
.parameters, .networks, .line { display: grid; gap: 12px; }
.parameters { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.networks { grid-template-columns: minmax(0, 2fr) minmax(0, 3fr); align-items: start; }
label { display: grid; min-width: 0; gap: 6px; }
.picker, label :deep(.ant-input-number-group-wrapper), label :deep(.ant-input-number) { width: 100%; max-width: 100%; }
label :deep(.ant-input-number-group-addon) { padding-inline: 7px; color: var(--edo-muted); font-size: 12px; }
.allocation { margin-top: 15px; }
.track { display: flex; height: 8px; border-radius: 4px; overflow: hidden; gap: 2px; }
.legend { margin-top: 7px; gap: 6px 16px; flex-wrap: wrap; }
.legend span { gap: 6px; }
.legend i { width: 8px; height: 8px; border-radius: 50%; }
.reserve { background: var(--edo-primary); }
.available { background: var(--edo-success, #27986c); }
.margin { background: color-mix(in srgb, var(--edo-muted) 50%, var(--edo-surface)); }
.picker + .members { margin-top: 12px; }
.line { grid-template-columns: minmax(0, 1fr) 120px 148px 28px; align-items: center; }
.fixed .line { grid-template-columns: minmax(0, 1fr) 112px 144px 106px; }
.member { border-top: 1px solid var(--edo-border); padding: 10px 0; }
.member:last-child { padding-bottom: 0; }
.member small { display: block; margin-top: 5px; }
.name { font-weight: 500; }
.headings { margin-bottom: 7px; }
.line label > span:first-child, .applied > span { display: none; }
.error, .issue { color: var(--edo-button-danger-text); }
.issue, .confirmation { margin: 0 0 10px; font-size: 13px; overflow-wrap: anywhere; }
.confirmation { color: var(--edo-text); }
.stop { margin-inline-end: auto; }
@media (max-width: 590px) {
  .members .line { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 8px 12px; }
  .members .headings { display: none; }
  .line .name { grid-column: 1; }
  .line > button, .line > .applied { grid-column: 2; grid-row: 1; justify-self: end; }
  .line label > span:first-child, .applied > span { display: inline; color: var(--edo-muted); font-size: 12px; }
  .parameters { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .parameters > :first-child { grid-column: 1 / -1; }
  .networks { grid-template-columns: minmax(0, 1fr); }
}
</style>
