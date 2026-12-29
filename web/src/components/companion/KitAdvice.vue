<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch, type CSSProperties } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowRight, ArrowUpDown, X } from 'lucide-vue-next'

const props = defineProps<{
  anchor?: HTMLElement; target?: HTMLElement; title: string; text: string; problem: boolean
  step: number; total: number; canAsk: boolean; resume: boolean; reduced: boolean
  model?: boolean; canSetup?: boolean; manual?: boolean
}>()
const emit = defineEmits<{ close: []; guide: []; ask: []; setup: []; advance: [change: number] }>()
const { t } = useI18n()
const bubble = ref<HTMLElement>(), style = ref<CSSProperties>({ visibility: 'hidden' }), highlight = ref<CSSProperties>()
let frame = 0
const edge = ref<'top' | 'bottom'>()
function moveHint() {
  edge.value = (bubble.value?.getBoundingClientRect().top ?? 0) < innerHeight / 2 ? 'bottom' : 'top'
  queue()
}
watch(() => props.step, () => { edge.value = undefined; queue() })
const bound = (v: number, max: number) => Math.max(8, Math.min(v, max - 8))
function position() {
  const box = bubble.value, anchor = props.anchor
  if (!box || !anchor) return
  const target = props.target?.getBoundingClientRect()
  // 键盘弹出后优先保留输入区，空间不足时只滚动气泡正文。
  const room = props.model && target ? Math.max(54, Math.max(target.top, innerHeight - target.bottom) - 20) : undefined
  const w = box.offsetWidth, h = Math.min(box.offsetHeight, room ?? Infinity)
  // 狐狸飞行时气泡直接停在落点，隐藏狐狸后仍跟随 Ask Kit 按钮。
  let a = anchor.getBoundingClientRect()
  if (target && !(props.model && anchor.classList.contains('kit-launcher'))) {
    const petHeight = anchor.offsetHeight, petWidth = anchor.offsetWidth
    const center = target.left + target.width / 2
    const top = target.top < petHeight ? target.bottom : target.top - petHeight
    a = new DOMRect(bound(center - petWidth / 2, innerWidth - petWidth), top, petWidth, petHeight)
  }
  // 模型引导在高亮框外留出尾巴的位置。
  const gap = props.model ? 12 : 8
  const side = a.left + a.width / 2 > innerWidth / 2 ? a.left - w - gap : a.right + gap
  const above = side < 8 || side + w > innerWidth - 8
  const x = above ? a.left + a.width / 2 - w / 2 : side
  let y = above ? (a.top > h + gap ? a.top - h - gap : a.bottom + gap) : a.bottom - h
  if (props.model && target && !above) y = a.top >= target.bottom ? a.top + gap : a.bottom - h - gap
  let left = bound(x, innerWidth - w), top = bound(y, innerHeight - h)
  if (target && left < target.right + 8 && left + w > target.left - 8 && top < target.bottom + 8 && top + h > target.top - 8) {
    if (target.left > w + 20 && a.left >= target.left) left = target.left - w - 12
    else if (target.right + w + 20 < innerWidth && a.right <= target.right) left = target.right + 12
    else if (Math.max(target.bottom, a.bottom) + h + 20 < innerHeight) top = Math.max(target.bottom, a.bottom) + 12
    else if (target.top >= h + 20) top = target.top - h - 12
    else if (props.model && target.bottom + h + 20 <= innerHeight) top = target.bottom + 12
  }
  if (props.manual) {
    // 在窄屏抽屉里给输入区和固定操作栏留出空间，用户也可以手动移开提示。
    if (innerWidth < 640 && target) {
      const bottom = innerHeight - h - 76
      if (target.bottom + 10 < bottom) top = bottom
      else if (target.top > h + 20) top = 8
    }
    if (edge.value) top = edge.value === 'top' ? 8 : bound(innerHeight - h - 76, innerHeight - h)
  }
  style.value = { left: left + 'px', top: top + 'px' }
  if (props.model) {
    if (room) style.value.maxHeight = room + 'px'
    const horizontal = left >= a.right || left + w <= a.left
    const tip = (value: number, size: number) => Math.max(20, Math.min(value, size - 20)) + 'px'
    style.value['--tip-x'] = horizontal ? (left >= a.right ? '0%' : '100%') : tip(a.left + a.width / 2 - left, w)
    style.value['--tip-y'] = horizontal ? tip(a.top + a.height / 2 - top, h) : (top >= a.bottom ? '0%' : '100%')
  }
  highlight.value = target?.width && target.height ? { left: target.left - 3 + 'px', top: target.top - 3 + 'px', width: target.width + 6 + 'px', height: target.height + 6 + 'px' } : undefined
}
function queue() { if (!frame) frame = requestAnimationFrame(() => { frame = 0; position() }) }
watch([() => props.anchor, () => props.target, bubble, () => props.model], ([anchor, target, box], _, cleanup) => {
  if (!anchor || !box) return
  const observer = new ResizeObserver(queue), motion = new MutationObserver(queue)
  observer.observe(box)
  if (target) observer.observe(target)
  if (!target || (props.model && anchor.classList.contains('kit-launcher'))) motion.observe(anchor, { attributes: true, attributeFilter: ['style'] })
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
  <div v-if="highlight" class="kit-highlight" :class="{ manual }" :style="highlight" />
  <aside ref="bubble" :style="style" class="kit-advice" :class="{ reduced, model, manual }" :aria-label="title">
    <div class="advice-body">
      <header><strong>{{ title }}</strong><span v-if="total">{{ step + 1 }} / {{ total }}</span>
        <button v-if="manual" type="button" :aria-label="t('kit.moveManual')" :title="t('kit.moveManual')" @click="moveHint"><ArrowUpDown :size="14" /></button>
        <button type="button" :aria-label="t('kit.dismiss')" @click="emit('close')"><X :size="15" /></button>
      </header>
      <p aria-live="polite">{{ text }}</p>
      <slot />
      <footer v-if="total">
        <button v-if="step" type="button" @click="emit('advance', -1)">{{ t('kit.prev') }}</button>
        <button type="button" @click="emit('advance', 1)">
          {{ t(step + 1 < total ? 'kit.next' : model ? 'kit.gotIt' : 'kit.done') }}
          <ArrowRight v-if="!model || step + 1 < total" :size="14" />
        </button>
      </footer>
      <footer v-else-if="model && canSetup">
        <button type="button" @click="emit('setup')">{{ t('kit.setup') }}<ArrowRight :size="14" /></button>
      </footer>
      <footer v-else-if="!model">
        <button type="button" @click="emit('guide')">{{ t(resume ? 'kit.resume' : 'kit.tour') }}</button>
        <button v-if="canAsk" type="button" @click="emit('ask')">{{ problem ? t('kit.ask') : 'Ask Kit' }}<ArrowRight :size="14" /></button>
      </footer>
    </div>
  </aside>
</template>

<style scoped>
.kit-highlight.manual{z-index:1101}
.kit-advice.manual{z-index:1102}
.manual header span{white-space:nowrap}
.manual header button:first-of-type{margin-left:auto}
.manual header button:last-child{margin-left:0}
.manual header strong{line-height:1.35}
.kit-highlight{position:fixed;z-index:949;border-radius:8px;pointer-events:none;outline:2px solid var(--kit-accent);box-shadow:0 0 0 6px color-mix(in srgb,var(--kit-accent) 15%,transparent)}
.kit-advice{position:fixed;z-index:954;width:min(278px,calc(100vw - 16px));max-height:calc(100dvh - 16px);overflow:auto;padding:12px 14px;background:var(--edo-surface);border:1px solid var(--edo-border);border-radius:15px;box-shadow:0 4px 24px rgba(23,26,36,.14);font-size:13px;line-height:1.6}
.kit-advice:not(.reduced){animation:kit-hint .2s ease-out}
header,footer,button{display:flex;align-items:center;gap:6px}
header span{color:var(--edo-muted);font-size:12px}
p{margin:5px 0 7px;overflow-wrap:anywhere}
button{border:none;background:none;cursor:pointer;padding:3px 0;color:var(--edo-muted)}
button:last-child{margin-left:auto}
footer button:last-child,button:hover{color:var(--kit-ink)}
.kit-advice.model{background:var(--kit-accent);color:#fff;box-shadow:0 5px 18px #7d290d30;border:0;padding:0;overflow:visible}
.model::before{content:"";position:absolute;left:var(--tip-x);top:var(--tip-y);width:13px;height:13px;border-radius:2px;transform:translate(-50%,-50%) rotate(45deg);background:inherit;pointer-events:none}
.model .advice-body{position:relative;overflow:auto;max-height:inherit;padding:10px 13px 12px}
.model header span,.model button{color:#fff}
.model header button{padding:4px;border-radius:50%}
.model button:hover{background:#ffffff24}
.model button:focus-visible{outline:2px solid #fff;outline-offset:2px}
.model footer button:last-child{padding:4px 11px;border-radius:16px;background:#fff6ed;color:#973008;font-weight:600}
.model footer button:last-child:hover{background:#fff}
@keyframes kit-hint{from{opacity:0;transform:translateY(4px)}}
</style>
