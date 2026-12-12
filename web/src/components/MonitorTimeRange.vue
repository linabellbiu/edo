<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, ChevronDown, Clock3, Search } from 'lucide-vue-next'
import { usageRanges, type UsageMinutes } from '@/utils/monitorTimeRange'

const props = defineProps<{ modelValue: UsageMinutes }>()
const emit = defineEmits<{ 'update:modelValue': [minutes: UsageMinutes] }>()
const { t } = useI18n()
const id = useId()
const trigger = ref<{ $el: HTMLButtonElement }>()
const input = ref<HTMLInputElement>()
const list = ref<HTMLElement>()
const open = ref(false)
const query = ref('')
const active = ref(0)
const normalize = (text: string) => text.toLowerCase().replace(/\s/g, '')
const options = computed(() => usageRanges.map(minutes => {
  const [unit, count, suffix] = minutes < 60 ? ['minutes', minutes, 'm'] as const
    : minutes <= 1440 ? ['hours', minutes / 60, 'h'] as const : ['days', minutes / 1440, 'd'] as const
  const label = t(`monitorTimeRange.${unit}`, count)
  return { minutes, label, search: normalize(label) + ' ' + count + suffix }
}))
const selected = computed(() => options.value.find(item => item.minutes === props.modelValue)!)
const filtered = computed(() => {
  const search = normalize(query.value)
  return options.value.filter(item => item.search.includes(search))
})
const current = computed(() => filtered.value[active.value])

function changeOpen(value: boolean) {
  open.value = value
  if (value) {
    query.value = ''
    active.value = options.value.indexOf(selected.value)
  }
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
  if (!['ArrowUp', 'ArrowDown', 'Home', 'End', 'Enter', 'Escape'].includes(key)) return
  event.stopPropagation()
  event.preventDefault()
  if (key === 'Escape') return close()
  if (!current.value) return
  if (key === 'Enter') return choose(current.value.minutes)
  const count = filtered.value.length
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
watch(query, () => { active.value = 0 }, { flush: 'sync' })
watch(current, reveal, { flush: 'post' })
watch([open, input], (_, __, cleanup) => {
  const field = input.value
  if (!open.value || !field) return
  // Ant 浮层定位期间不可见，待进入视口后再聚焦搜索框。
  const observer = new IntersectionObserver(entries => {
    if (!open.value || !entries.some(entry => entry.isIntersecting)) return
    field.focus({ preventScroll: true })
    reveal()
    observer.disconnect()
  })
  observer.observe(field)
  cleanup(() => observer.disconnect())
}, { flush: 'post' })
</script>

<template>
  <div class="monitor-time-range">
    <a-popover :open="open" trigger="click" placement="bottomRight" :arrow="false" destroy-tooltip-on-hide
      :overlay-inner-style="{ padding: '8px', background: 'var(--edo-surface)' }" @open-change="changeOpen">
      <a-button ref="trigger" class="range-trigger" :aria-label="t('monitorTimeRange.range') + ' ' + selected.label"
        aria-haspopup="dialog" :aria-controls="open ? id : undefined" :aria-expanded="open"
        @keydown="triggerKeydown">
        <Clock3 :size="15" aria-hidden="true" />
        <span>{{ selected.label }}</span>
        <ChevronDown :size="14" aria-hidden="true" />
      </a-button>
      <template #content>
        <div :id="id" class="range-picker" role="dialog" :aria-label="t('monitorTimeRange.range')">
          <label class="range-search">
            <Search :size="15" aria-hidden="true" />
            <input ref="input" v-model="query" role="combobox" aria-autocomplete="list" autocomplete="off"
              :aria-label="t('monitorTimeRange.search')" :placeholder="t('monitorTimeRange.search')" :aria-expanded="open"
              :aria-controls="id + '-options'" :aria-activedescendant="current ? id + '-' + current.minutes : undefined"
              @keydown="navigate" />
          </label>
          <ul :id="id + '-options'" ref="list" role="listbox" :aria-label="t('monitorTimeRange.range')">
            <li v-for="(item, index) in filtered" :id="id + '-' + item.minutes" :key="item.minutes" role="option"
              :aria-selected="item.minutes === modelValue" :class="{ active: active === index }"
              @mousedown.prevent @click="choose(item.minutes)">
              {{ item.label }}
              <Check v-if="item.minutes === modelValue" :size="16" aria-hidden="true" />
            </li>
          </ul>
          <div v-if="!filtered.length" class="range-empty" role="status">{{ t('monitorTimeRange.empty') }}</div>
        </div>
      </template>
    </a-popover>
    <span v-if="modelValue === 10080" class="range-retention" role="status">{{ t('monitorTimeRange.retention') }}</span>
  </div>
</template>

<style scoped>
.monitor-time-range { display: inline-flex; align-items: center; flex-wrap: wrap; gap: 4px 10px; max-width: 100%; }
.range-trigger.ant-btn { display: inline-flex; align-items: center; gap: 8px; padding: 0 10px; height: 32px; font-size: 13px; }
.range-trigger svg { color: var(--edo-muted); }
.range-trigger.ant-btn[aria-expanded="true"] { border-color: var(--edo-primary); }
.range-trigger.ant-btn:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; }
.range-retention, .range-empty { color: var(--edo-muted); font-size: 12px; }
.range-empty { padding: 10px 8px; text-align: center; }
.range-picker { width: min(222px, calc(100vw - 40px)); color: var(--edo-text); font-size: 13px; }
.range-search { display: flex; align-items: center; gap: 7px; padding: 0 9px; height: 32px; color: var(--edo-muted); border: 1px solid var(--edo-border); border-radius: 5px; }
.range-search:focus-within { border-color: var(--edo-primary); }
.range-search input { min-width: 0; flex: 1; border: 0; padding: 0; outline: none; background: transparent; color: var(--edo-text); font: inherit; }
.range-search input::placeholder { color: var(--edo-muted); }
.range-picker ul { position: relative; max-height: min(340px, 48dvh); margin: 6px 0 0; padding: 0; overflow-y: auto; overscroll-behavior: contain; list-style: none; }
.range-picker li { display: flex; justify-content: space-between; align-items: center; min-height: 34px; padding: 4px 10px; border-radius: 5px; cursor: pointer; }
.range-picker li.active, .range-picker li:hover { background: var(--edo-surface-soft); }
.range-picker li[aria-selected="true"] { background: var(--edo-primary-soft); color: var(--edo-tabs-selected-color); font-weight: 600; }
.range-picker li.active { box-shadow: inset 2px 0 var(--edo-primary); }
</style>
