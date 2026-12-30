<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import client from '@/api/client'
import { observeChanges } from '@/utils/deliveryEvents'
import { vCopyFullText } from '@/directives/copyFullText'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'
import { canWriteGatewayHost, useDomainDrawer } from '@/composables/useDomainDrawer'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/time'
import type { CertificateTarget, CertificateWorkspace, DomainCertificate, DomainOption, SyncKind } from '@/types/applicationDomain'

const props = defineProps<{ domain: DomainOption }>()
const emit = defineEmits<{ close: [] }>()
const { t, locale } = useI18n()
const auth = useAuthStore()
const path = '/dns/domains/' + encodeURIComponent(props.domain.id) + '/certificates'
const copy = (key: string) => t('applicationDomain.certificate.' + key)
const allowed = (action: string) => auth.canAny(['dns.read']) && auth.canAny(['dns.' + action])
const workspace = ref<CertificateWorkspace>(), removing = ref<DomainCertificate>()
const certificates = computed(() => workspace.value?.certificates ?? [])
const { load, save, busy, saving, error, stale, current } = useDomainDrawer<CertificateWorkspace>(
  path, () => emit('close'), value => { workspace.value = value })
const maxTargets = 24
const kinds: SyncKind[] = ['host','nginx','apisix','kubernetes']
const canSeeHosts = computed(() => auth.canAny(['cluster.read']))
function canTarget(kind: SyncKind) {
  if (kind === 'apisix') return true
  if (!canSeeHosts.value) return false
  if (kind === 'kubernetes') return auth.canAny(['kubernetes.config.read']) && auth.canAny(['kubernetes.secret.read']) &&
    auth.canAny(['kubernetes.config.create','kubernetes.config.update'])
  return canWriteGatewayHost(auth)
}
const kindOptions = computed(() => kinds.map(value => ({value, label:copy('kinds.' + value), disabled:!canTarget(value)})))
const options = (items?: DomainOption[]) => (items ?? []).map(item => ({value:item.id,label:item.name}))
const hostOptions = computed(() => canSeeHosts.value ? options(workspace.value?.hosts) : [])
const clusterOptions = computed(() => canSeeHosts.value ? options(workspace.value?.clusters) : [])
type DraftTarget = CertificateTarget & { row: number }
interface Draft { id?: string; version: number; prefix: string; email: string; directory_url: string; targets: DraftTarget[] }
let row = 0
const form = ref<Draft>(), consent = ref(false)
const original = computed(() => certificates.value.find(item => item.id === form.value?.id))
const needsConsent = computed(() => !original.value || original.value.email !== form.value?.email.trim() ||
  (original.value.directory_url ?? '') !== form.value?.directory_url.trim())
