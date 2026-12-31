<script setup lang="ts">
import { computed } from 'vue'
import { Globe, Server, ShieldCheck } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import type { BandwidthPolicy, BandwidthSnapshot } from '@/api/hostBandwidth'

const props = defineProps<{
  policy: BandwidthPolicy
  snapshot?: BandwidthSnapshot
  primaryName: string
  names: Map<string, string>
}>()
const { t } = useI18n()
const text = (key: string) => t(`hostBandwidth.${key}`)
const fixed = computed(() => props.policy.mode === 'fixed')
const allocation = computed(() => {
  const { total_mbps: total, reserve_mbps: reserve, margin_mbps: margin, members } = props.policy
  const limit = total - reserve - margin
  if (fixed.value || ![total, reserve, margin].every(Number.isInteger) || total > 100000 ||
      reserve < 1 || margin < 0 || limit < 1 || limit * 10 < members.length) return []
  return [
    { key: 'reserve', value: reserve },
    { key: 'poolLimit', value: limit },
    { key: 'margin', value: margin },
  ]
})

// 拓扑跟随草稿，采样和下发值仅取同一策略已确认的运行快照。
const live = computed(() => {
  const state = props.snapshot
  if (!state?.enabled || state.version !== props.policy.version || (state.mode === 'fixed') !== fixed.value) return
  return state
})
const nodes = computed(() => {
  const current = live.value
  const primary = {
    id: current?.primary_id,
    name: props.primaryName || text(fixed.value ? 'host' : 'primary'),
    protected: !fixed.value,
    cap: fixed.value ? props.policy.total_mbps : props.policy.reserve_mbps,
    rate: fixed.value ? current?.applied_kbps : current?.primary_kbps,
    confirmed: fixed.value ? current?.state === 'active' : current?.primary_kbps != null,
  }
  if (fixed.value) return [primary]
  const applied = new Map(current?.members.map(member => [member.host_id, member]))
  return [primary, ...props.policy.members.map(member => {
    const state = applied.get(member.host_id)
    return {
      id: member.host_id, name: props.names.get(member.host_id) || text('host'),
      protected: false, cap: member.max_mbps, rate: state?.applied_kbps, confirmed: state?.state === 'active',
    }
  })]
})
const appliedTotal = computed(() => {
  if (live.value?.state !== 'active' || fixed.value || !live.value.members.length ||
      live.value.members.length !== props.policy.members.length) return
  const members = nodes.value.slice(1)
  if (members.some(node => !node.confirmed || !node.rate || node.rate <= 0)) return
  return members.reduce((sum, node) => sum + (node.rate ?? 0), 0)
})

function rate(kbps?: number | null) {
  if (kbps == null || !Number.isFinite(kbps) || kbps < 0) return '—'
  return kbps > 0 && kbps < 1000 ? `${kbps} Kbps` : `${kbps / 1000} Mbps`
}
function limit(mbps: number) {
  return Number.isInteger(mbps) && mbps > 0 && mbps <= 100000 ? rate(mbps * 1000) : '—'
}
</script>

<template>
  <figure class="topology" :aria-label="text('topology')">
    <div class="tree" :class="{ fixed }">
      <div class="gateway">
        <div class="gateway-name">
          <span class="edo-meta"><Globe :size="16" aria-hidden="true" />{{ text('egress') }}</span>
          <strong v-if="!fixed">{{ limit(policy.total_mbps) }}</strong>
        </div>
        <template v-if="allocation.length">
          <div class="track" aria-hidden="true">
            <span v-for="piece in allocation" :key="piece.key" :class="piece.key" :style="{ flex: piece.value }" />
          </div>
          <div class="legend">
            <div v-for="piece in allocation" :key="piece.key">
              <span><i :class="piece.key" aria-hidden="true" />{{ text(piece.key) }}</span>
              <b>{{ rate(piece.value * 1000) }}</b>
            </div>
            <div v-if="appliedTotal != null" class="applied">
              <span>{{ text('appliedTotal') }}</span>
              <b>{{ rate(appliedTotal) }}</b>
            </div>
          </div>
        </template>
      </div>
      <ul class="branches">
        <li v-for="node in nodes" :key="node.id" class="branch" :class="{ protected: node.protected }">
          <div class="endpoint">
            <div class="identity">
              <ShieldCheck v-if="node.protected" :size="16" aria-hidden="true" />
              <Server v-else :size="16" aria-hidden="true" />
              <strong :title="node.name">{{ node.name }}</strong>
              <span v-if="node.protected && primaryName" class="edo-tag" data-tone="info">{{ text('protectedNode') }}</span>
            </div>
            <div class="metrics">
              <span>{{ text(node.protected ? 'reserve' : 'cap') }} <b>{{ limit(node.cap) }}</b></span>
              <span v-if="live">{{ text(node.protected ? 'sending' : 'inEffect') }}
                <b>{{ node.confirmed && (node.protected || node.rate) ? rate(node.rate) : '—' }}</b>
              </span>
            </div>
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
.gateway-name, .legend > div, .endpoint, .identity, .metrics, .legend span {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  min-width: 0;
  gap: 2px 6px;
}
.gateway-name, .legend > div, .endpoint { justify-content: space-between; }
.gateway-name, .identity { font-size: 13px; font-weight: 500; }
.gateway-name svg { color: var(--edo-nav-selected-color); }
strong, b { font-weight: 600; }
b { color: var(--edo-text); white-space: nowrap; }
.track { display: flex; height: 5px; margin: 8px 0; overflow: hidden; border-radius: 3px; }
.reserve { background: var(--edo-primary); }
.poolLimit { background: var(--green); }
.margin { background: var(--wire); }
.legend, .metrics { color: var(--edo-muted); }
.legend { display: grid; gap: 3px 12px; }
.legend i { width: 6px; height: 6px; border-radius: 50%; }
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
.metrics { gap: 2px 12px; }
.metrics span { white-space: nowrap; }
.fixed .gateway-name { justify-content: center; }
@container (max-width: 525px) {
  .tree { grid-template-columns: minmax(0, 1fr); padding: 9px; }
  .gateway { padding: 7px 10px; }
  .tree::before { grid-area: 2 / 1; margin-left: var(--branch); width: 1px; height: 8px; }
  .legend { grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); }
  .branches { margin-left: var(--branch); }
  .branch:first-child::after { display: block; top: 0; height: 100%; }
  .branch:only-child::after { height: 50%; }
  .fixed .gateway-name { justify-content: start; }
}
@container (max-width: 360px) {
  .tree { --branch: 14px; }
  .legend { display: flex; flex-wrap: wrap; }
  .metrics span { white-space: normal; }
}
</style>
