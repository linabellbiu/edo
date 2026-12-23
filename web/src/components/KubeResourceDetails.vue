<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {nodeConditionState} from '@/utils/kubernetesNode'
import {formatDateTime} from '@/utils/time'
import { useI18n } from 'vue-i18n'
import { formatKubeQuantity, podSpec, type KubeObject, type KubeServicePortSource, type KubeType } from '@/api/kubernetes'
import { resourceCells, resourceColumns, ingressRoutes, isHeadlessService, podReferences, policyDirections, policyPeer, serviceAccessHints, type KubeReference } from '@/utils/kubernetesPresentation'
import { kubeContainerDetails, kubeContainerProbes, kubeEnvironmentSources, kubeVolumeDetails } from '@/utils/kubernetesDetails'
import { limitFields, limitRules, limitTypes, quotaRows } from '@/utils/kubernetesNamespaceResources'
import KubeResourceCell from './KubeResourceCell.vue'
import KubeServiceAccessHint from './KubeServiceAccessHint.vue'
const props=defineProps<{object:KubeObject;type:KubeType;canFollow:(reference?:KubeReference)=>boolean;container?:string;containerKey?:string;selectionIdentity?:string;section?:'all'|'containers'|'storage'|'scheduling';servicePortSource?:KubeServicePortSource}>()
const emit=defineEmits<{follow:[reference:KubeReference];container:[name:string];containerKey:[key:string,identity?:string]}>()
const {t}=useI18n()
const cells=computed(()=>resourceCells(props.object,t))
const fields=computed(()=>resourceColumns(props.type,t).filter(item=>!['name','namespace','status','created','usage','images','quotaUsage','limitRules'].includes(item.key)))
const quota = computed(() => props.object.kind === 'ResourceQuota' ? quotaRows(props.object) : [])
const limits = computed(() => props.object.kind === 'LimitRange' ? limitRules(props.object) : [])
const hasLimitResources = computed(() => limits.value.some(rule => rule.resources.length))
const visibleLimitFields = computed(() => limitFields.filter(field => limits.value.some(rule => rule.resources.some(row => row[field] !== undefined))))
const limitTypeName = (type: string) => limitTypes.some(item => item === type) ? t(`k8s.limitType_${type}`) : type
const servicePorts = computed(() => (props.object.spec?.ports ?? []).map((port: KubeObject) => {
  const protocol = port.protocol ?? 'TCP'
  return { port, protocol, endpoint: `${port.port}/${protocol}`, hints: serviceAccessHints(props.object, port, t) }
}))
const serviceDNSHints = computed(() => serviceAccessHints(props.object, undefined, t))
const serviceAccessNote = computed(() => props.object.spec?.type === 'ExternalName' ? t('k8s.serviceAccessExternalNameNote')
  : isHeadlessService(props.object) ? t('k8s.serviceAccessHeadlessNote') : undefined)
