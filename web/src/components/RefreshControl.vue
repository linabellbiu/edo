<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { AlertCircle, ChevronDown, RefreshCw } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { APPLICATION_REFRESH_OPTIONS, isApplicationRefreshMode, type ApplicationRefreshMode } from '@/utils/applicationBrowsingPreferences'

const props = withDefaults(defineProps<{
  modelValue: ApplicationRefreshMode
  refreshing?: boolean
  disabled?: boolean
  refreshDisabled?: boolean
  errors?: Record<string, string>
  pending?: Record<string, boolean>
  labels?: Record<string, string>
}>(), { refreshing: false, disabled: false, refreshDisabled: false, errors: () => ({}), pending: () => ({}), labels: () => ({}) })
const emit = defineEmits<{
  'update:modelValue': [mode: ApplicationRefreshMode]
  refresh: []
  retry: [keys: string[]]
}>()
const { t } = useI18n()
const open = ref(false)
const toggleButton = ref<{ $el?: HTMLElement }>()
const menu = ref<{ $el?: HTMLElement }>()
let focusAtOpen: 'first' | 'last' | undefined
const errorKeys = computed(() => Object.keys(props.errors).filter(key => props.errors[key]))
const errorGroups = computed(() => {
  const groups = new Map<string, string[]>()
  for (const key of errorKeys.value) groups.set(props.errors[key]!, [...(groups.get(props.errors[key]!) || []), key])
  return Array.from(groups, ([message, keys], index) => ({ message, keys, menuKey: `retry:${index}` }))
})
const refreshLabel = computed(() => errorKeys.value.length ? t('refreshControl.failed', { count: errorKeys.value.length }) : t('refreshControl.refresh'))
const intervalLabel = computed(() => t('refreshControl.interval', { mode: modeLabel(props.modelValue) }))

