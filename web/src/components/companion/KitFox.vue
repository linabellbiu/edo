<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import type { TrailPoint } from './useKitMotion'
import type { FoxOptions, mountKitFox } from './kitFoxRenderer'
import KitFoxFallback from './KitFoxFallback.vue'

const props = defineProps<FoxOptions & { trail: TrailPoint[] }>()
const canvas = ref<HTMLCanvasElement>(), ghosts = ref<HTMLCanvasElement[]>([])
const ready = ref(false), fallback = ref(false)
const streak = useId() + '-streak'
let view: ReturnType<typeof mountKitFox>
onMounted(async () => {
  try {
    const { mountKitFox } = await import('./kitFoxRenderer')
    if (!canvas.value) return
    view = mountKitFox(canvas.value, ghosts.value, props)
    ready.value = !!view
  } catch (error) {
    console.warn('Ask Kit 三维渲染初始化失败，使用兼容显示', error)
  }
  fallback.value = !view
})
watch(() => [props.pose, props.facing, props.seasonal, props.reduced], () => view?.request())
onBeforeUnmount(() => view?.dispose())
</script>

<template>
  <span class="kit-fox" aria-hidden="true">
    <KitFoxFallback v-if="fallback" v-bind="props" />
    <span v-if="ready && !['jump', 'drag'].includes(pose)" class="fox-shadow" />
    <svg v-if="ready && trail.length && !reduced" class="jump-trail" viewBox="0 0 100 90">
      <defs><radialGradient :id="streak">
        <stop stop-color="#ff8834" /><stop offset="1" stop-color="#ff8834" stop-opacity="0" />
      </radialGradient></defs>
      <ellipse v-for="(p, i) in trail" :key="i" :transform="`translate(${p.x} ${p.y}) rotate(${p.angle} 50 45)`"
        :cx="50 + p.length / 2" cy="45" :rx="p.length * .48" ry="2.8" :fill="`url(#${streak})`" :opacity="p.opacity * .8" />
    </svg>
    <canvas v-for="i in 3" :key="i" ref="ghosts" class="ghost" :style="ready && !reduced && trail[i-1] ? {
      transform: 'translate(' + trail[i-1].x / 1.5 + '%, ' + trail[i-1].y / 1.35 + '%)',
      opacity: .24 * trail[i-1].opacity / i
    } : { display: 'none' }" />
    <canvas ref="canvas" class="fox-model" :style="{ visibility: ready ? 'visible' : 'hidden' }" />
  </span>
</template>

<style scoped>
.kit-fox{display:block;width:100%;height:100%;pointer-events:none;overflow:visible;position:relative}
canvas{position:absolute;top:-25%;left:-25%;width:150%;height:150%;max-width:none;pointer-events:none}
.jump-trail{position:absolute;inset:0;width:100%;height:100%;overflow:visible}
.fox-shadow{position:absolute;left:18%;width:64%;height:10%;bottom:-3%;background:radial-gradient(ellipse,#58240f4d,transparent 70%)}
</style>
