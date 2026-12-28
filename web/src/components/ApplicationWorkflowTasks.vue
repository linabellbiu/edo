<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PipelineExecutionGraph } from '@/types/pipeline'
import { pipelineTaskCount, pipelineTaskGroups } from '@/utils/pipelineRunProgress'

const props = defineProps<{ workflow: Pick<PipelineExecutionGraph, 'source' | 'stages'>; compact?: boolean }>()
const { t } = useI18n()
const groups = computed(() => pipelineTaskGroups(props.workflow))
</script>

<template>
  <span class="workflow-tasks">
    <span :class="{ 'edo-tag': compact }">{{ t('applicationCard.taskCount', { count: pipelineTaskCount(workflow) }) }}</span>
    <a-tooltip v-for="group in groups" :key="group.type" :trigger="['hover', 'focus']">
      <template #title>
        <div v-for="(name, index) in group.names" :key="index">{{ name }}</div>
      </template>
      <span class="task-kind" :class="{ 'edo-tag': compact }" tabindex="0">
        {{ t('applicationCard.taskTypes.' + group.type, { count: group.names.length }) }}
      </span>
    </a-tooltip>
  </span>
</template>

<style scoped>
.workflow-tasks { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; color: var(--edo-muted); font-size: 12px; white-space: nowrap; }
.task-kind { cursor: help; text-decoration: underline dotted var(--edo-border); text-underline-offset: 3px; }
.task-kind:hover, .task-kind:focus-visible { color: var(--edo-text); text-decoration-color: currentColor; }
</style>
