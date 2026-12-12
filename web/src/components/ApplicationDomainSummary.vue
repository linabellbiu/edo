<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowUpRight, Clock3 } from 'lucide-vue-next'
import { vCopyFullText } from '@/directives/copyFullText'
import type { ApplicationBinding, DomainSummary } from '@/types/applicationDomain'
import { formatDateTime } from '@/utils/time'

const props = defineProps<{ summary: DomainSummary; detail?: boolean }>()
const { t, locale } = useI18n()
const bindings = computed(() => props.summary.bindings ?? [])
const lifetime = computed(() => props.summary.lifetime)
const expiryDate = computed(() => lifetime.value?.expires_at ? new Date(lifetime.value.expires_at).toLocaleDateString(locale.value) : '')
function href(item: ApplicationBinding) {
  if (item?.status !== 'active' || !item.url) return
  try {
    const url = new URL(item.url)
    if (['https:', 'http:'].includes(url.protocol) && url.hostname === item.name && !url.username && !url.password) return url.origin
  } catch { return }
}
</script>

<template>
  <div class="domain-summary" :class="{detailed:detail}">
    <div v-for="binding in bindings" :key="binding.id" class="binding">
      <a-tooltip :title="binding.name" :trigger="['hover','focus']">
        <a v-if="href(binding)" v-copy-full-text :href="href(binding)" target="_blank" rel="noopener noreferrer"><span>{{ binding.name }}</span><ArrowUpRight :size="13"/></a>
        <span v-else v-copy-full-text class="address">{{ binding.name }}</span>
      </a-tooltip>
      <span v-if="detail || binding.status!=='active'" :class="{failed:binding.status==='failed'}">{{ t('applicationDomain.status.' + binding.status) }}</span>
    </div>
    <time v-if="lifetime?.expires_at" :datetime="lifetime.expires_at" :title="formatDateTime(lifetime.expires_at,locale)" :class="{failed:lifetime.expired}">
      <Clock3 :size="12"/> {{ lifetime.expired ? t('applicationDomain.expired') : t('applicationDomain.expiresShort',{date:expiryDate}) }}
    </time>
  </div>
</template>

<style scoped>
.domain-summary{display:grid;gap:2px;margin-top:3px;min-width:0;color:var(--edo-muted);font-size:12px}
.domain-summary:not(.detailed){max-height:86px;overflow:auto;scrollbar-width:thin}
.binding,.binding a,time{display:flex;align-items:center;gap:4px;min-width:0}
.binding a{color:var(--edo-primary)}
.binding a:hover{text-decoration:underline}
.binding svg,.binding span:not(.address):last-child{flex-shrink:0}
.binding a span,.address{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.failed{color:var(--edo-button-danger-text)}
.detailed{font-size:14px;margin:0}
.detailed .binding{justify-content:space-between}
.detailed .binding a span,.detailed .address{white-space:normal;overflow-wrap:anywhere}
</style>
