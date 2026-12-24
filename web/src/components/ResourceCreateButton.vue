<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { Plus } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { useApplicationOperationResources } from '@/composables/useApplicationOperationResources'
import { ownsProjectApplication } from '@/utils/applicationProject'
import type { CreatedResource } from '@/types/resourceCreation'

// 延迟加载原资源表单，始终保留当前编辑器及未提交的内容。
const ResourceForm = defineAsyncComponent(() => import('@/views/DevOpsView.vue'))
const PlanForm = defineAsyncComponent(() => import('@/views/DeploymentPlanView.vue'))
const VariableForm = defineAsyncComponent(() => import('@/views/DeliveryVariablesView.vue'))
const DatabaseForm = defineAsyncComponent(() => import('@/views/DeliveryControlsView.vue'))
const permissions = {
  'image-registries': 'image_registry', 'build-plans': 'build_plan', 'deployment-plans': 'deployment_plan',
  applications: 'application', configuration: 'delivery_variable', variable: 'delivery_variable',
  database: 'application_database',
} as const
const props = defineProps<{
  resource: keyof typeof permissions
  disabled?: boolean
  busy?: boolean
  applicationId?: string
  applicationName?: string
  usage?: 'build' | 'deploy'
  compose?: boolean
  context?: string
  kind?: string
}>()
const emit = defineEmits<{ created: [item: CreatedResource] }>()
const auth = useAuthStore()
const resources = useApplicationOperationResources()
const { t } = useI18n()
const open = ref(false)
const label = computed(() => t('resourceCreate.' + props.resource))
const permission = computed(() => permissions[props.resource])
function selectedProject() {
  try { return localStorage.getItem('edo.project') || '' } catch { return '' }
}
const project = ref(selectedProject())
const allowed = computed(() => !props.disabled && !!auth.user?.id &&
  !!project.value && auth.user.project_id === project.value && !resources?.restricts(props.applicationId) &&
  auth.canAny([permission.value + '.read']) && auth.canAny([permission.value + '.create']))
function identity() {
  return JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser,
    selectedProject(), props.resource, props.applicationId, props.context, props.kind, props.usage, props.compose])
}
let openedFor = ''
function close() { open.value = false; openedFor = '' }
function syncProject() { project.value = selectedProject(); if (openedFor !== identity()) close() }
function create() {
  syncProject()
  if (!allowed.value || !auth.authorizationReady || props.busy || open.value) return
  openedFor = identity()
  open.value = true
}
function created(item?: CreatedResource) {
  if (!open.value || !allowed.value || !auth.authorizationReady || identity() !== openedFor) return
  close()
  if (!item?.id || item.project_id !== project.value || item.is_active === false ||
      props.resource === 'applications' && !ownsProjectApplication(item,project.value)) {
    message.info(t('resourceCreate.unavailable'))
    return
  }
  const { id, name, project_id, is_active, namespace, kind, version, usage, is_secret, application_id, environment_id } = item
  emit('created', { id, name, project_id, is_active, namespace, kind, version, usage, is_secret, application_id, environment_id,
    repository_id: item.repository_id, build: item.build })
}
watch([identity, allowed], close, { flush: 'sync' })
onMounted(() => {
  window.addEventListener('storage', syncProject)
  window.addEventListener('edo:projects-changed', syncProject)
})
onBeforeUnmount(() => {
  close()
  window.removeEventListener('storage', syncProject)
  window.removeEventListener('edo:projects-changed', syncProject)
})
</script>

<template>
  <a-button v-if="allowed" class="resource-create" html-type="button" :title="label" :aria-label="label"
    :disabled="busy || !auth.authorizationReady" @click.stop="create"><Plus :size="16" aria-hidden="true"/></a-button>
  <Teleport v-if="open && allowed" to="body">
    <PlanForm v-if="resource === 'deployment-plans'" create-only :initial-kind="kind" @created="created" @close="close"/>
    <VariableForm v-else-if="resource === 'variable' || resource === 'configuration'" create-only
      :configuration-files="resource === 'configuration'" :compose-only="compose" :initial-usage="usage"
      :application-id="applicationId" :application-name="applicationName" @created="created" @close="close"/>
    <DatabaseForm v-else-if="resource === 'database'" create-only :application-id="applicationId" @created="created" @close="close"/>
    <ResourceForm v-else :section="resource" create-only :initial-kind="kind" @created="created" @close="close"/>
  </Teleport>
</template>

<style>
.edo-resource-picker { display: flex; align-items: center; gap: 6px; min-width: 0; width: 100%; }
.edo-resource-picker > .ant-select, .edo-resource-picker > .ant-tree-select { flex: 1 1 0; min-width: 0; }
.ant-btn.resource-create {
  flex: 0 0 34px; width: 34px; padding-inline: 0; display: inline-flex; align-items: center; justify-content: center;
}
</style>
