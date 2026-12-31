<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { Upload } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'

import client from '@/api/client'
import type { HostCapabilityKind, InfrastructureHost } from '@/api/infrastructure'
import { apiErrorMessage } from '@/api/resources'
import RuntimeBrandIcon from '@/components/RuntimeBrandIcon.vue'

interface KubernetesClusterOption {
  id: string
  name: string
  is_active: boolean
}

interface HostTestResult {
  test_token: string
  expires_at: string
  fingerprint: string
  architecture: 'amd64' | 'arm64'
  docker_version?: string
  kubernetes_version?: string
}

const props = withDefaults(defineProps<{
  open?: boolean
  host?: InfrastructureHost
  clusters?: KubernetesClusterOption[]
  canTest?: boolean
  canManageBandwidth?: boolean
  configureBandwidth?: boolean
}>(), {
  open: false,
  host: undefined,
  clusters: () => [],
  canTest: false,
  canManageBandwidth: false,
  configureBandwidth: false,
})

const emit = defineEmits<{
  saved: []
  'update:open': [value: boolean]
}>()

const formRef = ref<{ validate: () => Promise<void> }>()
const privateKeyFileInput = ref<HTMLInputElement>()
const readingPrivateKey = ref(false)
let privateKeyReadRevision = 0
const { t } = useI18n()
const form = reactive({
  name: '',
  address: '',
  ssh_port: 22,
  ssh_username: '',
  ssh_auth_type: 'private_key' as 'password' | 'private_key',
  password: '',
  private_key: '',
  passphrase: '',
  sudo_password: '',
  use_sudo: false,
  capability_kinds: ['ssh'] as HostCapabilityKind[],
  kubernetes_cluster_id: '',
})
const testing = ref(false)
const submitting = ref(false)
const tested = ref<HostTestResult>()
const hydrating = ref(false)
const replaceCredential = ref(false)
let requestController: AbortController | undefined

const editing = computed(() => Boolean(props.host))
const isLocal = computed(() => props.host?.mode === 'local')
// 普通编辑不触碰已存连接。只有显式修改时才发送带宽 SSH 字段。
type BandwidthAction = 'keep' | 'edit' | 'clear'
const bandwidthAction = ref<BandwidthAction>('keep')
const canConfigureBandwidth = computed(() => isLocal.value && !!props.host?.is_builtin && props.canTest && props.canManageBandwidth)
const needsTest = computed(() => !isLocal.value || bandwidthAction.value === 'edit')
const canSave = computed(() => isLocal.value ? bandwidthAction.value === 'keep' || canConfigureBandwidth.value : props.canTest)
const hasCredential = computed(() => editing.value && (isLocal.value ? !!props.host?.credential_configured : props.host?.credential_configured !== false))
const needsCredential = computed(() => !hasCredential.value || replaceCredential.value)
const targetNeedsCredential = computed(() => bandwidthAction.value === 'edit' && !needsCredential.value && (
  form.address.trim() !== props.host?.address || form.ssh_port !== props.host?.ssh_port || form.ssh_username.trim() !== props.host?.ssh_username
))
const hasKubernetes = computed(() => !isLocal.value && form.capability_kinds.includes('kubernetes'))

function localCapabilityOption(kind: 'docker' | 'local_exec') {
  return props.host?.capability_options?.find(item => item.kind === kind)
}

function localCapabilityDisabled(kind: 'docker' | 'local_exec') {
  const option = localCapabilityOption(kind)
  return (!option || !option.available) && !form.capability_kinds.includes(kind)
}

function localCapabilityHint(kind: 'docker' | 'local_exec') {
  const option = localCapabilityOption(kind)
  if (option?.available) {
    if (kind === 'docker' && option.version) return `已检测到 Docker ${option.version}`
    return kind === 'docker' ? '已检测到本地 Docker' : '当前运行方式支持直接终端执行'
  }
  return option?.reason || '等待后台检测'
}

watch(form, () => {
  if (!hydrating.value) {
    cancelPrivateKeyRead()
    invalidateTest()
  }
}, { deep: true, flush: 'sync' })

watch(replaceCredential, () => {
  if (hydrating.value) return
  if (!replaceCredential.value) {
    clearCredentials()
    form.ssh_auth_type = props.host?.ssh_auth_type === 'password' ? 'password' : 'private_key'
  } else invalidateTest()
}, { flush: 'sync' })

