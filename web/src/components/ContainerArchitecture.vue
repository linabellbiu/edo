<script setup lang="ts">
import { computed } from 'vue'
import { ArrowLeftRight } from 'lucide-vue-next'
import type { ContainerPlatform } from '@/utils/composeRuntime'

const props = defineProps<{ image?: unknown; host?: unknown; platforms?: ContainerPlatform[]; showHost?: boolean }>()
const label = (value: unknown) => typeof value === 'string' ? value.trim().toUpperCase() : ''
const images = computed(() => props.platforms?.length
  ? [...new Set(props.platforms.map(item => label(item.image_architecture)))]
  : [label(props.image)])
const host = computed(() => label(props.platforms?.find(item => item.host_architecture)?.host_architecture ?? props.host))
const cross = computed(() => host.value && images.value.some(image => image && image !== host.value))
const hint = computed(() => `镜像架构 ${images.value.map(image => image || '未知').join('、')}，Docker 主机架构 ${host.value || '未知'}${cross.value ? '，跨架构运行' : ''}`)
</script>

<template>
  <a-tooltip :title="hint" :trigger="['hover', 'focus']">
    <span class="container-architecture" tabindex="0" :aria-label="hint">
      <span v-for="image in images" :key="image" class="edo-tag">{{ image || '未知' }}</span>
      <ArrowLeftRight v-if="cross" :size="13" aria-hidden="true" />
      <span v-if="showHost && host && (cross || !images[0])" class="host-architecture">主机 {{ host }}</span>
    </span>
  </a-tooltip>
</template>

<style scoped>
.container-architecture { display: inline-flex; align-items: center; gap: 4px; flex: none; white-space: nowrap; font-size: 11px; color: var(--edo-muted); }
.container-architecture:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; border-radius: 4px; }
.host-architecture { font-size: 12px; }
</style>
