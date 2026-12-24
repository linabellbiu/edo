<script setup lang="ts">
import { computed } from 'vue'
import { hostRuntimeState, type HostRuntimeSource } from '@/utils/hostRuntime'

const props = defineProps<{ host: HostRuntimeSource; name?: string; interactive?: boolean }>()
const state = computed(() => hostRuntimeState(props.host))
</script>

<template>
  <a-tooltip v-if="interactive" :title="state.label" :trigger="['hover', 'focus', 'click']">
    <button type="button" class="host-status-indicator" :aria-label="`${name}：${state.label}`">
      <span class="host-runtime-dot" :class="state.className" aria-hidden="true" />
    </button>
  </a-tooltip>
  <span v-else class="host-runtime-dot" :class="state.className" role="img" :aria-label="state.label" :title="state.label" />
</template>

<style scoped>
.host-status-indicator { display:grid; width:24px; height:24px; flex:0 0 24px; place-items:center; margin:-2px 0; padding:0; border:0; border-radius:4px; background:transparent; cursor:help }
.host-status-indicator:focus-visible { outline:2px solid var(--edo-primary); outline-offset:1px }
.host-runtime-dot { display:inline-block; flex:0 0 auto; width:8px; height:8px; border-radius:50%; background:var(--edo-muted); vertical-align:middle }
.host-runtime-dot.ready { background:var(--edo-success, #167645) }
.host-runtime-dot.unavailable { background:var(--edo-error, #ef5656) }
.host-runtime-dot.unchecked { background:var(--edo-warning, #b67813) }
:global([data-theme="dark"] .host-runtime-dot.ready) { background:var(--edo-success, #6cdaa5) }
</style>