watch(() => form.ssh_auth_type, () => {
  if (!hydrating.value) clearCredentials()
}, { flush: 'sync' })

watch(() => form.use_sudo, enabled => {
  if (!hydrating.value && !enabled) form.sudo_password = ''
}, { flush: 'sync' })

watch(canSave, allowed => {
  if (!allowed) {
    clearCredentials()
    bandwidthAction.value = 'keep'
  }
}, { flush: 'sync' })

function sshFields(host?: InfrastructureHost) {
  return {
    address: host?.address ?? '',
    ssh_port: host?.ssh_port || 22,
    ssh_username: host?.ssh_username ?? '',
    ssh_auth_type: host?.ssh_auth_type === 'password' ? 'password' : 'private_key',
    password: '',
    private_key: '',
    passphrase: '',
    sudo_password: '',
    use_sudo: host?.use_sudo ?? Boolean(host?.capabilities.find(item => item.kind === 'docker')?.use_sudo),
  }
}

function changeBandwidthAction(action: BandwidthAction) {
  if (!canConfigureBandwidth.value || !props.open || testing.value || submitting.value || readingPrivateKey.value) return
  if (action === 'clear' && !hasCredential.value) return
  clearCredentials()
  replaceCredential.value = false
  Object.assign(form, sshFields(props.host))
  bandwidthAction.value = action
}

watch(() => [props.open, props.host, props.configureBandwidth] as const, ([open]) => {
  cancelPrivateKeyRead()
  invalidateTest()
  if (!open) {
    bandwidthAction.value = 'keep'
    clearCredentials()
    return
  }
  hydrating.value = true
  const host = props.host
  Object.assign(form, {
    name: host?.name ?? '',
    ...sshFields(host),
    capability_kinds: host
      ? host.capabilities.map(item => item.kind)
      : ['ssh'],
    kubernetes_cluster_id: host?.capabilities.find(item => item.kind === 'kubernetes')?.runtime_id ?? '',
  })
  bandwidthAction.value = canConfigureBandwidth.value && props.configureBandwidth ? 'edit' : 'keep'
  replaceCredential.value = false
  tested.value = undefined
  queueMicrotask(() => { hydrating.value = false })
}, { immediate: true, flush: 'sync' })

function invalidateTest() {
  requestController?.abort()
  requestController = undefined
  tested.value = undefined
  testing.value = false
  submitting.value = false
}

function clearCredentials() {
  cancelPrivateKeyRead()
  form.password = ''
  form.private_key = ''
  form.passphrase = ''
  form.sudo_password = ''
  invalidateTest()
}

function cancelPrivateKeyRead() {
  privateKeyReadRevision++
  readingPrivateKey.value = false
  if (privateKeyFileInput.value) privateKeyFileInput.value.value = ''
}

async function readPrivateKeyFile(file: File) {
  const allowed = () => props.open && canSave.value && needsTest.value && needsCredential.value &&
    form.ssh_auth_type === 'private_key' && !testing.value && !submitting.value
  if (!allowed()) return
  if (file.size === 0 || file.size > 64 * 1024) {
    message.error(t('hostForm.privateKeyFileSize'))
    return
  }
  cancelPrivateKeyRead()
  const revision = privateKeyReadRevision
  invalidateTest()
  readingPrivateKey.value = true
  try {
    const content = (await file.text()).trim()
    if (revision !== privateKeyReadRevision || !allowed()) return
    if (!/^-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----\r?\n/.test(content)) {
      message.error(t('hostForm.privateKeyFileFormat'))
      return
    }
    // 只填入当前表单，后端继续负责私钥解析、连接测试和加密保存。
    readingPrivateKey.value = false
    form.private_key = content
    message.success(t('hostForm.privateKeyLoaded'))
  } catch {
    if (revision === privateKeyReadRevision && allowed()) message.error(t('hostForm.privateKeyReadFailed'))
  } finally {
    if (revision === privateKeyReadRevision) readingPrivateKey.value = false
  }
}

async function importPrivateKey(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (file) await readPrivateKeyFile(file)
}

function currentRequest(controller: AbortController) {
  return requestController === controller && !controller.signal.aborted && props.open && canSave.value
}

