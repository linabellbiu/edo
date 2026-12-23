<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RefreshCw } from 'lucide-vue-next'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'
import ApplicationDomainSummary from '@/components/ApplicationDomainSummary.vue'
import { useDomainDrawer } from '@/composables/useDomainDrawer'
import type { DomainOption, WorkflowDomains } from '@/types/applicationDomain'
import type { DomainDeploymentChoice, WorkflowDomainConfig, WorkflowNode } from '@/types/pipeline'

const props = defineProps<{
  applicationID: string
  workflowID: string
  node: WorkflowNode
  deployments: Array<DomainDeploymentChoice & { stageName?: string }>
  hosts: DomainOption[]
  disabled: boolean
}>()
const emit = defineEmits<{ change: [value: WorkflowDomainConfig] }>()
const { t } = useI18n()
const path = '/applications/' + encodeURIComponent(props.applicationID) + '/workflows/' + encodeURIComponent(props.workflowID) + '/domains'
const workspace = ref<WorkflowDomains>()
const { load, error, busy, current } = useDomainDrawer<WorkflowDomains>(path,
  () => { workspace.value = undefined }, result => { workspace.value = result })
const config = computed(() => props.node.config.domain ?? {domain_id:'', deploy_node_id:'', label:''})
const deployment = computed(() => props.deployments.find(item => item.id === config.value.deploy_node_id))
const deploymentOptions = computed(() => props.deployments.map(item => ({
  value:item.id, label:item.name, stageName:item.stageName, search:[item.stageName,item.name].join(' '),
})))
const hostOptions = computed(() => (deployment.value?.hostIDs ?? []).map(id => ({
  value:id, label:props.hosts.find(host => host.id === id)?.name || id,
})))
const zones = computed(() => workspace.value?.domains ?? [])
const zone = computed(() => zones.value.find(item => item.id === config.value.domain_id))
const zoneOptions = computed(() => zones.value.map(item => ({
  value:item.id, label:item.name, gateway:item.gateway === 'apisix' ? 'APISIX' : 'Nginx', protocol:item.tls ? 'HTTPS' : 'HTTP',
  search:[item.name,item.gateway,item.tls?'HTTPS':'HTTP'].join(' '),
})))
const bindings = computed(() => (workspace.value?.bindings ?? []).filter(item =>
  item.workflow_id === props.workflowID && item.node_id === props.node.id))
function change(patch: Partial<WorkflowDomainConfig>) {
  if (props.disabled || !current()) return
  if (patch.deploy_node_id && patch.deploy_node_id !== config.value.deploy_node_id) {
    patch.host_id = undefined
    patch.port = undefined
    patch.service = undefined
  }
  emit('change', { ...config.value, ...patch })
}
onMounted(() => { void load() })
</script>

<template>
  <section class="domain-task">
    <ApplicationDomainSummary v-if="bindings.length" :summary="{bindings}" detail />
    <a-form-item :label="t('applicationDomain.deployment')" required>
      <KubeEditorSelect :value="deployment?.id" :aria-label="t('applicationDomain.deployment')" :active="!disabled"
        :options="deploymentOptions" show-search option-filter-prop="search" :placeholder="t('applicationDomain.chooseDeployment')"
        @update:value="change({deploy_node_id:$event})">
        <template v-for="slot in ['option','optionLabel']" #[slot]="item">
          <span class="edo-meta"><span v-if="item?.stageName" class="edo-tag">{{ item.stageName }}</span><span>{{ item?.label }}</span></span>
        </template>
      </KubeEditorSelect>
      <p v-if="!deployment && (config.deploy_node_id || !deployments.length)" role="alert">{{ t('applicationDomain.missingDeployment') }}</p>
    </a-form-item>
    <a-form-item required>
      <template #label>
        {{ t('applicationDomain.zone') }}
        <a-button type="text" size="small" :aria-label="t('applicationDomain.refresh')" :disabled="busy" @click="load()"><RefreshCw :size="14"/></a-button>
      </template>
      <KubeEditorSelect :value="zone?.id" :aria-label="t('applicationDomain.zone')" :active="!disabled && !busy && !error"
        :options="zoneOptions" show-search option-filter-prop="search" :placeholder="t('applicationDomain.chooseZone')" @update:value="change({domain_id:$event})">
        <template v-for="slot in ['option','optionLabel']" #[slot]="item">
          <span v-if="item" class="edo-meta"><span>{{ item.label }}</span><span class="edo-tag">{{item.gateway}}</span><span class="edo-tag">{{item.protocol}}</span></span>
        </template>
      </KubeEditorSelect>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="workspace && config.domain_id && !zone">{{ t('applicationDomain.missingZone') }}</p>
      <p v-else-if="workspace && !zones.length">{{ t('applicationDomain.noZone') }}</p>
    </a-form-item>
    <a-form-item :label="t('applicationDomain.label')" required>
      <a-input :value="config.label" :maxlength="63" :aria-label="t('applicationDomain.label')" :disabled="disabled"
        @update:value="change({label:$event.trim().toLowerCase()})">
        <template v-if="zone" #addonAfter><span class="suffix">.{{ zone.name }}</span></template>
      </a-input>
    </a-form-item>
    <a-form-item v-if="hostOptions.length>1 || config.host_id" :label="t('applicationDomain.host')" :required="hostOptions.length>1">
      <KubeEditorSelect :value="config.host_id" :active="!disabled" :aria-label="t('applicationDomain.host')" :options="hostOptions"
        show-search allow-clear option-filter-prop="label" @update:value="change({host_id:$event})"/>
    </a-form-item>
    <div class="domain-target">
      <a-form-item v-if="deployment?.kind!=='docker' || config.service" :label="t('applicationDomain.service')">
        <a-input :value="config.service" :aria-label="t('applicationDomain.service')" :disabled="disabled"
          :placeholder="t('applicationDomain.automatic')" @update:value="change({service:$event.trim() || undefined})" />
      </a-form-item>
      <a-form-item :label="t('applicationDomain.port')">
        <a-input-number :value="config.port" :aria-label="t('applicationDomain.port')" :disabled="disabled" :min="1" :max="65535" :precision="0"
          :placeholder="t('applicationDomain.automatic')" @update:value="change({port:$event ? Number($event) : undefined})" />
      </a-form-item>
    </div>
    <p>{{ t('applicationDomain.targetHint') }}</p>
  </section>
</template>

<style scoped>
.domain-task p{margin:4px 0;color:var(--edo-muted);font-size:12px;line-height:1.6}
.domain-task [role=alert]{color:var(--edo-button-danger-text)}
.domain-target{display:flex;gap:12px;flex-wrap:wrap;align-items:flex-start}
.domain-target :deep(.ant-form-item){margin-bottom:4px}
.domain-target :deep(.ant-input-number){width:130px}
.suffix{display:inline-block;width:max-content;max-width:min(200px,38vw);vertical-align:middle;word-break:break-all;white-space:normal;line-height:1.5}
</style>
