<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RefreshCw } from 'lucide-vue-next'

import PageToolbar from '@/components/PageToolbar.vue'
import ProjectDeliveryOverview from '@/components/ProjectDeliveryOverview.vue'
import { useAuthStore } from '@/stores/auth'
import { useRouter } from 'vue-router'
import { useSystemStore } from '@/stores/system'

const system = useSystemStore()
const auth = useAuthStore()
const router = useRouter()
const overview = ref<InstanceType<typeof ProjectDeliveryOverview>>()
const canConfigureDelivery = computed(() => ['application.read', 'workflow.read', 'workflow.create'].every(permission => auth.canAny([permission])))
const quickRelease = () => router.push({ path: '/applications', query: { delivery_kind: 'quick' } })
const { t } = useI18n()
const manualRefreshing = ref(false)
const history = ref<Array<number | null>>([])
let timer = 0
let disposed = false

const checkKeys = ['database', 'redis', 'nats', 'builder'] as const
const healthyCount = computed(() => checkKeys.filter(key => system.ready?.checks?.[key] === 'ok').length)
const checkCount = computed(() => checkKeys.filter(key => system.ready?.checks?.[key] !== undefined).length)
const healthPercent = computed(() => {
  const checks = system.ready?.checks
  if (!checks || !['ok', 'degraded', 'failed'].includes(system.ready?.status || '') || !(['database', 'redis', 'nats'] as const).every(key => ['ok', 'failed'].includes(checks[key])) || !['ok', 'unavailable'].includes(checks.builder)) return null
  return Math.round((healthyCount.value / checkCount.value) * 100)
})
const healthStatus = computed(() => {
  if (system.failed) return { color: 'default', label: system.ready ? 'dashboard.stale' : 'dashboard.syncFailed' }
  if (healthPercent.value === null) return { color: 'default', label: 'dashboard.noData' }
  if (system.ready?.status === 'ok') return { color: 'success', label: 'dashboard.healthy' }
  if (system.ready?.status === 'degraded') return { color: 'warning', label: 'dashboard.degraded' }
  return { color: 'error', label: 'dashboard.failed' }
})
const chartY = (value: number) => 80 - value * .8
const points = computed(() => history.value.map((value, index) => value === null ? null : { x: (index / Math.max(1, history.value.length - 1)) * 100, y: chartY(value) }))
const segments = computed(() => {
  const result: Array<Array<{ x: number; y: number }>> = []
  let segment: Array<{ x: number; y: number }> = []
  for (const point of points.value) {
    if (point) { segment.push(point) }
    else if (segment.length) { result.push(segment); segment = [] }
  }
  if (segment.length) result.push(segment)
  return result
})
const serviceValue = (value: unknown) => value === 'ok' ? '正常' : value === 'failed' ? '异常' : '—'
const cards = computed(() => [
  { key: 'overall', label: '基础服务', value: healthPercent.value === null ? '—' : `${healthPercent.value}%`, status: healthPercent.value === null || system.ready?.status === 'degraded' ? undefined : system.ready?.status },
  { key: 'database', label: '数据服务', value: serviceValue(system.ready?.checks?.database), status: system.ready?.checks?.database },
  { key: 'redis', label: '缓存服务', value: serviceValue(system.ready?.checks?.redis), status: system.ready?.checks?.redis },
  { key: 'nats', label: '任务服务', value: serviceValue(system.ready?.checks?.nats), status: system.ready?.checks?.nats },
])

async function refresh(manual = false) {
  if (disposed || (manual ? manualRefreshing.value : system.loading)) return
  if (manual) { manualRefreshing.value = true; overview.value?.refresh() }
  try {
    const accepted = await system.refresh()
    if (!accepted || disposed) return
    // 查询失败时保留卡片快照，但趋势图必须保留缺测断点。
    history.value = [...history.value, system.failed ? null : healthPercent.value].slice(-24)
  } finally {
    if (manual) manualRefreshing.value = false
  }
}

onMounted(() => {
  void refresh()
  timer = window.setInterval(() => void refresh(), 15_000)
})
onBeforeUnmount(() => { disposed = true; window.clearInterval(timer) })
</script>

<template>
  <div class="analytics-page">
    <PageToolbar>
      <template #filters><span class="overview-sync-status">基础服务上次同步 {{ system.updatedAt?.toLocaleTimeString('zh-CN', { hour12: false }) || '—' }}</span></template>
      <div class="overview-refresh">
        <span class="overview-sync-status" role="status">{{ system.failed ? t(system.ready ? 'dashboard.syncFailedStale' : 'dashboard.syncFailed') : '' }}</span>
        <a-button v-if="canConfigureDelivery" type="primary" @click="quickRelease">快速发布</a-button>
        <a-button :loading="manualRefreshing" @click="refresh(true)"><RefreshCw :size="15" />{{ t('common.refresh') }}</a-button>
      </div>
    </PageToolbar>

    <ProjectDeliveryOverview ref="overview" />
    <section class="trend-card vben-card">
      <div class="card-heading">
        <strong>服务状态趋势</strong>
        <a-tag :color="healthStatus.color">{{ t(healthStatus.label) }}</a-tag>
        <span v-for="card in cards" :key="card.key">{{ card.label }} <b>{{ card.value }}</b></span>
        <span>构建器 <b>{{ system.ready?.checks?.builder === 'ok' ? '正常' : system.ready?.checks?.builder === 'unavailable' ? '不可用' : '—' }}</b></span>
        <span>每 15 秒检查一次，保留最近 24 次</span>
      </div>
      <div class="trend-chart">
        <div v-for="line in 5" :key="line" class="grid-line" :style="{ top: `${chartY(100 - line * 20)}%` }"><span>{{ 100 - line * 20 }}%</span></div>
        <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-label="服务可用性趋势">
          <defs><linearGradient id="availability-area" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#6f8cff" stop-opacity=".5"/><stop offset="1" stop-color="#6f8cff" stop-opacity=".04"/></linearGradient></defs>
          <g v-for="(segment, index) in segments" :key="index">
            <polygon v-if="segment.length > 1" :points="`${segment[0]?.x},${chartY(0)} ${segment.map(point => `${point.x},${point.y}`).join(' ')} ${segment[segment.length - 1]?.x},${chartY(0)}`" fill="url(#availability-area)" />
            <polyline v-if="segment.length > 1" :points="segment.map(point => `${point.x},${point.y}`).join(' ')" fill="none" stroke="#5b7cfa" stroke-width="1.4" vector-effect="non-scaling-stroke" />
            <circle v-else :cx="segment[0]?.x" :cy="segment[0]?.y" r=".8" fill="#5b7cfa" />
          </g>
        </svg>
      </div>
    </section>

  </div>
</template>

<style scoped>
.overview-refresh, .card-heading { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; min-width: 0; }
.overview-sync-status, .card-heading span { color: var(--edo-muted); font-size: 12px; }
.card-heading { gap: 8px 14px; }
.card-heading b { font-weight: 500; color: var(--edo-text); }
.trend-card { margin-top: 12px; padding: 14px 16px 0; }
.trend-chart { position: relative; height: 120px; margin: 20px 0 0 48px; }.trend-chart svg { position: absolute; inset: 0; width: 100%; height: 100%; overflow: visible; }.grid-line { position: absolute; right: 0; left: 0; border-top: 1px dashed var(--edo-border); }.grid-line span { position: absolute; top: -9px; left: -44px; color: var(--edo-muted); font-size: 11px; }
</style>
