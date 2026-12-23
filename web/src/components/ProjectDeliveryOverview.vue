<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { InfrastructureHostStatus } from '@/api/infrastructure'
import { useOverviewData } from '@/composables/useOverviewData'
import { useAuthStore } from '@/stores/auth'
import type { ClusterConnection } from '@/utils/clusterConnection'
import { deliveryTotals, meanDuration, successRate, type DeliveryDay, type DeliveryOverview, type RunOverview } from '@/utils/deliveryOverview'

const router = useRouter()
const auth = useAuthStore()
const canDeployments = () => auth.canAny(['deployment.read'])
const canApplications = () => canDeployments() && auth.canAny(['application.read'])
const canRuns = () => auth.canAny(['pipeline_run.read'])
const canClusters = () => auth.canAny(['cluster.read'])
const canHosts = () => canClusters() || canDeployments()
const deployments = useOverviewData<DeliveryOverview>('/deployments/overview', canDeployments, () => 30)
const runs = useOverviewData<RunOverview>('/pipeline-runs/overview', canRuns)
const applications = useOverviewData<{ states: { state: string; total: number }[] }>('/deployments/overview/applications', canApplications)
const hosts = useOverviewData<{ hosts: InfrastructureHostStatus[] }>('/hosts/statuses', canHosts)
const clusters = useOverviewData<{ statuses: ClusterConnection[] }>('/kubernetes/clusters/connection-statuses', canClusters)
const containers = useOverviewData<{ total: number; abnormal: number; endpoints: number; unavailable: number }>('/docker/containers/overview', canClusters)
const areas = [deployments, runs, applications, hosts, clusters, containers]
function refresh() { for (const area of areas) void area.load() }
defineExpose({ refresh })

const range = ref(7)
const ranges = [7, 30].map(value => ({ label: value + ' 天', value }))
const preference = computed(() => JSON.stringify(['edo.overview.days', auth.user?.id, auth.user?.project_id]))
watch(preference, key => {
  try { range.value = localStorage.getItem(key) === '30' ? 30 : 7 } catch { range.value = 7 }
}, { immediate: true })
watch(range, value => {
  try { localStorage.setItem(preference.value, String(value)) } catch { /* 浏览器禁用存储时仅本页生效。 */ }
})
const today = computed(() => deployments.data.value?.days.at(-1))
const days = computed(() => deployments.data.value?.days.slice(-range.value) ?? [])
const totals = computed(() => days.value.length ? deliveryTotals(days.value) : undefined)
const peak = computed(() => Math.max(1, ...days.value.map(day => day.total)))
const date = ref('')
const chartScroll = ref<HTMLDivElement>()
watch([chartScroll, range], ([node]) => {
  if (node) node.scrollLeft = node.scrollWidth
}, { flush: 'post' })
watch([range, preference], () => { date.value = '' })
const selected = computed(() => days.value.find(day => day.date === date.value) ?? today.value)
const metrics = (day?: DeliveryDay) => [
  ['发布次数', day?.total ?? '—'], ['成功率', successRate(day)], ['失败次数', day?.failed ?? '—'], ['平均耗时', meanDuration(day)],
]
const statusLabels: Record<string, string> = {
  succeeded: '成功', failed: '失败', queued: '排队中', awaiting_approval: '待审批', running: '执行中',
  canceled: '已取消', disabled: '已停用', removed: '实例已移除', undeployed: '尚未部署',
}
function dayDescription(day: DeliveryDay) {
  return day.date + '，共 ' + day.total + ' 次，成功 ' + day.succeeded + ' 次，失败 ' + day.failed + ' 次，回退 ' + day.rollbacks + ' 次，平均耗时 ' + meanDuration(day)
}
const tasks = computed(() => [
  ['awaiting_approval', '待审批'], ['ready', '等待执行'], ['blocked', '已阻塞'], ['running', '执行中'], ['detected', '已检测'],
].map(([status, label]) => ({
  status, label, total: runs.data.value ? runs.data.value.pending[status] ?? 0 : '—',
  id: runs.data.value?.first[status],
})))
const appStates = computed(() => {
  const counts = new Map(applications.data.value?.states.map(item => [item.state, item.total]))
  return Object.entries(statusLabels)
    .filter(([state]) => ['succeeded', 'failed', 'disabled', 'undeployed'].includes(state) || counts.has(state))
    .map(([state, label]) => ({ state, label, total: applications.data.value ? counts.get(state) ?? 0 : '—' }))
})
function openRun(id?: string) {
  if (id && canRuns()) void router.push({ path: '/release-plans', query: { view: 'runs', run: id } })
}
function coverage(known: number, affected: number, unknown: number) {
  return { value: known || !unknown ? affected : '—', detail: unknown ? unknown + ' 项待确认' : '' }
}
const infrastructure = computed(() => {
  const active = hosts.data.value?.hosts.filter(host => host.is_active).map(host => host.capabilities?.find(c => c.kind === 'ssh' || c.kind === 'local_exec')?.status)
  const hostKnown = active?.filter(status => status === 'ready' || status === 'unreachable') ?? []
  const connections = clusters.data.value?.statuses.filter(status => status.reason !== 'disabled')
  const valid = connections?.filter(item => ['connected', 'unreachable', 'restricted'].includes(item.status) && (!item.expires_at || Date.parse(item.expires_at) > Date.now())) ?? []
  const snapshot = containers.data.value
  return [
    { label: '主机未连接', target: '/hosts', area: hosts, result: active && coverage(hostKnown.length, hostKnown.filter(s => s === 'unreachable').length, active.length - hostKnown.length) },
    ...(canClusters() ? [
      { label: '集群未连接或受限', target: '/hosts?view=clusters', area: clusters, result: connections && coverage(valid.length, valid.filter(item => item.status !== 'connected').length, connections.length - valid.length) },
      { label: '异常容器', target: '/hosts?view=resources', area: containers, result: snapshot && coverage(snapshot.endpoints - snapshot.unavailable, snapshot.abnormal, snapshot.unavailable) },
    ] : []),
  ]
})
const created = (value: string) => new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })
</script>