watch(() => [form.value?.email,form.value?.directory_url], () => { consent.value = false }, {flush:'sync'})
const prefix = computed(() => form.value?.prefix.trim().toLowerCase() || '')
const prefixError = computed(() => {
  const value = prefix.value
  if (value !== '*' && value !== '@') {
    const labels = value.replace(/^\*\./,'').split('.')
    if (labels.some(label => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label)) ||
      value.length + props.domain.name.length + 1 > 253) return copy('invalid')
  }
  return certificates.value.some(item => item.prefix === value && item.id !== form.value?.id) ? copy('duplicate') : ''
})
function edit(item?: DomainCertificate) {
  if (busy.value || stale.value || !allowed(item ? 'update' : 'create') || item?.status === 'issuing') return
  error.value = ''
  form.value = {
    id:item?.id, version:item?.version ?? 0, prefix:item?.prefix ?? '', email:item?.email ?? '', directory_url:item?.directory_url ?? '',
    targets:(item?.targets ?? []).map(target => ({...target, admin_key:'', row:++row})),
  }
}
function back() {
  if (saving.value) return
  form.value = undefined
  removing.value = undefined
  consent.value = false
  if (!stale.value) error.value = ''
}
function addTarget() {
  if (!form.value || form.value.targets.length >= maxTargets) return
  form.value?.targets.push({kind:kinds.find(canTarget) || 'apisix', row:++row})
}
function changeKind(index: number, kind: SyncKind) {
  if (form.value && canTarget(kind)) form.value.targets[index] = {kind,row:++row}
}
function updateAdminURL(target: DraftTarget, url: string) {
  if (target.admin_url !== url) target.admin_key = ''
  target.admin_url = url
}
function destination(target: CertificateTarget) {
  const { kind } = target
  if (kind === 'apisix') return {kind, admin_url:target.admin_url?.trim() || ''}
  if (kind === 'kubernetes') return {kind, cluster_id:target.cluster_id, namespace:target.namespace?.trim(), secret_name:target.secret_name?.trim()}
  return {kind, host_id:target.host_id, cert_path:target.cert_path?.trim(), key_path:target.key_path?.trim()}
}
// 只有未变化的同步目标可保留原目标身份和凭据。
function retained(target: CertificateTarget) {
  const previous = original.value?.targets?.find(item => item.id === target.id)
  return previous && JSON.stringify(destination(previous)) === JSON.stringify(destination(target)) ? previous : undefined
}
function validTarget(target: CertificateTarget) {
  if (target.kind === 'apisix') return Boolean(target.admin_url?.trim() && (target.admin_key?.trim() || retained(target)?.has_admin_key))
  if (!canTarget(target.kind)) return false
  if (retained(target)) return true
  if (target.kind === 'kubernetes') return Boolean(clusterOptions.value.some(item => item.value === target.cluster_id) &&
    target.namespace?.trim() && target.secret_name?.trim())
  return hostOptions.value.some(item => item.value === target.host_id) && target.cert_path?.trim().startsWith('/') &&
    target.key_path?.trim().startsWith('/') && target.cert_path.trim() !== target.key_path.trim()
}
const valid = computed(() => {
  const draft = form.value
  return Boolean(draft && !busy.value && !stale.value && allowed(draft.id ? 'update':'create') && !prefixError.value &&
    draft.email.trim() && (!needsConsent.value || consent.value) && draft.targets.length <= maxTargets && draft.targets.every(validTarget))
})
function complete(key: string) {
  back()
  message.success(copy(key))
  void load()
}
function submit() {
  const draft = form.value
  if (!valid.value || !draft) return
  const body = {
    id:draft.id, version:draft.version, prefix:prefix.value, email:draft.email.trim(), directory_url:draft.directory_url.trim(),
    accept_terms:needsConsent.value && consent.value,
    targets:draft.targets.map(item => ({
      id:retained(item)?.id,...destination(item), admin_key:item.kind === 'apisix' ? item.admin_key?.trim() || '' : undefined,
    })),
  }
  return save(options => draft.id ? client.put(path,body,options) : client.post(path,body,options), () => complete('saved'))
}
function retry(item: DomainCertificate) {
  if (!allowed('execute') || item.status==='issuing') return
  return save(options => client.post(path+'/'+encodeURIComponent(item.id)+'/retry',{version:item.version},options), () => complete('retried'))
}
function remove() {
  const item = removing.value
  if (!allowed('delete') || !item || item.in_use || item.status==='issuing') return
  return save(options => client.delete(path+'/'+encodeURIComponent(item.id),{...options,data:{version:item.version}}), () => complete('removed'))
}
function targetName(target: CertificateTarget) {
  return target.kind==='apisix' ? target.admin_url : target.kind === 'kubernetes'
    ? clusterOptions.value.find(option=>option.value===target.cluster_id)?.label : hostOptions.value.find(option=>option.value===target.host_id)?.label
}
let stopChanges: (() => void) | undefined
const pendingUpdate = ref(false)
const canRefresh = computed(() => !form.value && !removing.value && !busy.value && !stale.value)
async function refreshChanged() {
  if (!canRefresh.value || !pendingUpdate.value || !current()) return
  pendingUpdate.value = false
  await load(false)
}
watch(canRefresh, () => { void refreshChanged() })
onMounted(() => {
  if (!current() || !allowed('read')) { emit('close'); return }
  let initial = true
  stopChanges = observeChanges(['domain_certificates'], async () => {
    if (initial) { initial = false; await load(); return }
    pendingUpdate.value = true
    await refreshChanged()
  }, props.domain.id)
})
onBeforeUnmount(() => { stopChanges?.(); form.value = undefined })
</script>

