<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, ChevronDown, Clock3 } from 'lucide-vue-next'
import { usageRanges, type UsageMinutes } from '@/utils/monitorTimeRange'

const props = defineProps<{ modelValue: UsageMinutes }>()
const emit = defineEmits<{ 'update:modelValue': [minutes: UsageMinutes] }>()
const { t } = useI18n()
const id = useId()
const trigger = ref<{ $el: HTMLButtonElement }>()
const list = ref<HTMLElement>()
const open = ref(false)
const selectedIndex = computed(() => usageRanges.indexOf(props.modelValue))
const active = ref(selectedIndex.value)
const options = computed(() => usageRanges.map(minutes => {
  const [unit, count] = minutes < 60 ? ['minutes', minutes] as const
    : minutes <= 1440 ? ['hours', minutes / 60] as const : ['days', minutes / 1440] as const
  return { minutes, label: t(`monitorTimeRange.${unit}`, count) }
}))
const selected = computed(() => options.value[selectedIndex.value])
const current = computed(() => options.value[active.value])

function changeOpen(value: boolean) {
  open.value = value
  if (value) active.value = selectedIndex.value
}
function close() {
  changeOpen(false)
  trigger.value?.$el.focus({ preventScroll: true })
}
function choose(minutes: UsageMinutes) {
  if (minutes !== props.modelValue) emit('update:modelValue', minutes)
  close()
}
function triggerKeydown(event: KeyboardEvent) {
  if (open.value) return navigate(event)
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    event.stopPropagation()
    changeOpen(true)
  }
}
function navigate(event: KeyboardEvent) {
  if (event.isComposing) return
  const { key } = event
  if (key === 'Tab') {
    close()
    return
  }
  if (!['ArrowUp', 'ArrowDown', 'Home', 'End', 'Enter', ' ', 'Escape'].includes(key)) return
  event.stopPropagation()
  event.preventDefault()
  if (key === 'Escape') return close()
  if (!current.value) return
  if (key === 'Enter' || key === ' ') return choose(current.value.minutes)
  const count = options.value.length
  if (key === 'Home') active.value = 0
  else if (key === 'End') active.value = count - 1
  else active.value = (active.value + count + (key === 'ArrowDown' ? 1 : -1)) % count
}
function reveal() {
  const box = list.value
  const item = box?.children[active.value] as HTMLElement | undefined
  if (!box || !item) return
  // 只滚动下拉列表，避免连带滚动抽屉和页面。
  if (item.offsetTop < box.scrollTop) box.scrollTop = item.offsetTop
  else if (item.offsetTop + item.offsetHeight > box.scrollTop + box.clientHeight) {
    box.scrollTop = item.offsetTop + item.offsetHeight - box.clientHeight
  }
}
watch(active, reveal, { flush: 'post' })
watch([open, list], (_, __, cleanup) => {
  const box = list.value
  if (!open.value || !box) return
  // 浮层定位完成后再聚焦，避免滚动外层抽屉。
  const observer = new IntersectionObserver(entries => {
    if (!open.value || !entries.some(entry => entry.isIntersecting)) return
    box.focus({ preventScroll: true })
    reveal()
    observer.disconnect()
  })
  observer.observe(box)
  cleanup(() => observer.disconnect())
}, { flush: 'post' })
</script>

<template>
  <div class="monitor-time-range">
    <a-popover :open="open" trigger="click" placement="bottomLeft" :arrow="false" destroy-tooltip-on-hide
      :overlay-inner-style="{ padding: '4px', background: 'var(--edo-surface)' }" @open-change="changeOpen">
      <a-button ref="trigger" class="range-trigger" :aria-label="t('monitorTimeRange.range') + ' ' + selected.label"
        aria-haspopup="listbox" :aria-controls="open ? id : undefined" :aria-expanded="open"
        @keydown="triggerKeydown">
        <Clock3 :size="15" aria-hidden="true" />
        <span>{{ selected.label }}</span>
        <ChevronDown :size="14" aria-hidden="true" />
      </a-button>
      <template #content>
        <ul :id="id" ref="list" class="range-picker" role="listbox" tabindex="-1"
          :aria-label="t('monitorTimeRange.range')" :aria-activedescendant="id + '-' + current.minutes" @keydown="navigate">
          <li v-for="(item, index) in options" :id="id + '-' + item.minutes" :key="item.minutes" role="option"
            :aria-selected="item.minutes === modelValue" :class="{ active: active === index }"
            @mousedown.prevent @click="choose(item.minutes)">
            {{ item.label }}
            <Check v-if="item.minutes === modelValue" :size="16" aria-hidden="true" />
          </li>
        </ul>
      </template>
    </a-popover>
    <span v-if="modelValue === 10080" class="range-retention" role="status">{{ t('monitorTimeRange.retention') }}</span>
  </div>
</template>

<style scoped>
.monitor-time-range { display: inline-flex; align-items: center; flex-wrap: wrap; gap: 4px 10px; max-width: 100%; }
.range-trigger.ant-btn { display: inline-flex; align-items: center; justify-content: space-between; gap: 8px; min-width: 144px; padding: 0 10px; height: 32px; font-size: 13px; }
.range-trigger svg { color: var(--edo-muted); }
.range-trigger.ant-btn[aria-expanded="true"] { border-color: var(--edo-primary); }
.range-trigger.ant-btn:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; }
.range-retention { color: var(--edo-muted); font-size: 12px; }
.range-picker {
  position: relative;
  width: min(136px, calc(100vw - 40px));
  /* 按钮位于视口中部时，给上下翻转和浮层内边距留出空间。 */
  max-height: min(320px, 50dvh - 40px);
  margin: 0;
  padding: 0;
  overflow-y: auto;
  scrollbar-width: thin;
  overscroll-behavior: contain;
  list-style: none;
  outline: none;
  color: var(--edo-text);
  font-size: 13px;
}
.range-picker li { display: flex; justify-content: space-between; align-items: center; gap: 4px; min-height: 32px; padding: 4px 8px; border-radius: 5px; cursor: pointer; }
.range-picker li svg { flex: none; }
.range-picker li.active, .range-picker li:hover { background: var(--edo-surface-soft); }
.range-picker li[aria-selected="true"] { background: var(--edo-primary-soft); color: var(--edo-tabs-selected-color); font-weight: 600; }
.range-picker li.active { box-shadow: inset 2px 0 var(--edo-primary); }
</style>
