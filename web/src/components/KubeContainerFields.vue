<script setup lang="ts">
import {useI18n} from 'vue-i18n'
import KubeKeyValues from './KubeKeyValues.vue'
import ASelect from './KubeEditorSelect.vue'
import type {ContainerForm} from '@/utils/kubernetesWorkloadForm'
defineProps<{container:ContainerForm;editing:boolean;init?:boolean;active:boolean;disabled:boolean;volumes:string[]}>()
const {t}=useI18n()
</script>
<template>
 <div class="form-grid container-identity">
    <a-form-item :label="t('k8s.name')" required><a-input v-model:value="container.name" :aria-label="t('k8s.name')" :disabled="editing" /></a-form-item>
    <a-form-item :label="t('k8s.ports')"><a-input v-model:value="container.port" :aria-label="t('k8s.ports')" placeholder="80,443" /></a-form-item>
    <a-form-item :label="t('k8s.imagePullPolicy')"><a-select :active="active" :disabled="disabled" v-model:value="container.imagePullPolicy" :aria-label="t('k8s.imagePullPolicy')" :options="['','Always','IfNotPresent','Never'].map(value=>({value,label:value||t('k8s.defaultValue')}))" /></a-form-item>
    <a-form-item v-if="init" :label="t('k8s.nativeSidecar')"><a-switch v-model:checked="container.sidecar" :aria-label="t('k8s.nativeSidecar')" /></a-form-item></div>
 <a-form-item :label="t('k8s.image')" required><a-input v-model:value="container.image" :aria-label="t('k8s.image')" placeholder="registry.example.com/app:1.0" /></a-form-item>

 <a-collapse ghost class="container-options">
  <a-collapse-panel key="resources" :header="t('k8s.resourceRequestsLimits')">
  <div class="form-grid resource-amounts">
    <a-form-item :label="`${t('k8s.resourceRequests')} · CPU`"><a-input v-model:value="container.cpuRequest" :aria-label="`${t('k8s.resourceRequests')} · CPU`" placeholder="100m" /></a-form-item>
    <a-form-item :label="`${t('k8s.nodeDeclaredLimits')} · CPU`"><a-input v-model:value="container.cpuLimit" :aria-label="`${t('k8s.nodeDeclaredLimits')} · CPU`" placeholder="1" /></a-form-item>
    <a-form-item :label="`${t('k8s.resourceRequests')} · ${t('k8s.nodeMemory')}`"><a-input v-model:value="container.memoryRequest" :aria-label="`${t('k8s.resourceRequests')} · ${t('k8s.nodeMemory')}`" placeholder="128Mi" /></a-form-item>
    <a-form-item :label="`${t('k8s.nodeDeclaredLimits')} · ${t('k8s.nodeMemory')}`"><a-input v-model:value="container.memoryLimit" :aria-label="`${t('k8s.nodeDeclaredLimits')} · ${t('k8s.nodeMemory')}`" placeholder="1Gi" /></a-form-item></div>
 </a-collapse-panel>
 <a-collapse-panel key="startup" :header="t('k8s.startupAndEnv')">
  <template v-if="container.env.length" #extra><span class="option-count">{{ t('k8s.env') }} {{ container.env.length }}</span></template>
  <div class="form-grid">
    <a-form-item :label="t('k8s.commandLines')"><a-textarea v-model:value="container.command" :aria-label="t('k8s.commandLines')" :rows="3" /></a-form-item>
    <a-form-item :label="t('k8s.argumentLines')"><a-textarea v-model:value="container.args" :aria-label="t('k8s.argumentLines')" :rows="3" /></a-form-item></div><a-form-item :label="t('k8s.env')"><KubeKeyValues v-model="container.env" :disabled="disabled" /></a-form-item>
 </a-collapse-panel>
 <a-collapse-panel v-if="!init||container.sidecar" key="probes" :header="t('k8s.healthProbes')">
  <template #extra><span class="option-count">{{ Object.values(container.probes).filter(item => item.enabled).length }} / {{ Object.keys(container.probes).length }}</span></template>
  <section v-for="key in ['startupProbe','readinessProbe','livenessProbe']" :key="key" class="probe-section" :class="{ enabled: container.probes[key]!.enabled }"><div class="section-heading"><strong>{{ t(`k8s.${key}`) }}</strong><a-switch v-model:checked="container.probes[key]!.enabled" :aria-label="t(`k8s.${key}`)" /></div><template v-if="container.probes[key]!.enabled">
   <div class="form-grid probe-endpoint">
    <a-form-item :label="t('k8s.probeKind')"><a-select :active="active" :disabled="disabled" v-model:value="container.probes[key]!.kind" :aria-label="t('k8s.probeKind')" :options="['httpGet','tcpSocket','exec','grpc'].map(value=>({value,label:t(`k8s.probe_${value}`)}))" /></a-form-item>
    <a-form-item v-if="container.probes[key]!.kind!=='exec'" :label="t('k8s.targetPort')"><a-input v-model:value="container.probes[key]!.port" :aria-label="t('k8s.targetPort')" /></a-form-item>
   <template v-if="container.probes[key]!.kind==='httpGet'">
    <a-form-item :label="t('k8s.path')"><a-input v-model:value="container.probes[key]!.path" :aria-label="t('k8s.path')" /></a-form-item>
    <a-form-item label="HTTP / HTTPS"><a-select :active="active" :disabled="disabled" v-model:value="container.probes[key]!.scheme" aria-label="HTTP / HTTPS" :options="['HTTP','HTTPS'].map(value=>({value}))" /></a-form-item></template>
   </div>
   <a-form-item v-if="container.probes[key]!.kind==='exec'" :label="t('k8s.commandLines')"><a-textarea v-model:value="container.probes[key]!.command" :aria-label="t('k8s.commandLines')" :rows="3" /></a-form-item>

   <div class="form-grid probe-timing"><a-form-item v-for="field in ['initialDelaySeconds','periodSeconds','timeoutSeconds','failureThreshold','successThreshold'] as const" :key="field" :label="t(`k8s.${field}`)"><a-input-number v-model:value="container.probes[key]![field]" :aria-label="t(`k8s.${field}`)" :min="field==='initialDelaySeconds'?0:1" :precision="0" :disabled="field==='successThreshold'&&key!=='readinessProbe'" /></a-form-item></div>
  </template></section>
 </a-collapse-panel>
 <a-collapse-panel key="mounts" :header="t('k8s.volumeMounts')">
  <template v-if="container.mounts.length" #extra><span class="option-count">{{ container.mounts.length }}</span></template>
  <section v-for="(mount,index) in container.mounts" :key="index" class="mount-row"><div class="form-grid mount-fields">
    <a-form-item :label="t('k8s.volumeName')"><a-select :active="active" :disabled="disabled" v-model:value="mount.name" :aria-label="t('k8s.volumeName')" :options="volumes.map(value=>({value}))" /></a-form-item>
    <a-form-item :label="t('k8s.mountPath')"><a-input v-model:value="mount.mountPath" :aria-label="t('k8s.mountPath')" /></a-form-item>
    <a-form-item label="subPath"><a-input v-model:value="mount.subPath" aria-label="subPath" /></a-form-item>
    <a-form-item :label="t('k8s.readOnly')"><a-switch v-model:checked="mount.readOnly" :aria-label="t('k8s.readOnly')" /></a-form-item></div><a-button danger size="small" @click="container.mounts.splice(index,1)">{{ t('k8s.remove') }}</a-button></section>
  <a-button size="small" @click="container.mounts.push({name:'',mountPath:'',subPath:'',readOnly:false,raw:{}})">+ {{ t('k8s.volumeMounts') }}</a-button>
 </a-collapse-panel></a-collapse>
