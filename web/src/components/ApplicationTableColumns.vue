<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

interface Column {
  key: string
  title: string
  width: number
  minWidth?: number
  fixed?: 'right'
  align?: 'right'
}
const props = defineProps<{ columns: Column[]; userId?: string; projectId?: string }>()
const { t } = useI18n()
const container = ref<HTMLElement>()
const available = ref(0)
let observer: ResizeObserver | undefined
onMounted(() => {
  const table = container.value?.firstElementChild
  if (!table) return
  available.value = table.clientWidth
  if (typeof ResizeObserver === 'undefined') return
  observer = new ResizeObserver(([entry]) => { available.value = Math.floor(entry.contentRect.width) })
  observer.observe(table)
})
onBeforeUnmount(() => observer?.disconnect())

const scope = computed(() => props.userId && props.projectId
  ? `edo.applications.columns.v1:${encodeURIComponent(props.userId)}:${encodeURIComponent(props.projectId)}` : '')
const offsets = ref<Record<string, number>>({})
watch(scope, (key, _, cleanup) => {
  offsets.value = {}
  if (!key) return
  try {
    const raw = localStorage.getItem(key)
    if (raw && raw.length <= 1024) {
      const entries = Object.entries(JSON.parse(raw)).filter((entry): entry is [string, number] => Number.isSafeInteger(entry[1]))
      offsets.value = Object.fromEntries(entries)
    }
  } catch { /* 禁用存储或偏好损坏时仍可调整列宽。 */ }
  let pending: ReturnType<typeof setTimeout> | undefined
  const save = () => {
    pending = undefined
    try { localStorage.setItem(key, JSON.stringify(offsets.value)) } catch { /* 保持当前页面的调整。 */ }
  }
  const stop = watch(offsets, () => {
    clearTimeout(pending)
    pending = setTimeout(save, 200)
  }, { flush: 'sync' })
  cleanup(() => {
    stop()
    clearTimeout(pending)
    if (pending !== undefined) save()
  })
}, { immediate: true, flush: 'sync' })

// Ant 会把未占满的列等比拉伸。先算出实际宽度，再按相对默认值的偏移量还原偏好。
const columns = computed(() => {
  const total = props.columns.reduce((sum, col) => sum + col.width, 0)
  const fixed = props.columns.find(col => col.fixed)
  const fixedWidth = fixed?.width ?? 0
  const pinned = Math.min(220, Math.round(fixedWidth * Math.max(1, available.value / total)))
  const scale = Math.max(1, (available.value - pinned) / (total - fixedWidth))
  let end = 0
  return props.columns.map(col => {
    const base = col.fixed ? pinned : Math.round((end + col.width) * scale) - Math.round(end * scale)
    if (!col.fixed) end += col.width
    const minWidth = col.minWidth ?? 64
    const maxWidth = col.fixed ? Math.max(minWidth, Math.min(320, Math.floor(available.value / 2))) : Math.max(960, base)
    const width = Math.max(minWidth, Math.min(maxWidth, base + (offsets.value[col.key] ?? 0)))
    return {
      ...col, base, width, minWidth, maxWidth, resizable: true, scope: scope.value,
      customHeaderCell: () => ({
        tabindex: 0, title: t('applicationWorkspace.resizeColumn'), 'aria-keyshortcuts': 'ArrowLeft ArrowRight Home',
        onDblclick: reset,
        onKeydown(event: KeyboardEvent) {
          if (!['ArrowLeft', 'ArrowRight', 'Home'].includes(event.key)) return
          event.preventDefault()
          if (event.key === 'Home') reset()
          else resize(width + (event.key === 'ArrowLeft' ? -8 : 8), col)
        },
      }),
    }
  })
})
const scrollX = computed(() => columns.value.reduce((sum, col) => sum + col.width, 0))
function reset() { offsets.value = {} }
function resize(requested: number, column: { key?: unknown; scope?: string }) {
  if (column.scope !== undefined && column.scope !== scope.value) return
  const items = columns.value
  const index = items.findIndex(col => col.key === column.key)
  const current = items[index]
  if (!current || !Number.isFinite(requested)) return
  const width = Math.max(current.minWidth, Math.min(current.maxWidth, Math.round(requested)))
  const next = { ...offsets.value, [current.key]: width - current.base }
  // 表格刚好铺满时借用相邻列的空间，已横向滚动时只调整目标列。
  const neighbor = items[index + 1] ?? items[index - 1]
  if (neighbor) {
    const change = width - current.width
    const delta = change > 0 && scrollX.value <= available.value
      ? -change : Math.max(0, available.value - scrollX.value - change)
    next[neighbor.key] = Math.max(neighbor.minWidth, Math.min(neighbor.maxWidth, neighbor.width + delta)) - neighbor.base
  }
  offsets.value = next
}
</script>

<template>
  <div ref="container" class="application-columns">
    <slot :columns="columns" :scroll-x="scrollX" :resize="resize" />
  </div>
</template>

<style scoped>
.application-columns { min-width: 0; }
.application-columns :deep(th:focus-visible) { outline: 2px solid var(--edo-primary); outline-offset: -2px; }
.application-columns :deep(th .ant-table-resize-handle) { right: 0; width: 12px; user-select: none; }
.application-columns :deep(th .ant-table-resize-handle-line) { margin-left: auto; margin-right: 1px; }
</style>
