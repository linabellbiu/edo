<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onDeactivated, onMounted, reactive, ref, watch, type ShallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Bot, Eye, EyeOff, RefreshCw } from 'lucide-vue-next'
import { getAssistantSettings, revealAssistantKey, saveAssistantSettings, testAssistantSettings, type AssistantSettings, type AssistantSettingsInput } from '@/api/assistant'
import { apiErrorMessage } from '@/api/resources'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n(), auth = useAuthStore()
const settings = ref<AssistantSettings | null>(null), loading = ref(false), saving = ref(false), testing = ref(false), error = ref(''), testResult = ref('')
const form = reactive({ enabled: false, base_url: '', model: '', api_key: '', clear_api_key: false, max_steps: 8, timeout_seconds: 60 })
const canRead = computed(() => auth.canAny(['config.read'])), canUpdate = computed(() => auth.canAny(['config.update']))
const hasKey = computed(() => !form.clear_api_key && (Boolean(form.api_key.trim()) || Boolean(settings.value?.has_api_key)))
const busy = computed(() => loading.value || saving.value || testing.value)
const root = ref<HTMLElement>()
const modelForm = inject<ShallowRef<HTMLElement | undefined>>('edo.kit.modelForm')
watch([root, canRead, canUpdate, () => !!settings.value], ([element, read, update, ready], _, cleanup) => {
  if (!modelForm || !element || !read || !update || !ready) return
  modelForm.value = element
  cleanup(() => { if (modelForm.value === element) modelForm.value = undefined })
}, { flush: 'post' })
let controller: AbortController | undefined, revision = 0, disposed = false

// 明文只用于临时查看，不能回填到修改、保存或测试连接的表单中。
const revealedKey = ref(''), revealing = ref(false), replacingKey = ref(false)
const canReveal = computed(() => canRead.value && canUpdate.value && auth.canAny(['assistant.api_key.read']))
const showSavedKey = computed(() => settings.value?.has_api_key && !replacingKey.value)
const keyAction = computed(() => t(revealedKey.value ? 'assistant.hideKey' : 'assistant.revealKey'))
let keyRequest: AbortController | undefined, hideTimer: ReturnType<typeof setTimeout> | undefined

function hideKey() {
  keyRequest?.abort()
  keyRequest = undefined
  clearTimeout(hideTimer)
  revealedKey.value = ''
  revealing.value = false
}
function setReplacingKey(replace: boolean) {
  hideKey()
  replacingKey.value = replace
  form.api_key = ''
  testResult.value = ''
}
async function toggleKey() {
  if (revealedKey.value) return hideKey()
  if (disposed || busy.value || revealing.value || !canReveal.value || !showSavedKey.value || form.clear_api_key || !settings.value) return
  const request = new AbortController()
  keyRequest = request
  revealing.value = true
  error.value = ''
  try {
    const value = await revealAssistantKey(settings.value.version, request.signal)
    if (request.signal.aborted || !canReveal.value) return
    revealedKey.value = value
    hideTimer = setTimeout(hideKey, 30_000)
  } catch (cause) {
    if (!request.signal.aborted) error.value = apiErrorMessage(cause) || t('assistant.revealFailed')
  } finally {
    if (keyRequest === request) { keyRequest = undefined; revealing.value = false }
  }
}
function hideWhenInactive() {
  if (document.visibilityState !== 'visible') hideKey()
}
watch([canReveal, busy, () => settings.value?.version, () => form.base_url, () => form.clear_api_key], hideKey, { flush: 'sync' })
watch([() => auth.user?.id, canRead, canUpdate], () => setReplacingKey(false), { flush: 'sync' })

