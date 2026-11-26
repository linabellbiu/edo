<script setup lang="ts">
import { computed, h, onMounted, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import { FolderInput, Plus, RefreshCw } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged, type ResourceRecord } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import PageToolbar from '@/components/PageToolbar.vue'
import ResourceTable from '@/components/ResourceTable.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import PermissionPreview from '@/components/PermissionPreview.vue'
import ApplicationProjectAssignmentModal from '@/components/ApplicationProjectAssignmentModal.vue'
import ProjectResourcesDrawer from '@/components/ProjectResourcesDrawer.vue'
interface Project extends ResourceRecord {id:string;name:string;description:string;department_id:string;department_name?:string;is_active:boolean;is_default:boolean;updated_at:string}
interface Role {id:string;display_name:string;permissions:string[]}
interface Member extends ResourceRecord {user_id:string;username:string;nickname:string;role_id:string;role_name:string}
interface Detail {project:Project;members:Member[];users:Array<{id:string;username:string;nickname:string}>;roles:Role[];permissions:string[];catalog:Array<{code:string;resource:string;resource_name:string;action:string;action_name:string;description:string}>}
const {t}=useI18n(),auth=useAuthStore()
const rows=ref<Project[]>([]),departments=ref<Array<{id:string;name:string}>>([]),query=ref(''),loading=ref(false),saving=ref(false),open=ref(false),formOpen=ref(false),editingID=ref(''),selected=ref<Detail|null>(null)
const assignmentOpen=ref(false),resourcesOpen=ref(false),resourcesProject=ref<Project>()
function showResources(project:Project){if(auth.authorizationState!=='ready')return;resourcesProject.value={...project};resourcesOpen.value=true}
const canAssignApplications=computed(()=>auth.authorizationState==='ready'&&auth.canAny(['application.assign'])&&auth.canAny(['application.read']))
const form=reactive({name:'',description:'',department_id:'',is_active:true}),member=reactive({user_id:'',role_id:''}),roleDrafts=reactive<Record<string,string>>({})
const filtered=computed(()=>rows.value.filter(item=>`${item.name} ${item.description}`.toLowerCase().includes(query.value.toLowerCase())))
const columns=computed(()=>[{key:'name',label:t('workspace.name')},{key:'department_id',label:t('workspace.department'),width:'180px'},{key:'is_active',label:t('workspace.status'),width:'110px'},{key:'updated_at',label:t('workspace.updated'),width:'190px'}])
const can=(code:string)=>auth.authorizationState !== 'checking' && auth.authorizationState !== 'unavailable' && (auth.user?.is_superuser||selected.value?.permissions.includes(code)||selected.value?.permissions.includes('*'))
const roleOptions=computed(()=>selected.value?.roles.map(role=>({value:role.id,label:role.display_name,disabled:!auth.user?.is_superuser&&!role.permissions.every(code=>selected.value?.permissions.includes(code))}))||[])
const preview=computed(()=>selected.value?.roles.find(role=>role.id===member.role_id)?.permissions||[])
const authorizationAvailable=()=>auth.authorizationState!=='checking'&&auth.authorizationState!=='unavailable'
const identity=()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,[...(auth.user?.permissions??[])].sort()])
let revision=0,loadRevision=0,disposed=false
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
async function load(){
 if(disposed||!authorizationAvailable())return
 const request=++loadRevision,scope=identity(),current=()=>!disposed&&request===loadRevision&&authorizationAvailable()&&scope===identity()
 loading.value=true
 try{
  const projects=(await client.get<{projects:Project[]}>('/projects')).data.projects
  if(!current())return
  const items=auth.canAny(['department.read'])?(await client.get<{departments:typeof departments.value}>('/departments')).data.departments:[]
  if(!current())return
  rows.value=projects;departments.value=items
 }catch(error){if(current())message.error(apiErrorMessage(error))}finally{if(request===loadRevision)loading.value=false}
}
async function detail(id:string){const request=++revision;try{const value=(await client.get<Detail>(`/projects/${encodeURIComponent(id)}`)).data;if(request!==revision)return;selected.value=value;Object.assign(roleDrafts,Object.fromEntries(value.members.map(item=>[item.user_id,item.role_id])));Object.assign(member,{user_id:'',role_id:''});open.value=true}catch(error){if(request===revision)message.error(apiErrorMessage(error))}}
function closeDetail(){revision++;open.value=false;selected.value=null}
function edit(item?:Project){editingID.value=item?.id||'';Object.assign(form,{name:item?.name||'',description:item?.description||'',department_id:item?.department_id||auth.user?.department_id||'',is_active:item?.is_active??true});formOpen.value=true}
async function save(){
 if(!authorizationAvailable()||!form.name.trim()||saving.value)return
 const current=beginMutation();saving.value=true
 try{
  if(editingID.value)await client.put(`/projects/${editingID.value}`,form);else await client.post('/projects',form)
  if(!current())return
  formOpen.value=false;message.success(t('workspace.saved'));window.dispatchEvent(new Event('edo:projects-changed'))
  await load();if(current()&&open.value&&selected.value)await detail(selected.value.project.id)
 }catch(error){mutationError(error,current)}finally{saving.value=false}
}
function assign(userID:string,roleID:string){
 if(!selected.value||saving.value)return
 const {project,members,users,roles}=selected.value,existing=members.find(item=>item.user_id===userID)
 const target=existing||users.find(item=>item.id===userID),roleName=roleID?roles.find(item=>item.id===roleID)?.display_name:existing?.role_name
 if(!project.name||!target||!roleName)return
 const id=project.id,userName=target.nickname&&target.nickname!==target.username?`${target.nickname}（${target.username}）`:target.username
 const action=roleID?(existing?'confirmUpdateMember':'confirmAddMember'):'confirmRemoveMember'
 const current=beginMutation()
 // 确认信息与实际请求共用本次点击冻结的目标，不跟随后续列表选择变化。
 Modal.confirm({title:t(`workspace.${action}`),content:h('div',[
  h('p',`${t('workspace.name')}：${project.name}`),h('p',`${t('workspace.user')}：${userName}`),h('p',`${t('workspace.role')}：${roleName}`),
 ]),okText:t(roleID?(existing?'workspace.save':'workspace.addMember'):'workspace.removeMember'),cancelText:t('workspace.cancel'),okType:roleID?'primary':'danger',async onOk(){
  if(!current()||!authorizationAvailable())return
  saving.value=true
  try{await client.put(`/projects/${id}/members/${userID}`,{role_id:roleID});if(!current())return;message.success(t('workspace.saved'));await detail(id)}
  catch(error){if(!mutationError(error,current))throw error}finally{saving.value=false}
 }})
}
function remove(item:Project){const current=beginMutation();Modal.confirm({title:t('workspace.confirmDelete'),content:t('workspace.confirmDeleteHint'),okType:'danger',async onOk(){
 if(!current()||!authorizationAvailable())return
 try{await client.delete(`/projects/${item.id}`);if(!current())return;open.value=false;window.dispatchEvent(new Event('edo:projects-changed'));await load()}
 catch(error){if(!mutationError(error,current))throw error}
}})}
function useProject(item:Project){localStorage.setItem('edo.project',item.id);window.location.assign('/applications')}
watch([()=>auth.authorizationState,identity],([state,scope],[previous,oldScope])=>{
 if(state==='checking'||state==='unavailable'||scope!==oldScope){loadRevision++;loading.value=false;closeDetail();formOpen.value=false;assignmentOpen.value=false;resourcesOpen.value=false;resourcesProject.value=undefined;rows.value=[];departments.value=[]}
 if(authorizationAvailable()&&(previous==='checking'||previous==='unavailable'||scope!==oldScope))void load()
}, {flush:'sync'})
onBeforeUnmount(()=>{disposed=true;revision++;loadRevision++})
onMounted(load)
</script>
<template><section><div class="vben-card projects-card"><PageToolbar><a-input-search v-model:value="query" class="workspace-search" allow-clear :placeholder="t('workspace.search')" :aria-label="t('workspace.search')"/><a-button @click="load" :aria-label="t('workspace.refresh')" :class="{ 'is-busy': loading }" :aria-busy="loading"><RefreshCw :size="15"/></a-button><a-button v-if="canAssignApplications" @click="assignmentOpen=true"><FolderInput :size="15" aria-hidden="true"/>{{t('applicationAssignment.title')}}</a-button><a-button v-if="auth.canAny(['project.create'])" type="primary" @click="edit()"><Plus :size="15"/>{{t('workspace.create')}}</a-button></PageToolbar><ResourceTable :rows="filtered" :columns="columns" :loading="loading" :details="false"><template #cell-name="{row}"><button class="project-name" @click="detail(String(row.id))">{{row.name}}</button><a-tag v-if="row.is_default&&row.name!==t('workspace.default')" class="default-tag">{{t('workspace.default')}}</a-tag><p class="muted">{{row.description||'—'}}</p></template><template #cell-department_id="{row}">{{row.department_name||departments.find(item=>item.id===row.department_id)?.name||auth.user?.department_name||'—'}}</template><template #cell-is_active="{row}"><a-tag :color="row.is_active?'success':'default'">{{row.is_active?t('workspace.enabled'):t('workspace.disabled')}}</a-tag></template><template #cell-updated_at="{row}"><time>{{new Date(String(row.updated_at)).toLocaleString()}}</time></template><template #actions="{row}"><a-button size="small" @click="detail(String(row.id))">{{t('workspace.details')}}</a-button><a-button v-if="row.is_active&&auth.authorizationState==='ready'" size="small" class="edo-button-soft" @click="showResources(row as Project)">{{t('projectResources.entry')}}</a-button><a-button v-if="row.is_active" size="small" @click="useProject(row as Project)">{{t('workspace.useProject')}}</a-button></template></ResourceTable></div>
<ProjectResourcesDrawer v-if="resourcesOpen" v-model:open="resourcesOpen" :project="resourcesProject"/>
<ApplicationProjectAssignmentModal v-if="assignmentOpen" v-model:open="assignmentOpen" @completed="load"/>
<ResourceDetailDrawer v-model:open="open" :title="selected?.project.name" @close="closeDetail"><template #actions><a-button v-if="selected&&can('project.update')" @click="edit(selected.project)">{{t('workspace.edit')}}</a-button><a-button v-if="selected&&!selected.project.is_default&&can('project.delete')" danger @click="remove(selected.project)">{{t('workspace.remove')}}</a-button></template><template v-if="selected"><a-alert :message="selected.project.is_default?t('workspace.defaultHint'):t('workspace.note')" type="info" show-icon/><section class="resource-detail-section"><h4>{{t('workspace.members')}}</h4><template v-if="can('project.member.update')"><p class="muted">{{t('workspace.scopedHint')}}</p><div class="member-add"><a-select  :value="member.user_id||undefined" @update:value="member.user_id=String($event||'')" :aria-label="t('workspace.user')" show-search option-filter-prop="label" :placeholder="t('workspace.user')" :options="selected.users.map(item=>({value:item.id,label:item.nickname||item.username}))"/><a-select :value="member.role_id||undefined" @update:value="member.role_id=String($event||'')" :aria-label="t('workspace.role')" show-search option-filter-prop="label" :placeholder="t('workspace.role')" :options="roleOptions"/><a-button type="primary" :disabled="!member.user_id||!member.role_id||saving" @click="assign(member.user_id,member.role_id)">{{t('workspace.addMember')}}</a-button></div><PermissionPreview v-if="member.role_id" :codes="preview" :catalog="selected.catalog"/><div class="project-members"><ResourceTable :rows="selected.members" row-key="user_id" :columns="[{key:'nickname',label:t('workspace.user')},{key:'role_name',label:t('workspace.role')}]" :details="false"><template #cell-role_name="{row}"><a-select v-model:value="roleDrafts[String(row.user_id)]" :options="roleOptions" style="width:190px" :disabled="!auth.user?.is_superuser&&row.user_id===auth.user?.id"/></template><template #actions="{row}"><a-button size="small" :disabled="saving||roleDrafts[String(row.user_id)]===row.role_id" @click="assign(String(row.user_id),roleDrafts[String(row.user_id)]||'')">{{t('workspace.save')}}</a-button><a-button size="small" danger :disabled="saving||(!auth.user?.is_superuser&&row.user_id===auth.user?.id)" @click="assign(String(row.user_id),'')">{{t('workspace.removeMember')}}</a-button></template></ResourceTable></div></template><a-alert v-else :message="t('workspace.noMemberAccess')" type="info"/></section><section class="resource-detail-section"><h4>{{t('workspace.effective')}}</h4><PermissionPreview :codes="selected.permissions" :catalog="selected.catalog"/></section></template></ResourceDetailDrawer>
<a-drawer v-model:open="formOpen" :title="editingID?t('workspace.edit'):t('workspace.create')" width="min(620px, 94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving"><a-form layout="vertical" @finish="save"><a-form-item :label="t('workspace.name')" required><a-input v-model:value="form.name" :maxlength="96"/></a-form-item><a-form-item :label="t('workspace.department')"><a-select v-if="auth.user?.is_superuser&&!editingID" v-model:value="form.department_id" :options="departments.map(item=>({value:item.id,label:item.name}))"/><a-input v-else :value="departments.find(item=>item.id===form.department_id)?.name||rows.find(item=>item.department_id===form.department_id)?.department_name||auth.user?.department_name" disabled/></a-form-item><a-form-item :label="t('workspace.descriptionField')"><a-textarea v-model:value="form.description" :maxlength="255" :rows="3"/></a-form-item><a-form-item v-if="editingID" :label="t('workspace.status')"><a-switch v-model:checked="form.is_active" :disabled="selected?.project.is_default"/></a-form-item></a-form><template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="formOpen=false">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" @click="save">{{t('workspace.save')}}</a-button></div></template></a-drawer></section></template>
<style scoped>.projects-card{overflow:hidden}.workspace-search{width:300px;flex:0 1 300px}@media(max-width:560px){.workspace-search{width:100%;flex:1 1 100%}}.project-name{border:0;background:none;color:var(--edo-primary);font-weight:600;padding:0;cursor:pointer;font-size:14px}.muted{font-size:12px;color:var(--edo-muted);margin:6px 0;max-width:560px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.default-tag{margin-inline-start:10px}.member-add{display:flex;gap:10px;margin:14px 0;flex-wrap:wrap}.member-add .ant-select{min-width:200px;flex:1}.drawer-actions{display:flex;justify-content:flex-end;gap:8px}.project-members :deep(.resource-table){min-width:620px}</style>