<template>
  <a-drawer :open="true" width="min(610px,100vw)"
    :closable="!saving" :mask-closable="false" :keyboard="!saving && !removing" @close="!saving && emit('close')">
    <template #title><span class="edo-meta">{{ copy('title') }}<span class="edo-tag" :title="domain.name"><span v-copy-full-text tabindex="0">{{ domain.name }}</span></span></span></template>
    <template v-if="!form">
      <div class="certificate-toolbar">
        <a-button type="text" size="small" :disabled="busy" :aria-label="t('applicationDomain.refresh')" @click="load()"><RefreshCw :size="15"/></a-button>
        <a-button data-kit-id="cert-create" v-if="allowed('create')" type="primary" size="small" :disabled="busy || stale" @click="edit()"><Plus :size="15"/>{{ copy('add') }}</a-button>
      </div>
      <p v-if="!workspace && !error" role="status">{{ t('applicationDomain.loading') }}</p>
      <p v-else-if="workspace && !certificates.length" class="note">{{ copy('empty') }}</p>
      <article v-for="item in certificates" :key="item.id" class="certificate">
        <div class="topline">
          <strong>{{ item.name }}</strong>
          <a-tag v-if="item.in_use">{{ copy('using') }}</a-tag>
          <a-tag :color="item.status==='ready'?'success':item.status==='failed'?'error':'default'">{{ copy('status.'+item.status) }}</a-tag>
        </div>
        <p v-if="item.message" :role="item.status==='failed'?'alert':'status'" class="note">{{ item.message }}</p>
        <div class="details">
          <span>{{ item.email }}</span>
          <span v-if="item.expires_at" class="edo-meta">{{ t('applicationDomain.certExpires') }}<time class="edo-tag" :datetime="item.expires_at">{{ formatDateTime(item.expires_at,locale) }}</time></span>
          <span v-if="item.renew_at" class="edo-meta">{{ copy('renew') }}<time class="edo-tag" :datetime="item.renew_at">{{ formatDateTime(item.renew_at,locale) }}</time></span>
        </div>
        <ul v-if="item.targets?.length" class="destinations">
          <li v-for="target in item.targets" :key="target.id">
            <span class="edo-meta">
              <span class="edo-tag">{{ copy('kinds.' + target.kind) }}</span>
              {{ targetName(target) }}
              <code v-if="target.namespace || target.secret_name">{{ [target.namespace,target.secret_name].filter(Boolean).join('/') }}</code>
              <code v-if="target.cert_path">{{ target.cert_path }}</code>
            </span>
            <span v-if="target.status==='pending'" class="note">{{ copy('syncing') }}</span>
            <span v-if="target.synced_at" class="note">{{ t('applicationDomain.certificate.synced',{date:formatDateTime(target.synced_at,locale)}) }}</span>
            <span v-if="target.message" :role="target.status==='failed'?'alert':'status'">{{ target.message }}</span>
          </li>
        </ul>
        <div class="actions">
          <a-button v-if="allowed('execute') && (item.status==='failed' || item.targets?.some(row=>row.status==='failed'))" size="small" :disabled="busy || stale" @click="retry(item)">{{ t('applicationDomain.retry') }}</a-button>
          <a-button v-if="allowed('update')" size="small" :disabled="busy || stale || item.status==='issuing'" @click="edit(item)">{{ copy('edit') }}</a-button>
          <a-button v-if="allowed('delete')" size="small" danger :disabled="busy || stale || item.in_use || item.status==='issuing'" @click="removing=item">{{ copy('remove') }}</a-button>
        </div>
      </article>
    </template>
    <a-form v-else layout="vertical" :disabled="busy || stale" @finish="submit">
      <a-form-item :label="copy('name')" required>
        <a-input v-model:value="form.prefix" :aria-label="copy('name')" :disabled="Boolean(form.id)" :maxlength="253" placeholder="*">
          <template v-if="prefix!=='@'" #addonAfter><span class="suffix">.{{ domain.name }}</span></template>
        </a-input>
        <p class="note">{{ prefix==='@' ? domain.name : copy('hint') }}</p>
        <p v-if="prefix && prefixError" role="alert">{{ prefixError }}</p>
      </a-form-item>
      <div class="fields">
        <a-form-item :label="t('applicationDomain.email')" required>
          <a-input v-model:value="form.email" :aria-label="t('applicationDomain.email')" :maxlength="254" type="email" />
        </a-form-item>
        <a-form-item :label="t('applicationDomain.ca')">
          <a-input v-model:value="form.directory_url" :aria-label="t('applicationDomain.ca')" placeholder="Let's Encrypt" />
        </a-form-item>
      </div>
      <a-checkbox v-if="needsConsent" v-model:checked="consent">{{ t('applicationDomain.terms') }}</a-checkbox>
      <p class="note">{{ copy('automatic') }}</p>
      <div class="sync-block">
        <h3 class="edo-drawer-section-heading topline">
          <span class="edo-meta">{{ copy('sync') }}<span class="edo-tag">{{ form.targets.length }}</span></span>
          <a-button size="small" :disabled="form.targets.length>=maxTargets || busy || stale" @click="addTarget"><Plus :size="14"/>{{ copy('addTarget') }}</a-button>
        </h3>
        <p v-if="form.targets.length>=maxTargets" class="note">{{ t('applicationDomain.certificate.limit',{max:maxTargets}) }}</p>
        <p v-if="form.targets.length || original?.targets?.length" class="note">{{ copy('syncHint') }}</p>
        <section v-for="(target,index) in form.targets" :key="target.row" class="destination">
          <div class="topline">
            <strong>{{ t('applicationDomain.certificate.target',{number:index+1}) }}</strong>
            <KubeEditorSelect :value="target.kind" :aria-label="copy('type')" :options="kindOptions" :active="!busy && !stale" @update:value="changeKind(index,$event)" />
            <a-button type="text" danger :aria-label="copy('remove')+' '+(index+1)" @click="form.targets.splice(index,1)"><Trash2 :size="15"/></a-button>
          </div>
          <p v-if="!canTarget(target.kind)" role="alert">{{ copy('cannotSync') }}</p>
          <template v-if="target.kind==='apisix'">
            <a-form-item :label="t('applicationDomain.admin')" required>
              <a-input :value="target.admin_url" :aria-label="t('applicationDomain.admin')" placeholder="https://" @update:value="updateAdminURL(target,$event)" />
            </a-form-item>
            <a-form-item :label="t('applicationDomain.key')" :required="!retained(target)?.has_admin_key">
              <a-input-password v-model:value="target.admin_key" :aria-label="t('applicationDomain.key')" autocomplete="new-password" :placeholder="retained(target)?.has_admin_key ? t('applicationDomain.keepKey') : ''" />
            </a-form-item>
          </template>
          <template v-else-if="target.kind==='kubernetes'">
            <a-form-item :label="copy('cluster')" required>
              <KubeEditorSelect :value="clusterOptions.some(option=>option.value===target.cluster_id)?target.cluster_id:undefined" :aria-label="copy('cluster')"
                :options="clusterOptions" show-search option-filter-prop="label" :active="!busy && !stale && canTarget(target.kind)" :placeholder="target.cluster_id ? copy('targetUnavailable') : ''" @update:value="target.cluster_id=$event"/>
            </a-form-item>
            <div class="fields">
              <a-form-item :label="copy('namespace')" required><a-input v-model:value="target.namespace" :aria-label="copy('namespace')" :maxlength="63" :disabled="!canTarget(target.kind)" /></a-form-item>
              <a-form-item :label="copy('secret')" required><a-input v-model:value="target.secret_name" :aria-label="copy('secret')" :maxlength="253" :disabled="!canTarget(target.kind)" /></a-form-item>
            </div>
          </template>
          <template v-else>
            <a-form-item :label="t('applicationDomain.ssh')" required>
              <KubeEditorSelect :value="hostOptions.some(option=>option.value===target.host_id)?target.host_id:undefined" :aria-label="t('applicationDomain.ssh')"
                :options="hostOptions" show-search option-filter-prop="label" :active="!busy && !stale && canTarget(target.kind)" :placeholder="target.host_id ? copy('targetUnavailable') : ''" @update:value="target.host_id=$event"/>
            </a-form-item>
            <div class="fields">
              <a-form-item :label="copy('certPath')" required><a-input v-model:value="target.cert_path" :aria-label="copy('certPath')" :disabled="!canTarget(target.kind)" /></a-form-item>
              <a-form-item :label="copy('keyPath')" required><a-input v-model:value="target.key_path" :aria-label="copy('keyPath')" :disabled="!canTarget(target.kind)" /></a-form-item>
            </div>
            <p class="note">{{ copy('hostPath') }} {{ target.kind==='nginx' ? copy('nginxHint') : '' }}</p>
          </template>
        </section>
      </div>
    </a-form>
    <template #footer>
      <p v-if="error && !removing" role="alert">{{ error }}</p>
      <div class="edo-drawer-actions">
        <a-button :disabled="saving" @click="form ? back() : emit('close')">{{ form ? copy('back') : t('applicationDomain.close') }}</a-button>
        <a-button v-if="stale" :disabled="busy" @click="back(); load()">{{ t('applicationDomain.reload') }}</a-button>
        <a-button v-else-if="form" type="primary" :loading="saving" :disabled="!valid" @click="submit">{{ form.id ? t('applicationDomain.save') : copy('submit') }}</a-button>
      </div>
    </template>
    <a-modal v-if="removing" open centered :title="t('applicationDomain.certificate.confirm',{name:removing.name})" :ok-text="copy('remove')"
      :cancel-text="t('applicationDomain.cancel')" :ok-button-props="{danger:true,disabled:busy || stale}" :confirm-loading="saving" :mask-closable="false"
      :closable="!saving" :keyboard="!saving" :cancel-button-props="{disabled:saving}" @cancel="!saving && back()" @ok="remove">
      <p>{{ copy('impact') }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
    </a-modal>
  </a-drawer>
</template>

<style scoped>
.certificate-toolbar,.topline,.actions,.details{display:flex;align-items:center;gap:6px;flex-wrap:wrap}
.certificate-toolbar,.actions{justify-content:flex-end}
.certificate-toolbar{margin-bottom:12px}
.topline strong,.sync-block h3>span{margin-inline-end:auto;overflow-wrap:anywhere}
.topline :deep(.ant-tag){margin-inline-end:0}
.topline :deep(.ant-select){width:145px}
.certificate,.destination{border:1px solid var(--edo-border);border-radius:8px;padding:12px;margin-top:10px;overflow-wrap:anywhere}
.note,.details{color:var(--edo-muted);font-size:12px;line-height:1.6;margin-block:5px}
.details{column-gap:14px}
.destinations{list-style:none;padding:0;margin:10px 0 0}
.destinations li{display:grid;gap:2px;padding-block:6px;border-top:1px solid var(--edo-border);font-size:13px}
.destinations .note{margin:0}
.actions:not(:empty){margin-top:10px}
.sync-block{margin-top:32px}
.destination .topline{margin-bottom:10px}
.destination :deep(.ant-form-item){margin-bottom:10px}
.fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));column-gap:12px}
.suffix{display:inline-block;width:max-content;max-width:min(224px,42vw);vertical-align:middle;word-break:break-all;white-space:normal;line-height:1.5}
[role=alert]{color:var(--edo-button-danger-text);overflow-wrap:anywhere}
@media(max-width:500px){.fields{grid-template-columns:minmax(0,1fr)}}
</style>