<template>
  <div v-if="canDeployments() || canRuns() || canHosts()" class="delivery-grid">
    <section v-if="canDeployments()" class="vben-card delivery-panel main">
      <header>
        <strong>今日交付</strong>
        <span class="edo-tag">北京时间</span>
        <a-button v-if="deployments.error.value" size="small" :title="deployments.error.value" @click="deployments.load">{{ today ? '更新失败' : '读取失败' }}，重试</a-button>
      </header>
      <div class="numbers">
        <div v-for="[label, value] in metrics(today)" :key="label">
          <span>{{ label }}</span><b :class="{ failed: label === '失败次数' && today?.failed }">{{ value }}</b>
        </div>
      </div>
      <header class="chart-title">
        <strong>发布趋势</strong>
        <a-segmented v-model:value="range" :options="ranges" aria-label="发布统计范围" />
      </header>
      <div v-if="totals?.total" class="summary">
        <span>日均 {{ (totals.total / range).toFixed(1) }} 次</span><span>成功率 {{ successRate(totals) }}</span>
        <span>平均耗时 {{ meanDuration(totals) }}</span><span>回退 {{ totals.rollbacks }} 次</span>
      </div>
      <div v-if="totals?.total" ref="chartScroll" class="trend-scroll">
        <div class="trend" :class="{ month: range === 30 }" role="group" aria-label="每日发布，选择日期查看数据">
          <button v-for="(day, i) in days" :key="day.date" type="button" :aria-label="dayDescription(day)"
            :aria-pressed="selected?.date === day.date" :title="dayDescription(day)" @click="date = day.date" @focus="date = day.date">
            <span class="bar">
              <i class="other" :style="{ height: (day.total - day.succeeded - day.failed) * 100 / peak + '%' }" />
              <i class="bad" :style="{ height: day.failed * 100 / peak + '%' }" />
              <i class="good" :style="{ height: day.succeeded * 100 / peak + '%' }" />
            </span>
            <span>{{ range === 7 || i % 5 === 0 || i === range - 1 ? day.date.slice(5) : ' ' }}</span>
          </button>
        </div>
      </div>
      <div v-else-if="totals" class="trend-empty" role="status">近 {{ range }} 天暂无发布记录</div>
      <div v-if="selected && totals?.total" class="summary">
        <b class="edo-meta"><time :datetime="selected.date">{{ selected.date.slice(5) }}</time><span class="edo-tag">{{ selected.total }} 次</span></b>
        <span><i class="good" />成功 {{ selected.succeeded }}</span>
        <span><i class="bad" />失败 {{ selected.failed }}</span>
        <span><i class="other" />其他 {{ selected.total - selected.succeeded - selected.failed }}</span>
      </div>
      <p v-if="totals?.total">按提交日期统计发布和回退。成功率与耗时只统计成功和失败的记录，耗时另需完整起止时间。</p>
    </section>
    <aside class="rail" :class="{ full: !canDeployments() }">
      <section v-if="canRuns()" class="vben-card delivery-panel">
        <header><strong>流水线任务</strong><span>打开最早一条</span>
          <a-button v-if="runs.error.value" size="small" :title="runs.error.value" @click="runs.load">同步失败，重试</a-button>
        </header>
        <div class="rows">
          <button v-for="task in tasks" :key="task.status" type="button" :disabled="!task.id" @click="openRun(task.id)">
            {{ task.label }}<b :class="{ failed: task.status === 'blocked' && task.id }">{{ task.total }}</b>
          </button>
        </div>
      </section>
      <section v-if="canApplications()" class="vben-card delivery-panel">
        <header><strong>应用最近发布</strong><span>本项目所属应用</span>
          <a-button v-if="applications.error.value" size="small" :title="applications.error.value" @click="applications.load">同步失败，重试</a-button>
        </header>
        <div class="rows">
          <button v-for="item in appStates" :key="item.state" type="button" @click="router.push('/applications')">
            {{ item.label }}<b :class="{ failed: item.state === 'failed' && item.total !== '—' && item.total }">{{ item.total }}</b>
          </button>
        </div>
      </section>
      <section v-if="canHosts()" class="vben-card delivery-panel">
        <header><strong>基础设施</strong><span>可见资源的最近状态</span></header>
        <div class="rows infra">
          <div v-for="item in infrastructure" :key="item.label">
            <button type="button" @click="router.push(item.target)">
              {{ item.label }}<span v-if="item.result?.detail">{{ item.result.detail }}</span>
              <b :class="{ failed: typeof item.result?.value === 'number' && item.result.value > 0 }">{{ item.result?.value ?? '—' }}</b>
            </button>
            <a-button v-if="item.area.error.value" size="small" :title="item.area.error.value" @click="item.area.load">重试</a-button>
          </div>
        </div>
      </section>
    </aside>
    <section v-if="canDeployments()" class="vben-card delivery-panel full">
      <header><strong>最近发布</strong><span class="edo-meta">最近 6 条<span class="edo-tag">北京时间</span></span></header>
      <div class="records">
        <table>
          <thead><tr><th>时间</th><th v-if="canApplications()">应用</th><th>镜像或版本</th><th>目标</th><th>发起人</th><th>操作</th><th>结果</th></tr></thead>
          <tbody>
            <tr v-for="(row, index) in deployments.data.value?.recent" :key="index">
              <td>{{ created(row.created_at) }}</td>
              <td v-if="canApplications()">
                <router-link v-if="row.application_id" :title="row.application_name" :to="{ path: '/applications', query: { application: row.application_id } }">{{ row.application_name }}</router-link>
                <span v-else>—</span>
              </td>
              <td :title="row.version">{{ row.version || '—' }}</td>
              <td :title="row.target_name">{{ row.target_name || '—' }}</td>
              <td :title="row.requested_by">{{ row.requested_by || '—' }}</td>
              <td>{{ row.operation === 'rollback' ? '回退' : '发布' }}</td>
              <td>
                <button v-if="row.pipeline_run_id && canRuns()" type="button" :class="row.status" @click="openRun(row.pipeline_run_id)">{{ statusLabels[row.status] || '—' }} ↗</button>
                <span v-else :class="row.status">{{ statusLabels[row.status] || '—' }}</span>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="!deployments.data.value?.recent.length">{{ deployments.data.value ? '暂无发布记录' : '—' }}</p>
      </div>
    </section>
  </div>