function payload() {
  const base = {
    name: form.name.trim(),
    mode: isLocal.value ? 'local' : 'ssh',
    capability_kinds: isLocal.value
      ? form.capability_kinds.filter(kind => kind === 'docker' || kind === 'local_exec')
      : form.capability_kinds,
  }
  if (!needsTest.value) return bandwidthAction.value === 'clear' ? { ...base, bandwidth_ssh: false } : base
  const useSudo = form.use_sudo
  const ssh = needsCredential.value
    ? form.ssh_auth_type === 'password'
      ? { password: form.password, use_sudo: useSudo }
      : {
          private_key: form.private_key,
          passphrase: form.passphrase || undefined,
          use_sudo: useSudo,
          ...(useSudo && form.sudo_password ? { sudo_password: form.sudo_password } : {}),
        }
    : undefined
  return {
    ...base,
    ...(isLocal.value ? { bandwidth_ssh: true } : {}),
    address: form.address.trim(),
    ssh_port: form.ssh_port,
    ssh_username: form.ssh_username.trim(),
    ssh_auth_type: form.ssh_auth_type,
    ssh,
    use_sudo: useSudo,
    reuse_credential: !needsCredential.value,
    kubernetes_cluster_id: hasKubernetes.value ? form.kubernetes_cluster_id || undefined : undefined,
  }
}

async function validate() {
  await formRef.value?.validate()
  if (!isLocal.value && !form.capability_kinds.length) throw new Error('请选择至少一种主机能力')
  if (hasKubernetes.value && !form.kubernetes_cluster_id) throw new Error('请选择 Kubernetes 集群')
}

async function testConnection() {
  if (!props.open || !needsTest.value || targetNeedsCredential.value || testing.value || submitting.value || readingPrivateKey.value) return
  if (!canSave.value) {
    message.error('缺少主机连接测试权限')
    return
  }
  const controller = new AbortController()
  requestController = controller
  tested.value = undefined
  testing.value = true
  try {
    try {
      await validate()
    } catch (error) {
      if (currentRequest(controller) && error instanceof Error && ['请选择至少一种主机能力', '请选择 Kubernetes 集群'].includes(error.message)) message.error(error.message)
      return
    }
    if (!currentRequest(controller)) return
    const path = props.host ? `/hosts/${props.host.id}/test` : '/hosts/test'
    const response = await client.post<HostTestResult>(path, payload(), { timeout: 35_000, signal: controller.signal })
    if (!currentRequest(controller)) return
    tested.value = response.data
    message.success('主机连接正常')
  } catch (error) {
    if (currentRequest(controller)) message.error(apiErrorMessage(error))
  } finally {
    if (requestController === controller) {
      requestController = undefined
      testing.value = false
    }
  }
}

async function submit() {
  if (!props.open || targetNeedsCredential.value || testing.value || submitting.value || readingPrivateKey.value) return
  if (!canSave.value) {
    message.error('缺少主机连接测试权限')
    return
  }
  const controller = new AbortController()
  requestController = controller
  submitting.value = true
  try {
    try {
      await validate()
    } catch (error) {
      if (currentRequest(controller) && error instanceof Error && ['请选择至少一种主机能力', '请选择 Kubernetes 集群'].includes(error.message)) message.error(error.message)
      return
    }
    if (!currentRequest(controller)) return
    if (needsTest.value && !tested.value?.test_token) {
      message.error('请先测试主机连接与所选能力')
      return
    }
    const request = needsTest.value ? { ...payload(), test_token: tested.value?.test_token } : payload()
    const options = { timeout: 35_000, signal: controller.signal }
    if (editing.value && props.host) await client.put(`/hosts/${props.host.id}`, request, options)
    else await client.post('/hosts', request, options)
    if (!currentRequest(controller)) return
    message.success(editing.value ? '主机已更新' : '主机已添加')
    clearCredentials()
    emit('saved')
    emit('update:open', false)
  } catch (error) {
    if (currentRequest(controller)) {
      tested.value = undefined
      message.error(apiErrorMessage(error))
    }
  } finally {
    if (requestController === controller) {
      requestController = undefined
      submitting.value = false
    }
  }
}

function close() {
  if (testing.value || submitting.value) return
  clearCredentials()
  emit('update:open', false)
}

onBeforeUnmount(clearCredentials)
</script>

