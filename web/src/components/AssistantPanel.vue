<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowRight, ArrowUp, BookOpen, Bot, Camera, Check, CircleStop, Compass, Plus, RefreshCw, ShieldCheck } from 'lucide-vue-next'
import {
  createAssistantConversation, getAssistantConversation, getAssistantStatus, getAssistantCapabilities, listAssistantConversations,
  resolveAssistantAction, streamAssistantMessage, type AssistantAction, type AssistantConversation,
  type AssistantEvent, type AssistantMessage, type AssistantStatus, type AssistantCapability, type AssistantGuide, type GuideSummary,
} from '@/api/assistant'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import AssistantMessageContent from '@/components/AssistantMessageContent.vue'
import AssistantPlanDrawer from '@/components/AssistantPlanDrawer.vue'

import KitAttachment from './companion/KitAttachment.vue'
import KitManual from './companion/KitManual.vue'

const props = defineProps<{ compact?: boolean; page?: string; prompt?: string; resume?: boolean; builderPage?: boolean; hidden?: boolean; service?: AssistantStatus | null; setupHint?: string; canSetup?: boolean }>()
const emit = defineEmits<{ guide: []; manual: [guide: AssistantGuide]; setup: []; busy: [value: boolean]; consumed: [] }>()
const manualID = ref<string>(), suggestion = ref<GuideSummary>()
function startManual(guide: AssistantGuide) {
  manualID.value = undefined
  emit('manual', guide)
}
const historyOpen = ref(false), screenshot = ref(''), attachment = ref<InstanceType<typeof KitAttachment>>()
const input = ref<HTMLTextAreaElement>()
const disabled = computed(() => !available.value || !canExecute.value || loading.value || streaming.value || !!pendingAction.value)
const prompts = computed(() => {
  const platform = auth.canAny(['monitor.read']) && auth.canAny(['assistant.platform.read'])
  const middle = props.builderPage && auth.canAny(['config.read']) ? 'builder' : platform ? 'resources' : 'howTo'
  return ['status', middle, auth.canAny(['pipeline_run.read']) ? 'logs' : 'delivery']
})
function quick(text: string) {
  if (disabled.value) return
  if (draft.value || screenshot.value) { input.value?.focus(); return }
  draft.value = text
  void send()
}
function attachPrompt() {
  if (!draft.value.trim()) draft.value = t('kit.screen')
  input.value?.focus()
}
function requestText() {
  return draft.value.trim() + (props.page ? '\n[' + t('kit.context') + ' / ' + props.page + ']' : '')
}
function onStorage(event: StorageEvent) {
  if (!event.key || event.key === 'edo.project') contextChanged()
}
function focusInput() { void nextTick(() => input.value?.focus({ preventScroll: true })) }
const { t } = useI18n(), auth = useAuthStore()
const conversations = ref<AssistantConversation[]>([]), selected = ref(''), messages = ref<AssistantMessage[]>([]), actions = ref<AssistantAction[]>([])
const status = ref<AssistantStatus | null>(null), loading = ref(false), streaming = ref(false), pendingAction = ref(''), error = ref(''), draft = ref('')
const pendingDecision = ref('')
const previewID = ref(''), capabilitiesOpen = ref(false), capabilitiesLoading = ref(false), capabilities = ref<AssistantCapability[]>([])
const previewAction = computed(() => actions.value.find(action => action.id === previewID.value))
const executableKinds = ['pipeline_retry', 'pipeline_stop', 'workflow_create', 'workflow_activate', 'pipeline_deploy']
const tools = ref<Array<{ name: string; running: boolean }>>([]), transcript = ref<HTMLElement>(), clock = ref(Date.now())
const attachmentEpoch = ref(0)
const toolLabels: Record<string, string> = {
  project_health: 'toolHealth', build_agent_diagnostics: 'toolBuildAgents',
  project_resources: 'toolResources', project_tasks: 'toolTasks', application_deployments: 'toolDeployments', deployment_diagnostics: 'toolRuntime', deployment_logs: 'toolContainerLogs',
  kubernetes_pod_logs: 'toolPodLogs', kubernetes_diagnostics: 'toolKubeDiagnostics', platform_diagnostics: 'toolPlatform', list_applications: 'toolApplications', list_pipeline_runs: 'toolRuns',
  pipeline_failure_logs: 'toolPipelineLogs', prepare_pipeline_retry: 'toolRetry', prepare_pipeline_stop: 'toolStop', list_kubernetes_clusters: 'toolClusters',
  kubernetes_resources: 'toolKubeResources', kubernetes_resource_detail: 'toolKubeDetail', kubernetes_events: 'toolKubeEvents',
  edo_capabilities: 'capabilities', delivery_catalog: 'toolCatalog', knowledge_search: 'toolKnowledge', workflow_refs: 'toolRefs', operation_status: 'toolOperation', prepare_workflow: 'toolCreate', prepare_deploy: 'toolDeploy', prepare_workflow_activation: 'toolActivate', preview_kubernetes_yaml: 'toolYaml',
}
function toolLabel(name: string) { return t(`assistant.${toolLabels[name] || 'tool'}`) }
const canRead = computed(() => auth.canAny(['assistant.read'])), canExecute = computed(() => auth.canAny(['assistant.execute']))
const available = computed(() => status.value?.enabled && status.value.configured)
const canSend = computed(() => canRead.value && canExecute.value && available.value && Boolean(project()) && Boolean(draft.value.trim()) && !loading.value && !streaming.value && !pendingAction.value)
const safeActions = computed(() => actions.value.filter(action => executableKinds.includes(action.kind) || action.kind === 'yaml_draft'))
const unavailableHint = computed(() => {
  if (!project()) return t('assistant.noProject')
  if (!canExecute.value) return t('assistant.noExecute')
  if (!status.value) return t('assistant.loadFailed')
  return t('assistant.disabledHint')
})
let revision = 0, disposed = false, timer = 0
const controllers = new Set<AbortController>()
function project() { return localStorage.getItem('edo.project') || '' }
function identity() { return `${auth.user?.id || ''}:${project()}` }
function requestController() { const controller = new AbortController(); controllers.add(controller); return controller }
function current(request: number, context: string) { return !disposed && revision === request && identity() === context && canRead.value }
function invalidate() {
  manualID.value = undefined; suggestion.value = undefined
  attachmentEpoch.value++; screenshot.value = ''
  revision++
  for (const controller of controllers) controller.abort()
  controllers.clear()
  loading.value = false; streaming.value = false; pendingAction.value = ''; pendingDecision.value = ''; tools.value = []
  previewID.value = ''; capabilitiesOpen.value = false; capabilitiesLoading.value = false; capabilities.value = []
}
async function showCapabilities() {
  if (!canRead.value || capabilitiesLoading.value) return
  const request = revision, context = identity(), controller = requestController()
  capabilitiesOpen.value = true; capabilitiesLoading.value = true
  try { const result = await getAssistantCapabilities(controller.signal); if (current(request, context)) capabilities.value = result }
  catch (cause) { if (current(request, context) && !controller.signal.aborted) error.value = apiErrorMessage(cause) || t('assistant.loadFailed') }
  finally { controllers.delete(controller); if (current(request, context)) capabilitiesLoading.value = false }
}
function replaceAction(action: AssistantAction) {
  const index = actions.value.findIndex(item => item.id === action.id)
  if (index < 0) actions.value.push(action)
  else actions.value[index] = action
}
function actionStatus(action: AssistantAction) {
  if (action.status === 'pending' && Date.parse(action.expires_at) <= clock.value) return 'expired'
  return action.status
}
function actionLabel(action: AssistantAction) {
  const key: Record<string, string> = { draft: 'draftOnly', pending: 'actionPending', confirmed: 'actionConfirmed', executing: 'actionExecuting', rejected: 'actionRejected', succeeded: 'actionSucceeded', failed: 'actionFailed', expired: 'actionExpired' }
  return t(`assistant.${key[actionStatus(action)] || 'actionUnknown'}`)
}
async function scrollMessages() { await nextTick(); transcript.value?.scrollTo({ top: transcript.value.scrollHeight, behavior: 'auto' }) }

