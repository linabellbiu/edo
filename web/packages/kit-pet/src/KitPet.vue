<script setup lang="ts">
import { computed, shallowRef, toRef, watch } from 'vue'
import KitFox from './KitFox.vue'
import { useKitMotion } from './useKitMotion'

const props = withDefaults(defineProps<{
  anchor?: HTMLElement | null
  endInset?: number
  pinned?: boolean
  resetKey?: string | number
  getPerches?: () => Iterable<HTMLElement>
  height?: number
  enabled?: boolean
  reduced?: boolean
  sleep?: boolean
  dodge?: boolean
  flying?: boolean
  playful?: boolean
  follow?: boolean
  seasonal?: boolean
}>(), {
  height: 82, enabled: true, reduced: undefined, sleep: true, dodge: true,
  flying: true, playful: true, follow: true, seasonal: false, pinned: false,
})
const emit = defineEmits<{ click: [event: MouseEvent] }>()
const element = shallowRef<HTMLButtonElement>()
const systemReduced = shallowRef(false)
// 宿主显式传入偏好时直接采用，否则跟随系统设置。
watch(() => props.reduced, (value, _, cleanup) => {
  if (value !== undefined || typeof window === 'undefined' || !window.matchMedia) return
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const sync = () => { systemReduced.value = media.matches }
  sync()
  media.addEventListener('change', sync)
  cleanup(() => media.removeEventListener('change', sync))
}, { immediate: true })
const reduced = computed(() => props.reduced ?? systemReduced.value)
const {
  style, pose, facing, trail, swing, flight, atHome, dragging, onClick, onPointerDown,
  react, goHome, jumpToElement, syncPosition,
} = useKitMotion({
  pet: element, home: toRef(props, 'anchor'), enabled: toRef(props, 'enabled'), reduced,
  endInset: toRef(props, 'endInset'), pinned: toRef(props, 'pinned'), resetKey: toRef(props, 'resetKey'),
  sleep: toRef(props, 'sleep'), dodge: toRef(props, 'dodge'), flying: toRef(props, 'flying'),
  getPerches: toRef(props, 'getPerches'),
  onClick: event => emit('click', event),
})
defineExpose({ element, dragging, react, goHome, jumpToElement, syncPosition })
</script>

<template>
  <button v-if="enabled" ref="element" type="button" class="kit-pet" aria-label="Kit"
    :class="{ dragging }" :style="[style, { '--kit-pet-height': height + 'px' }]" :data-pose="pose"
    @pointerdown="onPointerDown" @click="onClick">
    <KitFox :pose="pose" :facing="facing" :trail="trail" :swing="swing" :flight="flight"
      :perched="atHome && !!anchor" :seasonal="seasonal" :reduced="reduced" :follow="follow" :playful="playful" />
  </button>
</template>

<style scoped>
.kit-pet {
  z-index: var(--kit-pet-z-index, 1000);
  display: block;
  box-sizing: border-box;
  overflow: visible;
  width: calc(var(--kit-pet-height) * 10 / 9);
  height: var(--kit-pet-height);
  margin: 0;
  padding: 0;
  border: 0;
  background: none;
  cursor: grab;
  -webkit-tap-highlight-color: transparent;
}
.kit-pet.dragging { cursor: grabbing; z-index: var(--kit-pet-drag-z-index, 1100) }
</style>