<template>
  <a-drawer
    :open="open"
    :title="isLocal ? '编辑本地主机' : editing ? '编辑主机' : '添加主机'"
    width="min(640px, 100vw)"
    :closable="!testing && !submitting"
    :mask-closable="!testing && !submitting"
    :keyboard="!testing && !submitting"
    @close="close"
  >
    <a-form ref="formRef" :model="form" layout="vertical" :disabled="testing || submitting || readingPrivateKey">
      <div class="form-grid" :class="{ local: isLocal }">
        <h3 class="edo-drawer-section-heading">基础信息</h3>
        <a-form-item :class="{ 'span-2': isLocal }" label="主机名称" name="name" :rules="[{ required: true, whitespace: true, message: '请输入主机名称' }]">
          <a-input v-model:value="form.name" placeholder="例如：上海构建节点 01" />
        </a-form-item>

        <a-form-item v-if="isLocal" class="span-2" label="本地的主机能力">
          <a-checkbox-group v-model:value="form.capability_kinds" class="capability-grid local-capabilities">
            <a-checkbox
              value="docker"
              class="capability-option"
              :class="{ unavailable: localCapabilityOption('docker')?.available !== true }"
              :disabled="localCapabilityDisabled('docker')"
              :title="localCapabilityHint('docker')"
            >
              <span class="capability-brand docker"><RuntimeBrandIcon kind="docker" /></span>
              <span><strong>本地 Docker</strong><small>{{ localCapabilityHint('docker') }}</small></span>
            </a-checkbox>
            <a-checkbox
              value="local_exec"
              class="capability-option"
              :class="{ unavailable: localCapabilityOption('local_exec')?.available !== true }"
              :disabled="localCapabilityDisabled('local_exec')"
              :title="localCapabilityHint('local_exec')"
            >
              <span class="capability-brand local_exec"><RuntimeBrandIcon kind="local_exec" /></span>
              <span><strong>直接终端执行</strong><small>{{ localCapabilityHint('local_exec') }}</small></span>
            </a-checkbox>
          </a-checkbox-group>
          <div class="field-hint">按当前 EDO 运行环境检测可用能力。</div>
        </a-form-item>

        <template v-if="canConfigureBandwidth">
          <h3 class="edo-drawer-section-heading ssh-heading">
            {{ t('hostBandwidth.sshTitle') }}
            <span class="edo-tag" :data-tone="bandwidthAction === 'clear' ? 'warning' : hasCredential ? 'success' : undefined">
              {{ t(bandwidthAction === 'clear' ? 'hostBandwidth.sshClearing' : hasCredential ? 'hostBandwidth.sshConfigured' : 'hostBandwidth.sshUnconfigured') }}
            </span>
          </h3>
          <div class="span-2 ssh-settings">
            <span class="field-hint" :class="{ clearing: bandwidthAction === 'clear' }">
              {{ t(bandwidthAction === 'clear' ? 'hostBandwidth.sshClearHint' : 'hostBandwidth.sshHint') }}
            </span>
            <div class="ssh-actions">
              <template v-if="bandwidthAction === 'keep'">
                <a-button v-if="hasCredential" size="small" danger @click="changeBandwidthAction('clear')">{{ t('hostBandwidth.clearSSH') }}</a-button>
                <a-button size="small" @click="changeBandwidthAction('edit')">{{ t(hasCredential ? 'hostBandwidth.editSSH' : 'hostBandwidth.configureSSH') }}</a-button>
              </template>
              <a-button v-else size="small" @click="changeBandwidthAction('keep')">{{ t('hostBandwidth.cancelSSH') }}</a-button>
            </div>
          </div>
        </template>

        <template v-if="needsTest">
          <h3 v-if="!isLocal" class="edo-drawer-section-heading">连接设置</h3>
          <a-form-item label="SSH 用户名" name="ssh_username" :rules="[{ required: true, whitespace: true, message: '请输入 SSH 用户名' }]">
            <a-input v-model:value="form.ssh_username" autocomplete="username" placeholder="例如：ubuntu" />
          </a-form-item>
          <a-form-item label="主机地址" name="address" :rules="[{ required: true, whitespace: true, message: '请输入 IP 地址或域名' }]">
            <a-input v-model:value="form.address" placeholder="IP 地址或域名" />
          </a-form-item>
          <a-form-item label="SSH 端口" name="ssh_port" :rules="[{ required: true, type: 'number', min: 1, max: 65535, message: '端口范围为 1–65535' }]">
            <a-input-number v-model:value="form.ssh_port" :min="1" :max="65535" />
          </a-form-item>

          <a-form-item v-if="!isLocal" class="span-2" label="主机能力" required>
            <a-checkbox-group v-model:value="form.capability_kinds" class="capability-grid">
              <a-checkbox value="ssh" class="capability-option">
                <span class="capability-brand ssh"><RuntimeBrandIcon kind="ssh" /></span>
                <span><strong>SSH 命令部署</strong><small>执行部署脚本</small></span>
              </a-checkbox>
              <a-checkbox value="docker" class="capability-option">
                <span class="capability-brand docker"><RuntimeBrandIcon kind="docker" /></span>
                <span><strong>Docker</strong><small>容器运行、日志与终端</small></span>
              </a-checkbox>
              <a-checkbox value="kubernetes" class="capability-option">
                <span class="capability-brand kubernetes"><RuntimeBrandIcon kind="kubernetes" /></span>
                <span><strong>Kubernetes</strong><small>关联已有集群</small></span>
              </a-checkbox>
            </a-checkbox-group>
          </a-form-item>

          <a-form-item v-if="hasKubernetes" class="span-2" label="关联 Kubernetes 集群" required>
            <div style="display:flex;gap:8px">
              <a-select
                v-model:value="form.kubernetes_cluster_id"
                style="min-width:0;flex:1"
                placeholder="选择已有集群"
                :options="clusters.filter(item => item.is_active).map(item => ({ value: item.id, label: item.name }))"
              />
            </div>
            <div class="field-hint">测试时核对主机与集群节点信息，不匹配无法关联。</div>
          </a-form-item>

          <a-form-item v-if="hasCredential" class="span-2">
            <div class="credential-toggle">
              <strong>SSH 凭据</strong>
              <a-switch v-model:checked="replaceCredential" checked-children="更换" un-checked-children="保留" />
            </div>
            <div v-if="targetNeedsCredential" role="alert" class="field-hint credential-error">{{ t('hostBandwidth.replaceHint') }}</div>
          </a-form-item>

          <template v-if="needsCredential">
            <h3 class="edo-drawer-section-heading">登录凭据</h3>
            <a-form-item class="span-2" label="认证方式" name="ssh_auth_type">
              <a-radio-group v-model:value="form.ssh_auth_type" button-style="solid">
                <a-radio-button value="private_key">SSH 私钥</a-radio-button>
                <a-radio-button value="password">密码</a-radio-button>
              </a-radio-group>
            </a-form-item>
            <a-form-item
              v-if="form.ssh_auth_type === 'password'"
              class="span-2"
              label="SSH 密码"
              name="password"
              :rules="[{ required: true, message: '请输入 SSH 密码' }]"
            >
              <a-input-password v-model:value="form.password" autocomplete="new-password" placeholder="密码只会加密保存" />
            </a-form-item>
            <template v-else>
              <a-form-item class="span-2 private-key-item" name="private_key" :rules="[{ required: true, whitespace: true, message: t('hostForm.privateKeyRequired') }]">
                <template #label><div class="private-key-label"><span>SSH 私钥</span><a-button class="private-key-upload-button" :loading="readingPrivateKey" :disabled="testing || submitting || !canTest" @click="privateKeyFileInput?.click()"><Upload :size="14" aria-hidden="true" />{{ t('hostForm.uploadPrivateKey') }}</a-button></div></template>
                <input ref="privateKeyFileInput" type="file" hidden :aria-label="t('hostForm.privateKeyFileLabel')" @change="importPrivateKey" />
                <a-textarea v-model:value="form.private_key" :rows="8" spellcheck="false" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" />
              </a-form-item>
              <a-form-item class="span-2" label="私钥口令（可选）" name="passphrase">
                <a-input-password v-model:value="form.passphrase" autocomplete="new-password" placeholder="私钥未加密时留空" />
              </a-form-item>
            </template>
          </template>
          <a-form-item class="span-2 sudo-toggle" name="use_sudo">
            <a-checkbox v-model:checked="form.use_sudo">{{ isLocal ? t('hostBandwidth.useSudo') : t('hostForm.installUseSudo') }}</a-checkbox>
            <div class="field-hint">{{ isLocal ? t('hostBandwidth.sudoHint') : t('hostForm.installSudoHint') }}</div>
          </a-form-item>
          <a-form-item
            v-if="needsCredential && form.ssh_auth_type === 'private_key' && form.use_sudo"
            class="span-2"
            :label="t('hostForm.sudoPassword')"
            name="sudo_password"
          >
            <a-input-password v-model:value="form.sudo_password" :maxlength="4096" autocomplete="new-password" :placeholder="t('hostForm.sudoPasswordPlaceholder')" />
          </a-form-item>
        </template>
      </div>
    </a-form>

    <a-alert
      v-if="needsTest && tested"
      class="test-result"
      type="success"
      show-icon
      message="主机连接正常"
    >
      <template #description>
        <div class="test-details">
          <span v-if="tested.docker_version">Docker {{ tested.docker_version }}</span>
          <span v-if="tested.kubernetes_version">Kubernetes {{ tested.kubernetes_version }}</span>
          <span>架构 {{ tested.architecture.toUpperCase() }}</span>
          <code>{{ tested.fingerprint }}</code>
        </div>
      </template>
    </a-alert>
    <a-alert
      v-else-if="needsTest && canTest"
      class="test-result"
      type="info"
      show-icon
      message="保存前请测试连接。"
    />
    <a-alert
      v-else-if="!isLocal"
      type="warning"
      show-icon
      message="远程主机保存前需要主机连接测试权限。"
    />

    <template #footer>
      <div class="drawer-actions">
        <a-button @click="close">取消</a-button>
        <a-button v-if="needsTest && canTest" :loading="testing" :disabled="submitting || readingPrivateKey || targetNeedsCredential" @click="testConnection">测试连接</a-button>
        <a-button type="primary" :loading="submitting" :danger="bandwidthAction === 'clear'" :disabled="testing || readingPrivateKey || targetNeedsCredential || !canSave || (needsTest && !tested?.test_token)" @click="submit">保存主机</a-button>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.form-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:0 16px}.span-2{grid-column:1/-1}.form-grid :deep(.ant-input-number){width:100%}.capability-grid{display:grid;width:100%;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}.capability-grid.local-capabilities{grid-template-columns:repeat(2,minmax(0,1fr))}.capability-option{display:flex;min-height:82px;align-items:center;padding:10px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface-soft)}.capability-option:has(.ant-checkbox-checked){border-color:color-mix(in srgb,var(--edo-primary) 55%,var(--edo-border));background:var(--edo-primary-soft)}.capability-option :deep(.ant-checkbox){align-self:center}.capability-option>span:last-child{display:flex;align-items:center;gap:8px}.capability-option strong,.capability-option small{display:block}.capability-option small{margin-top:2px;color:var(--edo-muted);font-size:11px;line-height:1.4}.capability-brand{display:grid;width:34px;height:34px;flex:0 0 34px;place-items:center;border-radius:9px;background:var(--edo-surface)}.capability-brand :deep(svg){width:21px;height:21px}.capability-brand.ssh,.capability-brand.local_exec{color:var(--edo-muted)}.capability-brand.docker{color:#2496ed}.capability-brand.kubernetes{color:#326ce5}.credential-toggle{display:flex;align-items:center;justify-content:space-between;padding:12px 14px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface-soft)}.field-hint{margin-top:6px;color:var(--edo-muted);font-size:12px}.test-result{margin-top:8px}.test-details{display:flex;flex-wrap:wrap;gap:8px 14px}.test-details code{width:100%;overflow-wrap:anywhere;color:var(--edo-muted)}.drawer-actions{display:flex;justify-content:flex-end;gap:8px}@media(max-width:640px){.form-grid,.capability-grid,.capability-grid.local-capabilities{grid-template-columns:1fr}.span-2{grid-column:auto}}
.capability-option.unavailable{opacity:.58}
.ssh-heading, .ssh-settings, .ssh-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.ssh-settings { margin-bottom: 16px; gap: 12px; }
.ssh-settings .field-hint { flex: 1 1 240px; margin: 0; overflow-wrap: anywhere; }
.ssh-settings .clearing, .credential-error { color: var(--edo-button-danger-text); }
.ssh-actions { margin-inline-start: auto; }
.private-key-label{display:flex;align-items:center;justify-content:space-between;width:100%;gap:12px}.private-key-item :deep(.ant-form-item-label>label){width:100%}@media(pointer:coarse){.private-key-upload-button{min-height:44px}}
</style>