async function load() {
  invalidate()
  const request = revision, context = identity(), controller = requestController()
  selected.value = ''; messages.value = []; actions.value = []; conversations.value = []; status.value = null; error.value = ''; draft.value = ''
  if (!canRead.value || !project()) { controllers.delete(controller); return }
  // 悬浮入口已核对服务状态。模型未开启时保留同一面板，不读取对话。
  if (props.service !== undefined && !props.service?.enabled) {
    status.value = props.service
    controllers.delete(controller)
    return
  }
  loading.value = true
  try {
    const [availability, list] = await Promise.all([props.service ?? getAssistantStatus(controller.signal), listAssistantConversations(controller.signal)])
    if (!current(request, context)) return
    status.value = availability; conversations.value = list
    if (list[0] && !props.compact) {
      const detail = await getAssistantConversation(list[0].id, controller.signal)
      if (!current(request, context)) return
      selected.value = detail.conversation.id; messages.value = detail.messages ?? []; actions.value = detail.actions ?? []
      void scrollMessages()
    }
  } catch (cause) { if (current(request, context) && !controller.signal.aborted) error.value = apiErrorMessage(cause) }
  finally { controllers.delete(controller); if (current(request, context)) loading.value = false }
}
async function selectConversation(id: string) {
  if (id === selected.value || pendingAction.value) return
  invalidate()
  const request = revision, context = identity(), controller = requestController()
  selected.value = id; messages.value = []; actions.value = []; error.value = ''; draft.value = ''; loading.value = true
  try {
    const detail = await getAssistantConversation(id, controller.signal)
    if (!current(request, context)) return
    messages.value = detail.messages ?? []; actions.value = detail.actions ?? []; void scrollMessages()
  } catch (cause) { if (current(request, context) && !controller.signal.aborted) error.value = apiErrorMessage(cause) }
  finally { controllers.delete(controller); if (current(request, context)) loading.value = false }
}
function newConversation() {
  if (!canExecute.value || pendingAction.value) return
  invalidate(); selected.value = ''; messages.value = []; actions.value = []; error.value = ''; draft.value = ''
}
async function synchronize(id: string, request: number, context: string) {
  const controller = requestController()
  try {
    const detail = await getAssistantConversation(id, controller.signal)
    if (!current(request, context) || selected.value !== id) return
    messages.value = detail.messages ?? []; actions.value = detail.actions ?? []
    conversations.value = [detail.conversation, ...conversations.value.filter(item => item.id !== id)]
    void scrollMessages()
  } catch { /* 同步失败保留已接收的消息，刷新后可重试。 */ }
  finally { controllers.delete(controller) }
}
async function send() {
  if (!canSend.value) return
  if (new TextEncoder().encode(requestText()).length > 8192 || requestText().length > 8000) { error.value = t('kit.draftTooLong'); return }
  const request = revision, context = identity(), projectID = project(), controller = requestController(), content = requestText(), image = screenshot.value
  streaming.value = true; error.value = ''; tools.value = []; suggestion.value = undefined
  let id = selected.value, answer: AssistantMessage | undefined, failed = false
  try {
    if (!id) {
      const conversation = await createAssistantConversation(controller.signal)
      if (!current(request, context)) return
      conversations.value.unshift(conversation); selected.value = id = conversation.id
    }
    messages.value.push({ id: `local-user-${Date.now()}`, role: 'user', content })
    answer = { id: `local-assistant-${Date.now()}`, role: 'assistant', content: '', status: 'streaming' }
    messages.value.push(answer)
    // 使用数组内的响应式对象，流式文字才能及时更新视图。
    answer = messages.value[messages.value.length - 1]!
    const onEvent = (event: AssistantEvent) => {
      if (!current(request, context) || controller.signal.aborted || !answer) return
      if (event.type === 'delta' && typeof event.text === 'string') answer.content += event.text
      if (event.type === 'tool_start') tools.value.push({ name: event.tool_name || t('assistant.tool'), running: true })
      if (event.type === 'tool_end') {
        if (event.tool_name === 'knowledge_search' && event.guide) suggestion.value = event.guide
        const activity = [...tools.value].reverse().find(item => item.name === event.tool_name && item.running)
        if (activity) activity.running = false
      }
      if (event.type === 'action_proposed' && event.action) replaceAction(event.action)
      if (event.type === 'done') {
        if (event.message) Object.assign(answer, event.message)
        answer.status = 'completed'
      }
      if (event.type === 'error') { failed = true; answer.status = 'failed'; error.value = event.error || t('assistant.requestFailed') }
      void scrollMessages()
    }
    await streamAssistantMessage(id, content, projectID, controller.signal, onEvent, image || undefined)
    if (!current(request, context) || controller.signal.aborted) return
    if (!failed) { draft.value = ''; screenshot.value = '' }
    await synchronize(id, request, context)
  } catch (cause) {
    if (!current(request, context) || controller.signal.aborted) return
    failed = true
    if (answer) answer.status = 'failed'
    error.value = cause instanceof Error && cause.name === 'AssistantStreamError' ? cause.message : t('assistant.requestFailed')
    if (id) await synchronize(id, request, context)
  } finally {
    controllers.delete(controller)
    if (current(request, context)) {
      if (failed && image) error.value += ' ' + t('kit.visionError')
      if (props.compact) focusInput()
      streaming.value = false; tools.value = tools.value.filter(item => !item.running)
    }
  }
}
async function stop() {
  const id = selected.value
  invalidate(); error.value = t('assistant.stopped')
  if (!id) return
  const request = revision, context = identity()
  loading.value = true
  try { await synchronize(id, request, context) }
  finally { if (current(request, context)) loading.value = false }
}
async function resolveAction(action: AssistantAction, decision: 'confirm' | 'reject') {
  if (!canExecute.value || pendingAction.value || streaming.value || loading.value || actionStatus(action) !== 'pending' || !executableKinds.includes(action.kind)) return
  if (decision === 'confirm' && action.preview && previewID.value !== action.id) { previewID.value = action.id; return }
  const request = revision, context = identity(), controller = requestController()
  pendingAction.value = action.id; pendingDecision.value = decision; error.value = ''
  try {
    const result = await resolveAssistantAction(action.id, decision, controller.signal)
    if (!current(request, context)) return
    replaceAction(result)
  } catch (cause) { if (current(request, context) && !controller.signal.aborted) error.value = apiErrorMessage(cause) || t('assistant.actionError') }
  finally { controllers.delete(controller); if (current(request, context)) { pendingAction.value = ''; pendingDecision.value = '' } }
}
function keydown(event: KeyboardEvent) {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) { event.preventDefault(); void send() }
}
function contextChanged() { void load() }
watch(streaming, value => { if (props.compact) emit('busy', value) })
watch([() => props.prompt, loading], ([prompt, waiting]) => {
  if (prompt && !waiting && !streaming.value && !pendingAction.value && !draft.value) {
    draft.value = prompt; emit('consumed'); focusInput()
  }
}, { flush: 'post' })
watch(loading, value => { if (!value && props.compact) focusInput() })
defineExpose({ showCapabilities, historyOpen, newConversation, focusInput, loading, streaming, pendingAction })
function pageHidden() { invalidate() }
watch([() => auth.user?.id, () => auth.user?.project_id, canRead, canExecute, () => props.service?.enabled, () => props.service?.configured], () => void load(), { immediate: true })
onMounted(() => {
  timer = window.setInterval(() => { clock.value = Date.now() }, 1000)
  window.addEventListener('storage', onStorage)
  window.addEventListener('edo:projects-changed', contextChanged)
  window.addEventListener('pagehide', pageHidden)
})
onBeforeUnmount(() => {
  disposed = true; invalidate(); window.clearInterval(timer)
  window.removeEventListener('storage', onStorage); window.removeEventListener('edo:projects-changed', contextChanged); window.removeEventListener('pagehide', pageHidden)
})
</script>

