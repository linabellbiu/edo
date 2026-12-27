<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { GitBranch, RefreshCw } from 'lucide-vue-next'
import { useRouter } from 'vue-router'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import PageToolbar from '@/components/PageToolbar.vue'
import { vCopyFullText } from '@/directives/copyFullText'
import { formatDateTime } from '@/utils/time'

interface Version {
  id: string
  number: number
  target_id: string
  target_name: string
  host_id: string
  runtime_id: string
  namespace: string
  workload_name: string
  container_name: string
  compose_service: string
  deployment_plan_kind: string
  operation: string
  pipeline_run_id: string
  workflow_name: string
  workflow_revision: number
  artifact_id: string
  artifact_name: string
  artifact_status: string
  image: string
  previous_image: string
  digest: string
  ref: string
  commit_sha: string
  commit_message?: string
  created_at: string
  finished_at?: string
}
interface Preview {
  confirmation: string
  workflow_name: string
  artifact_id: string
  digest: string
  gates: string[]
  targets: Array<Pick<Version,'namespace'|'container_name'|'workload_name'|'compose_service'|'runtime_id'> & { name:string; task_name:string; kind:string; id:string; host:string }>
}
const props = defineProps<{
  applicationID: string
  instances: { id: string; location_label?: string }[]
  workflows: { id: string; name: string; is_active: boolean }[]
  canPromote: boolean
  canRollback: boolean
}>()
const emit = defineEmits<{ rollback: [id:string]; promoted: [] }>()
const router = useRouter()
const rows = ref<Version[]>([]), before = ref(0), loading = ref(false), error = ref('')
const selected = ref<string[]>([]), comparing = ref(false)
const source = ref<Version>(), workflowID = ref<string>(), preview = ref<Preview>()
const checking = ref(false), submitting = ref(false), promotionError = ref('')
const current = computed(() => new Map(props.instances.map(item => [item.id, item.location_label])))
const workflows = computed(() => props.workflows.filter(item => item.is_active).map(item => ({label:item.name,value:item.id})))
const base = computed(() => '/applications/' + encodeURIComponent(props.applicationID) + '/versions')
const compareRows = computed(() => selected.value.flatMap(id => rows.value.filter(row => row.id === id)))
let listing: AbortController | undefined, checkingTarget: AbortController | undefined, disposed = false
onBeforeUnmount(() => {
  disposed = true
  listing?.abort()
  checkingTarget?.abort()
})
function location(row:Version) {
  return [row.target_name || row.target_id, row.namespace, row.workload_name, row.container_name, row.compose_service].filter(Boolean).join(' / ')
}
// 自定义分组只修饰当前实例，不参与历史版本的目标差异比较。
function displayLocation(row:Version) {
  return [current.value.get(row.id), location(row)].filter(Boolean).join(' / ')
}
function facts(row:Version) {
  return {
    部署位置: location(row), 主机或集群: row.host_id || row.runtime_id, 流水线: row.workflow_name,
    流水线修订号: row.workflow_revision, 代码来源: row.ref, 提交: row.commit_sha,
    制品: row.artifact_name, 制品摘要: row.digest, 发布镜像: row.image, 上一镜像: row.previous_image,
  }
}
const differences = computed(() => {
  if (compareRows.value.length !== 2) return []
  const [a,b] = compareRows.value.map(facts)
  return (Object.keys(a) as (keyof typeof a)[]).map(key => ({ key, left:a[key], right:b[key], changed:a[key] !== b[key] }))
})
async function load(append = false) {
  listing?.abort()
  const controller = listing = new AbortController()
  loading.value = true
  error.value = ''
  try {
    const response = await client.get<{versions:Version[]; before:number}>(base.value, {
      params:append ? { before:before.value } : {}, signal:controller.signal,
    })
    if (controller.signal.aborted) return
    rows.value = append ? [...rows.value,...response.data.versions] : response.data.versions
    before.value = response.data.before
    selected.value = selected.value.filter(id => rows.value.some(row => row.id === id))
  } catch (cause) {
    if (!controller.signal.aborted) error.value = apiErrorMessage(cause)
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}
function showRun(run:string) {
  void router.push({path:'/release-plans',query:{view:'runs',run}})
}
function closePromotion() {
  if (submitting.value) return
  checkingTarget?.abort()
  checking.value = false
  source.value = undefined
  preview.value = undefined
  workflowID.value = undefined
  promotionError.value = ''
}
watch(() => props.canPromote, allowed => { if (!allowed) closePromotion() })
async function checkTarget(id:string) {
  checkingTarget?.abort()
  const controller = checkingTarget = new AbortController()
  const row = source.value
  if (!row || !props.canPromote || submitting.value) return
  workflowID.value = id
  preview.value = undefined
  checking.value = true
  promotionError.value = ''
  try {
    const response = await client.post<{preview:Preview}>(base.value+'/'+encodeURIComponent(row.id)+'/promotion/preview',{workflow_id:id},{signal:controller.signal,timeout:35000})
    if (controller.signal.aborted) return
    if (response.data.preview.artifact_id !== row.artifact_id || response.data.preview.digest !== row.digest) {
      promotionError.value = '制品已变化，请刷新版本列表'
      return
    }
    preview.value = response.data.preview
  } catch (cause) {
    if (!controller.signal.aborted) promotionError.value = apiErrorMessage(cause)
  } finally {
    if (!controller.signal.aborted) checking.value = false
  }
}
async function promote() {
  const row = source.value, plan = preview.value
  if (!row || !plan || !props.canPromote || checking.value || submitting.value || !workflowID.value) return
  submitting.value = true
  promotionError.value = ''
  try {
    const { data } = await client.post<{pipeline_run:{id:string}}>(base.value+'/'+encodeURIComponent(row.id)+'/promotion',{workflow_id:workflowID.value,confirmation:plan.confirmation},{timeout:35000})
    if (disposed || !props.canPromote) return
    message.success('晋级已提交，可在运行记录中查看进度')
    emit('promoted')
    showRun(data.pipeline_run.id)
    source.value = undefined
  } catch (cause) {
    if (!disposed) promotionError.value = apiErrorMessage(cause)
  } finally { submitting.value = false }
}
void load()
</script>

<template>
  <div class="app-versions">
    <PageToolbar>
      <template #filters>
        <a-button size="small" :disabled="selected.length !== 2" @click="comparing=true">比较版本 ({{ selected.length }}/2)</a-button>
        <a-button v-if="selected.length" size="small" @click="selected=[]">清除选择</a-button>
      </template>
      <span v-if="error" role="alert" class="version-error">{{ error }}</span>
      <a-button size="small" :loading="loading" @click="load()"><RefreshCw :size="14"/>刷新</a-button>
    </PageToolbar>
    <a-empty v-if="!rows.length&&!loading&&!error" description="暂无成功发布的版本"/>
    <a-checkbox-group v-model:value="selected" class="version-list">
      <article v-for="row in rows" :key="row.id" class="version-row">
        <div class="version-head">
          <a-checkbox :value="row.id" :disabled="selected.length===2&&!selected.includes(row.id)" :aria-label="'比较版本 #'+row.number">#{{ row.number }}</a-checkbox>
          <a-tag v-if="current.has(row.id)" color="success">当前版本</a-tag>
          <a-tag v-if="row.operation==='rollback'">回退</a-tag>
          <time>{{ formatDateTime(row.finished_at||row.created_at) }}</time>
        </div>
        <div class="version-data">
          <strong v-copy-full-text tabindex="0" :title="displayLocation(row)">{{ displayLocation(row) }}</strong>
          <span v-if="row.commit_message" v-copy-full-text tabindex="0" :title="row.commit_message">{{ row.commit_message }}</span>
          <div class="edo-meta version-source">
            <span v-copy-full-text tabindex="0" :title="row.workflow_name">{{ row.workflow_name }}</span>
            <span class="edo-tag"><GitBranch :size="13" aria-hidden="true"/><span v-copy-full-text tabindex="0" :title="row.ref">{{ row.ref || '—' }}</span></span>
            <code v-if="row.commit_sha" v-copy-full-text tabindex="0" :title="row.commit_sha">{{ row.commit_sha }}</code>
          </div>
          <span v-if="row.deployment_plan_kind==='compose_stack'" class="version-stack">Compose 项目不支持按单个制品晋级。回退前将逐项核对服务与镜像摘要。</span>
          <code v-if="row.artifact_name || row.image" v-copy-full-text tabindex="0">{{ row.artifact_name || row.image }}</code>
          <code v-if="row.digest" v-copy-full-text tabindex="0">{{ row.digest }}</code>
        </div>
        <div class="version-actions">
          <a-button size="small" @click="showRun(row.pipeline_run_id)">运行记录</a-button>
          <a-button v-if="canPromote&&row.deployment_plan_kind!=='compose_stack'&&row.artifact_id&&row.digest&&row.artifact_status==='available'" size="small" type="primary" @click="source=row">晋级</a-button>
          <a-button v-if="canRollback&&current.has(row.id)&&(row.deployment_plan_kind==='compose_stack'||(['docker','compose','kubernetes'].includes(row.deployment_plan_kind)&&row.previous_image))" size="small" @click="emit('rollback',row.id)">{{ row.deployment_plan_kind==='compose_stack'?'回退项目镜像':'回退镜像' }}</a-button>
        </div>
      </article>
    </a-checkbox-group>
    <a-button v-if="before" :loading="loading" @click="load(true)">加载更早的版本</a-button>
    <a-modal v-model:open="comparing" title="版本比较" :footer="null" :width="760">
      <table v-if="compareRows.length===2" class="version-comparison">
        <thead><tr><th>对比项</th><th v-for="row in compareRows" :key="row.id">#{{ row.number }}</th></tr></thead>
        <tbody><tr v-for="fact in differences" :key="fact.key" :class="{changed:fact.changed}">
          <th>{{ fact.key }}</th><td>{{ fact.left || '—' }}</td><td>{{ fact.right || '—' }}</td>
        </tr></tbody>
      </table>
    </a-modal>
    <a-modal :open="!!source&&canPromote" title="制品晋级" ok-text="确认晋级" cancel-text="取消" :ok-button-props="{disabled:!preview||checking||submitting}" :confirm-loading="submitting" :closable="!submitting" :mask-closable="false" :keyboard="!submitting" @ok="promote" @cancel="closePromotion">
      <div v-if="source" class="version-confirm">
        <strong class="edo-meta"><span class="edo-tag">#{{ source.number }}</span>{{ displayLocation(source) }}</strong>
        <span>{{ source.artifact_name }}</span><code>{{ source.digest }}</code>
        <a-select :value="workflowID" :disabled="submitting" aria-label="目标流水线" placeholder="选择目标流水线" :options="workflows" @change="checkTarget"/>
        <span v-if="checking" role="status">正在核对制品与部署位置…</span>
        <span v-if="!workflows.length">没有已启用的流水线</span>
        <template v-if="preview">
          <strong>{{ preview.workflow_name }} 将发布到以下位置</strong>
          <div v-for="(target,index) in preview.targets" :key="index">
            {{ [target.task_name,target.name,target.host || target.runtime_id,target.namespace,target.workload_name,target.container_name,target.compose_service].filter(Boolean).join(' / ') }}
          </div>
          <span v-if="preview.gates.length" class="edo-meta">审核与放行<span v-for="(gate,index) in preview.gates" :key="index" class="edo-tag">{{ gate }}</span></span>
          <span>沿用此制品，跳过构建，执行目标流水线的其他任务。</span>
        </template>
        <span v-if="promotionError" class="version-error" role="alert">{{ promotionError }}</span>
        <a-button v-if="promotionError&&workflowID&&!submitting&&!preview" size="small" @click="checkTarget(workflowID)">重新检查</a-button>
      </div>
    </a-modal>
  </div>
</template>

<style scoped>
.app-versions, .version-list, .version-confirm, .version-data { display:grid; gap:8px; min-width:0; width:100%; }
.version-list { gap:0; }
.version-confirm { gap:12px; overflow-wrap:anywhere; }
.version-row { display:grid; grid-template-columns:minmax(138px,auto) minmax(0,1fr) auto; align-items:center; gap:10px; padding:12px 2px; border-bottom:1px solid var(--edo-border); font-size:12px; }
.version-head, .version-actions { display:flex; gap:6px; flex-wrap:wrap; align-items:center; }
.version-head { max-width:166px; }
.version-head time, .version-data > span, .version-data code, .version-source { color:var(--edo-muted); }
.version-data { gap:3px; }
.version-data > :not(.version-source), .version-source > :not(.edo-tag) { overflow:hidden; white-space:nowrap; text-overflow:ellipsis; }
.version-source > code { max-width:12ch; }
.version-data > .version-stack { white-space:normal; }
.version-error { color:var(--edo-danger,#c63858); }
.version-comparison { width:100%; border-collapse:collapse; table-layout:fixed; font-size:13px; }
.version-comparison td, .version-comparison th { padding:8px; border-bottom:1px solid var(--edo-border); text-align:left; overflow-wrap:anywhere; }
.version-comparison th:first-child { width:22%; }
.version-comparison tr.changed { background:var(--edo-primary-soft); }
@media(max-width:850px) {
  .version-row { grid-template-columns:minmax(0,1fr); }
  .version-head { max-width:none; }
}
</style>
