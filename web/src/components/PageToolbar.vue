<script setup lang="ts">
defineProps<{ summary?: string }>()
</script>

<template>
  <div class="page-toolbar">
    <span v-if="summary" class="page-toolbar-summary">{{ summary }}</span>
    <div v-if="$slots.filters" class="page-toolbar-filters"><slot name="filters" /></div>
    <div v-if="$slots.default" class="page-toolbar-actions"><slot /></div>
  </div>
</template>