<template>
  <section class="assistant-panel" :class="{ compact }">
    <a-alert v-if="!canRead" type="warning" :message="t('assistant.noRead')" show-icon />
    <template v-else>
      <div v-if="historyOpen" class="assistant-toolbar">
        <a-select :value="selected || undefined" :placeholder="t('assistant.emptyConversations')" :aria-label="t('assistant.conversations')" :disabled="loading || !!pendingAction" :options="conversations.map(item => ({ value: item.id, label: item.title || t('assistant.untitled') }))" @change="(value: unknown) => { historyOpen = false; selectConversation(String(value)) }" />
        <button type="button" :disabled="loading || streaming || !!pendingAction" :aria-label="t('assistant.refresh')" :title="t('assistant.refresh')" @click="load"><RefreshCw :size="15" /></button>
        <button v-if="canExecute" type="button" :disabled="loading || !!pendingAction" :aria-label="t('assistant.newConversation')" :title="t('assistant.newConversation')" @click="newConversation(); historyOpen = false"><Plus :size="17" /></button>
      </div>
      <KitManual v-if="manualID !== undefined" :initial-id="manualID" @close="manualID = undefined" @start="startManual" />
      <div v-show="manualID === undefined" class="assistant-workspace">
        <div class="assistant-chat">
          <div ref="transcript" class="assistant-transcript" role="log" :aria-label="t('assistant.title')" :aria-busy="loading || streaming">
            <a-spin v-if="loading" class="assistant-loading" />
            <div v-else-if="!messages.length" class="kit-welcome">
              <div v-if="setupHint" class="kit-setup">
                <p aria-live="polite">{{ setupHint }}</p>
                <button v-if="canSetup" type="button" @click="emit('setup')">{{ t('kit.setup') }}<ArrowRight :size="14" /></button>
              </div>
              <h3 v-else>{{ auth.user?.nickname || auth.user?.username ? t('kit.greeting', { name: auth.user?.nickname || auth.user?.username }) : t('kit.hello') }}</h3>
              <div v-if="available && canExecute" class="kit-choices">
                <button v-for="key in prompts" :key="key" type="button" :disabled="disabled || !!draft || !!screenshot" @click="quick(t('kit.' + key))">{{ t('kit.' + key) }}<ArrowRight :size="15" /></button>
                <button type="button" :disabled="disabled" @click="attachment?.open()">{{ t('kit.screen') }}<Camera :size="16" /></button>
              </div>
              <p v-if="available && canExecute">{{ t('kit.privacy') }}</p>
            </div>
            <article v-for="(item, i) in messages" :key="item.id" class="assistant-message" :class="{ 'is-user': item.role === 'user' }">
              <div v-if="item.role !== 'user'" class="assistant-message-role">
                <Bot :size="16" /><strong>{{ item.role === 'tool' ? t('assistant.tool') : 'Kit' }}</strong>
                <span v-if="item.status === 'streaming'">{{ t('assistant.generating') }}</span>
              </div>
              <div v-if="tools.length && i === messages.length - 1 && item.role === 'assistant' && item.status !== 'restricted'" class="assistant-tool-activity">
                <div v-for="(tool, index) in tools" :key="index">
                  <RefreshCw v-if="tool.running" class="running" :size="14" /><Check v-else :size="14" />
                  <span>{{ t(tool.running ? 'assistant.reading' : 'assistant.readDone') }}</span>
                  <span class="edo-tag">{{ toolLabel(tool.name) }}</span>
                </div>
              </div>
              <div class="assistant-message-content">
                <AssistantMessageContent v-if="item.role === 'assistant' && item.status !== 'restricted'" :content="item.content" />
                <template v-else>{{ item.content }}</template>
                <button v-if="suggestion && i === messages.length - 1 && item.role === 'assistant' && item.status === 'completed'" class="kit-reference" type="button" @click="manualID = suggestion.id">
                  <BookOpen :size="14" />{{ suggestion.title }}<ArrowRight :size="14" />
                </button>
              </div>
            </article>
            <article v-for="action in safeActions" :key="action.id" class="assistant-action">
              <div class="assistant-action-head"><ShieldCheck :size="17" /><strong>{{ action.title }}</strong><a-tag>{{ actionLabel(action) }}</a-tag></div>
              <div class="assistant-action-target">{{ t('assistant.target') }}：<strong>{{ action.target_name }}</strong></div><p v-if="action.summary">{{ action.summary }}</p>
              <div v-if="!action.preview" class="assistant-action-risk">{{ t(action.kind === 'pipeline_stop' ? 'assistant.stopRisk' : 'assistant.retryRisk') }}</div>
              <div v-else class="assistant-action-risk">{{ action.preview.changes.slice(0, 3).join('；') }}</div>
              <p v-if="action.result?.message">{{ action.result.message }}</p>
              <div class="assistant-action-buttons">
                <a-button v-if="action.preview" :disabled="!!pendingAction" @click="previewID = action.id">{{ t('assistant.preview') }}</a-button>
                <template v-if="actionStatus(action) === 'pending' && canExecute">
                  <a-button v-if="!action.preview" :type="action.kind === 'pipeline_stop' ? 'default' : 'primary'" :danger="action.kind === 'pipeline_stop'" :loading="pendingAction === action.id && pendingDecision === 'confirm'" :disabled="!!pendingAction || streaming || loading" @click="resolveAction(action, 'confirm')">{{ t('assistant.confirm') }}</a-button>
                  <a-button :loading="pendingAction === action.id && pendingDecision === 'reject'" :disabled="!!pendingAction || streaming || loading" @click="resolveAction(action, 'reject')">{{ t('assistant.reject') }}</a-button>
                </template>
                <RouterLink v-if="action.result?.pipeline_run_id && auth.canAny(['pipeline_run.read'])" :to="{ path: '/release-plans', query: { view: 'runs', run: action.result.pipeline_run_id } }">{{ t('assistant.viewRun') }}</RouterLink>
                <RouterLink v-if="action.result?.application_id && action.result?.workflow_id && auth.canAny(['workflow.read'])" :to="{ path: '/pipeline-plans/editor', query: { application: action.result.application_id, workflow: action.result.workflow_id } }">{{ t('assistant.viewWorkflow') }}</RouterLink>
              </div>
            </article>
          </div>
          <div v-if="!loading && !streaming && messages.at(-1)?.status === 'completed' && messages.at(-1)?.role === 'assistant' && !disabled && !draft && !screenshot" class="kit-followups">
            <button v-for="key in ['followup','evidence']" :key="key" type="button" @click="quick(t('kit.' + key))">{{ t('kit.' + key) }}</button>
          </div>
          <div class="assistant-composer">
            <a-alert v-if="error" type="warning" :message="error" show-icon closable @close="error = ''" />
            <div class="kit-shortcuts">
              <button type="button" @click="manualID = ''"><BookOpen :size="14" />{{ t('kit.manual') }}</button>
              <button type="button" @click="emit('guide')"><Compass :size="14" />{{ t(resume ? 'kit.resume' : 'kit.tour') }}</button>
            </div>
            <small v-if="screenshot" class="image-warning">{{ t('kit.private') }}</small>
            <div v-if="available && canExecute" class="kit-input">
              <KitAttachment :key="attachmentEpoch" ref="attachment" v-model="screenshot" :disabled="disabled || !!hidden" @error="error = $event" @attached="attachPrompt" />
              <textarea ref="input" v-model="draft" rows="1" :aria-label="t('assistant.placeholder')" :placeholder="t('kit.placeholder')" :maxlength="8000" :disabled="disabled" @keydown="keydown" @paste="attachment?.paste($event)" />
              <button v-if="streaming" type="button" :aria-label="t('assistant.stop')" @click="stop"><CircleStop :size="19" /></button>
              <button v-else type="button" :disabled="!canSend" :aria-label="t('assistant.send')" @click="send"><ArrowUp :size="18" /></button>
            </div>
            <div v-else-if="!loading && !error && !setupHint" class="kit-input kit-unavailable" role="status"><Bot :size="16" />{{ unavailableHint }}</div>
            <small v-if="available">{{ t('kit.historyNote') }}</small>
          </div>
        </div>
      </div>
      <AssistantPlanDrawer :action="previewAction" :busy="!!pendingAction" :can-confirm="!!previewAction && actionStatus(previewAction) === 'pending' && canExecute && !streaming && !loading" :confirming="pendingAction === previewAction?.id && pendingDecision === 'confirm'" :rejecting="pendingAction === previewAction?.id && pendingDecision === 'reject'" @close="previewID = ''" @confirm="previewAction && resolveAction(previewAction, 'confirm')" @reject="previewAction && resolveAction(previewAction, 'reject')" />
      <a-drawer :open="capabilitiesOpen" :title="t('assistant.capabilities')" width="min(620px, 100vw)" @close="capabilitiesOpen = false"><a-spin v-if="capabilitiesLoading" /><p class="assistant-capability-hint">{{ t('assistant.capabilityHint') }}</p><div v-for="item in capabilities" :key="item.id" class="assistant-capability"><div><strong>{{ item.name }}</strong><a-tag :color="item.available ? 'success' : 'default'">{{ t(item.available ? 'assistant.capabilityAvailable' : item.supported ? 'assistant.capabilityUnavailable' : 'assistant.capabilityUnsupported') }}</a-tag></div><p v-if="item.reason">{{ item.reason }}</p><span v-else-if="item.confirmation">{{ t('assistant.confirmationRequired') }}</span></div></a-drawer>
    </template>
  </section>
