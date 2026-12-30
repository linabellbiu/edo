<script setup lang="ts">
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, ref, shallowRef, watch, type ShallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { History, MessageCircleMore, Minus, ShieldCheck, SlidersHorizontal, X } from 'lucide-vue-next'
import type { AssistantGuide, AssistantStatus } from '@/api/assistant'
import { findNavigationItem } from '@/router/navigation'
import { useAuthStore } from '@/stores/auth'
import { pageContext, pageTip, type KitSignal } from './kitContext'
import { useKitPreferences } from './kitPreferences'
import { KitPet, type KitPetInstance } from '../../../packages/kit-pet/index'
import { useKitDock } from './useKitDock'
import KitSettings from './KitSettings.vue'
import KitAdvice from './KitAdvice.vue'
import KitManualTour from './KitManualTour.vue'

const AssistantPanel = defineAsyncComponent(() => import('../AssistantPanel.vue'))
const props = defineProps<{
  enabled: boolean; service: AssistantStatus | null; open: boolean; initialized: boolean; settings: boolean; signal?: KitSignal
}>()
const emit = defineEmits<{ toggle: [value: boolean]; show: []; minimize: []; close: []; preferences: []; back: [] }>()
const route = useRoute(), router = useRouter(), auth = useAuthStore(), { t } = useI18n()
const { prefs, memory, clear, reset } = useKitPreferences(auth.user!.id, auth.user?.project_id || '')
const launcher = ref<HTMLButtonElement>(), dialog = ref<HTMLElement>()
const pet = shallowRef<KitPetInstance>()
const dragging = computed(() => !!pet.value?.dragging)
const panel = ref<InstanceType<typeof AssistantPanel>>()
const expanded = computed(() => props.open || props.settings)
const revealed = ref(false), animateOpen = ref(false)
const panelVisible = ref(false), viewSettings = ref(props.settings)
const pinned = computed(() => revealed.value && panelVisible.value && !!dialog.value)
const home = computed(() => pinned.value ? dialog.value : launcher.value)
const page = computed(() => pageTip(route.path, route.query))
const title = computed(() => {
  const label = findNavigationItem(route.fullPath)?.label || route.meta.title
  return typeof label === 'string' ? t(label) : 'EDO'
})
const context = computed(() => pageContext(route.path, route.query, title.value))
const prompt = ref(''), busy = ref(false)
const system = matchMedia('(prefers-reduced-motion: reduce)'), systemReduced = ref(system.matches)
const reduced = computed(() => prefs.reduced || systemReduced.value)
function changeMotion() { systemReduced.value = system.matches }
system.addEventListener('change', changeMotion)
const shown = computed(() => props.enabled && prefs.show)
const height = computed(() => shown.value ? { small: 60, normal: 82, large: 104 }[prefs.size] : 0)
const advice = ref(''), problem = ref<KitSignal>()
const manual = shallowRef<AssistantGuide>()
function startManual(guide: AssistantGuide) {
  dismiss()
  manual.value = guide
  emit('minimize')
}
const steps = shallowRef<{ target: HTMLElement; key: string }[]>([]), step = ref(0)
const current = computed(() => steps.value[step.value])
const resume = computed(() => memory.pending === page.value)
const modelForm = inject<ShallowRef<HTMLElement | undefined>>('edo.kit.modelForm', shallowRef())
const setupRequested = ref(false), modelAdvice = ref(false)
const canSetup = computed(() => auth.canAny(['config.read']) && auth.canAny(['config.update']))
const setupHint = computed(() => {
  if (!props.service || (props.service.configured && props.service.enabled)) return ''
  if (!canSetup.value) return 'modelAdmin'
  return props.service.configured ? 'modelOff' : 'noModel'
})
const inSettings = computed(() => route.path === '/settings' && route.query.section === 'assistant')
// 可停靠的业务控件由宿主指定，仅在松手时查询当前页面。
const perchSelector = [
  '.vben-card', '.page-toolbar', '.ant-table-wrapper', '.ant-list', '.ant-card',
  '.ant-menu', '.ant-menu-item', '.ant-menu-submenu-title', '.ant-dropdown-menu',
  '.ant-modal-content', '.ant-drawer-content', '.ant-select-dropdown', '.resource-panel',
  '.ant-tabs-nav', '[role="listbox"]', '[data-kit-perch]',
].join(',')
const getPerches = () => document.querySelectorAll<HTMLElement>(perchSelector)
function goHome() { pet.value?.goHome() }
const { launcherStyle, dialogStyle, onLauncherDown, onLauncherClick, resetPosition } = useKitDock({
  userId: auth.user!.id, launcher, dialog, side: computed(() => prefs.side), open: revealed, height,
  syncPosition: () => pet.value?.syncPosition(), onClick: () => emit('show'),
})
let expiry = 0, firstTip = 0, lastAlert = 0
const alerts = new Map<string, number>()
function dismiss() {
  window.clearTimeout(expiry)
  if (steps.value.length) goHome()
  modelAdvice.value = false; setupRequested.value = false
  steps.value = []; step.value = 0; advice.value = ''; problem.value = undefined
}
function tell(key: string, duration = 8500, issue?: KitSignal) {
  if (manual.value) return
  dismiss()
  advice.value = key; problem.value = issue
  if (duration) expiry = window.setTimeout(dismiss, duration)
}
function rememberPage() {
  if (!memory.pages.includes(page.value)) memory.pages.push(page.value)
}
function tap(event: MouseEvent) {
  if (prefs.playful) pet.value?.react('wave')
  if (event.shiftKey) {
    prefs.tips = !prefs.tips
    tell(prefs.tips ? 'tipsOn' : 'tipsOff', 3500)
    return
  }
  dismiss()
  emit('show')
}
function investigate() {
  if (problem.value) {
    const item = problem.value
    const query = item.kind === 'problemRun' ? 'inspectRun' : item.kind === 'problemApp' ? 'inspectApp'
      : item.kind === 'problemDeploy' ? 'inspectDeploy' : 'inspectPlatform'
    prompt.value = [t('kit.' + query), item.id && 'ID ' + item.id, t('kit.diagnose')].filter(Boolean).join('\n')
  }
  dismiss()
  emit('show')
}
function notify(item?: KitSignal) {
  if (!item || !props.enabled || document.hidden || expanded.value || current.value || dragging.value || modelAdvice.value || setupRequested.value) return
  if (item.kind === 'created' || item.kind === 'success') {
    if (!prefs.celebrate || memory.milestones.includes(item.kind) || problem.value) return
    memory.milestones.push(item.kind)
    pet.value?.react('celebrate', 2600); tell(item.kind, 5000)
    return
  }
  if (!prefs.proactive || (prefs.frequency === 'low' && !item.urgent) || (problem.value?.urgent && !item.urgent)) return
  const key = item.kind + ':' + (item.id || ''), now = Date.now()
  const delay = prefs.frequency === 'high' ? 30_000 : 300_000
  if (now - (alerts.get(key) || 0) < delay || (!item.urgent && now - lastAlert < delay / 3)) return
  if (alerts.size >= 100) alerts.clear()
  alerts.set(key, now); lastAlert = now
  tell(item.kind, 14000, item)
}
async function setupModel() {
  if (!canSetup.value || !setupHint.value || !props.enabled) return
  offered = setupHint.value
  dismiss()
  emit('minimize')
  if (!inSettings.value) await router.push({ path: '/settings', query: { section: 'assistant' } })
  await nextTick()
  if (props.enabled && inSettings.value && canSetup.value && setupHint.value && !expanded.value) setupRequested.value = true
}
// 等模型表单读取完成再定位，仅使用固定的控件锚点，不读取表单内容。
watch([setupRequested, modelForm, inSettings, canSetup], ([requested, root, active, allowed]) => {
  if (!active || !allowed || !root) {
    if (modelAdvice.value && current.value) dismiss()
    if (!active || !allowed) setupRequested.value = false
    return
  }
  if (!requested) return
  setupRequested.value = false
  const order = props.service?.configured ? ['Enable', 'Test', 'Save'] : ['Enable', 'URL', 'Model', 'Key', 'Test', 'Save']
  steps.value = order.flatMap(name => {
    const target = root.querySelector<HTMLElement>(`[data-kit-model="${name}"]`)
    return target ? [{ target, key: 'setup' + name }] : []
  })
  modelAdvice.value = true
  advance(0)
}, { flush: 'post' })
function findTarget(selector: string) {
  return Array.from(document.querySelectorAll<HTMLElement>(selector)).find(element => {
    const rect = element.getBoundingClientRect()
    return element.checkVisibility?.() !== false && rect.width && rect.height && rect.right > 0 && rect.left < innerWidth
  })
}
async function guide() {
  dismiss()
  emit('minimize')
  await nextTick()
  const choices = [
    ['.vben-header .project-selector', 'guideScope'],
    ['.vben-navigation .ant-menu-item-selected', 'guideNav'],
    ['.vben-content .page-toolbar-filters', 'guideFilters'],
    ['.vben-content .page-toolbar-actions', 'guideActions'],
    ['.vben-content .ant-table-thead, .vben-content .ant-list', 'guideList'],
    ['.vben-content .page-toolbar, .vben-content .ant-tabs-nav, .vben-header .breadcrumb-label.current, .vben-content', 'tip' + page.value],
  ]
  steps.value = choices.flatMap(([selector, key]) => {
    const target = findTarget(selector)
    return target ? [{ target, key }] : []
  })
  if (!steps.value.length) { tell('tip' + page.value); return }
  rememberPage()
  step.value = resume.value ? Math.min(memory.step, steps.value.length - 1) : 0
  advance(0)
}
function advance(change: number) {
  let index = Math.max(0, step.value + change)
  while (steps.value[index] && !steps.value[index].target.isConnected) index++
  if (index >= steps.value.length) {
    if (!modelAdvice.value) { memory.pending = ''; memory.step = 0; memory.tours++ }
    dismiss()
    return
  }
  step.value = index
  if (!modelAdvice.value) { memory.pending = page.value; memory.step = index }
  const { target, key } = steps.value[index]
  advice.value = key
  target.scrollIntoView({ block: modelAdvice.value ? 'center' : 'nearest', inline: 'nearest', behavior: 'instant' })
  pet.value?.jumpToElement(target)
}
function minimize() {
  emit('minimize')
  void nextTick(() => launcher.value?.focus({ preventScroll: true }))
}
function enterPanel() {
  // v-show 在更新后的钩子里恢复布局，过早切换落点会量到零高度。
  panelVisible.value = revealed.value
}
function leavePanel(element: Element) {
  panelVisible.value = false
  // 关闭时 Vue 会先卸载会话，退场中的旧节点也要立即让出焦点和点击。
  element.setAttribute('inert', '')
}
function close() {
  if (props.settings && props.open) { emit('back'); return }
  prompt.value = ''; busy.value = false
  emit('close')
  void nextTick(() => launcher.value?.focus({ preventScroll: true }))
}
function togglePreferences() {
  if (!props.settings) emit('preferences')
  else if (props.enabled) emit('show')
  else minimize()
}

