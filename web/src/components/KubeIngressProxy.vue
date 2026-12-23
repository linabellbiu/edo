<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import type { KubeObject } from '@/api/kubernetes'
import { useAuthStore } from '@/stores/auth'
import KubeEditorSelect from './KubeEditorSelect.vue'

const props = defineProps<{ object: KubeObject; cluster: string; active: boolean }>()
const emit = defineEmits<{ remove: []; saved: [] }>()
const auth = useAuthStore()
const allowed = (permission: string) => auth.canAny([permission])
const canPreview = computed(() => ['application.read', 'pipeline_run.read', 'repository.read', 'deployment.read', 'kubernetes.workload.read'].every(allowed))
const meta = computed(() => props.object.metadata)
const annotations = computed(() => meta.value.annotations ?? {})
const preview = computed(() => meta.value.labels?.['edo.io/pr-preview'] === 'true')
const existing = computed(() => props.object.kind === 'Ingress' && meta.value.labels?.['edo.io/domain-proxy'] === 'true')
const ports = computed(() => (props.object.spec?.ports ?? []).filter((port: KubeObject) => (port.protocol ?? 'TCP') === 'TCP')
  .map((port: KubeObject) => ({ label: port.port + (port.name ? ' (' + port.name + ')' : ''), value: port.port, name: port.name })))
const canCreate = computed(() => props.object.kind === 'Service' && props.object.spec?.type !== 'ExternalName' && ports.value.length > 0 && allowed('kubernetes.network.create'))
const form = reactive({ host: '', class: '', port: ports.value[0]?.value as number | undefined, issuer_kind: '', issuer: '', preview: false })
const options = [{ label: 'HTTP', value: '' }, { label: 'HTTPS (Issuer)', value: 'Issuer' }, { label: 'HTTPS (ClusterIssuer)', value: 'ClusterIssuer' }]
const open = ref(false)
const busy = ref('')
const error = ref('')
interface Preview { number: number; commit: string; deployment_id: string; repository_id: string; application_id: string }
interface Result { name: string; host: string; certificate?: string; controller: string; preview?: Preview; confirmation?: string; uid?: string }
const checked = ref<Result>()
const certificate = ref('')
const prState = ref('')
const prStates: Record<string, string> = { open: 'PR 开放，提交一致', changed: 'PR 已更新，当前预览对应旧提交', merged: 'PR 已合并', missing: 'PR 不在开放列表', closed: 'PR 已关闭' }
const host = computed(() => props.object.spec?.rules?.[0]?.host)
const tls = computed(() => props.object.spec?.tls?.[0]?.secretName)
const address = computed(() => props.object.status?.loadBalancer?.ingress?.map((item: KubeObject) => item.ip || item.hostname).filter(Boolean).join('、'))
const input = computed(() => ({
  ...form, issuer: form.issuer_kind ? form.issuer.trim() : '', class: form.class.trim(), host: form.host.trim().toLowerCase(),
  cluster: props.cluster, namespace: meta.value.namespace, service: meta.value.name, uid: meta.value.uid, resource_version: meta.value.resourceVersion,
}))
const valid = computed(() => input.value.host && input.value.class && input.value.port && (!input.value.issuer_kind || input.value.issuer) && (!form.preview || canPreview.value))
let controller: AbortController | undefined
function reset() {
  controller?.abort()
  controller = undefined
  busy.value = error.value = certificate.value = prState.value = ''
  checked.value = undefined
}
watch(() => JSON.stringify([input.value, auth.user?.id, auth.user?.project_id, auth.authorizationReady, props.active]), reset, { flush: 'sync' })
onBeforeUnmount(reset)

async function request(action: string, work: (signal: AbortSignal) => Promise<() => void>) {
  if (busy.value || !props.active || !auth.authorizationReady) return
  const current = new AbortController()
  controller = current
  busy.value = action
  error.value = ''
  try {
    const accept = await work(current.signal)
    if (!current.signal.aborted) accept()
  } catch (cause) {
    if (current.signal.aborted) return
    error.value = apiErrorMessage(cause)
    if (action === 'save') checked.value = undefined
  } finally {
    if (controller === current) {
      controller = undefined
      busy.value = ''
    }
  }
}
function submit(save: boolean) {
  if (!canCreate.value || !valid.value || save && !checked.value?.confirmation) return
  void request(save ? 'save' : 'check', async signal => {
    const { data } = await client.post<Result>('/deployments/ingress-proxies' + (save ? '' : '/validate'),
      { ...input.value, confirmation: save ? checked.value?.confirmation : '' }, { signal, timeout: 45_000 })
    return () => {
      checked.value = data
      if (save) {
        message.success('已创建代理规则')
        emit('saved')
      }
    }
  })
}
function checkCertificate() {
  certificate.value = ''
  void request('certificate', async signal => {
    const { data } = await client.get<{state: string}>(`/kubernetes/clusters/${encodeURIComponent(props.cluster)}/ingresses/${encodeURIComponent(meta.value.name)}/certificate`,
      { signal, params: { namespace: meta.value.namespace, uid: meta.value.uid } })
    return () => { certificate.value = data.state === 'ready' ? '证书已就绪' : '证书尚未就绪' }
  })
}
function checkPR() {
  const a = annotations.value
  const id = a['edo.io/deployment-id']
  if (!canPreview.value || !id || a['edo.io/project-id'] !== auth.user?.project_id) return
  prState.value = ''
  void request('pr', async signal => {
    const { data } = await client.get<{ state: string; source: Preview }>('/deployments/ingress-proxies/preview/' + encodeURIComponent(id), { signal, timeout: 35_000 })
    const source = data.source
    const matches = source.deployment_id === id && source.repository_id === a['edo.io/repository-id'] && source.application_id === a['edo.io/application-id'] &&
      source.commit === a['edo.io/pr-commit'] && (!source.number || String(source.number) === a['edo.io/pr-number'])
    return () => { prState.value = matches && prStates[data.state] ? prStates[data.state] : '来源与预览标记不一致' }
  })
}
</script>

