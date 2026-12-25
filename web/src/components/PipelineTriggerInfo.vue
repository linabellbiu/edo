<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { vCopyFullText } from '@/directives/copyFullText'
import type { PipelineTriggerInfo } from '@/types/pipeline'
import { parseGitReference } from '@/utils/gitReference'
import { pipelineTriggerKey } from '@/utils/pipelineRunProgress'
import { formatDateTime } from '@/utils/time'

const props = defineProps<{ record: PipelineTriggerInfo; detailed?: boolean; noLogs?: boolean }>()
const { t } = useI18n()
const reference = computed(() => parseGitReference({ ref: props.record.ref, trigger: props.record.trigger }))
const field = (key: string) => t(`pipelineRunGraph.triggerDetails.${key}`)
</script>

<template>
  <div class="trigger-info" :class="{ detailed }">
    <div class="trigger-row">
      <strong v-if="detailed">{{ field('snapshot') }}</strong>
      <span>{{ t(pipelineTriggerKey(record.trigger)) }}</span>
      <span v-if="reference.name" v-copy-full-text>{{ field(reference.kind) }} {{ reference.name }}</span>
      <span v-if="record.source_branch && record.target_branch">{{ record.source_branch }} → {{ record.target_branch }}</span>
      <span v-if="record.trigger_action">{{ record.trigger_action }}</span>
      <code v-if="record.commit_sha" v-copy-full-text class="sha" :title="record.commit_sha" :aria-label="field('commit') + ' ' + record.commit_sha">{{ record.commit_sha }}</code>
    </div>
    <div class="trigger-row secondary">
      <time v-if="record.created_at" :datetime="record.created_at" :title="field('createdAt')">{{ formatDateTime(record.created_at) }}</time>
      <span v-if="record.commit_author">{{ field('author') }} {{ record.commit_author }}</span>
      <span v-if="detailed && record.workflow_revision">{{ field('revision') }} {{ record.workflow_revision }}</span>
    </div>
    <template v-if="detailed">
      <div v-if="record.commit_message" v-copy-full-text>{{ record.commit_message }}</div>
      <div v-if="record.created_by">{{ field('creator') }} <code v-copy-full-text>{{ record.created_by === 'system' ? field('system') : record.created_by }}</code></div>
      <div v-if="record.retry_of_id">{{ field('retryOf') }} <code v-copy-full-text>{{ record.retry_of_id }}</code></div>
      <div v-if="record.release_plan_execution_id">{{ field('release') }} <code v-copy-full-text>{{ record.release_plan_execution_id }}</code></div>
      <slot />
      <div v-if="noLogs" class="secondary">{{ field('history') }}</div>
    </template>
  </div>
</template>

<style scoped>
.trigger-info{display:grid;min-width:0;gap:3px;overflow-wrap:anywhere}
.trigger-row{display:flex;align-items:center;gap:3px 12px;flex-wrap:wrap}
.trigger-row>*{min-width:0}
.trigger-info:not(.detailed) .sha{max-width:8ch;white-space:nowrap;overflow:hidden}
.sha{color:var(--edo-primary);direction:ltr}
.secondary{color:var(--edo-muted);font-size:12px}
.detailed{padding:12px 14px;border-bottom:1px solid #26333e;gap:5px}
.detailed .secondary{color:#a3bacb}
.detailed .sha{color:#8bd8f7}
</style>
