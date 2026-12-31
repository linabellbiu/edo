<script setup lang="ts">
import { computed } from 'vue'
import { Globe, Server, ShieldCheck } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import type { BandwidthMember, BandwidthPool } from '@/api/hostBandwidth'

const props = defineProps<{ pool: BandwidthPool; snapshot: BandwidthPool; page: BandwidthMember[] }>()
const { t } = useI18n()
const text = (key: string) => t('hostBandwidth.' + key)

// 汇总使用整条带宽的快照，筛选和翻页只改变右侧分支。
const counts = computed(() => {
  const { mode, members } = props.pool
  if (mode === 'none' || members.length < 2) return []
  const dynamic = mode === 'dynamic'
  const first = members.filter(m => dynamic ? m.priority : !m.max_mbps).length
  return [
    { key: dynamic ? 'priorityHosts' : 'uncapped', count: first },
    { key: dynamic ? 'others' : 'capped', count: members.length - first },
  ].filter(group => group.count)
})
const priorityUsage = computed(() => {
  const { pool, snapshot } = props
  if (pool.id !== snapshot.id || pool.version !== snapshot.version || pool.mode !== 'dynamic' || snapshot.mode !== 'dynamic' || snapshot.state !== 'active') return
  const priority = snapshot.members.filter(m => m.priority)
  if (priority.length && priority.every(m => m.sampled_kbps != null)) {
    return priority.reduce((sum, m) => sum + (m.sampled_kbps ?? 0), 0) / 1000
  }
})
const applied = computed(() => {
  const { pool, snapshot } = props
  if (pool.id !== snapshot.id || pool.version !== snapshot.version || pool.mode !== snapshot.mode || snapshot.mode === 'none' || snapshot.state !== 'active') return
  const hosts = snapshot.members.filter(m => snapshot.mode === 'dynamic' ? !m.priority : m.max_mbps > 0)
  if (hosts.length && hosts.every(m => m.state === 'active' && m.applied_kbps > 0)) {
    return hosts.reduce((sum, m) => sum + m.applied_kbps, 0) / 1000
  }
})
</script>

<template>
  <figure class="topology" :aria-label="text('topology')">
    <slot name="toolbar" />
    <div class="tree">
      <div class="gateway">
        <div class="gateway-name">
          <Globe :size="15" aria-hidden="true" />{{ text('egress') }}<b>{{ pool.total_mbps || '—' }} Mbps</b>
        </div>
        <div class="legend">
          <div>{{ text('members') }}<b>{{ t('hostBandwidth.hostsCount', { count: pool.members.length }) }}</b></div>
          <div v-for="group in counts" :key="group.key">{{ text(group.key) }}<b>{{ t('hostBandwidth.hostsCount', { count: group.count }) }}</b></div>
          <div v-if="priorityUsage != null">{{ text('priorityUsage') }}<b>{{ priorityUsage }} Mbps</b></div>
          <div v-if="applied" class="applied">{{ text('appliedTotal') }}<b>{{ applied }} Mbps</b></div>
        </div>
      </div>
      <ul class="branches">
        <li v-for="member in page" :key="member.host_id" class="branch" :class="{ protected: pool.mode === 'dynamic' && member.priority }">
          <div class="endpoint">
            <div class="identity">
              <slot name="select" :member="member" />
              <ShieldCheck v-if="pool.mode === 'dynamic' && member.priority" :size="16" aria-hidden="true" />
              <Server v-else :size="16" aria-hidden="true" />
              <strong :title="member.name">{{ member.name }}</strong>
              <span class="edo-tag">{{ text('transport.' + member.transport) }}</span>
              <slot name="actions" :member="member" />
            </div>
            <slot name="controls" :member="member" />
          </div>
        </li>
        <li v-if="!page.length" class="branch"><div class="endpoint"><slot name="empty" /></div></li>
      </ul>
    </div>
    <slot name="pagination" />
  </figure>
</template>

<style scoped>
.topology {
  container-type: inline-size;
  --wire: color-mix(in srgb, var(--edo-muted) 42%, var(--edo-border));
  --green: #27986c;
  --branch: 21px;
  margin: 0;
  min-width: 0;
  color: var(--edo-text);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  line-height: 1.5;
  padding: 10px 12px;
  border-radius: 8px;
  background-color: var(--edo-surface-soft);
  background-image: radial-gradient(color-mix(in srgb, var(--edo-muted) 16%, transparent) 0.8px, transparent 1px);
  background-size: 12px 12px;
}
.tree {
  display: grid;
  grid-template-columns: minmax(190px, 26%) var(--branch) minmax(0, 1fr);
  align-items: center;
}
.gateway, .endpoint {
  position: relative;
  min-width: 0;
  border: 1px solid var(--edo-border);
  border-radius: 7px;
  background: var(--edo-surface);
}
.gateway { padding: 9px 12px; }
.gateway-name, .legend > div, .identity {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  min-width: 0;
  gap: 2px 6px;
}
.legend > div { justify-content: space-between; }
.gateway-name b { margin-inline-start: auto; }
.gateway-name, .identity { font-size: 13px; font-weight: 500; }
.gateway-name svg { color: var(--edo-nav-selected-color); }
strong, b { font-weight: 600; }
b { color: var(--edo-text); white-space: nowrap; }
.legend { display: grid; gap: 3px 12px; margin-top: 5px; color: var(--edo-muted); }
.applied b { color: var(--edo-button-soft-green-text); }
.branches {
  max-height: max(330px, 54vh);
  margin: 0;
  padding: 0;
  overflow: auto;
  scrollbar-width: thin;
  list-style: none;
}
.branch { position: relative; padding: 4px 0 4px var(--branch); }
.tree::before {
  content: '';
  grid-area: 1 / 2;
  height: 1px;
  background: var(--wire);
}
.branch::before, .branch::after, .endpoint::before {
  content: '';
  position: absolute;
  top: 50%;
  left: 0;
  width: var(--branch);
  height: 1px;
  background: var(--wire);
}
.branch::after { top: 0; height: 100%; width: 1px; }
.branch:first-child::after { top: 50%; height: 50%; }
.branch:last-child::after { height: 50%; }
.branch:only-child::after { display: none; }
.endpoint { display: grid; gap: 6px; padding: 9px 12px; min-width: 0; }
.endpoint::before { left: -4px; width: 6px; height: 6px; border-radius: 50%; transform: translateY(-50%); background: var(--green); }
.protected .endpoint { border-color: color-mix(in srgb, var(--edo-primary) 40%, var(--edo-border)); }
.protected .endpoint::before { background: var(--edo-primary); }
.identity { flex-wrap: nowrap; }
.identity .edo-tag { flex: none; }
.identity svg { flex: none; color: var(--edo-button-soft-green-text); }
.protected .identity svg { color: var(--edo-nav-selected-color); }
.identity strong { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
@container (max-width: 610px) {
  .tree { grid-template-columns: minmax(0, 1fr); }
  .gateway { padding: 7px 10px; }
  .tree::before { grid-area: 2 / 1; margin-left: var(--branch); width: 1px; height: 8px; }
  .legend { grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); }
  .branches { margin-left: var(--branch); max-height: none; }
  .branch:first-child::after { display: block; top: 0; height: 100%; }
  .branch:only-child::after { height: 50%; }
}
@container (max-width: 360px) {
  .tree { --branch: 14px; }
  .legend { display: flex; flex-wrap: wrap; }
}
</style>
