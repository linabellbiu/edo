<script setup lang="ts">
import { computed, defineAsyncComponent } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatKubeCPU, formatKubeMemory } from '@/api/kubernetes'
import type { RuntimeUsage } from '@/types/deploymentRuntime'
import type { ResourceSnapshot } from '@/types/resourceSnapshot'
import { deploymentUsage } from '@/utils/deploymentUsage'

const MetricTrend = defineAsyncComponent(() => import('./MetricTrend.vue'))
const props = defineProps<{ usage?: RuntimeUsage; snapshot?: ResourceSnapshot; failed?: boolean }>()
const { t } = useI18n()
const data = computed(() => deploymentUsage(props.usage, props.snapshot, props.failed))
const lines = computed(() => {
  const { timestamps, cpu, memory } = data.value
  return [
    { name: 'CPU', timestamps, values: cpu, format: (v: number) => formatKubeCPU(v / 1000) },
    { name: t('applicationCard.usageMemory'), timestamps, values: memory, format: formatKubeMemory },
  ]
})
</script>

<template>
  <div class="instance-usage" :class="{ 'is-stale': data.state === 'stale' }">
    <template v-if="data.state === 'ok' || data.state === 'stale'">
      <div v-for="line in lines" :key="line.name" class="usage-metric">
        <div><span>{{ line.name }}</span><strong>{{ line.format(line.values.at(-1)!) }}</strong></div>
        <MetricTrend :height="28" :line="line" />
      </div>
      <span v-if="data.state === 'stale'" class="usage-stale">{{ t('applicationCard.usageStale') }}</span>
    </template>
    <span v-else class="usage-status">{{ data.state === 'pending' ? t('applicationCard.usagePending') : data.state === 'unavailable' ? t('applicationCard.usageUnavailable') : '—' }}</span>
  </div>
</template>

<style scoped>
.instance-usage {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 0 18px;
  align-items: center;
  padding: 6px 14px 6px 0;
  color: var(--edo-muted);
  font-size: 12px;
}
.usage-metric { min-width: 0; }
.usage-metric:nth-child(2) { --edo-primary: var(--apps-success); }
.usage-metric > div:first-child { display: flex; align-items: baseline; flex-wrap: wrap; justify-content: space-between; gap: 0 6px; }
.usage-metric strong { font-weight: 600; color: var(--edo-text); font-variant-numeric: tabular-nums; white-space: nowrap; }
.usage-status, .usage-stale { grid-column: 1 / -1; }
.usage-stale { color: var(--apps-warning); }
@container application-instances (max-width: 900px) {
  .instance-usage { padding: 0 14px 8px; }
  .usage-metric { display: grid; grid-template-columns: auto 1fr; gap: 12px; align-items: center; }
  .usage-metric > div:first-child { gap: 0 8px; }
}
@container application-instances (max-width: 520px) {
  .instance-usage { padding-inline: 10px; }
  .usage-metric { display: block; }
}
</style>
