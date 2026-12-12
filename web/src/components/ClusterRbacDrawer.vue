<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Plus, RefreshCw, ShieldCheck } from 'lucide-vue-next'
import client from '@/api/client'
import '@/styles/kubernetes-forms.css'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import {
  getKubernetesRbac, previewKubernetesRbacGrant, saveKubernetesRbacGrant,
  deleteKubernetesRbacGrant, setKubernetesRbacMode, syncKubernetesRbac,
  type KubernetesRbacGrant, type KubernetesRbacGrantInput, type KubernetesRbacState,
  type KubernetesRbacPreview, type KubernetesRbacPermission,
} from '@/api/kubernetesRbac'

const props=withDefaults(defineProps<{open:boolean;cluster?:string;clusterName?:string;roleId?:string}>(),{cluster:'',roleId:''})
const emit=defineEmits<{'update:open':[boolean];changed:[KubernetesRbacState]}>()
const auth=useAuthStore()
const clusters=ref<Array<{id:string;name:string;is_active:boolean}>>([]),chosenCluster=ref('')
const previewPanel = ref<HTMLElement>()
const state=ref<KubernetesRbacState>(),preview=ref<KubernetesRbacPreview>()
const loading=ref(false),clustersLoading=ref(false),busy=ref(false),error=ref(''),clusterError=ref('')
const stale=ref(false)
const editorOpen=ref(false),editingID=ref(''),reviewSignature=ref(''),deleteReview=ref('')
const modeReview=ref<boolean|undefined>(),modeRevision=ref<number>()
const modeTarget=ref(true)
const form=reactive({role_id:'',namespace:'',cluster_scope:false,permissions:[] as string[]})
const selectedProject=ref(readProject())
let alive=true,revision=0,listRevision=0,request:AbortController|undefined,listRequest:AbortController|undefined
let pollRevision=0,pollRequest:AbortController|undefined,pollTimer:ReturnType<typeof setTimeout>|undefined
let modeTrigger:HTMLElement|undefined
const clusterID=computed(()=>props.cluster||chosenCluster.value)
const canManage=computed(()=>auth.canAny(['kubernetes.rbac.update']))
const canRead=computed(()=>auth.canAny(['kubernetes.rbac.read','kubernetes.rbac.update']))
const context=computed(()=>JSON.stringify([auth.user?.id??'',auth.user?.project_id??'',selectedProject.value,props.cluster,props.roleId]))
const role=computed(()=>state.value?.roles?.find(item=>item.id===form.role_id))
const visibleGrants=computed(()=>state.value?.grants.filter(item=>!props.roleId||item.role_id===props.roleId)??[])
const roleOptions=computed(()=>state.value?.roles?.map(item=>({value:item.id,label:item.display_name||item.name}))??[])
const namespaceOptions=computed(()=>state.value?.namespaces?.map(value=>({value}))??[])
const scopeFits=(permission:KubernetesRbacPermission)=>Array.isArray(permission.resource_scopes)&&permission.resource_scopes.every(scope=>scope==='namespace'||scope==='cluster')&&permission.resource_scopes.includes(form.cluster_scope?'cluster':'namespace')
const permissionChoices=computed(()=>state.value?.catalog?.filter(item=>role.value?.permissions.includes(item.code)&&scopeFits(item))??[])
const secretSelected=computed(()=>form.permissions.includes('kubernetes.secret.read'))
const signature=computed(()=>JSON.stringify([editingID.value,payload()]))
const validNamespace=computed(()=>form.cluster_scope||/^[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?$/.test(form.namespace.trim()))
const canPreview=computed(()=>Boolean(canManage.value&&state.value&&!stale.value&&!loading.value&&!busy.value&&role.value&&validNamespace.value&&form.permissions.length&&form.permissions.every(code=>permissionChoices.value.some(item=>item.code===code))))
const canSave=computed(()=>Boolean(canPreview.value&&preview.value&&reviewSignature.value===signature.value&&preview.value.revision===state.value?.revision))
const modePending=computed(()=>Boolean(state.value?.enabled&&state.value.desired_enabled===false))
const statusLabel=computed(()=>stale.value?'需刷新确认':modePending.value?(state.value?.status==='error'?'关闭未完成':'正在关闭映射'):!state.value?.enabled?'未启用':statusName(state.value.status))
const statusColor=computed(()=>stale.value?'orange':!state.value?.enabled?'default':['error','failed'].includes(state.value.status)?'red':state.value.status==='synced'?'green':'orange')
const selectedClusterName=computed(()=>props.cluster ? (props.clusterName || props.cluster) : clusters.value.find(item=>item.id===clusterID.value)?.name)
const permissionGroups = computed(() => {
  const groups = new Map<string, KubernetesRbacPermission[]>()
  for (const permission of permissionChoices.value) {
    const name = permission.resource_name || ''
    const entries = groups.get(name) ?? []
    entries.push(permission)
    groups.set(name, entries)
  }
  return [...groups].map(([name, items]) => ({ name, items }))
})

function statusName(value?:string){return ({disabled:'未启用',pending:'待同步',syncing:'同步中',synced:'已生效',error:'同步失败',failed:'同步失败'} as Record<string,string>)[value??'']||'待同步'}
function readProject(){return typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??''}
function syncProject(){const id=readProject();if(id===selectedProject.value)return true;selectedProject.value=id;return false}
function current(expected:string,id:string,token:number){return alive&&props.open&&syncProject()&&expected===context.value&&clusterID.value===id&&token===revision}
function cancel(){revision++;request?.abort();request=undefined;stopPoll();busy.value=false;loading.value=false}
function clearReview(){preview.value=undefined;reviewSignature.value='';deleteReview.value='';modeReview.value=undefined;modeRevision.value=undefined}
function resetEditor(){Object.assign(form,{role_id:props.roleId,namespace:'',cluster_scope:false,permissions:[]});editingID.value='';editorOpen.value=false;clearReview()}
function payload():KubernetesRbacGrantInput{return {role_id:form.role_id,namespace:form.cluster_scope?'':form.namespace.trim(),cluster_scope:form.cluster_scope,permissions:[...new Set(form.permissions)].sort(),expected_revision:state.value?.revision??0}}
function permissionLabel(code:string){return state.value?.catalog?.find(item=>item.code===code)?.name||code}
function roleLabel(id:string){const item=state.value?.roles?.find(item=>item.id===id);return item?.display_name||item?.name||id}
function mergeState(value:KubernetesRbacState){
  const previous=state.value
  state.value={...previous,...value,grants:value.grants??[],roles:value.roles??previous?.roles??[],catalog:value.catalog??previous?.catalog??[],namespaces:value.namespaces??previous?.namespaces??[]}
}
function applyState(value:KubernetesRbacState){
  mergeState(value)
  stale.value=false
  clearReview()
}
function stopPoll(){pollRevision++;if(pollTimer)clearTimeout(pollTimer);pollTimer=undefined;pollRequest?.abort();pollRequest=undefined}
function schedulePoll(){
  stopPoll()
  if(alive&&props.open&&canRead.value&&state.value?.enabled&&!busy.value&&['pending','syncing','error','failed'].includes(state.value.status))pollTimer=setTimeout(()=>void poll(),5000)
}
async function poll(){
  if(!state.value||busy.value||!props.open||!canRead.value||!syncProject())return
  const id=clusterID.value,expected=context.value,token=revision,version=state.value.revision,controller=new AbortController(),pollToken=++pollRevision;pollRequest=controller
  try{const result=await getKubernetesRbac(id,controller.signal)
    if(current(expected,id,token)&&pollToken===pollRevision&&!controller.signal.aborted&&!busy.value&&state.value?.revision===version){
      if(result.revision!==version)applyState(result);else mergeState(result)
    }
  }catch{/* Keep the last known sync state; explicit refresh shows connection errors. */}
  finally{if(alive&&pollToken===pollRevision)schedulePoll()}
}
async function loadClusters(){
  listRequest?.abort();const controller=new AbortController();listRequest=controller;const token=++listRevision,expected=context.value
  clustersLoading.value=true;clusterError.value=''
  try{const result=(await client.get<{clusters:Array<{id:string;name:string;is_active:boolean}>}>('/kubernetes/clusters',{signal:controller.signal})).data
    if(alive&&props.open&&token===listRevision&&syncProject()&&expected===context.value&&!controller.signal.aborted)clusters.value=result.clusters??[]
  }catch(reason){if(alive&&props.open&&token===listRevision&&expected===context.value&&!controller.signal.aborted)clusterError.value=apiErrorMessage(reason)}
  finally{if(alive&&token===listRevision)clustersLoading.value=false}
}
async function load(){
  cancel();state.value=undefined;error.value='';resetEditor()
  if(!props.open||!canRead.value||!clusterID.value||!syncProject())return
  const id=clusterID.value,expected=context.value,token=revision,controller=new AbortController();request=controller;loading.value=true
  try{const result=await getKubernetesRbac(id,controller.signal);if(current(expected,id,token)&&!controller.signal.aborted)applyState(result)}
  catch(reason){if(current(expected,id,token)&&!controller.signal.aborted)error.value=apiErrorMessage(reason)}
  finally{if(alive&&token===revision)loading.value=false}
}
function configure(grant?:KubernetesRbacGrant){
  if(!canManage.value||!state.value||busy.value)return
  clearReview();error.value='';editingID.value=grant?.id??''
  Object.assign(form,{role_id:grant?.role_id??props.roleId,namespace:grant?.namespace??'',cluster_scope:grant?.cluster_scope??false,permissions:[...(grant?.permissions??[])]})
  editorOpen.value=true
}
async function checkGrant(){
  if(!canPreview.value||!syncProject())return
  const id=clusterID.value,expected=context.value,token=revision,expectedSignature=signature.value,controller=new AbortController();request?.abort();request=controller;busy.value=true;error.value='';preview.value=undefined
  try{const result=await previewKubernetesRbacGrant(id,payload(),editingID.value,controller.signal)
    if (current(expected,id,token) && !controller.signal.aborted && signature.value === expectedSignature) {
      if (result.revision !== state.value?.revision) {
        stale.value = true
        error.value = '授权版本已变化，请刷新授权状态后重新预览。'
        return
      }
      preview.value = result
      reviewSignature.value = expectedSignature
      await nextTick()
      previewPanel.value?.focus()
    }
  }catch(reason){if(current(expected,id,token)&&!controller.signal.aborted&&signature.value===expectedSignature)error.value=apiErrorMessage(reason)}
  finally{if(alive&&token===revision)busy.value=false}
}
async function mutate(action:(id:string,signal:AbortSignal)=>Promise<KubernetesRbacState>){
  if(!canManage.value||!state.value||stale.value||busy.value||!syncProject())return
  const id=clusterID.value,expected=context.value,token=revision,controller=new AbortController();request?.abort();request=controller;busy.value=true;error.value=''
  try{const result=await action(id,controller.signal)
    if(current(expected,id,token)&&!controller.signal.aborted){applyState(result);editorOpen.value=false;emit('changed',result)}
  }catch(reason){if(current(expected,id,token)&&!controller.signal.aborted){clearReview();stale.value=true;error.value=`${apiErrorMessage(reason)}。请刷新授权状态后再操作。`}}
  finally{if(alive&&token===revision)busy.value=false}
}
async function save(){if(!canSave.value)return;const input=payload(),id=editingID.value;await mutate((cluster,signal)=>saveKubernetesRbacGrant(cluster,input,id,signal))}
function reviewMode(event?:Event){if(!state.value||!canManage.value||modePending.value||stale.value||busy.value)return;clearReview();modeTrigger=event?.currentTarget as HTMLElement|undefined;modeTarget.value=!state.value.enabled;modeReview.value=modeTarget.value;modeRevision.value=state.value.revision}
function restoreModeFocus(){if(props.open&&canManage.value&&modeTrigger?.isConnected&&!modeTrigger.matches(':disabled'))modeTrigger.focus();modeTrigger=undefined}
async function confirmMode(){if(modeReview.value===undefined||!state.value||modeRevision.value!==state.value.revision)return;const enabled=modeReview.value,version=modeRevision.value;await mutate((id,signal)=>setKubernetesRbacMode(id,enabled,version,signal))}
async function sync(){if(!state.value)return;const version=state.value.revision;await mutate((id,signal)=>syncKubernetesRbac(id,version,signal))}
function reviewDelete(grant:KubernetesRbacGrant){if(!canManage.value||busy.value)return;clearReview();deleteReview.value=grant.id}
async function remove(){const id=deleteReview.value;if(!id||!state.value)return;const version=state.value.revision;await mutate((cluster,signal)=>deleteKubernetesRbacGrant(cluster,id,version,signal))}
function close(){if(!busy.value)emit('update:open',false)}
function projectChanged(event:Event){if(event.type==='storage'&&(event as StorageEvent).key!==null&&(event as StorageEvent).key!=='edo.project')return;syncProject()}
function initialize(){cancel();listRevision++;listRequest?.abort();clusters.value=[];clusterError.value='';state.value=undefined;chosenCluster.value='';resetEditor();if(props.open&&canRead.value){if(!props.cluster)void loadClusters();void load()}}
watch(signature,()=>{preview.value=undefined;reviewSignature.value='';error.value=''})
watch(()=>[form.role_id,form.cluster_scope],()=>{form.permissions=form.permissions.filter(code=>permissionChoices.value.some(item=>item.code===code))})
watch(()=>props.open,open=>{if(open)initialize();else{cancel();listRevision++;listRequest?.abort();state.value=undefined;resetEditor()}})
watch(context,()=>{initialize()})
watch(chosenCluster,()=>{if(props.open&&!props.cluster)void load()})
watch(canRead,allowed=>{if(allowed&&props.open)initialize();else{cancel();state.value=undefined;resetEditor()}})
watch(canManage,allowed=>{if(!allowed){cancel();resetEditor()}})
watch(()=>[state.value?.status,state.value?.enabled,state.value?.desired_enabled,props.open,busy.value,canRead.value],schedulePoll)
onMounted(()=>{window.addEventListener('storage',projectChanged);window.addEventListener('edo:projects-changed',projectChanged);if(props.open)initialize()})
onBeforeUnmount(()=>{alive=false;cancel();listRevision++;listRequest?.abort();window.removeEventListener('storage',projectChanged);window.removeEventListener('edo:projects-changed',projectChanged)})
</script>

<template>
  <a-drawer :open="open" title="集群授权" width="min(880px,96vw)" :closable="!busy" :mask-closable="!busy" :keyboard="!busy" @close="close">
    <div class="cluster-rbac">
      <a-alert v-if="!canRead" type="warning" show-icon message="需要集群授权查看或管理权限" />
      <template v-else>
        <div v-if="!cluster" class="cluster-choice"><label for="rbac-cluster">选择集群</label><a-select id="rbac-cluster" v-model:value="chosenCluster" aria-label="授权集群" show-search option-filter-prop="label" :loading="clustersLoading" :disabled="busy" placeholder="选择当前项目的集群" :options="clusters.map(item=>({value:item.id,label:item.name,disabled:!item.is_active}))" /></div>
        <a-alert v-if="clusterError" type="error" show-icon message="集群列表读取失败" :description="clusterError"><template #action><a-button size="small" @click="loadClusters">重试</a-button></template></a-alert>
        <a-alert v-if="error" type="error" show-icon :message="error" />
        <a-spin :spinning="loading">
          <template v-if="state">
            <div class="rbac-heading"><div><strong v-if="cluster"><ShieldCheck :size="16" aria-hidden="true" />{{ selectedClusterName }}</strong><a-tag :color="statusColor">{{ statusLabel }}</a-tag><span class="rbac-revision">授权版本 {{ state.revision }}</span></div><div class="rbac-actions"><a-button :disabled="busy" @click="load"><RefreshCw :size="14" aria-hidden="true" />刷新</a-button><a-button v-if="canManage&&state.enabled" :disabled="stale" :loading="busy" @click="sync">重新同步</a-button><a-button v-if="canManage" :danger="state.enabled" :disabled="busy||stale||modePending" @click="reviewMode">{{ state.enabled?'关闭映射':'启用映射' }}</a-button></div></div>
            <a-alert v-if="state.last_error" type="error" show-icon message="授权同步未完成" :description="state.last_error" />
            <p v-if="modePending" class="rbac-note" role="status" aria-live="polite">正在关闭映射，清理完成前保留原生 RBAC 约束。</p><p v-else-if="!state.enabled" class="rbac-note">当前使用 EDO 应用层授权。</p>
            <section v-if="editorOpen&&canManage" class="grant-editor">
              <div class="section-heading"><h3>{{ editingID ? '编辑角色授权' : '添加角色授权' }}</h3></div>
              <a-form layout="vertical">
                <div class="grant-fields">
                  <a-form-item label="角色" required>
                    <a-select v-model:value="form.role_id" aria-label="角色" show-search option-filter-prop="label" :options="roleOptions" :disabled="busy||Boolean(roleId)" placeholder="选择角色" />
                  </a-form-item>
                  <a-form-item label="授权范围" required>
                    <a-radio-group v-model:value="form.cluster_scope" :disabled="busy" aria-label="授权范围">
                      <a-radio-button :value="false">指定命名空间</a-radio-button>
                      <a-radio-button :value="true">集群级资源</a-radio-button>
                    </a-radio-group>
                  </a-form-item>
                  <a-form-item v-if="!form.cluster_scope" label="命名空间" required>
                    <a-auto-complete v-model:value="form.namespace" aria-label="授权命名空间" :options="namespaceOptions" :disabled="busy" placeholder="选择或输入命名空间" />
                  </a-form-item>
                  <p v-else class="rbac-note">仅授权 Node、PV 等集群级资源，不含命名空间中的工作负载。</p>
                </div>
                <a-form-item label="允许的操作" required>
                  <a-checkbox-group v-if="permissionChoices.length" v-model:value="form.permissions" :disabled="busy" class="permission-options">
                    <div v-for="group in permissionGroups" :key="group.name" class="permission-group" role="group" :aria-label="group.name || '允许的操作'">
                      <strong v-if="group.name">{{ group.name }}</strong>
                      <div class="permission-grid">
                        <a-checkbox v-for="permission in group.items" :key="permission.code" :value="permission.code">
                          {{ permission.name }}<a-tag v-if="permission.dangerous" color="orange">敏感</a-tag>
                        </a-checkbox>
                      </div>
                    </div>
                  </a-checkbox-group>
                  <p v-else class="rbac-note">{{ role ? '该角色在当前范围没有可授权的操作' : '请先选择角色' }}</p>
                  <p v-if="role" class="field-help">仅可授予该角色在此范围内已有的权限，成员的个人拒绝仍生效。</p>
                </a-form-item>
              </a-form>
              <a-alert v-if="secretSelected" type="warning" show-icon message="包含 Secret 内容读取权限" description="此授权允许读取命名空间中的 Secret 内容，请核对实际需要。普通配置查看不会自动获得此权限。" />
              <div v-if="preview" ref="previewPanel" class="preview-panel" tabindex="-1" role="region" aria-label="授权预览"><h4>授权预览</h4>
                <p>将影响 {{ preview.affected_users }} 位项目成员。{{ state.enabled?'保存后同步到集群。':'当前映射未启用，保存规则后仍需明确启用。' }}</p>
                <a-alert v-for="(warning,index) in preview.warnings" :key="index" type="warning" show-icon :message="warning"/>
                <details open><summary>最终 Kubernetes RBAC 规则</summary><pre>{{ JSON.stringify(preview.rules,null,2) }}</pre></details>
                <details v-if="preview.subjects?.length"><summary>绑定的用户身份（{{ preview.subjects.length }}）</summary><pre>{{ preview.subjects.join('\n') }}</pre></details>
              </div>
              <div class="rbac-actions">
                <a-button :disabled="busy" @click="resetEditor">取消编辑</a-button>
                <a-button v-if="!preview" type="primary" :disabled="!canPreview" :loading="busy" @click="checkGrant">预览授权影响</a-button>
                <a-button v-else type="primary" :disabled="!canSave" :loading="busy" @click="save">确认保存授权</a-button>
              </div>
            </section>
            <template v-else>
            <div class="section-heading"><h3>角色授权范围 <span class="rbac-count">{{ visibleGrants.length }}</span></h3><a-button v-if="canManage" class="edo-button-soft" :disabled="busy || stale" @click="configure()"><Plus :size="14" aria-hidden="true" />添加授权</a-button></div>
            <a-empty v-if="!visibleGrants.length" description="尚未配置角色授权" />
            <article v-for="grant in visibleGrants" :key="grant.id" class="grant-card">
              <div class="grant-title"><strong>{{ grant.role_name||roleLabel(grant.role_id) }}</strong><a-tag class="grant-scope">{{ grant.cluster_scope?'集群级资源':grant.namespace }}</a-tag><a-tag v-if="grant.status">{{ statusName(grant.status) }}</a-tag><div v-if="canManage" class="rbac-actions"><a-button type="link" :disabled="busy || stale" @click="configure(grant)">编辑</a-button><a-button type="link" danger :disabled="busy || stale" @click="reviewDelete(grant)">撤销</a-button></div></div>
              <div class="grant-permissions"><a-tag v-for="code in grant.permissions" :key="code">{{ permissionLabel(code) }}</a-tag></div>
              <p v-if="grant.last_error" class="grant-error">{{ grant.last_error }}</p>
              <div v-if="deleteReview===grant.id" class="review-box"><p>确认撤销该角色在此范围的授权？旧连接会被重新验证。</p><div class="rbac-actions"><a-button :disabled="busy" @click="clearReview">取消</a-button><a-button danger type="primary" :loading="busy" @click="remove">确认撤销</a-button></div></div>
            </article>
            </template>
          </template>
          <a-empty v-else-if="!loading&&!error" :description="clusterID?'授权配置尚未读取':'请选择需要配置授权的集群'" />
          <a-button v-if="!state&&error&&clusterID" :disabled="loading" @click="load">重新读取授权配置</a-button>
        </a-spin>
      </template>
    </div>
  </a-drawer>
  <a-modal
    :open="open&&canManage&&modeReview!==undefined"
    :title="modeTarget?'确认启用集群 RBAC 映射':'确认关闭集群 RBAC 映射'"
    :ok-text="modeTarget?'确认启用':'确认关闭'"
    cancel-text="取消"
    :ok-button-props="{danger:!modeTarget,disabled:stale||modeRevision!==state?.revision}"
    :confirm-loading="busy"
    :cancel-button-props="{disabled:busy}"
    :closable="!busy"
    :mask-closable="!busy"
    :keyboard="!busy"
    :width="520"
    centered
    @cancel="!busy&&clearReview()"
    @ok="confirmMode"
    @after-close="restoreModeFocus"
  >
    <p class="rbac-mode-warning">{{ modeTarget?'启用后，没有已生效授权的普通用户将无法访问集群资源。请确认角色、命名空间和集群级授权已配置完整。':'关闭后将恢复当前集群的 EDO 应用层授权。请确认这符合该集群的访问策略。' }}</p>
  </a-modal>
</template>

<style scoped>
.rbac-mode-warning { margin: 0; line-height: 1.7; }
.cluster-rbac { display: grid; gap: 12px; grid-template-columns: minmax(0,1fr); container-type: inline-size; }
.cluster-rbac :is(h3, h4, p) { margin: 0; }
.cluster-rbac :is(h3, h4) { font-size: 14px; font-weight: 600; }
.cluster-rbac :deep(.ant-btn) { display: inline-flex; align-items: center; justify-content: center; gap: 5px; min-height: 28px; padding-inline: 10px; font-size: 12px; border-radius: 6px; }
.cluster-choice, .rbac-heading, .rbac-heading>div, .rbac-actions, .section-heading, .grant-title, .grant-permissions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.cluster-choice { gap: 12px; font-size: 13px; color: var(--kube-input-label); }
.cluster-choice .ant-select { width: min(100%, 270px); }
.rbac-heading, .section-heading { justify-content: space-between; }
.rbac-heading { margin-bottom: 10px; }
.rbac-heading strong { display: flex; align-items: center; gap: 6px; color: var(--kube-input-label); overflow-wrap: anywhere; }
.rbac-heading strong svg { flex: none; color: var(--edo-tabs-selected-color); }
.rbac-heading .ant-tag, .grant-title .ant-tag, .grant-permissions .ant-tag { max-width: 100%; margin: 0; font-size: 12px; white-space: normal; overflow-wrap: anywhere; }
.rbac-revision, .field-help, .rbac-note { color: var(--kube-input-muted); font-size: 12px; line-height: 1.6; }
.section-heading { margin: 12px 0 4px; padding: 6px 10px; border-radius: 7px; color: var(--edo-tabs-selected-color); background: var(--kube-group-bg); }
.rbac-count { font-size: 12px; font-weight: 500; margin-inline-start: 4px; }
.rbac-actions { justify-content: flex-end; }
.grant-card { padding: 10px 8px; }
.grant-card + .grant-card { border-top: 1px solid var(--edo-border); }
.grant-title strong { margin-right: 6px; font-size: 13px; overflow-wrap: anywhere; }
.grant-title > .rbac-actions { margin-left: auto; }
.grant-scope { background: var(--edo-primary-soft); color: var(--edo-tabs-selected-color); border: 0; }
.grant-permissions { margin-top: 6px; }
.grant-permissions .ant-tag { background: var(--edo-surface-soft); border: 0; color: var(--edo-text); }
.grant-error { color: var(--edo-button-danger-text); font-size: 12px; overflow-wrap: anywhere; }
.review-box { display: grid; gap: 10px; padding: 10px; margin-top: 8px; border-radius: 7px; background: var(--edo-surface-soft); }
.grant-editor, .preview-panel { display: grid; grid-template-columns: minmax(0,1fr); gap: 10px; }
.grant-fields { display: grid; grid-template-columns: minmax(0,240px) minmax(236px,auto) minmax(0,214px); align-items: start; justify-content: start; gap: 0 14px; }
.grant-fields .rbac-note { align-self: center; }
.grant-fields :deep(.ant-radio-button-wrapper) { font-size: 12px; padding-inline: 10px; }
.permission-options { display: grid; width: 100%; gap: 6px; }
.permission-group { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 12px; padding: 8px 10px; background: var(--edo-surface-soft); border-radius: 7px; }
.permission-group strong { flex: 0 1 110px; color: var(--kube-input-label); font-size: 12px; overflow-wrap: anywhere; }
.permission-grid { flex: 1 1 264px; display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%,184px), 1fr)); gap: 5px; }
.permission-grid :deep(.ant-checkbox-wrapper) {
  display: flex;
  align-items: center;
  min-width: 0;
  margin: 0;
  padding: 5px 7px;
  font-size: 12px;
  line-height: 1.5;
  overflow-wrap: anywhere;
  border-radius: 5px;
  cursor: pointer;
}
.permission-grid :deep(.ant-checkbox-wrapper-checked) { color: var(--edo-tabs-selected-color); background: var(--edo-tabs-selected-bg); }
.permission-grid :deep(.ant-checkbox-wrapper:not(.ant-checkbox-wrapper-disabled):hover) { background: var(--edo-primary-soft); }
.permission-grid :deep(.ant-checkbox-wrapper:focus-within) { outline: 2px solid var(--edo-tabs-focus-ring); }
.permission-grid .ant-tag { margin: 0 0 0 6px; padding-inline: 4px; font-size: 11px; line-height: 17px; }
.cluster-rbac .field-help { margin-top: 6px; }
.preview-panel { padding-top: 12px; border-top: 1px solid var(--edo-border); }
.preview-panel:focus-visible { outline: 2px solid var(--edo-tabs-focus-ring); outline-offset: 2px; }
.preview-panel :is(p, details) { font-size: 13px; }
.preview-panel summary { width: fit-content; padding-block: 3px; color: var(--edo-tabs-selected-color); cursor: pointer; }
.preview-panel pre { margin: 6px 0; padding: 10px; max-height: 220px; overflow: auto; border-radius: 6px; background: var(--edo-surface-soft); font-size: 12px; line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere; }
@container (max-width: 654px) {
  .grant-fields { grid-template-columns: minmax(0,320px); }
  .rbac-heading { align-items: flex-start; }
  .grant-title > .rbac-actions { margin-left: 0; }
  .grant-fields .rbac-note { margin-bottom: 8px; }
  .permission-group strong { flex-basis: 100%; }
}
</style>
