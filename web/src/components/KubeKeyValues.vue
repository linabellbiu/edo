<script setup lang="ts">
import { useI18n } from 'vue-i18n'
export interface KeyValue { key: string; value: string }
const props = withDefaults(defineProps<{ modelValue: KeyValue[]; secret?: boolean; disabled?: boolean; compact?:boolean }>(), {secret:false, disabled:false,compact:false})
const emit = defineEmits<{'update:modelValue':[value:KeyValue[]]}>()
const { t } = useI18n()
function change(index: number, field: 'key'|'value', value: string) { emit('update:modelValue', props.modelValue.map((item, position) => position === index ? {...item, [field]:value} : item)) }
</script>
<template>
  <div class="kube-key-values" :class="{compact}">
    <div v-for="(item,index) in modelValue" :key="index" class="kv-row">
      <a-input :value="item.key" :disabled="disabled" placeholder="Key" :aria-label="`Key ${index+1}`" @update:value="change(index,'key',$event)" />
      <a-input-password v-if="secret" :value="item.value" :disabled="disabled" placeholder="Value" :aria-label="`Value ${index+1}`" @update:value="change(index,'value',$event)" />
      <a-textarea v-else :value="item.value" :disabled="disabled" placeholder="Value" :auto-size="{minRows:1,maxRows:5}" :aria-label="`Value ${index+1}`" @update:value="change(index,'value',$event)" />
      <a-button type="text" danger :disabled="disabled" :aria-label="t('k8s.remove')" @click="emit('update:modelValue',modelValue.filter((_,position)=>position!==index))">−</a-button>
    </div>
    <a-button size="small" class="edo-button-soft" data-tone="add" :disabled="disabled" @click="emit('update:modelValue',[...modelValue,{key:'',value:''}])">+ {{ t('k8s.addEntry') }}</a-button>
  </div>
</template>
<style scoped>
.kube-key-values { display: grid; gap: 6px; grid-template-columns: minmax(0,1fr); max-width: 720px; container-type: inline-size; }
.kube-key-values > .ant-btn { justify-self: start; min-height: 26px; }
.kv-row { display: grid; grid-template-columns: minmax(0, 36%) minmax(0,1fr) 30px; gap: 8px; align-items: start; padding: 5px 6px; border-radius: 7px; background: var(--edo-surface-soft); }
.kv-row > * { min-width: 0; }
.kv-row .ant-btn { padding: 0; height: 30px; font-size: 17px; }
.kv-row :deep(textarea) { min-height: 30px; }
.compact .kv-row { grid-template-columns: minmax(0, min(40%, 230px)) minmax(0,1fr) 30px; }
@container (max-width: 390px) {
  .kube-key-values .kv-row { grid-template-columns: minmax(0, 1fr) 30px; gap: 5px; }
  .kv-row > :nth-child(2) { grid-column: 1/-1; }
  .kv-row .ant-btn { grid-area: 1 / 2; }
}
</style>
