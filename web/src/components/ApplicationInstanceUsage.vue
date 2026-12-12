<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown } from 'lucide-vue-next'
import { formatKubeCPU, formatKubeMemory } from '@/api/kubernetes'
import type { RuntimeUsage } from '@/types/deploymentRuntime'
import type { ResourceSnapshot } from '@/types/resourceSnapshot'
import { deploymentUsage } from '@/utils/deploymentUsage'
import { usagePreference, type UsageMinutes } from '@/utils/monitorTimeRange'
import MonitorTimeRange from './MonitorTimeRange.vue'

const MetricTrend = defineAsyncComponent(() => import('./MetricTrend.vue'))
const props = defineProps<{
  instance?: string
  userId?: string
  projectId?: string
  usage?: RuntimeUsage
  snapshot?: ResourceSnapshot
  failed?: boolean
  loading?: boolean
}>()
const emit = defineEmits<{ 'range-change': [minutes: number] }>()
const { t, locale } = useI18n()
const panelID = useId()
const expanded = ref(false)
const preference = computed(() => usagePreference(props.userId, props.projectId))
const minutes = ref<UsageMinutes>(preference.value.read())
const data = computed(() => deploymentUsage(props.usage, props.snapshot, props.failed, expanded.value ? minutes.value : 15))
const available = computed(() => data.value.state === 'ok' || data.value.state === 'stale')
const toggleLabel = computed(() => t(expanded.value ? 'applicationCard.usageCollapse' : 'applicationCard.usageExpand'))
const range = computed(() => ({ from: data.value.from, to: data.value.to }))
const waiting = computed(() => props.loading && minutes.value > 15 &&
  (!props.usage?.from || Date.parse(props.usage.from) / 1000 > data.value.from + 1))
