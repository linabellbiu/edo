<script setup lang="ts">
import { h, type VNode } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown } from 'lucide-vue-next'
import { pageSizes } from '@/utils/pagination'

const props = defineProps<{ current: number; pageSize: number; total: number; disabled?: boolean }>()
const emit = defineEmits<{ change: [current: number, pageSize: number] }>()
const { t } = useI18n()

function change(current: number, size = props.pageSize) {
  if (props.disabled || (current === props.current && size === props.pageSize)) return
  emit('change', size === props.pageSize ? current : 1, size)
}

function renderItem({ page, type, originalElement }: { page: number; type: string; originalElement: VNode }) {
  if (type !== 'page') return originalElement
  return h('span', {
    'aria-current': page === props.current ? 'page' : undefined,
    'aria-label': t('pagination.page', { page }),
  }, page)
}
</script>

<template>
  <nav v-if="total > 0" class="edo-pagination" :aria-label="t('pagination.label')">
    <div class="edo-pagination-controls">
      <span class="edo-pagination-total">{{ t('planList.total', { count: total }) }}</span>
      <a-pagination
        :current="current" :page-size="pageSize" :total="total" :disabled="disabled"
        :show-size-changer="false" :item-render="renderItem" @change="change"
      />
      <label class="edo-pagination-size">
        <select :aria-label="t('pagination.size')" :value="pageSize" :disabled="disabled"
          @change="change(1, Number(($event.target as HTMLSelectElement).value))">
          <option v-for="size in pageSizes" :key="size" :value="size">{{ t('pagination.perPage', { size }) }}</option>
        </select>
        <ChevronDown :size="14" aria-hidden="true" />
      </label>
    </div>
  </nav>
</template>

<style scoped>
.edo-pagination {
  container-type: inline-size;
  min-width: 0;
  width: 100%;
  flex: none;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
  color: var(--edo-text);
}
.edo-pagination-controls {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px 18px;
  padding: 10px 16px;
  flex-wrap: wrap;
}
.edo-pagination-total { color: var(--edo-muted); white-space: nowrap; }
.edo-pagination .ant-pagination {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  align-items: center;
  gap: 4px;
  margin: 0;
  font: inherit;
}
.edo-pagination :deep(.ant-pagination::after) { display: none; }
.edo-pagination :deep(.ant-pagination li) {
  display: block;
  min-width: 30px;
  height: 30px;
  margin: 0;
  border: none;
  border-radius: 7px;
  color: var(--edo-text);
  font: inherit;
  line-height: 30px;
}
.edo-pagination :deep(.ant-pagination .ant-pagination-item span) { display: block; padding-inline: 5px; }
.edo-pagination :deep(.ant-pagination .ant-pagination-item:not(.ant-pagination-item-active):hover) { background: var(--edo-surface-soft); }
.edo-pagination :deep(.ant-pagination .ant-pagination-item-active) {
  background: var(--edo-tabs-selected-bg);
  color: var(--edo-tabs-selected-color);
  font-weight: 600;
}
.edo-pagination :deep(.ant-pagination li:focus-visible),
.edo-pagination-size select:focus-visible { outline: 2px solid var(--edo-tabs-focus-ring); outline-offset: 1px; }
.edo-pagination-size { display: inline-flex; align-items: center; position: relative; }
.edo-pagination-size select {
  appearance: none;
  font: inherit;
  color: inherit;
  padding: 0 29px 0 10px;
  height: 30px;
  border-radius: 7px;
  background: var(--edo-surface);
  border: 1px solid var(--edo-border);
  cursor: pointer;
}
.edo-pagination-size select:enabled:hover { background: var(--edo-surface-soft); }
.edo-pagination-size svg { position: absolute; right: 8px; pointer-events: none; color: var(--edo-muted); }
.edo-pagination-size select:disabled, .edo-pagination :deep(.ant-pagination-disabled) { opacity: .6; cursor: not-allowed; }
@container (max-width: 680px) {
  .edo-pagination-controls { padding: 10px 6px; }
  .edo-pagination .ant-pagination { order: -1; flex-basis: 100%; gap: 2px; }
}
@container (max-width: 380px) {
  .edo-pagination .ant-pagination { gap: 0; }
  .edo-pagination :deep(.ant-pagination li) { min-width: 25px; }
  .edo-pagination :deep(.ant-pagination .ant-pagination-item span) { padding-inline: 2px; }
}
</style>