<template>
  <section v-if="canCreate || existing" class="resource-detail-section ingress-proxy">
    <template v-if="canCreate">
      <a-button size="small" :disabled="!!busy" :aria-expanded="open" @click="open = !open">{{ open ? '收起域名代理' : '配置域名代理' }}</a-button>
      <a-form v-if="open" layout="vertical" :disabled="!!busy" @submit.prevent>
        <div class="proxy-fields">
          <a-form-item label="入口类"><a-input v-model:value="form.class" aria-label="入口类" placeholder="NGINX 或 APISIX 的 IngressClass 名称" /></a-form-item>
          <a-form-item label="服务端口"><KubeEditorSelect v-model:value="form.port" aria-label="服务端口" :active="active" :options="ports"><template #option="{ value, name }"><span class="edo-meta">{{ value }}<span v-if="name" class="edo-tag">{{ name }}</span></span></template></KubeEditorSelect></a-form-item>
          <a-form-item :label="form.preview ? '预览根域名' : '域名'"><a-input v-model:value="form.host" aria-label="域名" placeholder="仅填写域名" /></a-form-item>
          <a-form-item label="访问方式"><KubeEditorSelect v-model:value="form.issuer_kind" aria-label="访问方式" :active="active" :options="options"><template #option="{ value }"><span class="edo-meta">{{ value ? 'HTTPS' : 'HTTP' }}<span v-if="value" class="edo-tag">{{ value }}</span></span></template></KubeEditorSelect></a-form-item>
          <a-form-item v-if="form.issuer_kind" label="签发机构名称"><a-input v-model:value="form.issuer" aria-label="签发机构名称" placeholder="现有 cert-manager 签发机构" /></a-form-item>
        </div>
        <a-checkbox v-if="canPreview && annotations['edo.io/target-id']" v-model:checked="form.preview">为当前 PR 创建预览域名</a-checkbox>
        <p v-if="form.preview">仅用于 PR 专用服务。域名前缀为 pr-编号，服务删除时自动回收入口。服务更新后流量随服务变化，PR 关闭后可在 Ingress 中核对并关闭预览。</p>
        <p v-if="form.issuer_kind">请将域名解析到入口控制器。证书由集群中的 cert-manager 自动签发和续期。</p>
        <div v-if="checked" class="review">
          <b class="edo-meta"><span class="edo-tag" data-tone="success">{{ checked.uid ? '已创建' : '检查通过' }}</span>{{ checked.name }}</b>
          <span>{{ checked.certificate ? 'https' : 'http' }}://{{ checked.host }}/ → {{ meta.namespace }}/{{ meta.name }}:{{ form.port }}</span>
          <span class="edo-meta"><span class="edo-tag">{{ checked.controller }}</span>{{ checked.certificate }}</span>
          <span v-if="checked.preview" class="edo-meta"><span class="edo-tag">PR #{{ checked.preview.number }}</span><code>{{ checked.preview.commit }}</code></span>
        </div>
        <div class="proxy-actions">
          <a-button v-if="checked?.confirmation" type="primary" :loading="busy === 'save'" @click="submit(true)">确认创建</a-button>
          <a-button v-else-if="!checked?.uid" :loading="busy === 'check'" :disabled="!valid || !!busy" @click="submit(false)">检查配置</a-button>
          <a-button v-else @click="checked = undefined">继续配置</a-button>
        </div>
      </a-form>
    </template>
    <template v-else-if="existing">
      <h4>{{ preview ? 'PR 预览' : '域名代理' }}</h4>
      <div class="review">
        <span class="edo-meta">{{ tls ? 'https' : 'http' }}://{{ host }}/<span class="edo-tag">{{ address || '尚未分配入口地址' }}</span></span>
        <span v-if="preview" class="edo-meta"><span class="edo-tag">PR #{{ annotations['edo.io/pr-number'] }}</span><code>{{ annotations['edo.io/pr-commit'] }}</code></span>
      </div>
      <div class="proxy-actions">
        <a-button v-if="tls" size="small" :disabled="!!busy" :loading="busy === 'certificate'" @click="checkCertificate">检查证书</a-button>
        <span v-if="certificate">{{ certificate }}</span>
        <a-button v-if="preview && canPreview && annotations['edo.io/project-id'] === auth.user?.project_id" size="small" :disabled="!!busy" :loading="busy === 'pr'" @click="checkPR">核对 PR</a-button>
        <span v-if="prState">{{ prState }}</span>
        <a-button v-if="preview && allowed('kubernetes.network.delete')" danger size="small" :disabled="!!busy" @click="emit('remove')">关闭预览</a-button>
      </div>
    </template>
    <p v-if="error" role="alert">{{ error }}</p>
  </section>
</template>

<style scoped>
.ingress-proxy { min-width: 0; }
.proxy-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(236px, 100%), 1fr)); gap: 0 12px; margin-top: 12px; }
.proxy-fields :deep(.ant-form-item) { margin-bottom: 10px; }
.proxy-fields :deep(.ant-select) { width: 100%; }
.review { display: grid; gap: 4px; margin-top: 8px; overflow-wrap: anywhere; font-size: 13px; }
.proxy-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; margin-top: 10px; font-size: 13px; }
.ingress-proxy p { margin: 6px 0; color: var(--edo-muted); font-size: 12px; }
.ingress-proxy p[role=alert] { color: var(--edo-danger, #be3450); }
</style>
