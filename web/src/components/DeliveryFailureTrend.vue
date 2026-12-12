<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { init, use, type EChartsType } from 'echarts/core'
import { BarChart } from 'echarts/charts'
import { GridComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { useOverviewData } from '@/composables/useOverviewData'
import { useAuthStore } from '@/stores/auth'
import { failureSummary, type RunOverview } from '@/utils/deliveryOverview'

const props = withDefaults(defineProps<{ height?: number }>(), { height: 132 })
const router = useRouter()
const auth = useAuthStore()
const canReadRuns = computed(() => auth.canAny(['pipeline_run.read']))
const days = ref(7)
const ranges = [7, 30, 90].map(value => ({ value, label: value + ' 天' }))
const { data, error, loading, load } = useOverviewData<RunOverview>('/pipeline-runs/overview', () => canReadRuns.value, () => days.value)
const summary = computed(() => data.value ? failureSummary(data.value.failures) : null)
const canvas = ref<HTMLElement>()
let plot: EChartsType | undefined, observer: ResizeObserver | undefined


use([BarChart, GridComponent, TooltipComponent, CanvasRenderer])

const hasFailures = computed(() => Boolean(summary.value && (summary.value.pipelineTotal + summary.value.releasePlanTotal) > 0))
const runsTarget = { path: '/release-plans', query: { view: 'runs', status: 'failed' } }
const openPipelineFailures = () => {
  const buckets = summary.value?.buckets
  if (!buckets?.length) return
  void router.push({ ...runsTarget, query: { ...runsTarget.query, from: new Date(buckets[0].start).toISOString(), to: new Date(buckets[buckets.length - 1].end).toISOString() } })
}
const openReleasePlanFailures = () => void router.push({ path: '/release-plans', query: { view: 'plans' } })
const openDay = (index: number) => {
  const bucket = summary.value?.buckets[index]
  if (!bucket) return
  void router.push({ path: '/release-plans', query: { view: 'runs', status: 'failed', from: new Date(bucket.start).toISOString(), to: new Date(bucket.end).toISOString() } })
}
function seriesColor(name: string, fallback: string) {
  const style = canvas.value ? getComputedStyle(canvas.value) : null
  return style?.getPropertyValue(name).trim() || fallback
}

function render() {
  if (!canvas.value) return
  const width = canvas.value.clientWidth
  const data = summary.value
  if (!width || !data) return
  if (!plot) {
    plot = init(canvas.value, undefined, { renderer: 'canvas', width, height: props.height })
    plot.on('click', (event: unknown) => {
      const detail = event as { seriesName?: string; dataIndex?: number }
      if (detail.seriesName && detail.dataIndex != null) openDay(detail.dataIndex)
    })
  }
  plot.resize({ width, height: props.height, silent: true })
  plot.setOption({
    animation: false,
    grid: { left: 30, right: 8, top: 12, bottom: 22 },
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    xAxis: {
      type: 'category',
      data: data.buckets.map(item => item.label),
      axisTick: { show: false },
      axisLine: { lineStyle: { color: '#cbd5e1' } },
      axisLabel: { color: '#64748b', fontSize: 11, hideOverlap: true },
    },
    yAxis: { type: 'value', minInterval: 1, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { lineStyle: { color: '#eef2f7' } } },
    series: [
      { name: '流水线失败', type: 'bar', stack: 'failure', barMaxWidth: 20, itemStyle: { color: seriesColor('--edo-primary', '#4f6ef7') }, data: data.buckets.map(item => item.pipeline) },
      { name: '发布计划失败', type: 'bar', stack: 'failure', barMaxWidth: 20, itemStyle: { color: seriesColor('--edo-warning', '#a76809') }, data: data.buckets.map(item => item.releasePlan) },
    ],
  }, { notMerge: true, silent: true })
}

onMounted(() => {
  observer = new ResizeObserver(() => render())
  if (canvas.value) observer.observe(canvas.value)
})
watch(canvas, (element, previous) => {
  if (previous) observer?.unobserve(previous)
  plot?.dispose()
  plot = undefined
  if (element) observer?.observe(element)
})
watch(summary, async () => {
  await nextTick()
  if (summary.value) render()
  else plot?.clear()
})
onBeforeUnmount(() => {
  observer?.disconnect()
  plot?.dispose()
  plot = undefined
})
</script>

<template>
  <article class="failure-panel vben-card" aria-label="交付失败">
    <header>
      <div><span>交付失败</span><h3>流水线失败与发布计划失败</h3></div>
      <div class="failure-tools">
        <a-segmented v-model:value="days" :options="ranges" aria-label="失败统计范围" />
        <button type="button" class="failure-chip pipeline" :disabled="!summary" @click="openPipelineFailures">
          流水线失败 <strong>{{ summary ? summary.pipelineTotal : '—' }}</strong>
        </button>
        <button type="button" class="failure-chip release" :disabled="!summary || !auth.canAny(['release_plan.read'])" @click="openReleasePlanFailures">
          发布计划失败 <strong>{{ summary ? summary.releasePlanTotal : '—' }}</strong>
        </button>
      </div>
    </header>
    <a-alert v-if="!canReadRuns" type="info" show-icon message="缺少流水线读取权限，无法统计交付失败" />
    <a-alert v-else-if="error && !summary" type="warning" show-icon :message="error"><template #action><a-button size="small" @click="load">重试</a-button></template></a-alert>
    <a-spin v-else :spinning="loading && !summary">
      <p v-if="summary && !hasFailures" class="failure-empty">最近 {{ days }} 天没有失败记录</p>
      <div v-show="!summary || hasFailures" ref="canvas" class="failure-chart" :style="{ height: props.height + 'px' }" />
      <p class="failure-note">
        按北京时间统计全部失败运行。发布计划按执行批次去重，计入最后失败日。
        <a-button v-if="error" size="small" @click="load">更新失败，重试</a-button>
      </p>
    </a-spin>
  </article>
</template>

<style scoped>
.failure-panel { display: grid; gap: 10px; padding: 16px 18px; }
.failure-panel > header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; }
.failure-panel header span { color: var(--edo-muted); font-size: 12px; }
.failure-panel h3 { margin: 2px 0 0; font-size: 15px; }
.failure-tools { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.failure-chip { display: inline-flex; align-items: center; gap: 8px; padding: 5px 12px; border: 1px solid var(--edo-border); border-radius: 999px; background: var(--edo-surface); color: var(--edo-text); font-size: 12px; cursor: pointer; }
.failure-chip strong { font-size: 13px; }
.failure-chip.pipeline strong { color: var(--edo-primary); }
.failure-chip.release strong { color: var(--edo-warning, #a76809); }
.failure-chip:hover:not(:disabled), .failure-chip:focus-visible { border-color: var(--edo-primary); }
.failure-chip:disabled { cursor: not-allowed; opacity: .6; }
.failure-chart { width: 100%; }
.failure-empty { margin: 0; padding: 34px 0; color: var(--edo-muted); font-size: 13px; text-align: center; }
.failure-note { margin: 2px 0 0; color: var(--edo-muted); font-size: 12px; }
</style>
