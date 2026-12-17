<script setup lang="ts">
import { computed, ref } from 'vue'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import { buildRuntimeImageError, DEFAULT_RUNTIME_IMAGE, runtimeImageOptions } from '@/utils/buildTarget'

const props = defineProps<{ value?: string; inheritedImage?: string; disabled: boolean }>()
const emit = defineEmits<{ change: [value: string] }>()
const error = computed(() => buildRuntimeImageError(props.value))
// 清空即撤销覆盖，但编辑过程中不能把方案值重新插入输入框。
const cleared = ref(false)
function change(value: unknown) {
  if (props.disabled) return
  const image = String(value ?? '')
  cleared.value = !image
  emit('change', image)
}
const help = computed(() => [
  '独立构建机使用此镜像运行脚本。内置构建使用 EDO 工作区已有的工具。',
  '镜像需包含 /bin/sh，并指定固定版本的 Tag 或摘要。',
  props.inheritedImage ? '修改仅对当前任务生效，清空后沿用构建方案。' : `留空使用 ${DEFAULT_RUNTIME_IMAGE}。`,
].join(''))
</script>

<template>
  <a-form-item :validate-status="error ? 'error' : undefined" :help="error || undefined">
    <template #label><span>运行镜像<DeploymentFieldHelp label="运行镜像说明" :text="help" /></span></template>
    <a-auto-complete
      :value="value ?? (cleared ? '' : inheritedImage ?? DEFAULT_RUNTIME_IMAGE)" :options="runtimeImageOptions"
      :placeholder="inheritedImage ? '沿用方案 · ' + inheritedImage : DEFAULT_RUNTIME_IMAGE"
      :disabled="disabled" allow-clear aria-label="运行镜像"
      @keydown.esc.stop.prevent @blur="cleared = false" @update:value="change"
    />
  </a-form-item>
</template>