function modeLabel(mode: ApplicationRefreshMode): string {
  return mode === 'off' || mode === 'auto' ? t(`refreshControl.${mode}`) : mode
}
function changeOpen(value: boolean) {
  open.value = !props.disabled && value
  if (!open.value) focusAtOpen = undefined
}
function menuItems(): HTMLElement[] {
  return Array.from(menu.value?.$el?.querySelectorAll<HTMLElement>('[role="menuitem"], [role="menuitemradio"]') || []).filter(item => item.getAttribute('aria-disabled') !== 'true')
}
function closeMenu() {
  changeOpen(false)
  void nextTick(() => toggleButton.value?.$el?.focus())
}
function focusMenuItem() {
  if (!open.value || !focusAtOpen) return
  const items = menuItems()
  const target = items[focusAtOpen === 'first' ? 0 : items.length - 1]
  if (!target) return
  target.focus({ preventScroll: true })
  if (target.ownerDocument && target.ownerDocument.activeElement !== target) return
  focusAtOpen = undefined
}
// 浮层会先挂载再定位，定位期间菜单项还不能获得焦点。
watch([menu, open], (_, __, onCleanup) => {
  focusMenuItem()
  if (!focusAtOpen || !menu.value) return
  const root = menu.value.$el
  if (!root) return
  const observer = new IntersectionObserver(entries => {
    if (entries.some(entry => entry.isIntersecting)) {
      focusMenuItem()
      observer.disconnect()
    }
  })
  observer.observe(root)
  onCleanup(() => observer.disconnect())
}, { flush: 'post' })
function triggerKeydown(event: KeyboardEvent) {
  if (props.disabled) return
  if (event.key === 'Escape') {
    event.preventDefault(); event.stopPropagation(); closeMenu()
  } else if (['ArrowDown', 'ArrowUp', 'Enter', ' '].includes(event.key)) {
    event.preventDefault()
    focusAtOpen = event.key === 'ArrowUp' ? 'last' : 'first'
    changeOpen(true)
    void nextTick(focusMenuItem)
  }
}
function menuKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault(); event.stopPropagation(); closeMenu()
    return
  }
  const current = (event.target as HTMLElement | null)?.closest<HTMLElement>('[role="menuitem"], [role="menuitemradio"]')
  if (event.key === 'Enter') {
    // 菜单项已处理 Enter，阻止焦点返回后再次激活下拉按钮。
    event.preventDefault()
  } else if (event.key === ' ' && current?.getAttribute('aria-disabled') !== 'true') {
    event.preventDefault(); current?.click()
  } else if (['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) {
    event.preventDefault()
    const items = menuItems(), index = current ? items.indexOf(current) : -1
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1 : (index + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length
    items[next]?.focus()
  }
}
function refresh() {
  if (!props.disabled && !props.refreshDisabled && !props.refreshing) emit('refresh')
}
function retry(keys: string[]) {
  if (props.disabled) return
  const available = keys.filter(key => props.errors[key] && !props.pending[key])
  if (available.length) emit('retry', available)
}
function select({ key }: { key: string | number }) {
  if (props.disabled) return
  if (isApplicationRefreshMode(key)) {
    if (key !== props.modelValue) emit('update:modelValue', key)
    closeMenu()
    return
  }
  if (key === 'retry:all') retry(errorKeys.value)
  else {
    const group = errorGroups.value.find(item => item.menuKey === key)
    if (group) retry(group.keys)
  }
}
watch(() => props.disabled, value => { if (value) changeOpen(false) })
watch(errorKeys, (keys, previous) => {
  if (open.value && previous.length && !keys.length) closeMenu()
})
</script>

<template>
  <div class="refresh-control">
    <a-button class="refresh-control-button refresh-control-main" :class="{ 'has-errors': errorKeys.length, 'is-busy': refreshing }" :disabled="disabled || refreshDisabled || refreshing" :aria-label="refreshLabel" :title="refreshLabel" :aria-busy="refreshing" @click="refresh">
      <RefreshCw v-if="refreshing || !errorKeys.length" :size="16" aria-hidden="true" />
      <AlertCircle v-else :size="16" aria-hidden="true" />
    </a-button>
    <a-dropdown :open="open" :trigger="['click']" :disabled="disabled" placement="bottomRight" @open-change="changeOpen">
      <a-button ref="toggleButton" class="refresh-control-button refresh-control-toggle" :disabled="disabled" :aria-label="intervalLabel" :title="intervalLabel" :aria-expanded="open" aria-haspopup="menu" @keydown="triggerKeydown">
        <ChevronDown :size="14" aria-hidden="true" />
      </a-button>
      <template #overlay>
        <a-menu ref="menu" class="refresh-control-menu" :selected-keys="[modelValue]" @click="select" @keydown="menuKeydown">
          <a-menu-item v-for="option in APPLICATION_REFRESH_OPTIONS" :key="option.value" role="menuitemradio" :aria-checked="modelValue === option.value" :disabled="disabled">{{ modeLabel(option.value) }}</a-menu-item>
          <template v-if="errorGroups.length">
            <a-menu-divider />
            <a-menu-item-group :title="t('refreshControl.diagnostics')">
              <a-menu-item v-if="errorGroups.length > 1" key="retry:all" :disabled="disabled || errorKeys.every(key => pending[key])">{{ t('refreshControl.retryAll') }}</a-menu-item>
              <a-menu-item v-for="group in errorGroups" :key="group.menuKey" :disabled="disabled || group.keys.every(key => pending[key])" class="refresh-control-diagnostic">
                <span class="refresh-control-diagnostic-content"><strong>{{ group.keys.map(key => labels[key] || key).join(t('refreshControl.separator')) }}</strong><span>{{ group.message }}</span></span>
                <span class="refresh-control-retry">{{ t(group.keys.every(key => pending[key]) ? 'refreshControl.retrying' : 'refreshControl.retry') }}</span>
              </a-menu-item>
            </a-menu-item-group>
          </template>
        </a-menu>
      </template>
    </a-dropdown>
  </div>
</template>

<style scoped>
.refresh-control{display:inline-flex;align-items:center;flex:none;height:32px}
.refresh-control-button.ant-btn{display:inline-flex;align-items:center;justify-content:center;flex:none;height:32px;padding:0;overflow:hidden;color:var(--edo-muted);border-color:var(--edo-border);background:var(--edo-surface);box-shadow:none}
.refresh-control-main.ant-btn{width:34px;overflow:hidden;border-radius:6px 0 0 6px}
.refresh-control-toggle.ant-btn{width:26px;overflow:hidden;margin-inline-start:-1px;border-radius:0 6px 6px 0}
.refresh-control-button.ant-btn:not(:disabled):hover{position:relative;z-index:1;color:var(--edo-text);border-color:var(--edo-border);background:var(--edo-bg)}
.refresh-control-button.ant-btn:focus-visible{position:relative;z-index:2;outline:2px solid var(--edo-primary);outline-offset:2px}
.refresh-control-button.ant-btn:disabled{color:var(--edo-muted);opacity:.5;cursor:not-allowed}
.refresh-control-main.ant-btn.has-errors{color:var(--edo-button-danger-text)}
.refresh-control-button svg{flex:none}
.refresh-control-menu{min-width:112px;max-width:min(400px,calc(100vw - 32px));max-height:min(600px,calc(100dvh - 96px));overflow-y:auto}
.refresh-control-menu :deep(.ant-dropdown-menu-item-selected){font-weight:600}
.refresh-control-diagnostic :deep(.ant-dropdown-menu-title-content){display:flex;align-items:flex-start;justify-content:space-between;gap:12px;white-space:normal}
.refresh-control-diagnostic-content{display:grid;gap:4px;min-width:0;font-size:12px;line-height:1.5;overflow-wrap:anywhere}
.refresh-control-diagnostic-content strong{font-weight:600;color:var(--edo-text)}
.refresh-control-diagnostic-content>span{color:var(--edo-text)}
.refresh-control-retry{flex:none;font-size:12px;line-height:1.5}
</style>
