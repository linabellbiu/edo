<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Plus, RefreshCw } from 'lucide-vue-next'
import client from '@/api/client'
import ApplicationDomainSummary from '@/components/ApplicationDomainSummary.vue'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'
import { useDomainDrawer } from '@/composables/useDomainDrawer'
import { formatDateTime } from '@/utils/time'
import type { ApplicationDomain, ApplicationTerm, ChannelType, DomainOption, NotificationOption } from '@/types/applicationDomain'

const props = defineProps<{
  application: DomainOption & { is_active: boolean }
  initialTab: 'domain' | 'lifetime'
  canCreateChannel: boolean
}>()
const emit = defineEmits<{ close: []; changed: [] }>()
const { t, locale } = useI18n()
const path = '/applications/' + encodeURIComponent(props.application.id)
const tab = ref(props.initialTab), data = ref<ApplicationDomain>()
const zoneID = ref<string>(), label = ref(''), targetID = ref<string>(), releaseID = ref('')
const term = ref<ApplicationTerm>('permanent'), renew = ref(false), channelIDs = ref<string[]>([])
const channel = ref<{ type: ChannelType; name: string; endpoint: string; token: string }>()
const binding = computed(() => data.value?.binding)
const lifetime = computed(() => data.value?.lifetime)
const zone = computed(() => data.value?.domains.find(item => item.id === zoneID.value))
const target = computed(() => data.value?.targets.find(item => item.id === binding.value?.target_id))
let updatingLifetime = false
const { load, save, busy, saving, loading, error, stale, current } = useDomainDrawer<ApplicationDomain>(
  path + '/domain', () => emit('close'), (result, reset) => {
    const old = binding.value
    const changed = old?.id !== result.binding?.id || old?.status !== result.binding?.status
    if ((reset && !updatingLifetime) || !data.value || changed) {
      zoneID.value = result.domains?.length === 1 ? result.domains[0].id : undefined
      targetID.value = undefined
      label.value = ''
    }
    if (reset || !data.value) {
      term.value = result.lifetime.term
      renew.value = result.lifetime.term !== 'permanent'
      channelIDs.value = [...(result.lifetime.channel_ids ?? [])]
    }
    if (!reset && changed) emit('changed')
    // 后台进度只更新域名，保留尚未保存的期限、渠道和原版本号。
    if (!reset && data.value) result.lifetime = data.value.lifetime
    data.value = { ...result, channels: result.channels ?? [], domains: result.domains ?? [], targets: result.targets ?? [] }
  },
)
const canRegister = computed(() => props.application.is_active && !lifetime.value?.expired)
const validTarget = computed(() => targetID.value ? data.value?.targets.some(item => item.id === targetID.value) : (data.value?.targets.length ?? 0) < 2)
const validRequest = computed(() => !busy.value && !stale.value && canRegister.value && !binding.value && zone.value && validTarget.value)
const validRetry = computed(() => !busy.value && !stale.value && canRegister.value && binding.value?.status === 'failed' &&
  (Boolean(binding.value.target_id) || validTarget.value))
