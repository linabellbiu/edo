<script setup lang="ts">
import { computed, h, onMounted, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import axios from 'axios'
import { FolderInput, Plus, RefreshCw } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged, type ResourceRecord } from '@/api/resources'
import { diagnoseProjectPermission, getProjectAuthorization, updateProjectAuthorization } from '@/api/projectAuthorization'
import type { PermissionDiagnosis, ProjectAuthorization, ProjectMemberAuthorization } from '@/types/projectAuthorization'
import { useAuthStore } from '@/stores/auth'
import PageToolbar from '@/components/PageToolbar.vue'
import ResourceTable from '@/components/ResourceTable.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import PermissionPreview from '@/components/PermissionPreview.vue'
import ApplicationProjectAssignmentModal from '@/components/ApplicationProjectAssignmentModal.vue'
import ProjectResourcesDrawer from '@/components/ProjectResourcesDrawer.vue'
import ProjectInfrastructureAuthorizationDrawer from '@/components/projects/ProjectInfrastructureAuthorizationDrawer.vue'
interface Project extends ResourceRecord {id:string;name:string;description:string;department_id:string;department_name?:string;is_active:boolean;is_default:boolean;can_enter?:boolean;can_inspect?:boolean;can_view_resources?:boolean;updated_at:string}
interface Role {id:string;display_name:string;permissions:string[]}
interface Member extends ResourceRecord {user_id:string;username:string;nickname:string;department_name?:string}
interface Detail {project:Project;members:Member[];users:Array<{id:string;username:string;nickname:string;department_name?:string}>;roles:Role[];permissions:string[];catalog:Array<{code:string;resource:string;resource_name:string;action:string;action_name:string;description:string}>}
const {t}=useI18n(),auth=useAuthStore()
const rows=ref<Project[]>([]),departments=ref<Array<{id:string;name:string}>>([]),query=ref(''),loading=ref(false),saving=ref(false),open=ref(false),formOpen=ref(false),editingID=ref(''),selected=ref<Detail|null>(null)
const assignmentOpen=ref(false),resourcesOpen=ref(false),resourcesProject=ref<Project>()
const infrastructureOpen=ref(false),infrastructureProjectID=ref('')
const infrastructureSavedHandler=ref<()=>void>(()=>{})
let infrastructureEpoch=0
const canReadInfrastructureAuthorization=computed(()=>auth.authorizationState==='ready'&&!!selected.value&&!!can('project.resource.read'))
function closeInfrastructureAuthorization(){infrastructureEpoch++;infrastructureOpen.value=false;infrastructureProjectID.value=''}
function showInfrastructureAuthorization(){
 if(!canReadInfrastructureAuthorization.value||!selected.value||infrastructureOpen.value)return
 const id=selected.value.project.id,scope=identity(),epoch=++infrastructureEpoch
 infrastructureProjectID.value=id;infrastructureOpen.value=true
 infrastructureSavedHandler.value=()=>{
  if(epoch!==infrastructureEpoch||scope!==identity()||!infrastructureOpen.value||!canReadInfrastructureAuthorization.value||id!==selected.value?.project.id)return
  void load();void detail(id)
 }
}
const canManageProject=(project:Project)=>!project.is_default||!!auth.user?.is_superuser
function canViewResources(project:Project){
 return auth.authorizationState==='ready'&&project.is_active&&project.can_view_resources===true&&auth.canAny(['project.resource.read'])
}
function showResources(project:Project){if(!canViewResources(project))return;resourcesProject.value={...project};resourcesOpen.value=true}
const canAssignApplications=computed(()=>auth.authorizationState==='ready'&&auth.canAny(['application.assign'])&&auth.canAny(['application.read']))
const form=reactive({name:'',description:'',department_id:'',is_active:true}),member=reactive({user_id:''})
const filtered=computed(()=>rows.value.filter(item=>`${item.name} ${item.description}`.toLowerCase().includes(query.value.toLowerCase())))
const columns=computed(()=>[{key:'name',label:t('workspace.name')},{key:'department_id',label:t('workspace.department'),width:'180px'},{key:'is_active',label:t('workspace.status'),width:'110px'},{key:'updated_at',label:t('workspace.updated'),width:'190px'}])
const hasDetailPermission=(code:string)=>auth.user?.is_superuser||selected.value?.permissions.includes(code)||selected.value?.permissions.includes('*')
const can=(code:string)=>auth.authorizationState !== 'checking' && auth.authorizationState !== 'unavailable' && (!selected.value||canManageProject(selected.value.project)) && hasDetailPermission(code)
const hasDetailActions=computed(()=>canReadInfrastructureAuthorization.value||!!selected.value&&(can('project.update')||!selected.value.project.is_default&&can('project.delete')))
const authorizationAvailable=()=>auth.authorizationState!=='checking'&&auth.authorizationState!=='unavailable'
const identity=()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,[...(auth.user?.permissions??[])].sort()])
let revision=0,loadRevision=0,disposed=false
let detailController:AbortController|undefined,loadController:AbortController|undefined
const mutationIdentity=()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??''])
let mutationIdentityRevision=0
watch(mutationIdentity,()=>{mutationIdentityRevision++},{flush:'sync'})
function beginMutation(){const scope=mutationIdentity(),epoch=mutationIdentityRevision;return()=>!disposed&&epoch===mutationIdentityRevision&&scope===mutationIdentity()}
function mutationError(error:unknown,current:()=>boolean){
 const acknowledged=isMutationAcknowledged(error)
 if(!current())return acknowledged
 if(acknowledged){message.info(apiErrorMessage(error));if(authorizationAvailable())void load()}
 else message.error(apiErrorMessage(error))
 return acknowledged
}
const canSetDefault=computed(()=>auth.authorizationState==='ready'&&auth.canAny(['project.default.set']))
const globalDefault=computed(()=>{
 const defaults=rows.value.filter(project=>project.is_default)
 return defaults.length===1&&defaults[0]?.is_active?defaults[0]:undefined
})
const defaultSavingID=ref('')
let defaultConfirmation:ReturnType<typeof Modal.confirm>|undefined
function closeDefaultConfirmation(){
 defaultConfirmation?.destroy()
 defaultConfirmation=undefined
}
watch([identity,mutationIdentity,canSetDefault],closeDefaultConfirmation,{flush:'sync'})
function defaultProjectLabel(project:Project){
 return !project.is_default&&project.department_name?`${project.name}（${project.department_name}）`:project.name
}
function confirmDefault(item:Project){
 const previous=globalDefault.value,target=rows.value.find(project=>project.id===item.id)
 if(disposed||!canSetDefault.value||defaultConfirmation||defaultSavingID.value||loading.value||
    !previous?.id||!target?.id||target.is_default||!target.is_active)return
 const id=target.id,expectedID=previous.id,name=defaultProjectLabel(target),oldName=defaultProjectLabel(previous)
 const current=beginMutation()
 const dialog:ReturnType<typeof Modal.confirm>=Modal.confirm({
  centered:true,title:t('workspace.confirmDefault',{name}),content:t('workspace.defaultImpact',{previous:oldName}),
  okText:t('workspace.setDefault'),cancelText:t('workspace.cancel'),
  onCancel(){if(dialog===defaultConfirmation)defaultConfirmation=undefined},
  async onOk(){
   if(dialog!==defaultConfirmation||defaultSavingID.value)return
   if(!current()||!canSetDefault.value){defaultConfirmation=undefined;return}
   const latest=rows.value.find(project=>project.id===id)
   if(!latest?.is_active||latest.is_default||defaultProjectLabel(latest)!==name||
      globalDefault.value?.id!==expectedID||defaultProjectLabel(globalDefault.value)!==oldName){
    defaultConfirmation=undefined
    message.info(t('workspace.defaultChanged'))
    return
   }
   defaultSavingID.value=id
   dialog.update({closable:false,maskClosable:false,keyboard:false,cancelButtonProps:{disabled:true}})
   try{
    await client.put(`/projects/${encodeURIComponent(id)}/default`,{expected_default_id:expectedID})
    if(!current())return
    message.success(t('workspace.defaultSaved',{name}))
   }catch(error){
    if(!current())return
    if(isMutationAcknowledged(error))message.info(apiErrorMessage(error))
    else message.error(apiErrorMessage(error))
   }finally{
    defaultSavingID.value=''
    if(dialog===defaultConfirmation)defaultConfirmation=undefined
   }
   // 并发修改或写入后的授权同步失败也可能改变默认项目，重读目录和权限，不重放写入。
   window.dispatchEvent(new Event('edo:projects-changed'))
   await load()
  },
 })
 defaultConfirmation=dialog
}
const authorizationOpen=ref(false),authorizationLoading=ref(false),authorizationSaving=ref(false),authorizationConfirming=ref(false)
const authorizationProject=ref<Project>(),authorizationSnapshot=ref<ProjectAuthorization>(),authorizationDraft=ref<ProjectMemberAuthorization[]>([])
const authorizationError=ref(''),authorizationConflict=ref(false)
let authorizationReloadPending=false
const canManageAuthorization=computed(()=>auth.authorizationState==='ready'&&!!selected.value&&!!can('project.member.update'))
const authorizationDirty=computed(()=>!!authorizationSnapshot.value&&JSON.stringify(authorizationDraft.value)!==JSON.stringify(authorizationSnapshot.value.members))
const authorizationRoleOptions=computed(()=>authorizationSnapshot.value?.roles.map(role=>({value:role.id,label:role.display_name||role.name}))??[])
const authorizationPermissionOptions=computed(()=>authorizationSnapshot.value?.catalog.map(item=>({value:item.code,label:`${item.resource_name} · ${item.action_name}`}))??[])
let authorizationEpoch=0,authorizationSession=0,authorizationController:AbortController|undefined,authorizationConfirmation:ReturnType<typeof Modal.confirm>|undefined
const diagnosticOpen=ref(false),diagnosticUser=ref(''),diagnosticPermission=ref('')
const diagnosticResult=ref<PermissionDiagnosis>(),diagnosticError=ref(''),diagnosticBusy=ref(false)
const diagnosticMembers=computed(()=>authorizationSnapshot.value?.members.map(item=>({value:item.user_id,label:authorizationMemberLabel(item.user_id)}))??[])
const diagnosticRoles=computed(()=>authorizationRoleOptions.value.filter(item=>diagnosticResult.value?.role_ids.includes(item.value)).map(item=>item.label).join('、'))
let diagnosticController:AbortController|undefined
function clearDiagnosis(){
 diagnosticController?.abort()
 diagnosticController=undefined
 diagnosticBusy.value=false
 diagnosticResult.value=undefined
 diagnosticError.value=''
}
watch([diagnosticUser,diagnosticPermission,diagnosticOpen],clearDiagnosis,{flush:'sync'})
async function checkPermission(){
 const id=authorizationProject.value?.id
 if(!id||!diagnosticOpen.value||diagnosticBusy.value||!canManageAuthorization.value||authorizationConflict.value||
    !diagnosticMembers.value.some(o=>o.value===diagnosticUser.value)||!authorizationPermissionOptions.value.some(o=>o.value===diagnosticPermission.value))return
 clearDiagnosis()
 const controller=new AbortController(),current=authorizationContext()
 diagnosticController=controller
 diagnosticBusy.value=true
 try{
  const result=await diagnoseProjectPermission(id,diagnosticUser.value,diagnosticPermission.value,controller.signal)
  if(current()&&!controller.signal.aborted)diagnosticResult.value=result
 }catch(error){
  if(current()&&!controller.signal.aborted)diagnosticError.value=apiErrorMessage(error)
 }finally{
  if(controller===diagnosticController){diagnosticBusy.value=false;diagnosticController=undefined}
 }
}
function invalidateAuthorization(){
 clearDiagnosis()
 diagnosticOpen.value=false;diagnosticUser.value='';diagnosticPermission.value=''
 authorizationEpoch++;authorizationController?.abort();authorizationController=undefined
 authorizationConfirmation?.destroy();authorizationConfirmation=undefined
 authorizationLoading.value=false;authorizationSaving.value=false;authorizationConfirming.value=false
}
function closeAuthorization(){
 authorizationSession++
 invalidateAuthorization();authorizationOpen.value=false;authorizationProject.value=undefined;authorizationSnapshot.value=undefined
 authorizationDraft.value=[];authorizationError.value='';authorizationConflict.value=false
 authorizationReloadPending=false
}
function pauseAuthorization(){
 // 中止写请求不能证明服务端未写入，旧版本必须在显式重读后才可再次保存。
 if(authorizationSaving.value){authorizationConflict.value=true;authorizationError.value=t('projectInfrastructureAuthorization.writeUnknown')}
 invalidateAuthorization()
}
function authorizationContext(){
 const epoch=authorizationEpoch,scope=mutationIdentity(),subject=identity(),id=authorizationProject.value?.id
 return()=>!disposed&&authorizationOpen.value&&epoch===authorizationEpoch&&scope===mutationIdentity()&&subject===identity()&&canManageAuthorization.value&&id===authorizationProject.value?.id&&id===selected.value?.project.id
}
function reportAuthorizationError(error:unknown,current:()=>boolean,subject:string,scope:string,session:number){
 if(axios.isCancel(error))return
 if(current())authorizationError.value=apiErrorMessage(error)
 // 真实拒绝可能先触发公共客户端重新核验；同一身份仍需看到本次拒绝。
 else if(!disposed&&session===authorizationSession&&authorizationOpen.value&&subject===identity()&&scope===mutationIdentity()&&auth.authorizationState!=='ready'&&axios.isAxiosError(error)&&error.response?.status===403)authorizationError.value=apiErrorMessage(error)
}
async function loadAuthorization(){
 if(!authorizationOpen.value||!authorizationProject.value||!canManageAuthorization.value||authorizationSaving.value)return
 invalidateAuthorization()
 authorizationReloadPending=false
 const id=authorizationProject.value.id,current=authorizationContext(),controller=new AbortController(),subject=identity(),scope=mutationIdentity(),session=authorizationSession
 authorizationController=controller;authorizationLoading.value=true;authorizationError.value=''
 if(authorizationSnapshot.value)authorizationConflict.value=true
 try{
  const value=await getProjectAuthorization(id,controller.signal)
  if(!current())return
  authorizationSnapshot.value=value
  authorizationDraft.value=value.members.map(item=>({...item,role_ids:[...item.role_ids],allow:[...item.allow],deny:[...item.deny]}))
  authorizationConflict.value=false
 }catch(error){reportAuthorizationError(error,current,subject,scope,session)}
 finally{if(current())authorizationLoading.value=false}
}
function showAuthorization(){
 if(!canManageAuthorization.value||!selected.value||authorizationOpen.value)return
 authorizationProject.value={...selected.value.project};authorizationOpen.value=true;void loadAuthorization()
}
function reloadAuthorization(){
 if(!canManageAuthorization.value||!authorizationOpen.value||authorizationLoading.value||authorizationSaving.value||authorizationConfirming.value)return
 if(!authorizationDirty.value){void loadAuthorization();return}
 const current=authorizationContext()
 authorizationConfirming.value=true
 authorizationConfirmation=Modal.confirm({centered:true,title:t('projectAuthorization.confirmReload'),content:t('projectAuthorization.reloadHint'),okText:t('projectAuthorization.reload'),cancelText:t('workspace.cancel'),
  onOk(){if(!current())return;authorizationConfirming.value=false;authorizationConfirmation=undefined;return loadAuthorization()},
  onCancel(){if(!current())return;authorizationConfirming.value=false;authorizationConfirmation=undefined},
 })
}
function authorizationMemberLabel(userID:string){
 const item=selected.value?.members.find(item=>item.user_id===userID)??selected.value?.users.find(item=>item.id===userID)
 return item?memberOptionLabel(item):userID
}
function saveAuthorization(){
 if(!canManageAuthorization.value||!authorizationProject.value||!authorizationSnapshot.value||authorizationLoading.value||authorizationSaving.value||authorizationConfirming.value||authorizationConflict.value)return
 const id=authorizationProject.value.id,current=authorizationContext(),inherited=authorizationSnapshot.value.mode==='inherited',subject=identity(),scope=mutationIdentity(),session=authorizationSession
 const payload={revision:authorizationSnapshot.value.revision,members:authorizationDraft.value.map(item=>({...item,role_ids:[...item.role_ids],allow:[...item.allow],deny:[...item.deny]}))}
 authorizationConfirming.value=true
 authorizationConfirmation=Modal.confirm({centered:true,title:t(inherited?'projectAuthorization.enable':'projectAuthorization.confirmSave'),
  content:h('div',[h('p',authorizationProject.value.name),h('p',t(inherited?'projectAuthorization.enableHint':'projectAuthorization.saveHint'))]),
  okText:t(inherited?'projectAuthorization.enable':'workspace.save'),cancelText:t('workspace.cancel'),
  onCancel(){if(!current())return;authorizationConfirming.value=false;authorizationConfirmation=undefined},
  async onOk(){
   if(!current()||authorizationSaving.value)return
   const controller=new AbortController();authorizationController=controller;authorizationSaving.value=true;authorizationError.value=''
   authorizationConfirmation?.update({closable:false,maskClosable:false,keyboard:false,cancelButtonProps:{disabled:true}})
   try{
    await updateProjectAuthorization(id,payload,controller.signal)
    if(!current())return
    closeAuthorization();message.success(t('projectAuthorization.saved'))
    window.dispatchEvent(new CustomEvent('edo:permissions-stale',{detail:{project:typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??''}}))
   }catch(error){
    reportAuthorizationError(error,current,subject,scope,session)
    if(!current())return
    if(axios.isCancel(error)){authorizationConflict.value=true;authorizationError.value=t('projectInfrastructureAuthorization.writeUnknown');return}
    if(axios.isAxiosError(error)&&error.response?.status===409)authorizationConflict.value=true
    if(isMutationAcknowledged(error))authorizationConflict.value=true
   }finally{
    if(current()){authorizationSaving.value=false;authorizationConfirming.value=false;authorizationConfirmation=undefined}
   }
  },
 })
}
watch(()=>[selected.value?.project.id,selected.value?.members.map(item=>item.user_id).sort().join('\n')] as const,([id,members],[oldID,oldMembers])=>{
 if(!authorizationOpen.value)return
 if(id!==oldID){closeAuthorization();return}
 if(members!==oldMembers){pauseAuthorization();authorizationReloadPending=true;authorizationConflict.value=true;void loadAuthorization()}
},{flush:'sync'})
const detailAuthorizationIdentity=()=>JSON.stringify([selected.value?.project.id,[...(selected.value?.permissions??[])].sort()])
watch([identity,mutationIdentity,detailAuthorizationIdentity],()=>{closeAuthorization();closeInfrastructureAuthorization();detailController?.abort();detailController=undefined;revision++},{flush:'sync'})
async function load(){
 if(disposed||!authorizationAvailable())return
 loadController?.abort();const controller=new AbortController();loadController=controller
 const request=++loadRevision,scope=identity(),current=()=>!disposed&&request===loadRevision&&authorizationAvailable()&&scope===identity()
 loading.value=true
 try{
  const projects=(await client.get<{projects:Project[]}>('/projects?scope=manage',{signal:controller.signal})).data.projects
  if(!current())return
  rows.value=projects
  const items=auth.canAny(['department.read'])?(await client.get<{departments:typeof departments.value}>('/departments',{signal:controller.signal})).data.departments:[]
  if(!current())return
  departments.value=items
 }catch(error){if(current()&&!axios.isCancel(error))message.error(apiErrorMessage(error))}finally{if(request===loadRevision){loading.value=false;loadController=undefined}}
}
async function detail(id:string){
 if(disposed||!authorizationAvailable()||rows.value.some(item=>item.id===id&&item.can_inspect===false))return
 detailController?.abort();const controller=new AbortController();detailController=controller
 const request=++revision,scope=identity(),current=()=>!disposed&&request===revision&&authorizationAvailable()&&scope===identity()
 try{const value=(await client.get<Detail>(`/projects/${encodeURIComponent(id)}`,{signal:controller.signal})).data;if(!current())return;selected.value=value;member.user_id='';open.value=true}
 catch(error){if(current()&&!axios.isCancel(error))message.error(apiErrorMessage(error))}
 finally{if(request===revision)detailController=undefined}
}
function closeDetail(){closeAuthorization();closeInfrastructureAuthorization();detailController?.abort();detailController=undefined;revision++;open.value=false;selected.value=null}
function edit(item?:Project){if(item&&!canManageProject(item))return;editingID.value=item?.id||'';Object.assign(form,{name:item?.name||'',description:item?.description||'',department_id:item?.department_id||auth.user?.department_id||'',is_active:item?.is_active??true});formOpen.value=true}
async function save(){
 if(!authorizationAvailable()||!form.name.trim()||saving.value||editingID.value&&rows.value.some(item=>item.id===editingID.value&&!canManageProject(item)))return
 const current=beginMutation();saving.value=true
 try{
  if(editingID.value)await client.put(`/projects/${editingID.value}`,form);else await client.post('/projects',form)
  if(!current())return
  formOpen.value=false;message.success(t('workspace.saved'));window.dispatchEvent(new Event('edo:projects-changed'))
  await load();if(current()&&open.value&&selected.value)await detail(selected.value.project.id)
 }catch(error){mutationError(error,current)}finally{saving.value=false}
}
function memberOptionLabel(item:{username:string;nickname:string;department_name?:string}){
 const name=item.nickname&&item.nickname!==item.username?`${item.nickname}（${item.username}）`:item.username
 return item.department_name?`${name} · ${item.department_name}`:name
}
function memberTarget(userID:string){
 const state=selected.value
 if(!state)return undefined
 return state.users.find(item=>item.id===userID)
}
function addMember(){
 const state=selected.value
 if(!state||state.project.is_default||saving.value||!member.user_id)return
 const {project}=state,target=memberTarget(member.user_id)
 if(!project.name||!target)return
 const id=project.id,userID=member.user_id,userName=target.nickname&&target.nickname!==target.username?`${target.nickname}（${target.username}）`:target.username
 const current=beginMutation()
 Modal.confirm({title:t('workspace.confirmAddMember'),content:h('div',[
  h('p',`${t('workspace.name')}：${project.name}`),h('p',`${t('workspace.user')}：${userName}`),
 ]),okText:t('workspace.addMember'),cancelText:t('workspace.cancel'),async onOk(){
  if(!current()||!authorizationAvailable()||saving.value)return
  saving.value=true
  try{await client.put(`/projects/${id}/members/${userID}`);if(!current())return;message.success(t('workspace.saved'));await detail(id)}
  catch(error){if(!mutationError(error,current))throw error}finally{saving.value=false}
 }})
}
function removeMember(userID:string){
 const state=selected.value
 if(!state||state.project.is_default||saving.value)return
 const {project}=state,target=state.members.find(item=>item.user_id===userID)
 if(!project.name||!target)return
 const id=project.id,userName=target.nickname&&target.nickname!==target.username?`${target.nickname}（${target.username}）`:target.username
 const current=beginMutation()
 Modal.confirm({title:t('workspace.confirmRemoveMember'),content:h('div',[
  h('p',`${t('workspace.name')}：${project.name}`),h('p',`${t('workspace.user')}：${userName}`),
 ]),okText:t('workspace.removeMember'),okType:'danger',cancelText:t('workspace.cancel'),async onOk(){
  if(!current()||!authorizationAvailable())return
  saving.value=true
  try{await client.delete(`/projects/${id}/members/${userID}`);if(!current())return;message.success(t('workspace.saved'));await detail(id)}
  catch(error){if(!mutationError(error,current))throw error}finally{saving.value=false}
 }})
}
function remove(item:Project){const current=beginMutation();Modal.confirm({title:t('workspace.confirmDelete'),content:t('workspace.confirmDeleteHint'),okType:'danger',async onOk(){
 if(!current()||!authorizationAvailable())return
 try{await client.delete(`/projects/${item.id}`);if(!current())return;open.value=false;window.dispatchEvent(new Event('edo:projects-changed'));await load()}
 catch(error){if(!mutationError(error,current))throw error}
}})}
function useProject(item:Project){
 if(disposed||auth.authorizationState!=='ready'||!rows.value.some(row=>row.id===item.id&&row.is_active&&row.can_enter))return
 localStorage.setItem('edo.project',item.id);window.location.assign('/applications')
}
watch([()=>auth.authorizationState,identity],([state,scope],[previous,oldScope])=>{
 if(state==='checking'||state==='unavailable'||scope!==oldScope){loadController?.abort();loadController=undefined;loadRevision++;loading.value=false;detailController?.abort();detailController=undefined;revision++}
 if(scope!==oldScope){closeDetail();formOpen.value=false;assignmentOpen.value=false;resourcesOpen.value=false;resourcesProject.value=undefined;rows.value=[];departments.value=[]}
 else if(state==='checking'||state==='unavailable')pauseAuthorization()
 if(authorizationAvailable()&&(previous==='checking'||previous==='unavailable'||scope!==oldScope))void load()
 if(state==='ready'&&authorizationOpen.value&&(!authorizationSnapshot.value||authorizationReloadPending))void loadAuthorization()
}, {flush:'sync'})
onBeforeUnmount(()=>{disposed=true;closeDefaultConfirmation();closeDetail();loadController?.abort();loadRevision++})
onMounted(load)
</script>
<template><section><div class="vben-card projects-card"><PageToolbar><template #filters><a-input-search v-model:value="query" class="workspace-search" allow-clear :placeholder="t('workspace.search')" :aria-label="t('workspace.search')"/></template><a-button @click="load" :aria-label="t('workspace.refresh')" :class="{ 'is-busy': loading }" :aria-busy="loading"><RefreshCw :size="15"/></a-button><a-button v-if="canAssignApplications" @click="assignmentOpen=true"><FolderInput :size="15" aria-hidden="true"/>{{t('applicationAssignment.title')}}</a-button><a-button v-if="auth.canAny(['project.create'])" type="primary" @click="edit()"><Plus :size="15"/>{{t('workspace.create')}}</a-button></PageToolbar><ResourceTable :rows="filtered" :columns="columns" :loading="loading" :details="false"><template #cell-name="{row}"><button v-if="row.can_inspect!==false" class="project-name" @click="detail(String(row.id))">{{row.name}}</button><strong v-else>{{row.name}}</strong><a-tag v-if="row.is_default" class="default-tag">{{t('workspace.default')}}</a-tag><p class="muted">{{row.description||'—'}}</p></template><template #cell-department_id="{row}">{{row.is_default?t('workspace.global'):row.department_name||departments.find(item=>item.id===row.department_id)?.name||auth.user?.department_name||'—'}}</template><template #cell-is_active="{row}"><a-tag :color="row.is_active?'success':'default'">{{row.is_active?t('workspace.enabled'):t('workspace.disabled')}}</a-tag></template><template #cell-updated_at="{row}"><time>{{new Date(String(row.updated_at)).toLocaleString()}}</time></template><template #actions="{row}">
  <a-button v-if="row.can_inspect!==false" size="small" @click="detail(String(row.id))">{{t('workspace.details')}}</a-button>
  <a-button v-if="canViewResources(row as Project)" size="small" class="edo-button-soft" @click="showResources(row as Project)">{{t('projectResources.entry')}}</a-button>
  <a-button v-if="canSetDefault&&globalDefault&&row.is_active&&!row.is_default" size="small" class="edo-button-soft" data-tone="success"
    :loading="defaultSavingID===row.id" :disabled="loading||!!defaultSavingID" @click="confirmDefault(row as Project)">{{t('workspace.setDefault')}}</a-button>
  <a-button v-if="row.is_active&&row.can_enter" size="small" :disabled="auth.authorizationState!=='ready'" @click="useProject(row as Project)">{{t('workspace.useProject')}}</a-button>
