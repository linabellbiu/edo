<script setup lang="ts">
import { computed, getCurrentInstance, onBeforeUnmount, onDeactivated, shallowRef, type ObjectDirective } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import { useClusterConnections, clusterConnectionLabel, type ClusterConnection, type ConnectionCluster } from '@/utils/clusterConnection'
import ClusterConnectionBadge from '@/components/ClusterConnectionBadge.vue'
interface ClusterOption { value: string; label: string; disabled?: boolean }
interface ConnectionOption extends ClusterOption { name: string; cluster: ConnectionCluster; connection?: ClusterConnection }
defineOptions({ inheritAttrs: false })
const props = withDefaults(defineProps<{ clusters: ConnectionCluster[]; options?: ClusterOption[]; value?: string; disabled?: boolean; placeholder?: string; readConnectionStatus?: boolean }>(), { readConnectionStatus: true })
const emit = defineEmits<{ 'update:value': [value: string]; change: [value: string] }>()
const byID = computed(() => new Map(props.clusters.map(cluster => [cluster.id, cluster])))
const selected = computed(() => props.value ? byID.value.get(props.value) : undefined)
const rendered = new Map<Element, string>()
const visible = new Set<Element>()
const visibleIDs = shallowRef<string[]>([])
let observer: IntersectionObserver | undefined
let visibleTimer: ReturnType<typeof setTimeout> | undefined

// 虚拟列表还会挂载可视区外的备选行，按实际相交范围订阅，搜索和滚动沿用选择框自身的结果。
function syncVisible() {
  // 展开时组件会自动滚动到已选项，等本轮布局及滚动完成后再提交范围。
  clearTimeout(visibleTimer)
  visibleTimer = setTimeout(() => {
    visibleIDs.value = [...visible].map(element => rendered.get(element)!).filter(Boolean).sort()
  }, 100)
}
function dropdownChanged(open: boolean) {
  observer?.disconnect()
  observer = undefined
  visible.clear()
  clearTimeout(visibleTimer)
  visibleIDs.value = []
  if (!open || typeof IntersectionObserver === 'undefined') return
  observer = new IntersectionObserver((entries, current) => {
    if (observer !== current) return
    for (const entry of entries) {
      if (entry.isIntersecting && entry.intersectionRatio > 0 && rendered.has(entry.target)) visible.add(entry.target)
      else visible.delete(entry.target)
    }
    syncVisible()
  }, { threshold: 0.001 })
  for (const element of rendered.keys()) observer.observe(element)
}
const vClusterOption: ObjectDirective<HTMLElement, string> = {
  mounted(element, { value }) {
    rendered.set(element, value)
    observer?.observe(element)
  },
  updated(element, { value, oldValue }) {
    if (value === oldValue) return
    rendered.set(element, value)
    if (visible.has(element)) syncVisible()
  },
  unmounted(element) {
    observer?.unobserve(element)
    rendered.delete(element)
    if (visible.delete(element)) syncVisible()
  },
}
if (getCurrentInstance()) {
  onBeforeUnmount(() => dropdownChanged(false))
  onDeactivated(() => dropdownChanged(false))
}
const probeClusters = computed(() => {
  const candidates = selected.value ? [selected.value] : []
  for (const id of new Set(visibleIDs.value)) {
    const cluster = byID.value.get(id)
    if (cluster?.is_active && id !== props.value) candidates.push(cluster)
  }
  return candidates
})
const { statuses, error, pending, refresh } = useClusterConnections(() => probeClusters.value, () => props.readConnectionStatus !== false)
const selectedConnection = computed(() => props.value ? statuses.value[props.value] : undefined)
const options = computed(() => {
  const candidates = props.options || props.clusters.filter(cluster => cluster.is_active || cluster.id === props.value).map(cluster => ({ value: cluster.id, label: cluster.name, disabled: !cluster.is_active }))
  const values: ConnectionOption[] = candidates.map(option => {
    const found = byID.value.get(option.value)
    const cluster = found || { id: option.value, name: option.label, is_active: false }
    const connection: ClusterConnection | undefined = found ? statuses.value[cluster.id] : { cluster_id: option.value, status: 'unknown', reason: 'missing', message: '原集群不可用，请重新选择' }
    return { ...option, label: `${option.label} (${clusterConnectionLabel(cluster, connection)})`, name: option.label, cluster, connection, disabled: option.disabled || !cluster.is_active }
  })
  if (props.value && !values.some(option => option.value === props.value)) values.push({ value: props.value, label: '原集群不可用', name: '原集群不可用', cluster: { id: props.value, name: '原集群不可用', is_active: false }, connection: { cluster_id: props.value, status: 'unknown', reason: 'missing', message: '原集群不可用，请重新选择' }, disabled: true })
  return values
})
function change(value: string) { emit('update:value', value); emit('change', value) }
</script>
<template>
  <div class="kubernetes-cluster-select">
    <a-select v-bind="$attrs" :value="value || undefined" :disabled="disabled" :options="options" show-search option-filter-prop="label" :placeholder="placeholder || '选择 Kubernetes 集群'" @dropdown-visible-change="dropdownChanged" @update:value="change">
      <template #option="option"><span v-cluster-option="option.value" class="cluster-option"><span>{{ option.name }}</span><ClusterConnectionBadge :cluster="option.cluster" :connection="option.connection" /><slot name="option-action" :value="option.value" /></span></template>
    </a-select>
    <div class="cluster-connection-feedback" :class="{ failed: error || selectedConnection && ['unreachable','restricted'].includes(selectedConnection.status) }" role="status">
      <template v-if="error"><a-tooltip :title="`连接状态读取失败：${error}`" :trigger="['hover','focus','click']"><span tabindex="0">连接状态读取失败：{{ error }}</span></a-tooltip><button type="button" :disabled="pending" @click="refresh()">重试</button></template>
      <template v-else-if="selected && selectedConnection && (['unreachable','restricted','checking'].includes(selectedConnection.status) || selectedConnection.reason === 'stalled')"><a-tooltip :title="selectedConnection.message" :trigger="['hover','focus','click']"><span tabindex="0">{{ selectedConnection.message }}</span></a-tooltip><a-button v-if="selectedConnection.status!=='checking' || pending" type="text" size="small" :disabled="pending" :class="{ 'is-busy': pending }" :aria-busy="pending" aria-label="刷新集群连接状态" @click="refresh()"><RefreshCw :size="13" aria-hidden="true" /></a-button></template>
    </div>
  </div>
</template>
<style scoped>
.kubernetes-cluster-select{min-width:0;width:100%}.kubernetes-cluster-select>.ant-select{width:100%}.cluster-option{display:flex;align-items:center;gap:12px;min-width:0}.cluster-option>span:first-child{flex:1;overflow:hidden;text-overflow:ellipsis}.cluster-connection-feedback{display:flex;align-items:center;gap:8px;margin-top:6px;height:20px;font-size:12px;line-height:20px;color:var(--edo-muted)}.cluster-connection-feedback>span{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.failed{color:var(--edo-danger,#d74747)}.cluster-connection-feedback button{display:inline-flex;align-items:center;flex:none;border:0;background:transparent;color:inherit;padding:2px;cursor:pointer}.cluster-connection-feedback button:disabled{cursor:wait;opacity:.5}
</style>
