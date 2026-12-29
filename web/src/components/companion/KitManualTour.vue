<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, RouterLink } from 'vue-router'
import type { AssistantGuide } from '@/api/assistant'
import { findNavigationItem } from '@/router/navigation'
import { useAuthStore } from '@/stores/auth'
import { useInterfaceSettingsStore } from '@/stores/interfaceSettings'
import KitAdvice from './KitAdvice.vue'
import { guideText, manualDestination, manualSelector } from './kitManual'

const props = defineProps<{ guide: AssistantGuide; anchor?: HTMLElement; reduced: boolean }>()
const emit = defineEmits<{ close: [] }>()
const route = useRoute(), auth = useAuthStore(), settings = useInterfaceSettingsStore(), { t } = useI18n()
const index = ref(0), target = shallowRef<HTMLElement>(), missing = ref(false)
const step = computed(() => props.guide.steps[index.value])
const path = computed(() => step.value?.path || props.guide.path)
const menu = computed(() => manualDestination(path.value, settings.showDeliveryControls, codes => auth.canAny(codes)))
const here = computed(() => findNavigationItem(route.fullPath)?.path === path.value)
const text = computed(() => guideText(step.value?.text || props.guide.verification))
function advance(change: number) {
  if (index.value + change > props.guide.steps.length) emit('close')
  else index.value = Math.max(0, index.value + change)
}

// 延迟挂载的表单和弹窗可能替换控件。每次只在当前步骤、当前可见页面重新定位。
watch([step, menu, here, () => route.fullPath], ([item, allowed, active], _, cleanup) => {
  target.value = undefined; missing.value = false
  if (!item || !allowed || !active) return
  const selector = manualSelector(item.target)
  if (!selector) return
  let frame = 0
  const locate = () => {
    frame = 0
    const matches = [...document.querySelectorAll<HTMLElement>(selector)]
    const found = matches.findLast(el => el.checkVisibility?.() !== false && el.getClientRects().length && !el.closest('[aria-hidden="true"]'))
    if (target.value !== found) {
      target.value = found
      found?.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'instant' })
    }
  }
  const queue = () => { if (!frame) frame = requestAnimationFrame(locate) }
  const observer = new MutationObserver(queue)
  observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'aria-hidden', 'hidden'] })
  const timer = window.setTimeout(() => { missing.value = true }, 1500)
  window.addEventListener('resize', queue)
  queue()
  cleanup(() => {
    window.removeEventListener('resize', queue)
    window.clearTimeout(timer); observer.disconnect(); cancelAnimationFrame(frame)
  })
}, { immediate: true, flush: 'post' })
</script>

<template>
  <KitAdvice manual :anchor="anchor" :target="target" :step="index" :total="guide.steps.length + 1" :reduced="reduced"
    :title="step ? guide.title : t('kit.manualCheck')" :text="text" :problem="false" :can-ask="false" :resume="false"
    @advance="advance" @close="emit('close')">
    <template v-if="step">
      <small v-if="!menu">{{ t('kit.manualUnavailable') }}</small>
      <RouterLink v-else-if="!here && (step.path || step.target !== 'page')" :to="menu.path">{{ t('assistant.openManagement', { page: t(menu.label) }) }}</RouterLink>
      <small v-else-if="missing && !target">{{ t('kit.manualWait') }}</small>
    </template>
  </KitAdvice>
</template>

<style scoped>
small{display:block;color:var(--edo-muted);font-size:12px;margin-bottom:5px}
a{color:var(--kit-ink);text-decoration:underline;text-underline-offset:3px}
</style>