function payload(): AssistantSettingsInput {
  return {
    enabled: form.enabled, base_url: form.base_url.trim(), model: form.model.trim(),
    max_steps: form.max_steps, timeout_seconds: form.timeout_seconds, expected_version: settings.value?.version ?? 0,
    ...(form.clear_api_key ? { clear_api_key: true } : form.api_key.trim() ? { api_key: form.api_key.trim() } : {}),
  }
}
function validate(requireModel = form.enabled) {
  if (!form.base_url.trim() || (requireModel && !form.model.trim())) { error.value = t('assistant.required'); return false }
  try {
    const url = new URL(form.base_url.trim())
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) throw new Error()
  } catch { error.value = t('assistant.invalidURL'); return false }
  return true
}
async function load() {
  if (!canRead.value || busy.value) return
  controller?.abort()
  const request = ++revision
  controller = new AbortController()
  loading.value = true; error.value = ''; testResult.value = ''
  try {
    const result = await getAssistantSettings(controller.signal)
    if (disposed || request !== revision) return
    settings.value = result
    replacingKey.value = false
    Object.assign(form, { enabled: result.enabled, base_url: result.base_url, model: result.model, max_steps: result.max_steps, timeout_seconds: result.timeout_seconds, api_key: '', clear_api_key: false })
  } catch (cause) { if (!disposed && request === revision) error.value = apiErrorMessage(cause) || t('assistant.loadFailed') }
  finally { if (!disposed && request === revision) loading.value = false }
}
async function save() {
  if (!canUpdate.value || busy.value || !settings.value || !validate()) return
  const request = ++revision
  controller = new AbortController()
  saving.value = true; error.value = ''; testResult.value = ''
  try {
    const result = await saveAssistantSettings(payload(), controller.signal)
    if (disposed || request !== revision) return
    settings.value = result; form.api_key = ''; form.clear_api_key = false; replacingKey.value = false
    window.dispatchEvent(new Event('edo:assistant-settings-changed'))
    message.success(t('assistant.saved'))
  } catch (cause) { if (!disposed && request === revision) error.value = apiErrorMessage(cause) || t('assistant.saveFailed') }
  finally { if (!disposed && request === revision) saving.value = false }
}
async function testConnection() {
  if (!canUpdate.value || busy.value || !settings.value || !hasKey.value || !validate(true)) return
  const request = ++revision
  controller = new AbortController()
  testing.value = true; error.value = ''; testResult.value = ''
  try {
    const result = await testAssistantSettings(payload(), controller.signal)
    if (disposed || request !== revision) return
    if (result.success) testResult.value = result.message
    else error.value = result.message || t('assistant.testFailed')
  } catch (cause) { if (!disposed && request === revision) error.value = apiErrorMessage(cause) || t('assistant.testFailed') }
  finally { if (!disposed && request === revision) testing.value = false }
}
onMounted(() => {
  document.addEventListener('visibilitychange', hideWhenInactive)
  window.addEventListener('pagehide', hideKey)
  void load()
})
onDeactivated(hideKey)
onBeforeUnmount(() => {
  disposed = true; revision++; controller?.abort(); form.api_key = ''
  document.removeEventListener('visibilitychange', hideWhenInactive)
  window.removeEventListener('pagehide', hideKey)
  hideKey()
})
</script>