</template></ResourceTable></div>
<ProjectResourcesDrawer v-if="resourcesOpen" v-model:open="resourcesOpen" :project="resourcesProject"/>
<ApplicationProjectAssignmentModal v-if="assignmentOpen" v-model:open="assignmentOpen" @completed="load"/>
<ResourceDetailDrawer v-model:open="open" :title="selected?.project.name" @close="closeDetail"><template v-if="hasDetailActions" #actions><a-button v-if="canReadInfrastructureAuthorization" @click="showInfrastructureAuthorization">{{t('projectInfrastructureAuthorization.title')}}</a-button><a-button v-if="selected&&can('project.update')" @click="edit(selected.project)">{{t('workspace.edit')}}</a-button><a-button v-if="selected&&!selected.project.is_default&&can('project.delete')" danger @click="remove(selected.project)">{{t('workspace.remove')}}</a-button></template><template v-if="selected"><section class="resource-detail-section"><div class="project-members-heading"><h4>{{t('workspace.members')}}</h4><a-button v-if="can('project.member.update')" :disabled="!canManageAuthorization" size="small" @click="showAuthorization">{{t('projectAuthorization.title')}}</a-button></div><template v-if="hasDetailPermission('project.member.update')"><p v-if="selected.project.is_default" class="project-authorization-hint">{{t('workspace.defaultHint')}}</p><div v-else class="member-add"><a-select :disabled="!authorizationAvailable()||saving" :value="member.user_id||undefined" @update:value="member.user_id=String($event||'')" :aria-label="t('workspace.user')" show-search option-filter-prop="label" :placeholder="t('workspace.user')" :options="selected.users.map(item=>({value:item.id,label:memberOptionLabel(item)}))"/><a-button type="primary" :disabled="!authorizationAvailable()||!member.user_id||saving" @click="addMember()">{{t('workspace.addMember')}}</a-button></div><div class="project-members"><ResourceTable :rows="selected.members" row-key="user_id" :columns="[{key:'nickname',label:t('workspace.user')},{key:'department_name',label:t('workspace.department'),width:'150px'}]" :details="false"><template v-if="!selected.project.is_default" #actions="{row}"><a-button size="small" danger :disabled="!authorizationAvailable()||saving||(!auth.user?.is_superuser&&row.user_id===auth.user?.id)" @click="removeMember(String(row.user_id))">{{t('workspace.removeMember')}}</a-button></template></ResourceTable></div></template><a-alert v-else :message="t('workspace.noMemberAccess')" type="info"/></section><section class="resource-detail-section"><h4>{{t('workspace.effective')}}</h4><PermissionPreview :codes="selected.permissions" :catalog="selected.catalog"/></section></template></ResourceDetailDrawer>
<ProjectInfrastructureAuthorizationDrawer v-if="infrastructureOpen&&infrastructureProjectID===selected?.project.id" v-model:open="infrastructureOpen" :project-id="infrastructureProjectID" @saved="infrastructureSavedHandler"/>
<a-drawer :open="authorizationOpen" :title="t('projectAuthorization.title')" width="min(760px, 100vw)" :closable="!authorizationSaving" :mask-closable="!authorizationSaving" :keyboard="!authorizationSaving" :body-style="{overflow:'auto'}" @close="closeAuthorization">
  <div class="project-authorization-summary">
    <strong>{{authorizationProject?.name}}</strong>
    <a-tag v-if="authorizationSnapshot">{{t(`projectAuthorization.${authorizationSnapshot.mode}`)}}</a-tag>
    <a-button size="small" :loading="authorizationLoading" :disabled="!canManageAuthorization||authorizationLoading||authorizationSaving||authorizationConfirming" @click="reloadAuthorization">{{t('projectAuthorization.reload')}}</a-button>
  </div>
  <div class="project-authorization-feedback" role="status" aria-live="polite">
    <span v-if="authorizationLoading">{{t('projectAuthorization.loading')}}</span>
    <a-alert v-if="authorizationError" type="error" show-icon :message="authorizationError"/>
    <a-alert v-if="authorizationConflict&&!authorizationLoading" type="warning" show-icon :message="t('projectAuthorization.conflict')"/>
  </div>
  <template v-if="authorizationSnapshot">
    <p class="project-authorization-hint">{{t(authorizationSnapshot.mode==='inherited'?'projectAuthorization.inheritedHint':'projectAuthorization.independentHint')}}</p>
    <p class="project-authorization-hint">{{t('projectAuthorization.denyHint')}}</p>
    <template v-if="canManageAuthorization&&authorizationSnapshot.members.length&&!authorizationConflict&&!authorizationLoading">
      <a-button size="small" :aria-expanded="diagnosticOpen" :disabled="authorizationSaving||authorizationConfirming" @click="diagnosticOpen=!diagnosticOpen">{{t('projectAuthorization.diagnosis')}}</a-button>
      <div v-if="diagnosticOpen" class="permission-diagnosis">
        <a-select :value="diagnosticUser||undefined" @update:value="diagnosticUser=$event" show-search option-filter-prop="label" :aria-label="t('projectAuthorization.member')" :placeholder="t('projectAuthorization.member')" :options="diagnosticMembers"/>
        <a-select :value="diagnosticPermission||undefined" @update:value="diagnosticPermission=$event" show-search option-filter-prop="label" :aria-label="t('projectAuthorization.action')" :placeholder="t('projectAuthorization.action')" :options="authorizationPermissionOptions"/>
        <a-button type="primary" :loading="diagnosticBusy" :disabled="!diagnosticUser||!diagnosticPermission||diagnosticBusy" @click="checkPermission">{{t('projectAuthorization.check')}}</a-button>
        <div v-if="diagnosticResult" role="status">
          <a-tag :color="diagnosticResult.allowed?'success':'error'">{{t(diagnosticResult.allowed?'projectAuthorization.granted':'projectAuthorization.denied')}}</a-tag>
          {{t('projectAuthorization.'+diagnosticResult.mode)}} · {{t('projectAuthorization.'+diagnosticResult.reason)}}
          <div v-if="diagnosticRoles">{{t('projectAuthorization.roles')}} · {{diagnosticRoles}}</div>
          <p class="project-authorization-hint">{{t('projectAuthorization.scope')}}</p>
        </div>
        <a-alert v-if="diagnosticError" type="error" :message="diagnosticError"/>
      </div>
    </template>
    <a-collapse :bordered="false" class="project-authorization-roles">
      <a-collapse-panel key="roles" :header="t('projectAuthorization.rolePermissions')">
        <a-collapse :bordered="false">
          <a-collapse-panel v-for="role in authorizationSnapshot.roles" :key="role.id" :header="role.display_name||role.name">
            <PermissionPreview :codes="role.permissions" :catalog="authorizationSnapshot.catalog"/>
          </a-collapse-panel>
        </a-collapse>
      </a-collapse-panel>
    </a-collapse>
    <a-empty v-if="!authorizationDraft.length" :description="t('projectAuthorization.empty')"/>
    <a-form layout="vertical" :disabled="authorizationLoading||authorizationSaving||authorizationConfirming||authorizationConflict||!canManageAuthorization">
      <section v-for="item in authorizationDraft" :key="item.user_id" class="project-authorization-member">
        <h4 class="edo-drawer-section-heading">{{authorizationMemberLabel(item.user_id)}}</h4>
        <a-form-item :label="t('projectAuthorization.roles')">
          <a-select v-model:value="item.role_ids" mode="multiple" show-search option-filter-prop="label" :aria-label="`${authorizationMemberLabel(item.user_id)} · ${t('projectAuthorization.roles')}`" :placeholder="t('projectAuthorization.noRoles')" :options="authorizationRoleOptions"/>
        </a-form-item>
        <a-collapse :bordered="false">
          <a-collapse-panel key="overrides" :header="t('projectAuthorization.overrides')">
            <a-form-item :label="t('projectAuthorization.allow')">
              <a-select v-model:value="item.allow" mode="multiple" show-search option-filter-prop="label" :aria-label="`${authorizationMemberLabel(item.user_id)} · ${t('projectAuthorization.allow')}`" :options="authorizationPermissionOptions.map(option=>({...option,disabled:item.deny.includes(option.value)}))"/>
            </a-form-item>
            <a-form-item :label="t('projectAuthorization.deny')">
              <a-select v-model:value="item.deny" mode="multiple" show-search option-filter-prop="label" :aria-label="`${authorizationMemberLabel(item.user_id)} · ${t('projectAuthorization.deny')}`" :options="authorizationPermissionOptions.map(option=>({...option,disabled:item.allow.includes(option.value)}))"/>
            </a-form-item>
          </a-collapse-panel>
        </a-collapse>
      </section>
    </a-form>
  </template>
  <template #footer><div class="edo-drawer-actions">
    <a-button :disabled="authorizationSaving" @click="closeAuthorization">{{t('workspace.cancel')}}</a-button>
    <a-button type="primary" :loading="authorizationSaving" :disabled="!authorizationSnapshot||!canManageAuthorization||authorizationLoading||authorizationSaving||authorizationConfirming||authorizationConflict" @click="saveAuthorization">{{t(authorizationSnapshot?.mode==='inherited'?'projectAuthorization.enable':'workspace.save')}}</a-button>
  </div></template>