const short = computed(() => term.value !== 'permanent')
const extend = computed(() => short.value && renew.value && lifetime.value?.term !== 'permanent')
const channels = computed(() => data.value?.channels ?? [])
const missing = computed(() => channelIDs.value.filter(id => !channels.value.some(item => item.id === id)))
const validLifetime = computed(() => {
  if (busy.value || stale.value || !lifetime.value || channel.value) return false
  if (!short.value) return lifetime.value.term !== 'permanent'
  return !missing.value.length && channelIDs.value.length > 0 && channelIDs.value.length <= 10
})
const channelOptions = computed(() => [
  ...channels.value.map(item => ({
    value: item.id, label: item.name + ' · ' + t('applicationDomain.channelType.' + item.type),
    disabled: channelIDs.value.length >= 10 && !channelIDs.value.includes(item.id),
  })),
  ...missing.value.map(value => ({ value, label: t('applicationDomain.missingChannel') })),
])
const targetOptions = computed(() => (data.value?.targets ?? []).map(item => ({value:item.id, label:item.name})))
const zoneOptions = computed(() => (data.value?.domains ?? []).map(item => ({
  value: item.id, label: item.name + ' · ' + (item.gateway === 'apisix' ? 'APISIX' : 'Nginx') + (item.tls ? ' · HTTPS' : ' · HTTP'),
})))
const channelTypes = ['feishu','dingtalk','wecom','email'] as const
const terms: ApplicationTerm[] = ['permanent','1d','3d','7d','1m']
const validChannel = computed(() => {
  const item = channel.value
  return props.canCreateChannel && !busy.value && !stale.value && channelIDs.value.length < 10 && item &&
    item.name.trim().length >= 2 && Boolean(item.endpoint.trim())
})
function changed(key: string, reset = false) {
  message.success(t('applicationDomain.' + key))
  releaseID.value = ''
  if (reset) emit('changed')
  updatingLifetime = reset
  void load(reset).finally(() => { updatingLifetime = false })
}
function requestDomain() {
  if (!validRequest.value) return
  const body = {domain_id: zoneID.value, label: label.value.trim(), target_id: targetID.value || ''}
  return save(options => client.post(path + '/domain', body, options), () => changed('requested'))
}
function retryDomain() {
  if (!binding.value || !validRetry.value) return
  const body = { id:binding.value.id, target_id:binding.value.target_id ? undefined : targetID.value }
  return save(options => client.post(path + '/domain/retry', body, options), () => changed('retried'))
}
function release() {
  if (!releaseID.value || releaseID.value !== binding.value?.id || binding.value.status === 'releasing') return
  const id = releaseID.value
  return save(options => client.delete(path + '/domain', {...options, data:{id}}), () => changed('released'))
}
function saveLifetime() {
  if (!validLifetime.value || !lifetime.value) return
  const body = {term:term.value, renew:extend.value, channel_ids:short.value ? [...channelIDs.value] : [], version:lifetime.value.version}
  return save(options => client.put(path + '/lifetime', body, options), () => changed('lifetimeSaved', true))
}
function openChannel() {
  if (!props.canCreateChannel || channelIDs.value.length >= 10 || busy.value || stale.value) return
  channel.value = { name:'', type:'feishu', endpoint:'', token:'' }
}
watch(() => channel.value?.type, () => {
  if (channel.value) { channel.value.endpoint = ''; channel.value.token = '' }
}, {flush:'sync'})
function createChannel() {
  if (!validChannel.value || !channel.value) return
  const item = channel.value
  const body = { name:item.name.trim(), type:item.type, endpoint:item.endpoint.trim(),
    token:item.type === 'feishu' || item.type === 'dingtalk' ? item.token.trim() : '' }
  return save(options => client.post<{channel: NotificationOption}>('/notification-channels', body, options), result => {
    const {id,name,type} = result.data.channel
    if (!data.value || !id) return
    data.value.channels.push({id,name,type})
    channelIDs.value.push(id)
    channel.value = undefined
    message.success(t('applicationDomain.created'))
  })
}
let timer: number | undefined
onMounted(() => {
  if (!current()) { emit('close'); return }
  void load()
  timer = window.setInterval(() => {
    if (tab.value === 'domain' && !releaseID.value && !document.hidden && !busy.value && !stale.value &&
      (binding.value?.status === 'pending' || binding.value?.status === 'releasing')) void load(false)
  }, 5000)
})
onBeforeUnmount(() => { window.clearInterval(timer); channel.value = undefined })
</script>