watch([page, shown], () => {
  window.clearTimeout(firstTip)
  dismiss()
  if (!shown.value || !prefs.tips || memory.pages.includes(page.value)) return
  firstTip = window.setTimeout(() => {
    if (expanded.value || dragging.value || advice.value || document.hidden || !prefs.tips || memory.pages.includes(page.value)) return
    tell(memory.pages.length ? 'tip' + page.value : 'first')
    rememberPage()
    if (prefs.playful) pet.value?.react('wave')
  }, 1250)
}, { immediate: true })
watch(() => props.signal, notify, { immediate: true })
watch(dragging, value => { if (value) dismiss() })
watch([expanded, () => props.settings], ([open, settings], [wasOpen]) => {
  // 收起时沿用当前内容和高度，避免设置先切回对话、上沿从脚下跳开。
  if (!open) return
  viewSettings.value = settings
  if (wasOpen) return
  manual.value = undefined
  dismiss()
}, { immediate: true })
watch(pinned, visible => {
  if (!visible) return
  dialog.value?.focus({ preventScroll: true })
  if (!props.settings) panel.value?.focusInput()
}, { flush: 'post' })
// 首次展开按实际内容高度入场。加载较慢时先显示可收起的等待界面，后续刷新不重复入场。
const contentReady = computed(() => props.settings || (!!panel.value && !panel.value.loading))
watch([expanded, contentReady, reduced], ([open, ready, reduce], _, cleanup) => {
  if (!open || reduce) animateOpen.value = false
  if (!open) { revealed.value = false; return }
  if (revealed.value) return
  function reveal() { animateOpen.value = !reduce; revealed.value = true }
  if (ready) return reveal()
  const timer = window.setTimeout(reveal, 180)
  cleanup(() => window.clearTimeout(timer))
}, { immediate: true })
let offered = ''
watch([setupHint, () => props.enabled, expanded], ([hint, enabled, showing]) => {
  if (!enabled || !hint) {
    if (modelAdvice.value || setupRequested.value) dismiss()
    if (!enabled || props.service) offered = ''
    return
  }
  if (props.open) { offered = hint; return }
  if (showing || offered === hint) return
  offered = hint
  tell(hint, 16000)
  modelAdvice.value = true
}, { immediate: true })
watch(busy, value => {
  if (value) pet.value?.react('think', Infinity)
  else pet.value?.react('wave', 900)
})
watch(() => props.initialized, value => { if (!value) { busy.value = false; prompt.value = '' } })
onBeforeUnmount(() => {
  window.clearTimeout(firstTip); window.clearTimeout(expiry)
  system.removeEventListener('change', changeMotion)
})
</script>