</template>
<style scoped>
.form-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 0 12px; min-width: 0; }
.container-identity { grid-template-columns: minmax(0, 224px) minmax(0, 136px) minmax(0, 168px) minmax(0,1fr); }
.container-options { container-type: inline-size; }
.container-options :deep(.ant-collapse-item) { margin-bottom: 8px; border: none; }
.container-options :deep(.ant-collapse-item > .ant-collapse-header) {
  display: flex;
  align-items: center;
  min-height: 34px;
  padding: 6px 10px;
  border-radius: 6px;
  background: var(--kube-group-bg);
  color: var(--kube-input-label);
  font-size: 13px;
  font-weight: 550;
  cursor: pointer;
}
.container-options :deep(.ant-collapse-item-active > .ant-collapse-header),
.container-options :deep(.ant-collapse-item > .ant-collapse-header:hover) {
  color: var(--edo-tabs-selected-color);
  background: var(--edo-tabs-selected-bg);
}
.container-options :deep(.ant-collapse-item > .ant-collapse-content > .ant-collapse-content-box) { padding: 12px 4px 4px; }
.option-count { display: inline-flex; padding-inline: 7px; border-radius: 5px; font-size: 12px; font-weight: 500; color: var(--edo-tabs-selected-color); background: var(--edo-surface); }
.resource-amounts { grid-template-columns: repeat(auto-fit, minmax(min(100%, 126px), 144px)); }
.probe-section, .mount-row { padding: 6px 10px; margin-bottom: 6px; border-radius: 8px; background: var(--edo-surface-soft); }
.probe-section.enabled { padding-top: 8px; }
.section-heading { display: flex; align-items: center; gap: 10px; font-size: 12px; color: var(--kube-input-label); }
.enabled .section-heading { margin-bottom: 8px; color: var(--edo-tabs-selected-color); }
.probe-endpoint { grid-template-columns: minmax(0,142px) minmax(0,104px) minmax(0,1fr) minmax(0,118px); }
.probe-timing { grid-template-columns: repeat(auto-fit, minmax(min(100%, 106px), 1fr)); }
.mount-row { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
.mount-fields { flex: 1 1 480px; grid-template-columns: minmax(0,1fr) minmax(0,1.3fr) minmax(0,1fr) 72px; }
.mount-fields :deep(.ant-form-item), .probe-section :deep(.ant-form-item) { margin-bottom: 6px; }
@container (max-width: 560px) {
  .mount-fields, .probe-endpoint { grid-template-columns: repeat(2,minmax(0,1fr)); }
}
@container (max-width: 360px) {
  .form-grid:not(.probe-timing,.resource-amounts) { grid-template-columns: minmax(0,1fr); }
}
@media (max-width: 875px) {
  .container-identity { grid-template-columns: repeat(2,minmax(0,1fr)); }
}
@media (max-width: 510px) {
  .container-identity > :first-child { grid-column: 1/-1; }
}
@media (max-width: 355px) {
  .container-identity { grid-template-columns: minmax(0,1fr); }
}
</style>