<template>
  <a-drawer :open="true" :title="t('applicationDomain.title')+' · '+application.name" width="min(540px,100vw)"
    :mask-closable="false" :closable="!saving" :keyboard="!saving && !releaseID && !channel" @close="!saving && emit('close')">
    <div class="domain-tabs">
      <a-radio-group v-model:value="tab" option-type="button" button-style="solid" :disabled="saving"
        :options="[{value:'domain',label:t('applicationDomain.access')},{value:'lifetime',label:t('applicationDomain.term')}]"/>
      <a-button v-if="data && !stale && tab==='domain'" type="text" :aria-label="t('applicationDomain.refresh')" :disabled="busy" @click="load(false)"><RefreshCw :size="15"/></a-button>
    </div>
    <span v-if="!data && loading" role="status">{{ t('applicationDomain.loading') }}</span>
    <template v-else-if="data && tab==='domain'">
      <template v-if="binding">
        <ApplicationDomainSummary :summary="{binding}" detail/>
        <p v-if="binding.message" :role="binding.status==='failed'?'alert':'status'" class="note">{{ binding.message }}</p>
        <dl class="facts">
          <template v-if="target"><dt>{{ t('applicationDomain.target') }}</dt><dd>{{ target.name }}</dd></template>
          <template v-if="binding.certificate_expires_at"><dt>{{ t('applicationDomain.certExpires') }}</dt><dd>{{ formatDateTime(binding.certificate_expires_at,locale) }}</dd></template>
        </dl>
        <a-form v-if="binding.status==='failed' && !binding.target_id && data.targets.length && canRegister" layout="vertical" @finish="retryDomain">
          <a-form-item :label="t('applicationDomain.target')" :required="data.targets.length>1">
            <KubeEditorSelect v-model:value="targetID" :aria-label="t('applicationDomain.target')" :active="!busy && !stale" :options="targetOptions"
              show-search allow-clear option-filter-prop="label" :placeholder="t(data.targets.length>1?'applicationDomain.target':'applicationDomain.automatic')"/>
          </a-form-item>
        </a-form>
      </template>
      <p v-else-if="!canRegister" class="note">{{ t('applicationDomain.disabled') }}</p>
      <p v-else-if="!data.domains.length" class="note">{{ t('applicationDomain.noZone') }}</p>
      <a-form v-else layout="vertical" :disabled="busy || stale" @finish="requestDomain">
        <a-form-item :label="t('applicationDomain.zone')" required>
          <KubeEditorSelect v-model:value="zoneID" :aria-label="t('applicationDomain.zone')" :active="!busy && !stale" :options="zoneOptions" show-search option-filter-prop="label" :placeholder="t('applicationDomain.chooseZone')"/>
        </a-form-item>
        <a-form-item :label="t('applicationDomain.label')">
          <a-input v-model:value="label" :aria-label="t('applicationDomain.label')" :maxlength="63" :placeholder="t('applicationDomain.autoLabel')">
            <template v-if="zone" #addonAfter><span class="suffix">.{{ zone.name }}</span></template>
          </a-input>
        </a-form-item>
        <a-form-item :label="t('applicationDomain.target')" :required="data.targets.length>1">
          <KubeEditorSelect v-if="data.targets.length" v-model:value="targetID" :aria-label="t('applicationDomain.target')" :active="!busy && !stale" :options="targetOptions"
            show-search allow-clear option-filter-prop="label" :placeholder="t(data.targets.length>1?'applicationDomain.target':'applicationDomain.automatic')"/>
          <p class="note">{{ t('applicationDomain.targetHint') }}</p>
        </a-form-item>
      </a-form>
      <p v-if="binding?.status==='failed' && !canRegister" class="note">{{ t('applicationDomain.disabled') }}</p>
    </template>
    <template v-else-if="lifetime">
      <dl v-if="lifetime.expires_at" class="facts">
        <dt>{{ t('applicationDomain.expires') }}</dt><dd>{{ formatDateTime(lifetime.expires_at,locale) }} <a-tag v-if="lifetime.expired" color="error">{{ t('applicationDomain.expired') }}</a-tag></dd>
        <template v-if="lifetime.reminded_at"><dt>{{ t('applicationDomain.notified') }}</dt><dd>{{ formatDateTime(lifetime.reminded_at,locale) }}</dd></template>
      </dl>
      <p v-if="lifetime.expired" class="note">{{ t('applicationDomain.expiredHint') }}</p>
      <a-form layout="vertical" :disabled="busy || stale" @finish="saveLifetime">
        <a-form-item :label="t('applicationDomain.newTerm')">
          <a-radio-group v-model:value="term" option-type="button" button-style="solid" :options="terms.map(value=>({value,label:t('applicationDomain.termsList.'+value)}))" />
          <template v-if="short">
            <div v-if="lifetime.expires_at && !lifetime.expired" class="renew-row">
              <a-radio-group v-model:value="renew" :options="[{value:true,label:t('applicationDomain.renew')},{value:false,label:t('applicationDomain.change')}]"/>
            </div>
            <p class="note">{{ t(extend && !lifetime.expired ? 'applicationDomain.fromExpiry' : 'applicationDomain.fromNow') }}</p>
          </template>
        </a-form-item>
        <a-form-item v-if="short" required :label="t('applicationDomain.reminder')">
          <KubeEditorSelect v-model:value="channelIDs" :aria-label="t('applicationDomain.reminder')" mode="multiple" :active="!busy && !stale && !channel" :options="channelOptions"
            show-search option-filter-prop="label" :placeholder="t('applicationDomain.channels')"/>
          <div class="notice-row">
            <span class="note">{{ t('applicationDomain.notice',{hours:term==='1d'?6:24}) }}</span>
            <a-button v-if="canCreateChannel" size="small" :disabled="busy || stale || channelIDs.length>=10" @click="openChannel"><Plus :size="14"/>{{ t('applicationDomain.createChannel') }}</a-button>
          </div>
          <p v-if="missing.length" role="alert">{{ t('applicationDomain.removeMissing') }}</p>
          <p v-if="!channels.length && !canCreateChannel" class="note">{{ t('applicationDomain.noChannels') }}</p>
        </a-form-item>
        <p v-if="short" class="note">{{ t('applicationDomain.expiryHint') }}</p>
      </a-form>
    </template>
    <template #footer>
      <p v-if="error && !channel && !releaseID" role="alert">{{ error }}</p>
      <div class="edo-drawer-actions">
        <a-button v-if="tab==='domain' && binding && binding.status!=='releasing'" danger class="release" :disabled="busy || stale" @click="releaseID=binding.id">{{ t('applicationDomain.release') }}</a-button>
        <a-button :disabled="saving" @click="emit('close')">{{ t('applicationDomain.close') }}</a-button>
        <a-button v-if="stale" :disabled="busy" @click="load()">{{ t('applicationDomain.reload') }}</a-button>
        <a-button v-else-if="tab==='lifetime'" type="primary" :loading="saving && !channel" :disabled="!validLifetime" @click="saveLifetime">{{ t(extend?'applicationDomain.renew':'applicationDomain.save') }}</a-button>
        <a-button v-else-if="binding?.status==='failed' && canRegister" type="primary" :disabled="!validRetry" :loading="saving && !releaseID" @click="retryDomain">{{ t('applicationDomain.retry') }}</a-button>
        <a-button v-else-if="!binding && canRegister && data?.domains.length" type="primary" :disabled="!validRequest" :loading="saving" @click="requestDomain">{{ t('applicationDomain.register') }}</a-button>
      </div>
    </template>
    <a-modal v-if="releaseID && binding" open centered :title="t('applicationDomain.confirm',{name:binding.name})" :ok-text="t('applicationDomain.release')"
      :cancel-text="t('applicationDomain.cancel')" :ok-button-props="{danger:true,disabled:busy || stale}" :confirm-loading="saving" :mask-closable="false"
      :closable="!saving" :keyboard="!saving" :cancel-button-props="{disabled:saving}" @cancel="!saving && (releaseID='')" @ok="release">
      <p>{{ t('applicationDomain.impact') }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
    </a-modal>
    <a-modal v-if="channel && canCreateChannel" open centered :title="t('applicationDomain.createChannel')" :ok-text="t('applicationDomain.create')"
      :cancel-text="t('applicationDomain.cancel')" :ok-button-props="{disabled:!validChannel}" :confirm-loading="saving" :mask-closable="false"
      :closable="!saving" :keyboard="!saving" :cancel-button-props="{disabled:saving}" @cancel="!saving && (channel=undefined)" @ok="createChannel">
      <a-form layout="vertical" :disabled="busy || stale" @finish="createChannel">
        <a-form-item :label="t('applicationDomain.method')" required>
          <a-radio-group v-model:value="channel.type" option-type="button" button-style="solid" :options="channelTypes.map(value=>({value,label:t('applicationDomain.channelType.'+value)}))" />
        </a-form-item>
        <a-form-item :label="t('applicationDomain.channelName')" required><a-input v-model:value="channel.name" :aria-label="t('applicationDomain.channelName')" :maxlength="128" /></a-form-item>
        <a-form-item v-if="channel.type==='email'" :label="t('applicationDomain.recipient')" required>
          <a-input v-model:value="channel.endpoint" :aria-label="t('applicationDomain.recipient')" type="email" autocomplete="off" />
          <p class="note">{{ t('applicationDomain.smtp') }}</p>
        </a-form-item>
        <a-form-item v-else :label="t('applicationDomain.endpoint')" required>
          <a-input-password v-model:value="channel.endpoint" :aria-label="t('applicationDomain.endpoint')" placeholder="https://" autocomplete="new-password" />
        </a-form-item>
        <a-form-item v-if="channel.type==='feishu'||channel.type==='dingtalk'" :label="t('applicationDomain.secret')">
          <a-input-password v-model:value="channel.token" :aria-label="t('applicationDomain.secret')" autocomplete="new-password" />
        </a-form-item>
      </a-form>
      <p v-if="error" role="alert">{{ error }}</p>
    </a-modal>
  </a-drawer>
</template>

<style scoped>
.domain-tabs,.notice-row{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:8px}
.domain-tabs{margin-bottom:20px}
.notice-row,.renew-row{margin-top:8px}
.facts{display:grid;grid-template-columns:max-content minmax(0,1fr);gap:8px 18px;margin-block:14px;font-size:13px}
.facts dt,.note{color:var(--edo-muted)}
.facts dd{margin:0;overflow-wrap:anywhere}
.note{font-size:13px;line-height:1.6;margin:6px 0 10px;overflow-wrap:anywhere}
.notice-row .note{margin:0}
.release{margin-inline-end:auto}
[role="alert"]{color:var(--edo-button-danger-text);overflow-wrap:anywhere}
.suffix{display:inline-block;width:max-content;max-width:min(224px,42vw);vertical-align:middle;word-break:break-all;white-space:normal;line-height:1.5}
</style>