<template>
  <div class="kit-root" :style="{ '--fox-height': height + 'px' }" :class="{ 'kit-enter': animateOpen, 'kit-still': reduced }">
    <button v-if="enabled" ref="launcher" class="kit-launcher" type="button"
      :style="[launcherStyle, modelAdvice && current && shown ? { visibility: 'hidden' } : {}]"
      :aria-expanded="revealed" :inert="expanded" aria-label="Ask Kit" :aria-controls="expanded ? 'edo-assistant-dialog' : undefined"
      @pointerdown="onLauncherDown" @click="onLauncherClick" @contextmenu.prevent="emit('preferences')">
      <MessageCircleMore :size="16" />Ask Kit
    </button>
    <!-- 最小化保留对话，关闭直接卸载。只变换内层，狐狸始终按外层的真实位置落脚。 -->
    <Transition name="kit-panel" :css="!reduced" @enter="enterPanel" @before-leave="leavePanel" @after-leave="viewSettings = settings">
      <section v-if="expanded || initialized" v-show="revealed" :inert="!revealed" id="edo-assistant-dialog" ref="dialog" :style="dialogStyle"
        class="kit-dialog" role="dialog" aria-modal="false" :aria-label="viewSettings ? t('kit.prefs') : 'Ask Kit'" tabindex="-1" @keydown.esc.stop.prevent="minimize">
        <div class="kit-surface">
          <header>
            <div><strong>{{ viewSettings ? t('kit.prefs') : 'Ask Kit' }}</strong>
              <small>{{ viewSettings ? t('kit.personal') : title }}</small>
            </div>
            <template v-if="!viewSettings && initialized && panel">
              <button type="button" :title="t('assistant.capabilities')" :aria-label="t('assistant.capabilities')" @click="panel.showCapabilities()"><ShieldCheck /></button>
              <button type="button" :title="t('kit.history')" :aria-label="t('kit.history')" :aria-pressed="panel.historyOpen" @click="panel.historyOpen = !panel.historyOpen"><History /></button>
            </template>
            <button v-if="!viewSettings || enabled" type="button" :title="t(viewSettings ? 'kit.chat' : 'kit.prefs')" :aria-label="t(viewSettings ? 'kit.chat' : 'kit.prefs')" :aria-pressed="viewSettings" @click="togglePreferences"><SlidersHorizontal /></button>
            <button v-if="!viewSettings && initialized" type="button" :title="t('assistant.minimize')" :aria-label="t('assistant.minimize')" @click="minimize"><Minus /></button>
            <button type="button" :title="t(viewSettings ? 'assistant.close' : 'kit.closeChat')" :aria-label="t(viewSettings ? 'assistant.close' : 'kit.closeChat')" @click="close"><X /></button>
          </header>
          <a-spin v-if="!viewSettings && !panel" class="kit-initial" />
          <KitSettings v-if="viewSettings" :model-value="prefs" :enabled="enabled" :pages="memory.pages.length" :tours="memory.tours"
            @toggle="emit('toggle', $event)" @clear="clear" @reset="reset(); resetPosition(); goHome()" @close="minimize" />
          <AssistantPanel v-if="initialized || open" v-show="!viewSettings" ref="panel" compact :hidden="!open || viewSettings" :service="service"
            :setup-hint="setupHint ? t('kit.' + setupHint) : ''" :can-setup="canSetup" @setup="setupModel"
            :page="context" :prompt="prompt" :resume="resume" :builder-page="['Build','Pipelines','Runs','Settings'].includes(page)"
            @consumed="prompt = ''" @busy="busy = $event" @guide="guide" @manual="startManual" />
        </div>
      </section>
    </Transition>
    <KitPet v-if="shown" ref="pet" :anchor="home" :pinned="pinned" :end-inset="pinned ? 64 : undefined"
      :get-perches="getPerches" :reset-key="page" :height="height" :reduced="reduced" :seasonal="prefs.seasonal"
      :sleep="prefs.sleep && !busy && !advice" :dodge="prefs.dodge && !advice" :flying="prefs.flying"
      :follow="prefs.follow" :playful="prefs.playful" :aria-label="t('kit.pet')" :aria-expanded="revealed"
      :aria-controls="expanded ? 'edo-assistant-dialog' : undefined" @click="tap" @contextmenu.prevent="emit('preferences')" />
    <KitManualTour v-if="manual" :guide="manual" :anchor="launcher" :reduced="reduced" @close="manual = undefined" />
    <KitAdvice v-else-if="advice" :anchor="pet?.element ?? home" :target="current?.target" :step="step" :total="steps.length"
      :model="modelAdvice" :can-setup="canSetup" @setup="setupModel"
      :title="modelAdvice ? 'Ask Kit' : current ? t('kit.tour') : title" :text="t('kit.' + advice)" :problem="!!problem" :resume="resume"
      :can-ask="!!service?.enabled && service.configured && auth.canAny(['assistant.execute'])" :reduced="reduced" @close="dismiss" @ask="investigate" @guide="guide" @advance="advance" />
  </div>
