<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import type { TrailPoint } from './useKitMotion'
import type { FoxOptions, mountKitFox } from './kitFoxRenderer'
import KitFoxFallback from './KitFoxFallback.vue'

const props = defineProps<FoxOptions & { trail: TrailPoint[] }>()
const canvas = ref<HTMLCanvasElement>()
const ready = ref(false), fallback = ref(false)
const streak = useId() + '-streak'
let view: ReturnType<typeof mountKitFox>
onMounted(async () => {
  try {
    const { mountKitFox } = await import('./kitFoxRenderer')
    if (!canvas.value) return
    view = mountKitFox(canvas.value, props)
    ready.value = !!view
  } catch (error) {
    console.warn('Ask Kit 三维渲染初始化失败，使用兼容显示', error)
  }
  fallback.value = !view
})
watch(() => [props.pose, props.facing, props.perched, props.seasonal, props.reduced], () => view?.request())
onBeforeUnmount(() => view?.dispose())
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
    <KitFoxFallback v-if="fallback" :pose :facing :perched :seasonal :reduced :follow :playful />
    <span v-if="ready && !['jump', 'drag'].includes(pose)" class="fox-shadow" />
    <canvas v-if="!fallback" ref="canvas" class="fox-model" :style="{ visibility: ready ? 'visible' : 'hidden' }" />
  </span>
</template>

<style scoped>
.kit-fox{display:block;width:100%;height:100%;pointer-events:none;overflow:visible;position:relative}
canvas{position:absolute;top:-25%;left:-25%;width:150%;height:150%;max-width:none;pointer-events:none}
.jump-trail{position:absolute;inset:0;width:100%;height:100%;overflow:visible}
@media (prefers-reduced-motion: reduce){.jump-trail{display:none}}
.fox-shadow{position:absolute;left:18%;width:64%;height:10%;bottom:-3%;background:radial-gradient(ellipse,#58240f4d,transparent 70%)}
</style>
