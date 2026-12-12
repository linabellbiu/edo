<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import client from '@/api/client'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'
import { useDomainDrawer } from '@/composables/useDomainDrawer'
import { useAuthStore } from '@/stores/auth'
import type { ApplicationBinding, DomainOption, RegistrationPolicy } from '@/types/applicationDomain'

const props = defineProps<{ domain: DomainOption }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const { t } = useI18n(), auth = useAuthStore()
const path = '/dns/domains/' + encodeURIComponent(props.domain.id) + '/registration'
const original = ref<RegistrationPolicy>(), form = ref<RegistrationPolicy>()
const bindings = ref<ApplicationBinding[]>([])
const locked = computed(() => bindings.value.length > 0)
const hosts = ref<DomainOption[]>([]), adminKey = ref(''), accepted = ref(false)
const { load, save, busy, saving, error, stale, current } = useDomainDrawer<{ policy: RegistrationPolicy; hosts: DomainOption[]; bindings?: ApplicationBinding[] }>(
  path, () => emit('close'), data => {
    original.value = data.policy
    form.value = {
      ...data.policy, gateway: data.policy.gateway || 'nginx', config_dir: data.policy.config_dir || '/etc/nginx/conf.d',
      record_type: data.policy.record_type || 'A', subdomain: data.policy.subdomain ?? '', admin_url: data.policy.admin_url ?? '',
      directory_url: data.policy.directory_url ?? '', email: data.policy.email ?? '', record_value: data.policy.record_value ?? '',
    }
    bindings.value = data.bindings ?? []
    hosts.value = data.hosts ?? []
    adminKey.value = ''
    accepted.value = false
  },
)
const retainKey = computed(() => original.value?.has_admin_key && original.value.admin_url === form.value?.admin_url.trim())
const needsConsent = computed(() => form.value?.enabled && form.value.tls && (
  !original.value?.tls || (original.value.directory_url ?? '') !== form.value.directory_url.trim() || (original.value.email ?? '') !== form.value.email.trim()
))
watch(() => [form.value?.directory_url, form.value?.email, form.value?.tls], () => { accepted.value = false })
watch(() => [form.value?.gateway, form.value?.admin_url], () => { adminKey.value = '' }, {flush:'sync'})
const canSave = computed(() => {
  const f = form.value
  if (!f || stale.value || busy.value || !auth.user?.is_superuser) return false
  if (!f.enabled) return original.value?.enabled || (original.value?.gateway === 'apisix' && Boolean(adminKey.value.trim()))
  if (locked.value && original.value?.enabled) return f.gateway === 'apisix' && Boolean(adminKey.value.trim())
  if (!f.record_value.trim() || (f.tls && (!f.email.trim() || (needsConsent.value && !accepted.value)))) return false
  if (f.gateway === 'nginx') return hosts.value.some(h => h.id === f.host_id) && Boolean(f.config_dir.trim())
  return Boolean(f.admin_url.trim() && (adminKey.value.trim() || retainKey.value))
})
async function submit() {
  if (!canSave.value || !form.value || !original.value) return
  // 关闭时只提交已保存的参数，避免意外修改使用中的网关。
  const f = form.value.enabled ? form.value : original.value
  const nginx = f.gateway === 'nginx'
  const body = {
    enabled: form.value.enabled, version: f.version, subdomain: f.subdomain?.trim() || '', record_type: f.record_type,
    record_value: f.record_value.trim(), gateway: f.gateway, host_id: nginx ? f.host_id : '', config_dir: nginx ? f.config_dir.trim() : '',
    admin_url: nginx ? '' : f.admin_url.trim(), admin_key: nginx || (!form.value.enabled && original.value.enabled) ? '' : adminKey.value.trim(),
    local_upstream_host: f.local_upstream_host?.trim() || '',
    tls: f.tls, email: f.tls ? f.email.trim() : '', directory_url: f.tls ? f.directory_url?.trim() || '' : '',
    accept_terms: Boolean(needsConsent.value && accepted.value),
  }
  await save(options => client.put(path, body, options), () => {
    adminKey.value = ''
    message.success(t('applicationDomain.saved'))
    emit('saved')
  })
}
onMounted(() => { if (current() && auth.user?.is_superuser) void load(); else emit('close') })
onBeforeUnmount(() => { adminKey.value = '' })
</script>

