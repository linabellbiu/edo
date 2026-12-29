<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { firstExhale, sleepCycle } from './kitFoxIdle'
import type { TrailPoint } from './types'
import type { FoxOptions, mountKitFox } from './kitFoxRenderer'

const props = defineProps<FoxOptions & { trail: TrailPoint[] }>()
const canvas = ref<HTMLCanvasElement>()
const ready = ref(false), fallback = ref(false)
const streak = useId() + '-streak'
// 加载中、显卡上下文丢失时沿用同一份 Blender 工程的透明渲染。
const stills = import.meta.glob<string>('./assets/*.webp', { eager: true, import: 'default', query: '?url' })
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
const poster = computed(() => stills[`./assets/kit-${props.seasonal ? 'winter-' : ''}${stillPose()}.webp`])
const controller = new AbortController()
let view: Awaited<ReturnType<typeof mountKitFox>>
onMounted(async () => {
  try {
    const { mountKitFox } = await import('./kitFoxRenderer')
    if (!canvas.value || controller.signal.aborted) return
    view = await mountKitFox(canvas.value, props, controller.signal, visible => { ready.value = visible })
    if (controller.signal.aborted) return
  } catch (error) {
    if (controller.signal.aborted) return
    console.warn('Kit 三维渲染初始化失败，使用兼容显示', error)
  }
  fallback.value = !view
})
watch(() => [props.pose, props.facing, props.perched, props.seasonal, props.reduced], () => view?.request())
onBeforeUnmount(() => controller.abort())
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
    <span v-if="pose === 'sleep' && !reduced" class="fox-snore"
      :style="{ '--exhale': firstExhale + 's', '--cycle': sleepCycle + 's' }">
      <span v-for="i in 3" :key="i">Z</span>
    </span>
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
.fox-snore {
  position:absolute;
  left:46%;
  top:36%;
  font:900 max(14px,calc(var(--kit-pet-height,82px) * .2))/1 system-ui,sans-serif;
  color:var(--kit-pet-snore-color,#6465aa);
  -webkit-text-stroke:.11em var(--kit-pet-snore-outline,#ffffffed);
  paint-order:stroke fill;
}
.fox-snore span {
  position:absolute;
  left:0;
  bottom:0;
  opacity:0;
  animation:snore var(--cycle) linear var(--exhale) infinite;
}
.fox-snore span:nth-child(2){animation-delay:calc(var(--exhale) + .53s)}
.fox-snore span:nth-child(3){animation-delay:calc(var(--exhale) + 1.06s)}
@keyframes snore {
  0% {opacity:0;transform:translate(-.3em,.55em) rotate(-12deg) scale(.45)}
  9% {opacity:1;transform:translate(.12em,.06em) rotate(-5deg) scale(.68)}
  25% {opacity:1;transform:translate(.8em,-.7em) rotate(10deg) scale(.9)}
  38% {opacity:.95;transform:translate(1.08em,-1.42em) rotate(6deg) scale(1.08)}
  50%,100% {opacity:0;transform:translate(1.7em,-2.04em) rotate(-8deg) scale(1.18)}
}
@media (prefers-reduced-motion: reduce){.fox-snore{display:none}}
</style>