</a-drawer>
<a-drawer v-model:open="formOpen" :title="editingID?t('workspace.edit'):t('workspace.create')" width="min(620px, 94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving"><a-form layout="vertical" :disabled="!authorizationAvailable()||saving" @finish="save"><a-form-item :label="t('workspace.name')" required><a-input v-model:value="form.name" :maxlength="96"/></a-form-item><a-form-item :label="t('workspace.department')"><a-select v-if="auth.user?.is_superuser&&!editingID" v-model:value="form.department_id" :options="departments.map(item=>({value:item.id,label:item.name}))"/><a-input v-else :value="rows.find(item=>item.id===editingID)?.is_default?t('workspace.global'):departments.find(item=>item.id===form.department_id)?.name||rows.find(item=>item.department_id===form.department_id)?.department_name||auth.user?.department_name" disabled/></a-form-item><a-form-item :label="t('workspace.descriptionField')"><a-textarea v-model:value="form.description" :maxlength="255" :rows="3"/></a-form-item><a-form-item v-if="editingID" :label="t('workspace.status')"><a-switch v-model:checked="form.is_active" :disabled="selected?.project.is_default"/></a-form-item></a-form><template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="formOpen=false">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" :disabled="!authorizationAvailable()" @click="save">{{t('workspace.save')}}</a-button></div></template></a-drawer></section></template>
<style scoped>
@media(max-width:760px){
 .projects-card :deep(.resource-row-actions){width:max-content;max-width:min(48vw,200px);flex-wrap:wrap}
}
.permission-diagnosis{display:flex;flex-wrap:wrap;gap:8px;margin-block:10px;align-items:center}
.permission-diagnosis .ant-select{flex:1 1 180px;min-width:0;max-width:100%}
.permission-diagnosis [role=status],.permission-diagnosis .ant-alert{flex:1 0 100%;overflow-wrap:anywhere}
.projects-card{overflow:hidden}.workspace-search{width:300px;flex:0 1 300px}@media(max-width:560px){.workspace-search{width:100%;flex:1 1 100%}}.project-name{border:0;background:none;color:var(--edo-primary);font-weight:600;padding:0;cursor:pointer;font-size:14px}.muted{font-size:12px;color:var(--edo-muted);margin:6px 0;max-width:560px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.default-tag{margin-inline-start:10px}.member-add{display:flex;gap:10px;margin:14px 0;flex-wrap:wrap}.member-add .ant-select{min-width:200px;flex:1}.drawer-actions{display:flex;justify-content:flex-end;gap:8px}.project-members :deep(.resource-table){min-width:620px}.project-members-heading{display:flex;align-items:center;justify-content:space-between;gap:8px}.project-members-heading h4{margin:0}.project-authorization-summary{display:flex;align-items:center;flex-wrap:wrap;gap:8px}.project-authorization-summary strong{overflow-wrap:anywhere;min-width:0}.project-authorization-summary .ant-btn{margin-inline-start:auto}.project-authorization-feedback{min-height:24px;padding-block:6px}.project-authorization-feedback .ant-alert+.ant-alert{margin-top:8px}.project-authorization-hint{color:var(--edo-muted);font-size:13px;line-height:1.6;margin:8px 0}.project-authorization-roles{margin-block:12px}.project-authorization-member{min-width:0;margin-top:16px}.project-authorization-member .ant-select{width:100%;min-width:0}.project-authorization-member .edo-drawer-section-heading{overflow-wrap:anywhere}.project-authorization-member :deep(.ant-select-selection-item-content){overflow:hidden;text-overflow:ellipsis}@media(max-width:560px){.project-authorization-member :deep(.ant-collapse-content-box){padding-inline:8px}}
</style>