</template>

<style scoped>
.assistant-panel,.assistant-workspace,.assistant-chat{display:flex;flex-direction:column;min-height:0;flex:1 1 auto;color:var(--edo-text);font-size:13px}
.assistant-toolbar{display:flex;align-items:center;gap:6px;padding:10px 14px 0}
.assistant-toolbar .ant-select{min-width:0;flex:1}
.assistant-toolbar button{display:grid;place-items:center;border:0;background:none;color:var(--edo-muted);cursor:pointer;width:28px;height:28px}
.assistant-panel>.ant-alert{margin:12px 14px 0;flex-shrink:0;font-size:13px}
.assistant-transcript{flex:1 1 auto;min-height:0;overflow:auto;overscroll-behavior:contain;padding:15px 16px 0;line-height:1.65}
.assistant-loading{display:block;margin:32px auto}
.kit-welcome h3{font-size:16px;font-weight:600;margin:0 0 11px;overflow-wrap:anywhere}
.kit-welcome .kit-setup p{background:var(--kit-accent);color:#fff;border-radius:12px 12px 12px 3px;padding:10px 13px;margin:0 14px 8px 0;font-size:13px}
.kit-setup button{display:flex;gap:5px;align-items:center;margin-left:auto;border:1px solid var(--edo-border);border-radius:16px;background:var(--edo-surface);color:var(--kit-ink);padding:6px 12px;cursor:pointer}
.kit-setup button:hover{background:var(--edo-surface-soft)}
.kit-choices{overflow:hidden;border-radius:11px;border:1px solid var(--edo-border)}
.kit-choices button{display:flex;align-items:center;justify-content:space-between;width:100%;border:0;gap:8px;text-align:left;padding:10px 12px;background:transparent;color:var(--edo-text);font-size:13px;line-height:1.5;cursor:pointer}
.kit-choices button+button{border-top:1px solid var(--edo-border)}
.kit-choices svg{flex:none;color:var(--edo-muted)}
.kit-choices button:hover:not(:disabled){background:var(--edo-surface-soft)}
.kit-choices button:hover svg,.assistant-toolbar button:hover{color:var(--kit-ink)}
.kit-welcome p,.image-warning{margin:12px 0 0;color:var(--edo-muted);font-size:12px;line-height:1.55}
.assistant-message{margin:0 0 14px;overflow-wrap:anywhere;white-space:pre-wrap}
.assistant-message-role{display:flex;align-items:center;gap:6px;margin-bottom:4px;color:var(--edo-muted);font-size:12px}
.is-user .assistant-message-role{display:none}
.is-user .assistant-message-content{margin-left:auto;width:fit-content;max-width:94%;padding:8px 11px;border-radius:12px 12px 3px 12px;background:var(--edo-surface-soft)}
.assistant-tool-activity{color:var(--edo-muted);font-size:12px;margin:6px 0 10px}
.assistant-tool-activity>div,.assistant-action-head,.assistant-action-buttons{display:flex;align-items:center;gap:7px;margin:5px 0;flex-wrap:wrap}
.assistant-tool-activity svg{color:var(--kit-ink)}
.assistant-tool-activity .running{animation:kit-check 1.2s linear infinite}
@keyframes kit-check{to{transform:rotate(360deg)}}
.assistant-action{margin:8px 0 12px;padding:10px 12px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface-soft);overflow-wrap:anywhere}
.assistant-action-head .ant-tag{margin-left:auto}
.assistant-action p{white-space:pre-wrap;margin:7px 0}
.assistant-action-risk,.assistant-capability-hint,.assistant-capability p{color:var(--edo-muted);line-height:1.6}
.assistant-action-buttons{margin:10px 0 0}
.assistant-capability{padding:12px 0;border-bottom:1px solid var(--edo-border)}
.assistant-capability>div{display:flex;justify-content:space-between}
.kit-followups{display:flex;gap:7px;flex-wrap:wrap;padding:3px 14px}
.kit-followups button{border:1px solid var(--edo-border);background:transparent;color:var(--edo-text);border-radius:14px;font-size:12px;padding:4px 9px;cursor:pointer}
.kit-followups button:hover{color:var(--kit-ink);border-color:currentColor}
.assistant-composer{flex:none;padding:12px 14px 10px}
.kit-reference{display:flex;align-items:center;gap:6px;background:none;padding:6px 0;text-align:left;white-space:normal;color:var(--kit-ink);border:0;font:inherit;cursor:pointer}
.kit-reference svg{flex-shrink:0}
.kit-shortcuts{display:flex;align-items:center;gap:6px;flex-wrap:wrap;font-size:12px;margin-bottom:8px}
.kit-shortcuts button{display:inline-flex;align-items:center;gap:5px;background:var(--edo-surface-soft);color:var(--edo-text);border:0;border-radius:12px;padding:5px 9px;cursor:pointer}
.kit-shortcuts button:hover,.kit-shortcuts a{color:var(--kit-ink)}
.kit-input.kit-unavailable{align-items:center;color:var(--edo-muted);padding:11px 12px;line-height:1.5;font-size:13px}
.kit-unavailable svg{flex:none}
.assistant-composer .ant-alert,.image-warning{display:block;margin:0 0 8px}
.image-warning{padding-left:82px;min-height:50px}
.assistant-composer>small:last-child{display:block;text-align:center;color:var(--edo-muted);font-size:11px;margin-top:7px}
.kit-input{display:flex;align-items:flex-end;gap:6px;padding:6px;border:1px solid var(--edo-border);border-radius:14px}
.kit-input:focus-within{border-color:var(--kit-accent);box-shadow:0 0 0 3px color-mix(in srgb,var(--kit-accent) 10%,transparent)}
.kit-input textarea{display:block;flex:1;border:0;padding:6px 0;background:transparent;color:var(--edo-text);font:inherit;line-height:20px;resize:none;min-width:0;outline:none;max-height:108px;field-sizing:content}
.kit-input>button{width:32px;height:32px;display:grid;place-items:center;border-radius:50%;border:0;background:var(--kit-accent);color:white;cursor:pointer}
button:disabled{opacity:.48;cursor:not-allowed}
button:focus-visible{outline:2px solid var(--kit-accent);outline-offset:-2px}
@media(prefers-reduced-motion:reduce){.assistant-tool-activity .running{animation:none}}
</style>