const containers=computed(()=>kubeContainerDetails(props.object))
const containerGroups=computed(()=>(['app','init','ephemeral'] as const).map(kind=>({kind,items:containers.value.filter(item=>item.kind===kind)})).filter(group=>group.items.length))
const selectedContainerKey=ref('')
const selectedContainer=computed(()=>containers.value.find(item=>item.key===selectedContainerKey.value))
const containerMissing=computed(()=>Boolean(selectedContainerKey.value)&&!selectedContainer.value)
function initialContainerKey(){
  if(props.containerKey)return props.containerKey
  if(props.container)return containers.value.find(item=>item.container.name===props.container)?.key??`missing/${props.container}`
  return containers.value.find(item=>item.kind==='app')?.key??containers.value[0]?.key??''
}
function selectContainer(key:string,name?:string){
  const item=containers.value.find(container=>container.key===key)
  if(!item||name!==undefined&&item.container.name!==name)return
  selectedContainerKey.value=key
  if(props.object.kind==='Pod')emit('container',item.container.name)
}
function containerKeydown(event:KeyboardEvent){
  if(!['ArrowUp','ArrowDown','Home','End'].includes(event.key))return
  const items=containerGroups.value.flatMap(group=>group.items)
  if(!items.length)return
  const current=items.findIndex(item=>item.key===selectedContainerKey.value)
  const index=event.key==='Home'?0:event.key==='End'?items.length-1:current<0?(event.key==='ArrowUp'?items.length-1:0):event.key==='ArrowUp'?(current-1+items.length)%items.length:(current+1)%items.length
  event.preventDefault();selectContainer(items[index]!.key)
  const root=event.currentTarget as HTMLElement|null
  root?.querySelectorAll<HTMLButtonElement>('[data-container-key]')[index]?.focus()
}
watch(()=>`${props.selectionIdentity??''}/${props.object.kind}/${props.object.metadata?.uid??props.object.metadata?.name}`,()=>{selectedContainerKey.value=initialContainerKey()}, {immediate:true})
watch(()=>props.containerKey,key=>{if(key!==undefined)selectedContainerKey.value=key||initialContainerKey()},{flush:'sync'})
watch(()=>props.container,name=>{if(name!==undefined&&props.containerKey===undefined)selectedContainerKey.value=initialContainerKey()},{flush:'sync'})
watch(containers,()=>{if(!selectedContainerKey.value)selectedContainerKey.value=initialContainerKey()})
// 已保存的选择失效时保留原标识并提示，不能静默切到另一个容器。
watch(selectedContainerKey,key=>{if(key&&props.section&&props.section!=='all'&&containers.value.some(item=>item.key===key)){if(props.selectionIdentity)emit('containerKey',key,props.selectionIdentity);else emit('containerKey',key)}},{immediate:true})
const environment=computed(()=>kubeEnvironmentSources(selectedContainer.value?.container??{},props.object.metadata?.namespace))
const probes=computed(()=>kubeContainerProbes(selectedContainer.value?.container??{}))
const configuration=computed(()=>podSpec(props.object))
const volumes=computed(()=>kubeVolumeDetails(props.object))
const schedulingFields=computed(()=>[
  ['nodeName','nodeAndIP'],['serviceAccountName','serviceAccount'],['priorityClassName','priorityClass'],
  ['restartPolicy','restartPolicy'],['terminationGracePeriodSeconds','terminationGracePeriod'],['hostNetwork','hostNetwork'],['dnsPolicy','dnsPolicy'],
].filter(([key])=>configuration.value[key!]!==undefined&&configuration.value[key!]!=='').map(([key,label])=>({key:key!,label:label!,value:configuration.value[key!]})))
const schedulingRules=computed(()=>['affinity','tolerations','topologySpreadConstraints'].filter(key=>configuration.value[key]&&Object.keys(configuration.value[key]).length))
const references=computed(()=>podReferences(props.object))
const routes=computed(()=>ingressRoutes(props.object))
const policyRules=computed(()=>policyDirections(props.object).flatMap(direction=>(props.object.spec?.[direction.toLowerCase()]??[]).map((rule:KubeObject,index:number)=>({direction,index,peers:rule[direction==='Ingress'?'from':'to']??[],ports:rule.ports??[]}))))
const parameters=computed(()=>Object.entries(props.object.parameters??{}))
const source=computed(()=>{const spec=props.object.spec??{};if(spec.csi)return {label:'CSI',value:`${spec.csi.driver} / ${spec.csi.volumeHandle}`};if(spec.nfs)return {label:'NFS',value:`${spec.nfs.server}:${spec.nfs.path}`};if(spec.local)return {label:'Local',value:spec.local.path};if(spec.hostPath)return {label:'HostPath',value:spec.hostPath.path};return undefined})
const containerState=(runtime?:KubeObject)=>runtime?.state?.waiting?.reason??runtime?.state?.terminated?.reason??(runtime?.state?.running?t('k8s.containerRunning'):'—')
const booleanValue=(value:unknown)=>typeof value==='boolean'?t(value?'k8s.yes':'k8s.no'):'—'
const environmentSourceLabel=(kind:string)=>t(`k8s.${({direct:'directlyConfigured',field:'fieldReference',resource:'resourceReference',configmap:'type_configmaps',secret:'type_secrets'} as Record<string,string>)[kind]??'state_unknown'}`)
const volumeTypeLabel=(kind:string)=>['emptyDir','configMap','secret','persistentVolumeClaim'].includes(kind)?t(`k8s.volume_${kind}`):kind||'—'
const volumePropertyLabel=(key:string)=>t(`k8s.${({medium:'volumeMedium',sizeLimit:'sizeLimit',path:'path',type:'volumeType',driver:'volumeDriver',fsType:'fileSystem',readOnly:'readOnly',optional:'optionalReference',defaultMode:'fileMode'} as Record<string,string>)[key]}`)
const volumeProperties=(volume:KubeObject)=>['medium','sizeLimit','path','type','driver','fsType','readOnly','optional','defaultMode'].filter(key=>volume.source[key]!==undefined).map(key=>({key,value:key==='sizeLimit'?formatKubeQuantity('storage',volume.source[key]):typeof volume.source[key]==='boolean'?booleanValue(volume.source[key]):String(volume.source[key])}))
const resources=(container:KubeObject,field:string)=>Object.entries(container.resources?.[field]??{}).map(([key,value])=>`${key}: ${formatKubeQuantity(key,value)}`)
const rawResources=(container:KubeObject,field:string)=>Object.entries(container.resources?.[field]??{}).map(([key,value])=>`${key}: ${value}`).join('\n')
</script>
<template>
  <section v-if="object.kind === 'ResourceQuota'" class="resource-detail-section">
    <h4>{{ t('k8s.quotaUsage') }}</h4>
    <div v-if="quota.length" class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.quotaUsage')">
      <table class="kube-detail-table quota-detail-table">
        <thead><tr><th scope="col">{{ t('k8s.resourceKey') }}</th><th scope="col">{{ t('k8s.used') }}</th><th scope="col">{{ t('k8s.quotaEffective') }}</th><th scope="col">{{ t('k8s.quotaHard') }}</th></tr></thead>
        <tbody><tr v-for="row in quota" :key="row.name"><th scope="row">{{ row.name }}</th><td>{{ row.used ?? '—' }}</td><td>{{ row.effective ?? '—' }}</td><td>{{ row.configured ?? '—' }}</td></tr></tbody>
      </table>
    </div>
    <a-empty v-else :description="t('k8s.emptyData')" />
    <dl v-if="object.spec?.scopes?.length || object.spec?.scopeSelector?.matchExpressions?.length" class="kube-detail-facts additional-facts">
      <div v-if="object.spec?.scopes?.length"><dt>{{ t('k8s.quotaScopes') }}</dt><dd><span class="edo-meta"><span v-for="scope in object.spec.scopes" :key="scope" class="edo-tag">{{ scope }}</span></span></dd></div>
      <div v-if="object.spec?.scopeSelector?.matchExpressions?.length"><dt>{{ t('k8s.quotaScopeSelector') }}</dt><dd v-for="(rule, index) in object.spec.scopeSelector.matchExpressions" :key="index">{{ rule.scopeName }} {{ rule.operator }} {{ rule.values?.join(', ') }}</dd></div>
    </dl>
  </section>

  <section v-if="object.kind === 'LimitRange'" class="resource-detail-section">
    <h4>{{ t('k8s.limitRules') }}</h4>
    <div v-if="hasLimitResources" class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.limitRules')">
      <table class="kube-detail-table quota-detail-table">
        <thead><tr><th scope="col">{{ t('k8s.limitType') }}</th><th scope="col">{{ t('k8s.resourceKey') }}</th><th v-for="field in visibleLimitFields" :key="field" scope="col">{{ t(`k8s.limit_${field}`) }}</th></tr></thead>
        <tbody v-for="(rule, index) in limits" :key="index"><tr v-for="row in rule.resources" :key="row.name"><td>{{ limitTypeName(rule.type) }}</td><th scope="row">{{ row.name }}</th><td v-for="field in visibleLimitFields" :key="field">{{ row[field] ?? '—' }}</td></tr></tbody>
      </table>
    </div>
    <a-empty v-else :description="t('k8s.emptyData')" />
  </section>

  <section v-if="(!section||section==='all')&&fields.length" class="resource-detail-section kube-facts-section"><h4 v-if="type.group!=='namespaces'">{{ t('k8s.resourceSettings') }}</h4><dl class="kube-detail-facts"><div v-for="field in fields" :key="field.key"><dt>{{ field.label }}</dt><dd><KubeResourceCell :cell="cells[field.key]" :date="['jobTiming','lastSchedule'].includes(field.key)" :can-follow="canFollow(cells[field.key]?.reference)" :service-port-source="field.key==='servicePorts'?servicePortSource:undefined" @follow="emit('follow',$event)" /></dd></div></dl></section>

  <section v-if="(!section||section==='all'||section==='containers')&&(containers.length||containerMissing||section==='containers')" class="resource-detail-section kube-container-config">
    <div class="kube-container-layout">
      <nav class="kube-container-list" :aria-label="t('k8s.containers')" @keydown="containerKeydown">
        <section v-for="group in containerGroups" :key="group.kind" class="kube-container-group">
          <h4>{{ t(`k8s.containerKind_${group.kind}`) }} <span>{{ group.items.length }}</span></h4>
          <button v-for="item in group.items" :key="item.key" type="button" :data-container-key="item.key" class="kube-container-choice" :class="{'is-selected':selectedContainer?.key===item.key}" :aria-pressed="selectedContainer?.key===item.key" @click="selectContainer(item.key,item.container.name)">
            <strong>{{ item.container.name }}</strong><span v-if="item.container.restartPolicy==='Always'">{{ t('k8s.nativeSidecar') }}</span>
          </button>
        </section>
      </nav>
      <div class="kube-container-content">
        <a-alert v-if="containerMissing" type="warning" show-icon message="所选容器已不存在，请在左侧重新选择容器。" />
        <a-empty v-else-if="!selectedContainer" :description="t('k8s.emptyData')" />
        <div v-if="selectedContainer" :key="`${object.metadata.uid}/${selectedContainer.key}`" class="kube-container-summary">
      <header class="kube-container-heading"><h4>{{ selectedContainer.container.name }}</h4><a-tag>{{ t(`k8s.containerKind_${selectedContainer.kind}`) }}</a-tag></header>
      <dl class="kube-detail-facts">
        <div class="container-image"><dt>{{ t('k8s.image') }}</dt><dd><code>{{ selectedContainer.container.image||'—' }}</code></dd></div>
        <div :title="rawResources(selectedContainer.container,'requests')"><dt>{{ t('k8s.resourceRequests') }}</dt><dd><span v-if="Object.keys(selectedContainer.container.resources?.requests??{}).length" class="edo-meta"><span v-for="entry in resources(selectedContainer.container,'requests')" :key="entry" class="edo-tag">{{ entry }}</span></span><template v-else>—</template></dd></div>
        <div :title="rawResources(selectedContainer.container,'limits')"><dt>{{ t('k8s.resourceLimits') }}</dt><dd><span v-if="Object.keys(selectedContainer.container.resources?.limits??{}).length" class="edo-meta"><span v-for="entry in resources(selectedContainer.container,'limits')" :key="entry" class="edo-tag">{{ entry }}</span></span><template v-else>—</template></dd></div>
        <div v-if="object.kind==='Pod'"><dt>{{ t('k8s.status') }}</dt><dd>{{ containerState(selectedContainer.runtime) }}<div v-if="selectedContainer.runtime" class="muted">{{ t('k8s.restarts') }}: {{ selectedContainer.runtime.restartCount??'—' }}</div></dd></div>
        <div v-if="selectedContainer.container.imagePullPolicy"><dt>{{ t('k8s.imagePullPolicy') }}</dt><dd>{{ selectedContainer.container.imagePullPolicy }}</dd></div>
        <div v-if="selectedContainer.container.workingDir"><dt>{{ t('k8s.workingDir') }}</dt><dd><code>{{ selectedContainer.container.workingDir }}</code></dd></div>
        <div v-if="object.kind==='Pod'&&selectedContainer.runtime"><dt>{{ t('k8s.readyAndStarted') }}</dt><dd>{{ booleanValue(selectedContainer.runtime.ready) }} / {{ booleanValue(selectedContainer.runtime.started) }}</dd></div>
        <div v-if="selectedContainer.runtime?.state?.running?.startedAt"><dt>{{ t('k8s.containerStarted') }}</dt><dd>{{ formatDateTime(selectedContainer.runtime.state.running.startedAt) }}</dd></div>
        <div v-if="selectedContainer.runtime?.containerID"><dt>{{ t('k8s.containerID') }}</dt><dd><code>{{ selectedContainer.runtime.containerID }}</code></dd></div>
        <div v-if="selectedContainer.runtime?.imageID"><dt>{{ t('k8s.imageID') }}</dt><dd><code>{{ selectedContainer.runtime.imageID }}</code></dd></div>
        <div v-if="selectedContainer.runtime?.state?.waiting?.message"><dt>{{ t('k8s.containerWaiting') }}</dt><dd>{{ selectedContainer.runtime.state.waiting.message }}</dd></div>
        <div v-if="selectedContainer.runtime?.state?.terminated"><dt>{{ t('k8s.currentContainerInstance') }}</dt><dd><span class="edo-meta">{{ selectedContainer.runtime.state.terminated.reason||'—' }}<span class="edo-tag">{{ t('k8s.exitCode') }} {{ selectedContainer.runtime.state.terminated.exitCode??'—' }}</span></span><div>{{ formatDateTime(selectedContainer.runtime.state.terminated.finishedAt) }}</div></dd></div>
        <div v-if="selectedContainer.runtime?.lastState?.terminated"><dt>{{ t('k8s.previousContainerInstance') }}</dt><dd><span class="edo-meta">{{ selectedContainer.runtime.lastState.terminated.reason||'—' }}<span class="edo-tag">{{ t('k8s.exitCode') }} {{ selectedContainer.runtime.lastState.terminated.exitCode??'—' }}</span></span><div>{{ formatDateTime(selectedContainer.runtime.lastState.terminated.finishedAt) }}</div></dd></div>
      </dl>
      <template v-if="selectedContainer.container.command?.length||selectedContainer.container.args?.length"><h4>{{ t('k8s.startupAndEnv') }}</h4><dl class="kube-detail-facts"><div v-if="selectedContainer.container.command?.length"><dt>{{ t('k8s.commandLines') }}</dt><dd><code>{{ selectedContainer.container.command.join(' ') }}</code></dd></div><div v-if="selectedContainer.container.args?.length"><dt>{{ t('k8s.argumentLines') }}</dt><dd><code>{{ selectedContainer.container.args.join(' ') }}</code></dd></div></dl></template>
      <template v-if="selectedContainer.container.ports?.length"><h4>{{ t('k8s.ports') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.ports')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.name') }}</th><th scope="col">{{ t('k8s.protocol') }}</th><th scope="col">{{ t('k8s.ports') }}</th><th scope="col">{{ t('k8s.hostPort') }}</th></tr></thead><tbody><tr v-for="(port,index) in selectedContainer.container.ports" :key="index"><td>{{ port.name||'—' }}</td><td>{{ port.protocol??'TCP' }}</td><td>{{ port.containerPort??'—' }}</td><td>{{ port.hostPort!==undefined?`${port.hostIP?`${port.hostIP}:`:''}${port.hostPort}`:'—' }}</td></tr></tbody></table></div></template>
      <template v-if="environment.length"><h4>{{ t('k8s.env') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.env')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.name') }}</th><th scope="col">{{ t('k8s.environmentSource') }}</th><th scope="col">{{ t('k8s.referenceName') }}</th></tr></thead><tbody><tr v-for="(env,index) in environment" :key="index"><td><code>{{ env.name }}</code><div v-if="env.prefix" class="muted">{{ t('k8s.environmentPrefix') }}: {{ env.prefix }}</div></td><td>{{ environmentSourceLabel(env.kind) }}<div v-if="env.optional!==undefined" class="muted">{{ t('k8s.optionalReference') }}: {{ booleanValue(env.optional) }}</div></td><td><template v-if="env.reference"><button v-if="canFollow(env.reference)" type="button" class="detail-link" @click="emit('follow',env.reference)">{{ env.reference.name }}</button><span v-else>{{ env.reference.name }}</span><span v-if="env.key"> / {{ env.key }}</span></template><code v-else>{{ env.field||'—' }}</code></td></tr></tbody></table></div></template>
      <template v-if="probes.length"><h4>{{ t('k8s.healthProbes') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.healthProbes')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.probeKind') }}</th><th scope="col">{{ t('k8s.referenceName') }}</th><th scope="col">{{ t('k8s.resourceSettings') }}</th></tr></thead><tbody><tr v-for="probe in probes" :key="probe.key"><td>{{ t(`k8s.${probe.key}`) }}<div v-if="probe.method" class="muted">{{ t(`k8s.probe_${probe.method}`) }}</div></td><td><code>{{ probe.target||'—' }}</code></td><td><div v-for="timing in probe.timings" :key="timing.key">{{ t(`k8s.${timing.key}`) }}: {{ timing.value }}</div></td></tr></tbody></table></div></template>
      <template v-if="selectedContainer.container.volumeMounts?.length"><h4>{{ t('k8s.volumeMounts') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.volumeMounts')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.volumeName') }}</th><th scope="col">{{ t('k8s.mountPath') }}</th><th scope="col">{{ t('k8s.subPath') }}</th><th scope="col">{{ t('k8s.readOnly') }}</th></tr></thead><tbody><tr v-for="mount in selectedContainer.container.volumeMounts" :key="`${mount.name}/${mount.mountPath}`"><td>{{ mount.name }}</td><td><code>{{ mount.mountPath }}</code></td><td>{{ mount.subPath??mount.subPathExpr??'—' }}</td><td>{{ booleanValue(mount.readOnly) }}</td></tr></tbody></table></div></template>
        </div>
      </div>
    </div>
  </section>

  <section v-if="(!section||section==='all'||section==='scheduling')&&containers.length&&(schedulingFields.length||Object.keys(configuration.nodeSelector??{}).length||schedulingRules.length)" class="resource-detail-section"><h4>{{ t('k8s.scheduling') }}</h4><dl class="kube-detail-facts"><div v-for="field in schedulingFields" :key="field.key"><dt>{{ t(`k8s.${field.label}`) }}</dt><dd><button v-if="field.key==='nodeName'&&canFollow({resource:'nodes',name:field.value})" type="button" class="detail-link" @click="emit('follow',{resource:'nodes',name:field.value})">{{ field.value }}</button><span v-else>{{ typeof field.value==='boolean'?booleanValue(field.value):field.value }}</span></dd></div><div v-if="Object.keys(configuration.nodeSelector??{}).length"><dt>{{ t('k8s.nodeSelector') }}</dt><dd><div v-for="(value,key) in configuration.nodeSelector" :key="key"><code>{{ key }}={{ value }}</code></div></dd></div></dl><details v-for="key in schedulingRules" :key="key" class="kube-scheduling-rule"><summary>{{ t(`k8s.${key==='topologySpreadConstraints'?'topologySpread':key}`) }}</summary><pre class="kube-detail-code">{{ JSON.stringify(configuration[key],null,2) }}</pre></details></section>

  <section v-if="(!section||section==='all'||section==='storage')&&volumes.length" class="resource-detail-section"><h4>{{ t('k8s.volumes') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.volumes')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.volumeName') }}</th><th scope="col">{{ t('k8s.volumeType') }}</th><th scope="col">{{ t('k8s.referenceName') }}</th><th scope="col">{{ t('k8s.resourceSettings') }}</th></tr></thead><tbody><tr v-for="volume in volumes" :key="volume.name"><td>{{ volume.name }}</td><td>{{ volumeTypeLabel(volume.kind) }}</td><td><div v-for="reference in volume.references" :key="`${reference.resource}/${reference.name}`"><button v-if="canFollow(reference)" type="button" class="detail-link" @click="emit('follow',reference)">{{ reference.name }}</button><span v-else>{{ reference.name }}</span></div><span v-if="!volume.references.length">—</span></td><td><div v-for="property in volumeProperties(volume)" :key="property.key"><span class="muted">{{ volumePropertyLabel(property.key) }}: </span>{{ property.value }}</div></td></tr></tbody></table></div></section>

  <section v-if="(!section||section==='all')&&references.length" class="resource-detail-section"><h4>{{ t('k8s.referencedResources') }}</h4><div class="reference-list"><div v-for="reference in references" :key="`${reference.resource}/${reference.name}`"><span class="muted">{{ t(`k8s.type_${reference.resource}`) }}</span><button v-if="canFollow(reference)" type="button" class="detail-link" @click="emit('follow',reference)">{{ reference.name }}</button><span v-else>{{ reference.name }}</span></div></div></section>

  <a-empty v-if="section==='storage'&&!volumes.length" :description="t('k8s.workloadNoVolumes')" />
  <a-empty v-if="section==='scheduling'&&!schedulingFields.length&&!Object.keys(configuration.nodeSelector??{}).length&&!schedulingRules.length" :description="t('k8s.workloadNoScheduling')" />

  <section v-if="object.kind==='Service'" class="resource-detail-section">
    <template v-if="servicePorts.length">
      <h4>{{ t('k8s.portMapping') }}</h4>
      <div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.portMapping')">
        <table class="kube-detail-table">
          <thead><tr>
            <th scope="col">{{ t('k8s.name') }}</th><th scope="col">{{ t('k8s.protocol') }}</th>
            <th scope="col">{{ t('k8s.servicePort') }}</th><th scope="col">{{ t('k8s.targetPort') }}</th>
            <th scope="col">NodePort</th><th scope="col" class="service-access-column">{{ t('k8s.serviceAccessColumn') }}</th>
          </tr></thead>
          <tbody>
            <tr v-for="{port, protocol, endpoint, hints} in servicePorts" :key="`${object.metadata.uid}/${endpoint}`">
              <td>{{ port.name||'—' }}</td><td>{{ protocol }}</td><td>{{ port.port }}</td>
              <td>{{ port.targetPort??port.port }}</td><td>{{ port.nodePort??'—' }}</td>
              <td class="service-access-column"><KubeServiceAccessHint v-if="hints.length" :hints="hints" :endpoint="endpoint" :note="serviceAccessNote" /><span v-else>—</span></td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
    <KubeServiceAccessHint v-else-if="serviceDNSHints.length" :key="object.metadata.uid" :hints="serviceDNSHints" :note="serviceAccessNote" />
    <dl class="kube-detail-facts additional-facts"><div><dt>{{ t('k8s.sessionAffinity') }}</dt><dd>{{ object.spec?.sessionAffinity??'None' }}</dd></div><div><dt>{{ t('k8s.externalTrafficPolicy') }}</dt><dd>{{ object.spec?.externalTrafficPolicy??'—' }}</dd></div><div><dt>{{ t('k8s.publishNotReady') }}</dt><dd>{{ t(object.spec?.publishNotReadyAddresses?'k8s.yes':'k8s.no') }}</dd></div></dl>
    <p class="detail-hint">{{ t('k8s.serviceReachabilityHint') }}</p>
  </section>

  <section v-if="object.kind==='Ingress'" class="resource-detail-section"><h4>{{ t('k8s.routes') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.routes')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.hostname') }}</th><th scope="col">{{ t('k8s.path') }}</th><th scope="col">{{ t('k8s.pathType') }}</th><th scope="col">{{ t('k8s.backend') }}</th><th scope="col">{{ t('k8s.servicePort') }}</th></tr></thead><tbody><tr v-for="(route,index) in routes" :key="index"><td>{{ route.host }}</td><td>{{ route.path }}</td><td>{{ route.pathType }}</td><td><button v-if="route.service&&canFollow({resource:'services',name:route.service,namespace:object.metadata.namespace})" type="button" class="detail-link" @click="emit('follow',{resource:'services',name:route.service!,namespace:object.metadata.namespace})">{{ route.service }}</button><span v-else>{{ route.service??route.resource??'—' }}</span></td><td>{{ route.port??'—' }}</td></tr></tbody></table></div><a-empty v-if="!routes.length" :description="t('k8s.emptyData')" /><div v-if="object.spec?.tls?.length" class="tls-list"><div v-for="(tls,index) in object.spec.tls" :key="index"><span>{{ (tls.hosts??[]).join(', ')||'*' }}</span><span class="muted">Secret</span><button v-if="tls.secretName&&canFollow({resource:'secrets',name:tls.secretName,namespace:object.metadata.namespace})" type="button" class="detail-link" @click="emit('follow',{resource:'secrets',name:tls.secretName,namespace:object.metadata.namespace})">{{ tls.secretName }}</button><span v-else>{{ tls.secretName||'—' }}</span></div></div><p class="detail-hint">{{ t('k8s.ingressReachabilityHint') }}</p></section>

  <section v-if="object.kind==='NetworkPolicy'" class="resource-detail-section"><h4>{{ t('k8s.policyRules') }}</h4><p class="detail-hint">{{ t('k8s.policyRulesHint') }}</p><a-empty v-if="!policyRules.length" :description="t('k8s.denySelectedDirections')" /><div v-else class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.policyRules')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.policyDirection') }}</th><th scope="col">{{ t('k8s.sourceOrDestination') }}</th><th scope="col">{{ t('k8s.allowedPorts') }}</th></tr></thead><tbody><tr v-for="rule in policyRules" :key="`${rule.direction}/${rule.index}`"><td>{{ t(rule.direction==='Ingress'?'k8s.ingressTraffic':'k8s.egressTraffic') }} #{{ rule.index+1 }}</td><td><div v-for="(peer,index) in rule.peers" :key="index">{{ policyPeer(peer,t) }}</div><span v-if="!rule.peers.length">{{ t('k8s.allTraffic') }}</span></td><td><span v-if="rule.ports.length" class="edo-meta"><span v-for="(port,index) in rule.ports" :key="index" class="edo-tag">{{ port.port??'*' }}{{ port.endPort?'–'+port.endPort:'' }}/{{ port.protocol??'TCP' }}</span></span><template v-else>{{ t('k8s.allPorts') }}</template></td></tr></tbody></table></div></section>

  <section v-if="object.kind==='PersistentVolume'||object.kind==='StorageClass'" class="resource-detail-section"><h4>{{ t('k8s.storageSettings') }}</h4><dl class="kube-detail-facts"><div v-if="source"><dt>{{ source.label }}</dt><dd>{{ source.value }}</dd></div><div><dt>{{ t('k8s.mountOptions') }}</dt><dd>{{ (object.mountOptions??object.spec?.mountOptions??[]).join(', ')||'—' }}</dd></div><div v-for="[key,value] in parameters" :key="key"><dt>{{ key }}</dt><dd>{{ value }}</dd></div></dl></section>

  <section v-if="(!section||section==='all')&&object.status?.conditions?.length" class="resource-detail-section"><h4>{{ t('k8s.conditions') }}</h4><div class="detail-table-scroll" tabindex="0" role="region" :aria-label="t('k8s.conditions')"><table class="kube-detail-table"><thead><tr><th scope="col">{{ t('k8s.conditionType') }}</th><th scope="col">{{ t('k8s.status') }}</th><th scope="col">{{ t('k8s.reason') }}</th><th scope="col">{{ t('k8s.message') }}</th><th scope="col">{{ t('k8s.nodeHeartbeat') }}</th><th scope="col">{{ t('k8s.nodeTransition') }}</th></tr></thead><tbody><tr v-for="condition in object.status.conditions" :key="condition.type"><td>{{ condition.type }}</td><td><a-tag :color="object.kind==='Node'?nodeConditionState(condition):'default'">{{ condition.status }}</a-tag></td><td>{{ condition.reason||'—' }}</td><td>{{ condition.message||'—' }}</td><td>{{ formatDateTime(condition.lastHeartbeatTime) }}</td><td>{{ formatDateTime(condition.lastTransitionTime) }}</td></tr></tbody></table></div></section>