</template>

<style scoped>
.delivery-grid { display: grid; grid-template-columns: minmax(0, 1.9fr) minmax(310px, 1fr); gap: 12px; color: var(--edo-text); }
.delivery-panel { min-width: 0; padding: 14px 16px; }
.full { grid-column: 1 / -1; }
.rail { display: grid; gap: 12px; min-width: 0; }
header, .summary { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 14px; }
header strong { font-size: 14px; }
header span, .summary, .numbers span, .infra span, p { font-size: 12px; color: var(--edo-muted); }
p { margin: 10px 0 0; }
.numbers { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); margin: 12px 0; gap: 10px; }
.numbers b { display: block; margin-top: 3px; font-size: clamp(17px, 1.45vw, 22px); font-weight: 600; font-variant-numeric: tabular-nums; }
.chart-title { justify-content: space-between; border-top: 1px solid var(--edo-border); padding: 12px 0 8px; }
.summary b { color: var(--edo-text); }
.summary i { display: inline-block; width: 8px; height: 8px; border-radius: 2px; margin-right: 4px; }
.trend-scroll, .records { overflow-x: auto; margin-top: 8px; }
.trend { display: flex; min-width: 320px; height: 148px; margin-bottom: 8px; }
.trend.month { min-width: 720px; }
.delivery-panel button:not(.ant-btn) { border: 0; background: transparent; color: inherit; }
.delivery-panel button:not(.ant-btn):enabled { cursor: pointer; }
.delivery-panel button:not(.ant-btn):enabled:hover, .trend button[aria-pressed=true] { background: var(--edo-primary-soft); color: var(--edo-primary); }
.delivery-panel button:not(.ant-btn):focus-visible { outline: 2px solid var(--edo-primary); outline-offset: -2px; }
.trend button { display: flex; flex-direction: column; align-items: center; justify-content: flex-end; flex: 1 1 0; min-width: 0; gap: 6px; padding: 5px 0 0; border-radius: 5px; font-size: 11px; white-space: nowrap; }
.trend button span:last-child { color: var(--edo-muted); }
.trend button:first-child span:last-child { align-self: flex-start; }
.trend button:last-child span:last-child { align-self: flex-end; }
.bar { display: flex; flex-direction: column; justify-content: flex-end; width: min(60%, 32px); height: 100%; border-bottom: 1px solid var(--edo-border); }
.good { background: var(--edo-primary); }
.bad { background: var(--edo-danger, #c43b52); }
.other { background: var(--edo-muted); }
.delivery-panel .failed, .delivery-panel button.failed:not(.ant-btn) { color: var(--edo-danger, #c43b52); }
.rows { display: grid; grid-template-columns: 1fr 1fr; gap: 4px 14px; margin-top: 8px; }
.rows button { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 4px 6px; min-height: 30px; border-radius: 5px; font-size: 13px; }
.rows button:disabled { cursor: default; }
.rows b { font-variant-numeric: tabular-nums; font-weight: 600; }
.infra { grid-template-columns: 1fr; }
.infra > div { display: flex; gap: 4px; align-items: center; }
.infra button:not(.ant-btn) { flex: 1; }
.infra .ant-btn { flex: none; }
.trend-empty { display: grid; place-items: center; min-height: 96px; color: var(--edo-muted); font-size: 13px; }
.records table { width: 100%; border-collapse: collapse; text-align: left; font-size: 13px; }
.records td, .records th { max-width: 200px; padding: 8px; border-bottom: 1px solid var(--edo-border); text-overflow: ellipsis; white-space: nowrap; overflow: hidden; }
.records th { color: var(--edo-muted); font-weight: 500; }
.records button { padding: 0 4px; min-height: 24px; text-decoration: underline; text-underline-offset: 3px; }
@media (max-width: 1040px) { .delivery-grid { grid-template-columns: minmax(0, 1fr); } .rail { grid-template-columns: repeat(auto-fit, minmax(min(280px, 100%), 1fr)); } }
@media (max-width: 640px) { .numbers { grid-template-columns: 1fr 1fr; } .delivery-panel { padding: 12px; } }
</style>