</template>

<style scoped>
.kit-root{--kit-accent:#c7460a;--kit-ink:#bc420c;--kit-pet-z-index:952;color:var(--edo-text);font-size:13px;line-height:1.5}
:global([data-theme="dark"] .kit-root){--kit-ink:#ff995c;--kit-pet-snore-color:#d0ceff;--kit-pet-snore-outline:#343362}
.kit-dialog,.kit-launcher{z-index:950;box-sizing:border-box}
.kit-launcher{border:1px solid #b83e08;display:flex;gap:6px;align-items:center;justify-content:center;height:35px;min-width:94px;padding:0 13px;border-radius:24px;background:var(--kit-accent);color:white;box-shadow:0 3px 12px #6c2c1129;font-weight:600;font-size:13px;white-space:nowrap}
.kit-launcher:hover{background:#b33b05}
.kit-dialog{display:flex;flex-direction:column;width:min(388px,calc(100vw - 24px));max-height:min(644px,calc(100dvh - var(--fox-height) - 32px));outline:none}
.kit-surface{display:flex;flex-direction:column;min-height:0;max-height:inherit;box-sizing:border-box;background:var(--edo-surface);border:1px solid var(--edo-border);border-radius:16px;box-shadow:0 4px 12px rgba(16,24,40,.06),0 14px 46px rgba(16,24,40,.14);transform-origin:var(--kit-origin)}
.kit-initial{margin:32px auto}
.kit-surface>header{display:flex;align-items:center;padding:10px 10px 10px 16px;gap:2px;border-bottom:1px solid var(--edo-border);flex:none}
header>div{min-width:0;flex:1}
header strong{font-size:15px}
header small{display:block;color:var(--edo-muted);font-size:12px}
header small{overflow:hidden;white-space:nowrap;text-overflow:ellipsis}
header button{display:grid;place-items:center;width:30px;height:30px;border:0;border-radius:8px;background:transparent;color:var(--edo-muted);cursor:pointer}
header button svg{width:16px;height:16px}
header button:hover,header button[aria-pressed=true]{color:var(--kit-ink);background:var(--edo-surface-soft)}
button:focus-visible{outline:2px solid var(--kit-ink);outline-offset:2px}
.kit-enter .kit-launcher[aria-expanded=true]{opacity:0;transition:opacity .18s ease-out,visibility .18s}
.kit-root:not(.kit-still) .kit-launcher[aria-expanded=false]{transition:opacity .2s ease-out}
.kit-panel-enter-active{--kit-transition:.32s cubic-bezier(.23,1,.32,1)}
.kit-panel-leave-active{--kit-transition:.22s cubic-bezier(.55,0,.85,.45);pointer-events:none}
.kit-panel-enter-active,.kit-panel-leave-active{transition:opacity var(--kit-transition)}
.kit-panel-enter-active .kit-surface,.kit-panel-leave-active .kit-surface{transition:transform var(--kit-transition)}
.kit-panel-enter-from,.kit-panel-leave-to{opacity:0}
.kit-panel-enter-from .kit-surface,.kit-panel-leave-to .kit-surface{transform:translateY(var(--kit-exit-y)) scale(.98)}
.kit-still .kit-dialog,.kit-still .kit-surface{transition:none}
.kit-enter .kit-surface :deep(.kit-choices button){animation:kit-choice .3s ease-out backwards}
.kit-enter .kit-surface :deep(.kit-choices button:nth-child(2)){animation-delay:40ms}
.kit-enter .kit-surface :deep(.kit-choices button:nth-child(3)){animation-delay:80ms}
.kit-enter .kit-surface :deep(.kit-choices button:nth-child(4)){animation-delay:120ms}
@keyframes kit-choice{from{opacity:0;transform:translateY(5px)}}
</style>
