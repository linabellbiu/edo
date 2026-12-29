<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { getAssistantStatus, type AssistantStatus } from '@/api/assistant'
import { useAuthStore } from '@/stores/auth'
import { observeKitSignals } from './companion/kitSignals'
import type { KitSignal } from './companion/kitContext'

const KitDock = defineAsyncComponent(() => import('./companion/KitDock.vue'))
const auth = useAuthStore(), route = useRoute(), router = useRouter()
const status = ref<AssistantStatus | null>(null), checked = ref(false), open = ref(false), initialized = ref(false)
const settings = ref(false), preference = ref<string | null>(null)
const signal = ref<KitSignal>()
const preferenceKey = () => 'edo.kit.enabled.' + auth.user?.id
const enabled = computed(() => preference.value === 'on' || (preference.value !== 'off' && visible.value))
function readPreference() {
  try { preference.value = localStorage.getItem(preferenceKey()) } catch { preference.value = null }
}
function toggle(value: boolean) {
  preference.value = value ? 'on' : 'off'
  try { localStorage.setItem(preferenceKey(), preference.value) } catch { /* Session only. */ }
  if (!value) { open.value = false; initialized.value = false }
}
function preferences() { if (canRead.value) settings.value = true }
defineExpose({ enabled, toggle, preferences })
const canRead = computed(() => Boolean(auth.user) && auth.canAny(['assistant.read']))
const visible = computed(() => canRead.value && status.value?.enabled === true)
let controller: AbortController | undefined, revision = 0, disposed = false, timer = 0

function context() { return `${auth.user?.id || ''}:${localStorage.getItem('edo.project') || ''}` }
function reset() { open.value = false; initialized.value = false; status.value = null }
async function refresh() {
  controller?.abort()
  const request = ++revision, identity = context()
  if (!canRead.value) { reset(); checked.value = true; return }
  controller = new AbortController()
  try {
    const result = await getAssistantStatus(controller.signal)
    if (disposed || request !== revision || identity !== context() || !canRead.value) return
    status.value = result
    if (!result.enabled && initialized.value) close()
    if (result.enabled && open.value) initialized.value = true
  } catch {
    // 状态未能确认时收起入口，下次聚焦或定时校准时重新检查。
    if (!disposed && request === revision) reset()
  } finally { if (!disposed && request === revision) checked.value = true }
}
function show() {
  if (!canRead.value || (!visible.value && !enabled.value)) return
  if (visible.value) initialized.value = true
  settings.value = false; open.value = true
}
function minimize() { open.value = false; settings.value = false }
function close() { minimize(); initialized.value = false }
function changeContext() { reset(); settings.value = false; readPreference(); checked.value = false; void refresh() }
function settingsChanged() { reset(); void refresh() }
function focus() { if (document.visibilityState !== 'hidden') void refresh() }
function storage(event: StorageEvent) {
  if (event.key === 'edo.project' || event.key === null) changeContext()
  else if (event.key === preferenceKey()) { readPreference(); if (!enabled.value) { minimize(); initialized.value = false } }
}

watch([() => auth.user?.id, () => auth.user?.project_id, () => auth.user?.department_id, canRead], changeContext, { immediate: true })
watch([() => auth.user?.id, () => auth.user?.project_id, () => canRead.value && (!checked.value || enabled.value)], ([,, listen], _, cleanup) => {
  signal.value = undefined
  if (listen) cleanup(observeKitSignals(value => { signal.value = value }))
}, { immediate: true })
watch(() => [route.query.assistant, visible.value, checked.value], () => {
  if (route.query.assistant !== 'open' || !checked.value) return
  if (visible.value || enabled.value) show()
  const query = { ...route.query }; delete query.assistant
  void router.replace({ path: route.path, query, hash: route.hash })
}, { immediate: true })
onMounted(() => {
  window.addEventListener('edo:assistant-settings-changed', settingsChanged)
  window.addEventListener('edo:projects-changed', changeContext)
  window.addEventListener('storage', storage)
  window.addEventListener('focus', focus)
  document.addEventListener('visibilitychange', focus)
  timer = window.setInterval(focus, 60_000)
})
onBeforeUnmount(() => {
  disposed = true; revision++; controller?.abort(); window.clearInterval(timer)
  window.removeEventListener('edo:assistant-settings-changed', settingsChanged)
  window.removeEventListener('edo:projects-changed', changeContext)
  window.removeEventListener('storage', storage)
  window.removeEventListener('focus', focus)
  document.removeEventListener('visibilitychange', focus)
})
</script>

<template>
  <Teleport to="body">
    <KitDock v-if="canRead && (enabled || settings || open)" :key="context()" :enabled="enabled" :service="status"
      :open="open" :initialized="initialized" :settings="settings" :signal="signal" @toggle="toggle" @show="show"
      @minimize="minimize" @close="close" @preferences="preferences" @back="settings = false" />
  </Teleport>
</template>
