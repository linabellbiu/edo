<script setup lang="ts">
import { computed } from 'vue'
import { Globe, Server, ShieldCheck } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import type { BandwidthPool } from '@/api/hostBandwidth'

const props = defineProps<{ pool: BandwidthPool; snapshot: BandwidthPool }>()
const { t, locale } = useI18n()
const text = (key: string) => t('hostBandwidth.' + key)

// 按配额角色聚合。主机逐台明细在下方分页展示，拓扑不随主机总数增高。
const groups = computed(() => {
  const { mode, members } = props.pool
  // 少量未限速主机直接显示分支，避免在相邻位置重复展示相同的主机总数。
  if (mode === 'none' && members.length <= 3) {
    return members.map(m => ({ key: 'host', id: m.host_id, label: m.name, names: m.address ?? '', count: 0 }))
  }
  const rows: Record<string, BandwidthPool['members']> = mode === 'dynamic'
    ? { priorityHosts: members.filter(m => m.priority), others: members.filter(m => !m.priority) }
    : mode === 'manual'
      ? { uncapped: members.filter(m => !m.max_mbps), capped: members.filter(m => m.max_mbps) }
      : { members }
  return Object.entries(rows).filter(([, hosts]) => hosts.length).map(([key, hosts]) => ({
    key, id: key, label: text(key), count: hosts.length, names: hosts.slice(0, 3).map(m => m.name).join(locale.value.startsWith('zh') ? '、' : ', ') + (hosts.length > 3 ? ' …' : ''),
  }))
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
    <div class="tree">
      <div class="gateway">
        <div class="gateway-name">
          <Globe :size="15" aria-hidden="true" />{{ text('egress') }}<b>{{ pool.total_mbps || '—' }} Mbps</b>
        </div>
        <div v-if="pool.mode !== 'none'" class="legend">
          <div>{{ text('members') }}<b>{{ t('hostBandwidth.hostsCount', { count: pool.members.length }) }}</b></div>
          <div v-if="priorityUsage != null">{{ text('priorityUsage') }}<b>{{ priorityUsage }} Mbps</b></div>
          <div v-if="applied" class="applied">{{ text('appliedTotal') }}<b>{{ applied }} Mbps</b></div>
        </div>
      </div>
      <ul class="branches">
        <li v-for="group in groups" :key="group.id" class="branch" :class="{ protected: group.key === 'priorityHosts' }">
          <div class="endpoint">
            <div class="identity">
              <ShieldCheck v-if="group.key === 'priorityHosts'" :size="15" /><Server v-else :size="15" />
              <strong :title="group.label">{{ group.label }}</strong>
              <span v-if="group.count" class="edo-tag">{{ t('hostBandwidth.hostsCount', { count: group.count }) }}</span>
            </div>
            <span v-if="group.names" class="names" :title="group.names">{{ group.names }}</span>
          </div>
        </li>
      </ul>
    </div>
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
}
.tree {
  display: grid;
  grid-template-columns: minmax(194px, 32%) var(--branch) minmax(0, 1fr);
  align-items: center;
  padding: 10px 12px;
  border-radius: 8px;
  background-color: var(--edo-surface-soft);
  background-image: radial-gradient(color-mix(in srgb, var(--edo-muted) 16%, transparent) 0.8px, transparent 1px);
  background-size: 12px 12px;
}
.gateway, .endpoint {
  position: relative;
  min-width: 0;
  border: 1px solid var(--edo-border);
  border-radius: 7px;
  background: var(--edo-surface);
}
.gateway { padding: 9px 12px; }
.gateway-name, .legend > div, .endpoint, .identity {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  min-width: 0;
  gap: 2px 6px;
}
.legend > div, .endpoint { justify-content: space-between; }
.gateway-name b { margin-inline-start: auto; }
.gateway-name, .identity { font-size: 13px; font-weight: 500; }
.gateway-name svg { color: var(--edo-nav-selected-color); }
strong, b { font-weight: 600; }
b { color: var(--edo-text); white-space: nowrap; }
.legend { display: grid; gap: 3px 12px; margin-top: 5px; color: var(--edo-muted); }
.names { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--edo-muted); }
.applied b { color: var(--edo-button-soft-green-text); }
.branches {
  max-height: 256px;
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
.endpoint { padding: 7px 10px; gap: 3px 10px; }
.endpoint::before { left: -4px; width: 6px; height: 6px; border-radius: 50%; transform: translateY(-50%); background: var(--green); }
.protected .endpoint { border-color: color-mix(in srgb, var(--edo-primary) 40%, var(--edo-border)); }
.protected .endpoint::before { background: var(--edo-primary); }
.identity { flex: 1 1 150px; flex-wrap: nowrap; }
.identity .edo-tag { flex: none; }
.identity svg { flex: none; color: var(--edo-button-soft-green-text); }
.protected .identity svg { color: var(--edo-nav-selected-color); }
.identity strong { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
@container (max-width: 525px) {
  .tree { grid-template-columns: minmax(0, 1fr); padding: 9px; }
  .gateway { padding: 7px 10px; }
  .tree::before { grid-area: 2 / 1; margin-left: var(--branch); width: 1px; height: 8px; }
  .legend { grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); }
  .branches { margin-left: var(--branch); }
  .branch:first-child::after { display: block; top: 0; height: 100%; }
  .branch:only-child::after { height: 50%; }
}
@container (max-width: 360px) {
  .tree { --branch: 14px; }
  .legend { display: flex; flex-wrap: wrap; }
}
</style>