</template>
<style scoped>
.kube-container-config{padding:0;overflow:hidden;border:0;box-shadow:none}
.kube-container-layout{display:grid;grid-template-columns:190px minmax(0,1fr);gap:12px;min-width:0;border:0;border-radius:6px;background:var(--kube-surface)}
.kube-container-list{min-width:0;border-radius:5px;background:var(--kube-surface-soft);padding:12px 0}
.kube-container-group+.kube-container-group{margin-top:16px}
.kube-container-group h4{display:flex;align-items:center;justify-content:space-between;padding:0 12px;font-size:12px;color:var(--kube-muted);margin-bottom:6px}
.kube-container-group h4 span{font-weight:400;font-variant-numeric:tabular-nums}
.kube-container-choice{width:100%;min-height:40px;display:flex;flex-direction:column;gap:4px;text-align:left;padding:10px 12px;border:0;color:var(--kube-text);background:transparent;cursor:pointer;overflow-wrap:anywhere;font:inherit}
.kube-container-choice strong{font-size:13px;font-weight:500}
.kube-container-choice>span{font-size:12px;color:var(--kube-muted)}
.kube-container-choice:not(.is-selected):hover{background:var(--kube-hover)}
.kube-container-choice.is-selected{background:var(--kube-selected);color:var(--kube-link)}
.kube-container-choice:focus-visible{outline:2px solid var(--kube-focus);outline-offset:-2px}
.kube-container-content{min-width:0;padding:16px}
.kube-container-heading{display:flex;align-items:center;gap:10px;padding-bottom:10px}
.kube-container-heading h4{margin:0;font-size:14px;overflow-wrap:anywhere}
.kube-container-heading :deep(.ant-tag){margin:0;flex-shrink:0}
.kube-container-summary>h4{margin-top:20px}
.kube-container-summary>.kube-detail-facts{grid-template-columns:repeat(2,minmax(0,1fr));margin-bottom:8px}
.kube-container-summary>.kube-detail-facts>div{border-bottom:0}
.container-image{grid-column:1/-1}.container-image code{font-size:12px}
.kube-container-content :deep(.ant-alert){margin-bottom:0}
.resource-detail-section{color:var(--kube-text)}
h4{font-size:13px;font-weight:600;margin:0 0 12px;color:var(--kube-text)}
.kube-detail-facts{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:0 20px;margin:0}
.kube-detail-facts>div{padding:10px 0;border-bottom:1px solid var(--kube-border);min-width:0}
dt{color:var(--kube-muted);font-size:12px;margin-bottom:5px;line-height:1.5}
dd{font-size:13px;margin:0;line-height:1.6;overflow-wrap:anywhere;font-variant-numeric:tabular-nums}
.additional-facts{margin-top:10px}
.detail-table-scroll{overflow-x:auto;overscroll-behavior-x:contain;max-width:100%;border:1px solid var(--kube-border);border-radius:4px;scroll-padding:8px}
.detail-table-scroll:focus-visible{outline:2px solid var(--kube-focus);outline-offset:2px}
.kube-detail-table{width:100%;min-width:520px;border-collapse:separate;border-spacing:0;font-size:13px;text-align:left;color:var(--kube-text);font-variant-numeric:tabular-nums}
.kube-detail-table th{background:var(--kube-heading);color:var(--kube-text);font-size:12px;font-weight:600;white-space:nowrap}
.quota-detail-table th[scope="row"]{background:transparent;overflow-wrap:anywhere;white-space:normal}
.kube-detail-table th,.kube-detail-table td{padding:8px 10px;border-bottom:1px solid var(--kube-border);border-right:1px solid var(--kube-border);vertical-align:top;min-width:90px;line-height:1.6}
.kube-detail-table tr>:last-child{border-right:0}.kube-detail-table tbody tr:last-child td{border-bottom:0}
.kube-detail-table tbody tr:nth-child(even) td{background:var(--kube-stripe)}
.service-access-column{position:sticky;inset-inline-end:0;z-index:1;width:1%;white-space:nowrap;box-shadow:-1px 0 var(--kube-border)}
.kube-detail-table td.service-access-column{background:var(--kube-surface)}
.kube-detail-table code{display:block;min-width:180px;max-width:330px;overflow-wrap:anywhere;font-size:12px}
.muted{color:var(--kube-muted);font-size:12px;margin-left:5px}
.detail-hint{font-size:12px;color:var(--kube-muted);margin:12px 0 0;line-height:1.7}
.detail-link{display:inline-block;min-height:24px;border:0;border-radius:2px;background:none;padding:1px 0;color:var(--kube-link);cursor:pointer;text-align:left;font:inherit;line-height:1.6;overflow-wrap:anywhere}
.detail-link:hover{text-decoration:underline}.detail-link:focus-visible{outline:2px solid var(--kube-focus);outline-offset:2px}
.reference-list{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:12px}
.reference-list>div{display:grid;gap:4px;font-size:13px;min-width:0}.reference-list .muted{margin:0}
.tls-list{margin-top:12px;display:grid;gap:8px;font-size:13px}.tls-list>div{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.kube-scheduling-rule>summary{min-height:28px;padding-block:4px;font-size:13px;cursor:pointer;color:var(--kube-link)}
.kube-scheduling-rule>summary:focus-visible{outline:2px solid var(--kube-focus);outline-offset:2px}
@media(max-width:800px){.kube-detail-facts,.reference-list{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media(max-width:760px){.kube-container-layout{grid-template-columns:minmax(0,1fr)}.kube-container-list{max-height:260px;overflow-y:auto}.kube-container-group{display:flex;flex-wrap:wrap;gap:4px 8px;padding:0 12px}.kube-container-group h4{flex-basis:100%;padding:0 4px}.kube-container-choice{width:auto;max-width:100%;padding:10px 12px;border-radius:4px}.kube-container-content{padding:12px}.kube-container-summary>.kube-detail-facts{grid-template-columns:minmax(0,1fr)}}
@media(max-width:480px){.kube-detail-facts,.reference-list{grid-template-columns:1fr}}
</style>
