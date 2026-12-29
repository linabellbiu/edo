<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import type { TrailPoint } from './useKitMotion'
import type { FoxOptions, mountKitFox } from './kitFoxRenderer'

const props = defineProps<FoxOptions & { trail: TrailPoint[] }>()
const canvas = ref<HTMLCanvasElement>()
const ready = ref(false), fallback = ref(false)
const streak = useId() + '-streak'
// 加载中、显卡上下文丢失时沿用同一份 Blender 工程的透明渲染。
const stills = import.meta.glob<string>('./kit/*.webp', { eager: true, import: 'default', query: '?url' })
function stillPose() {
  const { pose, flight } = props
  if (pose === 'sleep' || pose === 'rest' || pose === 'hide') return 'sleep'
  if (pose === 'land') return 'impact'
  if (pose === 'jump' && flight) {
    if (flight.brace > .5) return 'brace'
    if (flight.dive > .3) return 'dive'
    if (flight.upright > .55) return 'up'
  }
  return pose === 'drag' || pose === 'jump' || pose === 'wave' ? pose : 'perch'
}
const poster = computed(() => stills[`./kit/kit-${props.seasonal ? 'winter-' : ''}${stillPose()}.webp`])
const controller = new AbortController()
let view: Awaited<ReturnType<typeof mountKitFox>>
onMounted(async () => {
  try {
    const { mountKitFox } = await import('./kitFoxRenderer')
    if (!canvas.value || controller.signal.aborted) return
    view = await mountKitFox(canvas.value, props, controller.signal, visible => { ready.value = visible })
    if (controller.signal.aborted) { view?.dispose(); return }
  } catch (error) {
    if (controller.signal.aborted) return
    console.warn('Ask Kit 三维渲染初始化失败，使用兼容显示', error)
  }
  fallback.value = !view
})
watch(() => [props.pose, props.facing, props.perched, props.seasonal, props.reduced], () => view?.request())
onBeforeUnmount(() => { controller.abort(); view?.dispose() })
</script>

<template>
  <span class="kit-fox" aria-hidden="true">
    <svg v-if="pose === 'jump' && trail.length && !reduced" class="jump-trail" viewBox="-50 -45 100 90" focusable="false">
      <defs><radialGradient :id="streak">
        <stop stop-color="#ff7d32" />
        <stop offset=".35" stop-color="#ff7d32" stop-opacity=".81" />
        <stop offset="1" stop-color="#ff7d32" stop-opacity="0" />
      </radialGradient></defs>
      <ellipse v-for="(p, i) in trail" :key="i" :transform="`translate(${p.x} ${p.y}) rotate(${p.angle})`"
        :rx="p.length / 2" :ry="p.thickness / 2" :fill="`url(#${streak})`" :opacity="p.opacity" />
    </svg>
    <span v-if="!ready && !['jump', 'drag'].includes(pose)" class="fox-shadow" />
    <img v-if="!ready" :src="poster" alt="" draggable="false" :class="{ mirror: facing === 'right' }" />
    <canvas v-if="!fallback" ref="canvas" class="fox-model" :style="{ visibility: ready ? 'visible' : 'hidden' }" />
  </span>
</template>

<style scoped>
.kit-fox{display:block;width:100%;height:100%;pointer-events:none;overflow:visible;position:relative}
canvas,img{position:absolute;top:-25%;left:-25%;width:150%;height:150%;max-width:none;pointer-events:none}
canvas{top:calc(-100% * 5 / 12);height:calc(100% * 11 / 6)}
.mirror{transform:scaleX(-1)}
.jump-trail{position:absolute;inset:0;width:100%;height:100%;overflow:visible}
@media (prefers-reduced-motion: reduce){.jump-trail{display:none}}
.fox-shadow{position:absolute;left:6%;width:84%;height:16%;bottom:-8%;background:radial-gradient(ellipse,#33191170,#36251936 44%,transparent 71%)}
</style>