const firstSample = computed(() => {
  const first = data.value.timestamps[0]
  if (!first || first - data.value.from <= (props.usage?.interval_seconds || 30) * 2.5) return ''
  const date = minutes.value >= 1440 ? { month: '2-digit', day: '2-digit' } as const : {}
  return new Date(first * 1000).toLocaleString(locale.value, { ...date, timeZone: 'Asia/Shanghai', hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' })
})
const lines = computed(() => {
  const { timestamps, cpu, memory } = data.value
  return [
    { name: 'CPU', timestamps, values: cpu, format: (v: number) => formatKubeCPU(v / 1000, expanded.value && v < 0.03) },
    { name: t('applicationCard.usageMemory'), timestamps, values: memory, format: (v: number) => formatKubeMemory(v) },
  ]
})
function toggle() {
  expanded.value = !expanded.value
  emit('range-change', expanded.value ? minutes.value : 0)
}
function selectRange(value: UsageMinutes) {
  if (minutes.value === value) return
  minutes.value = value
  preference.value.write(value)
  emit('range-change', value)
}
watch(available, valid => {
  if (!valid && expanded.value) toggle()
})
onBeforeUnmount(() => { if (expanded.value) emit('range-change', 0) })
</script>

<template>
  <div class="instance-usage" :class="{ 'has-usage': available, 'is-expanded': expanded }" @click="available && toggle()">
    <template v-if="available">
      <div v-for="line in lines" :key="line.name" class="usage-metric">
        <div><span>{{ line.name }}</span><strong>{{ line.format(line.values.at(-1)!) }}</strong></div>
        <MetricTrend v-if="!expanded" :height="28" :line="line" />
      </div>
      <button type="button" class="usage-toggle" :title="toggleLabel" :aria-label="[toggleLabel, instance].filter(Boolean).join(' · ')"
        :aria-expanded="expanded" :aria-controls="expanded ? panelID : undefined" @click.stop="toggle">
        <ChevronDown :size="16" aria-hidden="true" />
      </button>
      <span v-if="data.state === 'stale'" class="usage-stale">{{ t('applicationCard.usageStale') }}</span>
    </template>
    <span v-else class="usage-status">{{ data.state === 'pending' ? t('applicationCard.usagePending') : data.state === 'unavailable' ? t('applicationCard.usageUnavailable') : '—' }}</span>
  </div>
  <section v-if="expanded && available" :id="panelID" class="usage-detail" :aria-label="[instance, t('applicationCard.usageTitle')].filter(Boolean).join(' · ')">
    <div class="usage-toolbar">
      <span v-if="waiting" role="status">{{ t('applicationCard.usageLoading') }}</span>
      <span v-else-if="usage?.history_partial && minutes > 60" role="status">{{ t('applicationCard.usagePartial') }}</span>
      <span v-else-if="firstSample">{{ t('applicationCard.usageSince', { time: firstSample }) }}</span>
      <MonitorTimeRange class="usage-range" :model-value="minutes" @update:model-value="selectRange" />
    </div>
    <div class="usage-graphs" :aria-busy="waiting">
      <div v-for="line in lines" :key="line.name" class="usage-graph">
        <div class="usage-caption">
          <strong>{{ line.name }}</strong>
          <span v-if="!waiting">{{ t('applicationCard.usagePeak') }} {{ line.format(Math.max(...line.values.filter(v => v !== null))) }}</span>
        </div>
        <MetricTrend :height="145" :line="line" :range="range" />
      </div>
    </div>
  </section>
</template>

<style scoped>
.instance-usage {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr)) 24px;
  gap: 0 10px;
  align-items: center;
  padding: 6px 10px 6px 0;
  color: var(--edo-muted);
  font-size: 12px;
}
.has-usage { cursor: pointer; }
.usage-toggle {
  display: grid;
  place-items: center;
  padding: 0;
  width: 24px;
  height: 26px;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--edo-muted);
  cursor: pointer;
}
.has-usage:hover .usage-toggle, .usage-toggle:focus-visible, .is-expanded .usage-toggle { color: var(--edo-primary); background: var(--edo-primary-soft); }
.usage-toggle:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; }
.is-expanded .usage-toggle svg { transform: rotate(180deg); }
.usage-metric, .usage-graph { min-width: 0; }
.usage-metric:nth-child(2), .usage-graph:nth-child(2) { --edo-primary: var(--apps-success); }
.usage-metric > div:first-child { display: flex; align-items: baseline; flex-wrap: wrap; justify-content: space-between; gap: 0 6px; }
.usage-metric strong { font-weight: 600; color: var(--edo-text); font-variant-numeric: tabular-nums; white-space: nowrap; }
.usage-status, .usage-stale { grid-column: 1 / -1; }
.usage-stale { color: var(--apps-warning); }
.usage-detail {
  grid-column: 1 / -1;
  min-width: 0;
  padding: 4px 14px 12px;
  color: var(--edo-muted);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.usage-toolbar, .usage-caption { display: flex; align-items: center; gap: 6px 12px; flex-wrap: wrap; justify-content: space-between; }
.usage-toolbar { margin-bottom: 10px; }
.usage-range { margin-inline-start: auto; flex-direction: row-reverse; }
.usage-graphs { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
.usage-graph { border: 1px solid var(--edo-border); border-radius: 8px; padding: 10px 12px 6px; background: var(--edo-surface); }
.usage-caption strong { display: flex; align-items: center; gap: 6px; font-weight: 600; color: var(--edo-text); }
.usage-caption strong::before { content: ''; width: 12px; height: 3px; border-radius: 2px; background: var(--edo-primary); }
@container application-instances (max-width: 900px) {
  .instance-usage { padding: 0 14px 8px; }
  .instance-usage:not(.is-expanded) .usage-metric { display: grid; grid-template-columns: auto 1fr; gap: 12px; align-items: center; }
  .usage-metric > div:first-child { gap: 0 8px; }
}
@container application-instances (max-width: 720px) {
  .usage-graphs { grid-template-columns: minmax(0, 1fr); }
}
@container application-instances (max-width: 520px) {
  .instance-usage, .usage-detail { padding-inline: 10px; }
  .instance-usage:not(.is-expanded) .usage-metric { display: block; }
  .usage-graph { padding-inline: 8px; }
}
</style>