<template>
  <a-drawer :open="true" :title="t('applicationDomain.policy')+' · '+domain.name" width="min(580px, 100vw)"
    :closable="!saving" :mask-closable="false" :keyboard="!saving" @close="!saving && emit('close')">
    <a-form v-if="form" layout="vertical" :disabled="busy || stale" @finish="submit">
      <div class="policy-toggle">
        <a-switch v-model:checked="form.enabled" :aria-label="t('applicationDomain.enable')" />
        <span>{{ t('applicationDomain.enable') }}</span>
      </div>
      <p class="policy-note">{{ t('applicationDomain.retained') }}</p>
      <div v-if="locked" class="managed">
        <h3 class="edo-drawer-section-heading">{{ t('applicationDomain.managed') }} · {{ bindings.length }}</h3>
        <ul>
          <li v-for="item in bindings" :key="item.id">
            <span>{{ item.name }}</span>
            <a-tag :color="item.status === 'failed' ? 'error' : item.status === 'active' ? 'success' : 'default'">{{ t('applicationDomain.status.'+item.status) }}</a-tag>
            <span v-if="item.message" class="policy-note">{{ item.message }}</span>
          </li>
        </ul>
        <p class="policy-note">{{ t('applicationDomain.locked') }}</p>
      </div>
      <a-form-item v-if="!form.enabled && !original?.enabled && original?.gateway==='apisix'" :label="t('applicationDomain.key')">
        <a-input-password v-model:value="adminKey" :aria-label="t('applicationDomain.key')" autocomplete="new-password" :placeholder="t('applicationDomain.keepKey')" />
      </a-form-item>
      <div v-if="form.enabled" class="policy-fields">
        <h3 class="edo-drawer-section-heading">{{ t('applicationDomain.dns') }}</h3>
        <a-form-item class="wide" :label="t('applicationDomain.prefix')">
          <a-input v-model:value="form.subdomain" :aria-label="t('applicationDomain.prefix')" :disabled="locked" :maxlength="63" :placeholder="t('applicationDomain.optional')">
            <template #addonAfter><span class="suffix">.{{ domain.name }}</span></template>
          </a-input>
        </a-form-item>
        <a-form-item :label="t('applicationDomain.record')" required>
          <KubeEditorSelect v-model:value="form.record_type" :aria-label="t('applicationDomain.record')" :active="!busy && !stale && !locked" :options="['A','AAAA','CNAME'].map(value => ({ value, label: value }))"/>
        </a-form-item>
        <a-form-item :label="t('applicationDomain.destination')" required>
          <a-input v-model:value="form.record_value" :aria-label="t('applicationDomain.destination')" :disabled="locked" :placeholder="form.record_type === 'CNAME' ? 'gateway.example.com' : form.record_type === 'AAAA' ? '2001:db8::1' : '192.0.2.1'" />
        </a-form-item>
        <h3 class="edo-drawer-section-heading">{{ t('applicationDomain.gateway') }}</h3>
        <a-form-item class="wide">
          <a-radio-group v-model:value="form.gateway" :disabled="locked" :aria-label="t('applicationDomain.gateway')" option-type="button" button-style="solid" :options="[{label:'Nginx',value:'nginx'},{label:'APISIX',value:'apisix'}]" />
        </a-form-item>
        <template v-if="form.gateway === 'nginx'">
          <a-form-item class="wide" :label="t('applicationDomain.ssh')" required>
            <KubeEditorSelect :value="form.host_id || undefined" :aria-label="t('applicationDomain.ssh')" :active="!busy && !stale && !locked" show-search option-filter-prop="label"
              :options="hosts.map(host => ({value:host.id, label:host.name}))" @update:value="form.host_id=$event" />
          </a-form-item>
          <a-form-item class="wide" :label="t('applicationDomain.directory')" required>
            <a-input v-model:value="form.config_dir" :aria-label="t('applicationDomain.directory')" :disabled="locked" />
            <p class="policy-note">{{ t('applicationDomain.directoryHint') }}</p>
          </a-form-item>
        </template>
        <template v-else>
          <a-form-item class="wide" :label="t('applicationDomain.admin')" required><a-input v-model:value="form.admin_url" :aria-label="t('applicationDomain.admin')" :disabled="locked" placeholder="https://apisix.example.com:9180" /></a-form-item>
          <a-form-item class="wide" :label="t('applicationDomain.key')" :required="!retainKey">
            <a-input-password v-model:value="adminKey" :aria-label="t('applicationDomain.key')" autocomplete="new-password" :placeholder="retainKey ? t('applicationDomain.keepKey') : ''" />
          </a-form-item>
        </template>
        <a-form-item class="wide" :label="t('applicationDomain.localHost')">
          <a-input v-model:value="form.local_upstream_host" :aria-label="t('applicationDomain.localHost')" :disabled="locked" :placeholder="t('applicationDomain.optional')" />
          <p class="policy-note">{{ t('applicationDomain.localHint') }}</p>
        </a-form-item>
        <h3 class="edo-drawer-section-heading"><a-checkbox v-model:checked="form.tls" :disabled="locked">{{ t('applicationDomain.tls') }}</a-checkbox></h3>
        <template v-if="form.tls">
          <a-form-item class="wide" :label="t('applicationDomain.email')" required><a-input v-model:value="form.email" :aria-label="t('applicationDomain.email')" :disabled="locked" type="email" /></a-form-item>
          <a-form-item class="wide" :label="t('applicationDomain.ca')"><a-input v-model:value="form.directory_url" :aria-label="t('applicationDomain.ca')" :disabled="locked" placeholder="Let's Encrypt" /></a-form-item>
          <a-checkbox v-if="needsConsent" v-model:checked="accepted" class="wide">{{ t('applicationDomain.terms') }}</a-checkbox>
        </template>
      </div>
    </a-form>
    <span v-else-if="!error" role="status">{{ t('applicationDomain.loading') }}</span>
    <template #footer>
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="edo-drawer-actions">
        <a-button :disabled="saving" @click="emit('close')">{{ t('applicationDomain.cancel') }}</a-button>
        <a-button v-if="stale" :disabled="busy" @click="load()">{{ t('applicationDomain.reload') }}</a-button>
        <a-button v-else type="primary" :loading="saving" :disabled="!canSave" @click="submit">{{ t('applicationDomain.save') }}</a-button>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.managed{margin:32px 0 16px}
.managed ul{list-style:none;margin:0;padding:0;max-height:180px;overflow:auto}
.managed li{display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:start;padding-block:4px;overflow-wrap:anywhere}
.managed .policy-note{grid-column:1/-1}
.policy-toggle{display:flex;align-items:center;gap:10px}
.policy-note{font-size:12px;color:var(--edo-muted);margin:6px 0 0;line-height:1.6}
.policy-fields{display:grid;grid-template-columns:minmax(116px,1fr) minmax(0,3fr);column-gap:12px;margin-top:32px}
.policy-fields .wide{grid-column:1/-1;min-width:0}
.suffix{display:inline-block;width:max-content;max-width:min(224px,42vw);vertical-align:middle;word-break:break-all;white-space:normal;line-height:1.5}
[role="alert"]{color:var(--edo-button-danger-text);overflow-wrap:anywhere}
@media(max-width:460px){.policy-fields{grid-template-columns:minmax(0,1fr)}}
</style>
