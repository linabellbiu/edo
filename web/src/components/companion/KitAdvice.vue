<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch, type CSSProperties } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowRight, X } from 'lucide-vue-next'

const props = defineProps<{
  anchor?: HTMLElement; target?: HTMLElement; title: string; text: string; problem: boolean
  step: number; total: number; canAsk: boolean; resume: boolean; reduced: boolean
}>()
const emit = defineEmits<{ close: []; guide: []; ask: []; advance: [change: number] }>()
const { t } = useI18n()
const bubble = ref<HTMLElement>(), style = ref<CSSProperties>({ visibility: 'hidden' }), highlight = ref<CSSProperties>()
let frame = 0
const bound = (v: number, max: number) => Math.max(8, Math.min(v, max - 8))
function position() {
  const box = bubble.value, anchor = props.anchor
  if (!box || !anchor) return
  const target = props.target?.getBoundingClientRect()
  const w = box.offsetWidth, h = box.offsetHeight
  // Keep the controls at the landing point while Kit travels to the next step.
  let a = anchor.getBoundingClientRect()
  if (target) {
    const petHeight = anchor.offsetHeight, petWidth = anchor.offsetWidth
    const center = target.left + target.width / 2
    const top = target.top < petHeight ? target.bottom : target.top - petHeight
    a = new DOMRect(bound(center - petWidth / 2, innerWidth - petWidth), top, petWidth, petHeight)
  }
  // Prefer the side opposite the closest screen edge. Avoid covering the pet or the tour controls.
  const side = a.left + a.width / 2 > innerWidth / 2 ? a.left - w - 8 : a.right + 8
  const above = side < 8 || side + w > innerWidth - 8
  const x = above ? a.left + a.width / 2 - w / 2 : side
  const y = above ? (a.top > h + 8 ? a.top - h - 8 : a.bottom + 8) : a.bottom - h
  let left = bound(x, innerWidth - w), top = bound(y, innerHeight - h)
  if (target && left < target.right + 8 && left + w > target.left - 8 && top < target.bottom + 8 && top + h > target.top - 8) {
    if (target.left > w + 20 && a.left >= target.left) left = target.left - w - 12
    else if (target.right + w + 20 < innerWidth && a.right <= target.right) left = target.right + 12
    else if (Math.max(target.bottom, a.bottom) + h + 20 < innerHeight) top = Math.max(target.bottom, a.bottom) + 12
    else if (target.top > h + 20) top = target.top - h - 12
  }
  style.value = { left: left + 'px', top: top + 'px' }
  highlight.value = target?.width && target.height ? { left: target.left - 3 + 'px', top: target.top - 3 + 'px', width: target.width + 6 + 'px', height: target.height + 6 + 'px' } : undefined
}
function queue() { if (!frame) frame = requestAnimationFrame(() => { frame = 0; position() }) }
watch([() => props.anchor, () => props.target, bubble], ([anchor, target, box], _, cleanup) => {
  if (!anchor || !box) return
  const observer = new ResizeObserver(queue), motion = new MutationObserver(queue)
  observer.observe(box)
  if (target) observer.observe(target)
  if (!target) motion.observe(anchor, { attributes: true, attributeFilter: ['style'] })
  window.addEventListener('scroll', queue, true)
  window.addEventListener('resize', queue)
  void nextTick(position)
  cleanup(() => {
    observer.disconnect(); motion.disconnect()
    window.removeEventListener('scroll', queue, true); window.removeEventListener('resize', queue)
  })
}, { flush: 'post', immediate: true })
function escape(event: KeyboardEvent) { if (event.key === 'Escape') emit('close') }
window.addEventListener('keydown', escape)
onBeforeUnmount(() => { cancelAnimationFrame(frame); window.removeEventListener('keydown', escape) })
</script>

<template>
  <div v-if="highlight" class="kit-highlight" :style="highlight" />
  <aside ref="bubble" :style="style" class="kit-advice" :class="{ reduced }" :aria-label="title">
    <header><strong>{{ title }}</strong><span v-if="total">{{ step + 1 }} / {{ total }}</span>
      <button type="button" :aria-label="t('kit.dismiss')" @click="emit('close')"><X :size="15" /></button>
    </header>
    <p aria-live="polite">{{ text }}</p>
    <footer v-if="total">
      <button v-if="step" type="button" @click="emit('advance', -1)">{{ t('kit.prev') }}</button>
      <button type="button" @click="emit('advance', 1)">{{ t(step + 1 === total ? 'kit.done' : 'kit.next') }}<ArrowRight :size="14" /></button>
    </footer>
    <footer v-else>
      <button type="button" @click="emit('guide')">{{ t(resume ? 'kit.resume' : 'kit.tour') }}</button>
      <button v-if="canAsk" type="button" @click="emit('ask')">{{ problem ? t('kit.ask') : 'Ask Kit' }}<ArrowRight :size="14" /></button>
    </footer>
  </aside>
</template>

<style scoped>
.kit-highlight{position:fixed;z-index:949;border-radius:8px;pointer-events:none;outline:2px solid var(--kit-accent);box-shadow:0 0 0 6px color-mix(in srgb,var(--kit-accent) 15%,transparent)}
.kit-advice{position:fixed;z-index:954;width:min(278px,calc(100vw - 16px));max-height:calc(100dvh - 16px);overflow:auto;padding:12px 14px;background:var(--edo-surface);border:1px solid var(--edo-border);border-radius:15px;box-shadow:0 4px 24px rgba(23,26,36,.14);font-size:13px;line-height:1.6}
.kit-advice:not(.reduced){animation:kit-hint .2s ease-out}
header,footer,button{display:flex;align-items:center;gap:6px}
header span{color:var(--edo-muted);font-size:12px}
p{margin:5px 0 7px;overflow-wrap:anywhere}
button{border:none;background:none;cursor:pointer;padding:3px 0;color:var(--edo-muted)}
button:last-child{margin-left:auto}
footer button:last-child,button:hover{color:var(--kit-ink)}
@keyframes kit-hint{from{opacity:0;transform:translateY(4px)}}
</style>