<template>
  <article ref="root" v-if="canRead" class="assistant-settings vben-card">
    <header><Bot :size="22" /><div><h3>{{ t('assistant.modelSettings') }}</h3><p>{{ t('assistant.settingsHint') }}</p></div><a-button :disabled="busy" :aria-label="t('assistant.refresh')" @click="load"><RefreshCw :size="15" /></a-button></header>
    <a-alert type="warning" :message="t('assistant.developmentNotice')" show-icon />
    <a-alert v-if="error" type="error" :message="error" show-icon />
    <a-alert v-if="testResult" type="success" :message="testResult" show-icon />
    <a-spin :spinning="loading">
      <a-form :model="form" layout="vertical" :disabled="!canUpdate || busy || !settings" @finish="save">
        <a-form-item data-kit-model="Enable" :label="t('assistant.enabled')" :extra="t('assistant.enabledHint')"><a-switch v-model:checked="form.enabled" :aria-label="t('assistant.enabled')" /></a-form-item>
        <a-form-item data-kit-model="URL" :label="t('assistant.baseURL')" required :extra="t('assistant.baseURLHint')"><a-input v-model:value="form.base_url" autocomplete="off" placeholder="https://example.com/v1" @change="testResult = ''" /></a-form-item>
        <a-form-item data-kit-model="Model" :label="t('assistant.model')" :required="form.enabled"><a-input v-model:value="form.model" autocomplete="off" placeholder="model-name" @change="testResult = ''" /></a-form-item>
        <a-form-item data-kit-model="Key" :label="t('assistant.apiKey')" :extra="revealedKey ? t('assistant.keyVisible') : replacingKey ? t('assistant.keyHint') : ''">
          <div class="assistant-key">
            <template v-if="showSavedKey">
              <div class="assistant-key-value" @keydown.esc="hideKey">
                <code v-if="revealedKey" dir="ltr">{{ revealedKey }}</code>
                <span v-else class="assistant-key-mask"><span aria-hidden="true">••••••••••••</span>{{ t('assistant.keySaved') }}</span>
                <a-button v-if="canReveal" type="text" size="small" :class="{ 'is-busy': revealing }"
                  :aria-busy="revealing" :disabled="busy || revealing || form.clear_api_key"
                  :aria-label="keyAction" :title="keyAction" :aria-pressed="Boolean(revealedKey)" @click="toggleKey">
                  <EyeOff v-if="revealedKey" :size="16" /><Eye v-else :size="16" />
                </a-button>
              </div>
              <a-button v-if="canUpdate" :disabled="form.clear_api_key || busy" @click="setReplacingKey(true)">{{ t('assistant.replaceKey') }}</a-button>
            </template>
            <template v-else>
              <a-input-password v-model:value="form.api_key" :visibility-toggle="!!form.api_key" :disabled="form.clear_api_key || !canUpdate || busy"
                :placeholder="t(replacingKey ? 'assistant.newKey' : 'assistant.keyEmpty')" autocomplete="new-password" @change="testResult = ''" />
              <a-button v-if="replacingKey" :disabled="busy" @click="setReplacingKey(false)">{{ t('assistant.cancel') }}</a-button>
            </template>
          </div>
        </a-form-item>
        <a-form-item v-if="settings?.has_api_key && canUpdate && !replacingKey" :extra="form.clear_api_key ? t('assistant.clearKeyHint') : ''"><a-checkbox v-model:checked="form.clear_api_key" @change="form.api_key = ''; testResult = ''">{{ t('assistant.clearKey') }}</a-checkbox></a-form-item>
        <div class="assistant-setting-limits">
          <a-form-item>
            <template #label>
              <span>{{ t('assistant.maxSteps') }}<DeploymentFieldHelp :label="t('assistant.maxStepsHelp')" :text="t('assistant.maxStepsHint')" /></span>
            </template>
            <a-input-number v-model:value="form.max_steps" :aria-label="t('assistant.maxSteps')" :min="1" :max="20" :precision="0" />
          </a-form-item>
          <a-form-item :label="t('assistant.timeout')"><a-input-number v-model:value="form.timeout_seconds" :min="10" :max="180" :precision="0" /></a-form-item>
        </div>
        <a-alert v-if="!hasKey" :type="form.enabled?'warning':'info'" :message="t('assistant.unconfigured')" :description="t('assistant.setupHint')" show-icon />
        <div v-if="canUpdate" class="assistant-setting-actions"><a-button data-kit-model="Save" type="primary" html-type="submit" :loading="saving" :disabled="busy || !settings">{{ t('assistant.save') }}</a-button><a-button data-kit-model="Test" :loading="testing" :disabled="busy || !settings || !hasKey" @click="testConnection">{{ t('assistant.test') }}</a-button></div>
      </a-form>
    </a-spin>
  </article>
</template>

<style scoped>
.assistant-key,.assistant-key-value,.assistant-key-mask{display:flex;align-items:center;gap:8px;min-width:0}
.assistant-key-value{flex:1;min-height:32px;padding:3px 6px 3px 11px;border:1px solid var(--edo-border);border-radius:6px;justify-content:space-between}
.assistant-key-value code{min-width:0;overflow-wrap:anywhere;user-select:text}
.assistant-key-mask{color:var(--edo-muted);font-size:12px;flex-wrap:wrap;gap:0 10px}
.assistant-key-mask>span{color:var(--edo-text);letter-spacing:1px;user-select:none}
.assistant-key :deep(.ant-input-affix-wrapper){flex:1;min-width:0}
.assistant-key :deep(.ant-btn){flex-shrink:0}
.assistant-settings{max-width:900px;padding:22px;color:var(--edo-text)}header{display:flex;align-items:flex-start;gap:12px;margin-bottom:20px}header>svg{color:var(--edo-primary);margin-top:2px;flex-shrink:0}header>div{flex:1}h3{margin:0 0 6px;font-size:16px}p{margin:0;color:var(--edo-muted)}.assistant-settings>.ant-alert{margin-bottom:16px}.assistant-setting-limits{display:grid;grid-template-columns:1fr 1fr;gap:16px}.assistant-setting-actions{display:flex;gap:10px;margin-top:20px}.assistant-settings :deep(.ant-input-number){width:100%}@media(max-width:600px){.assistant-settings{padding:16px}.assistant-setting-limits{grid-template-columns:1fr;gap:0}}
</style>
