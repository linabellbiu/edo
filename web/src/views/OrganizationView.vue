<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import { Plus, RefreshCw, Building2, FolderClosed, UserRound, UserPlus, MoreHorizontal, ChevronRight, Search } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged, type ResourceRecord } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import { explicitProjectIDs, projectSelectOptions, type ProjectOptionSource } from '@/utils/projectOptions'

interface Department extends ResourceRecord { id:string; parent_id:string; name:string; description:string; member_count:number; is_default:boolean; is_active?:boolean }
interface DepartmentMember {
 id:string
 username:string
 nickname:string
 department_id:string
 department_name?:string
 is_active:boolean
 is_superuser?:boolean
 can_reset_password?:boolean
 role_ids?:string[]
 project_ids?:string[]
 role_names?:Record<string,string>
 permission_overrides?:{ allow:string[]; deny:string[] }
 effective_permissions?:string[]
 last_login_at?:string
}
interface RoleOption { id:string; name?:string; display_name:string; permissions:string[] }
interface PermissionCatalogItem {
 code:string
 scope?:'project'|'platform'
 group?:string
 resource?:string
 resource_name?:string
 action?:string
 action_name?:string
 name?:string
 description?:string
 dangerous?:boolean
}
interface PermissionResource { key:string; name:string; items:PermissionCatalogItem[] }
interface PermissionGroup { name:string; resources:PermissionResource[] }
interface OrganizationNode { key:string; title:string; department?:Department; children:OrganizationNode[] }

const {t}=useI18n(),auth=useAuthStore()
const company=reactive({name:'',description:''}), rows=ref<Department[]>([]), query=ref(''), loading=ref(false), saving=ref(false), companyOpen=ref(false), departmentOpen=ref(false), selected=ref<Department|null>(null)
const companyForm=reactive({name:'',description:''})
const members=ref<DepartmentMember[]>([]),membersLoading=ref(false),membersLoaded=ref(false),membersError=ref(''),memberQuery=ref(''),memberPage=ref(1)
const userStatus=ref<'all'|'active'|'inactive'>('all')
const userRoleID=ref('')
const addUserOpen=ref(false),createUserOpen=ref(false),userDepartmentOpen=ref(false),accessOpen=ref(false)
const createUserSelectOpen=reactive({department:false,roles:false})
const addUserForm=reactive({department_id:'',user_ids:[] as string[]})
const createUserForm=reactive({username:'',nickname:'',password:'',department_id:'',role_ids:[] as string[]})
const userDepartmentForm=reactive({department_id:''})
const passwordTarget=ref<{id:string;username:string;department_id:string;scope:string}|null>(null)
const userPasswordForm=reactive({next:'',confirm:''})
const editingUser=ref<DepartmentMember|null>(null)
const accessForm=reactive({role_ids:[] as string[],project_ids:[] as string[],effects:{} as Record<string,'inherit'|'allow'|'deny'>})
const accessPermissionQuery=ref(''),accessOnlyChanged=ref(false)
const candidateUsers=ref<DepartmentMember[]>([]),candidatesLoading=ref(false),candidatesError=ref('')
const roles=ref<RoleOption[]>([]),permissions=ref<PermissionCatalogItem[]>([]),rolesLoading=ref(false)
const assignableProjects=ref<ProjectOptionSource[]>([]),projectsLoading=ref(false)
const projectOptions=computed(()=>projectSelectOptions(assignableProjects.value))

const canReadMembers=computed(()=>auth.canAny(['user.read','user.create','user.update','user.delete']))
const canReadDepartments=computed(()=>auth.canAny(['department.read','department.create','department.update','department.delete']))
const canLoadDepartments=computed(()=>auth.canAny(['department.read','department.create','department.update','department.delete','user.create','user.update']))
const memberDirectoryAllowed=computed(()=>canReadMembers.value)
const authorizationAvailable=()=>auth.authorizationState!=='checking'&&auth.authorizationState!=='unavailable'
function changeCreateUserSelectOpen(field:'department'|'roles',open:boolean){
 createUserSelectOpen[field]=Boolean(open&&createUserOpen.value&&authorizationAvailable()&&(field!=='department'||auth.user?.is_superuser))
}
function createUserSelectKeydown(field:'department'|'roles',event:KeyboardEvent){
 if(event.key==='Escape'&&createUserSelectOpen[field]){
  event.stopPropagation()
  event.preventDefault()
  createUserSelectOpen[field]=false
 }
}
watch([createUserOpen,()=>auth.user?.is_superuser],([open,superuser])=>{
 if(!open)createUserSelectOpen.department=createUserSelectOpen.roles=false
 else if(!superuser)createUserSelectOpen.department=false
},{flush:'sync'})
const canCreateUser=computed(()=>authorizationAvailable()&&auth.canAny(['user.create']))
const canUpdateUser=computed(()=>authorizationAvailable()&&auth.canAny(['user.update']))
const canDeleteUser=computed(()=>authorizationAvailable()&&auth.canAny(['user.delete']))
const canResetPasswords=computed(()=>auth.authorizationState==='ready'&&Boolean(auth.user?.id)&&canReadMembers.value&&auth.canAny(['user.password.reset']))
const canAddUser=computed(()=>authorizationAvailable()&&Boolean(auth.user?.is_superuser)&&auth.canAny(['user.update'])&&canReadMembers.value)
const knownCanReadRoles=computed(()=>Boolean(auth.user?.is_superuser||['role.read','role.create','role.update','role.delete','user.create','user.update'].some(code=>auth.permissions.has(code))))
const canReadRoles=computed(()=>authorizationAvailable()&&auth.canAny(['role.read','role.create','role.update','role.delete','user.create','user.update']))
const canReadPermissions=computed(()=>authorizationAvailable()&&auth.canAny(['role.read','role.create','role.update','role.delete','user.update']))

function canDelegatePermission(code:string){
 if(!authorizationAvailable())return false
 if(auth.user?.is_superuser)return true
 // 项目权限不在账号配置里判定：能否使用取决于该用户是否有项目访问范围。
 if(permissionScopes.value.get(code)==='project')return true
 return auth.permissions.has(code)
}
const permissionScopes=computed(()=>new Map(permissions.value.map(item=>[item.code,item.scope])))
function canCreateUserInDepartment(department?:Department|null){
 if(!canCreateUser.value)return false
 if(auth.user?.is_superuser)return department?true:rows.value.length>0
 const own=auth.user?.department_id||''
 if(!own)return false
 return department?department.id===own:true
}
function canAddUserToDepartment(department?:Department|null){
 return canAddUser.value&&(department?true:rows.value.length>0)
}
function canManageUserAccess(item:DepartmentMember){
 if(!authorizationAvailable()||!auth.canAny(['user.update'])||item.is_superuser||item.id===auth.user?.id)return false
 if(auth.user?.is_superuser)return true
 const roleByID=new Map(roles.value.map(role=>[role.id,role]))
 const roleOK=(item.role_ids||[]).every(id=>{
  const role=roleByID.get(id)
  return Boolean(role&&role.permissions.every(permission=>canDelegatePermission(permission)))
 })
 const allowOK=(item.permission_overrides?.allow||[]).every(permission=>canDelegatePermission(permission))
 return roleOK&&allowOK
}
function canChangeUserDepartment(item:DepartmentMember){
 return authorizationAvailable()&&Boolean(auth.user?.is_superuser)&&auth.canAny(['user.update'])&&!item.is_superuser&&rows.value.length>0
}
function canResetUserPassword(item:DepartmentMember){
 return canResetPasswords.value&&item.can_reset_password===true&&!item.is_superuser&&!!item.id&&item.id!==auth.user?.id
}
function canToggleUser(item:DepartmentMember){
 return authorizationAvailable()&&auth.canAny(['user.update'])&&!item.is_superuser&&item.id!==auth.user?.id
}
function canRemoveUser(item:DepartmentMember){
 return authorizationAvailable()&&auth.canAny(['user.delete'])&&!item.is_superuser&&item.id!==auth.user?.id
}

const departmentOptions=computed(()=>rows.value.filter(row=>row.is_active!==false).map(row=>({value:row.id,label:row.name})))
const departmentNames=computed(()=>new Map(rows.value.map(row=>[row.id,row.name])))
const movableUserOptions=computed(()=>candidateUsers.value
 .filter(user=>!user.is_superuser&&user.department_id!==addUserForm.department_id)
 .map(user=>{
  const deptName=departmentNames.value.get(user.department_id)||user.department_name||t('workspace.parentUnavailable')
  const display=user.nickname?`${user.nickname} (${user.username})`:user.username
  return {value:user.id,label:`${display} · ${deptName}`}
 }))
const delegableRoleOptions=computed(()=>roles.value.map(item=>{
 const disabled=!item.permissions.every(code=>canDelegatePermission(code))
 return {value:item.id,label:disabled?`${item.display_name}（超出可委派范围）`:item.display_name,disabled}
}))
const userRoleLabels=computed(()=>new Map(members.value.map(item=>[
 item.id,
 (item.role_ids||[]).map(id=>({id,name:item.role_names?.[id]?.trim()||t('workspace.unknownRole')})),
])))
const userRoleOptions=computed(()=>{
 const names=new Map<string,string>()
 for(const member of scopedMembers.value){
  for(const item of userRoleLabels.value.get(member.id)||[])names.set(item.id,item.name)
 }
 return [...names].map(([value,label])=>({value,label}))
})

const membersByDepartment=computed(()=>{
 const result=new Map<string,DepartmentMember[]>()
 for(const member of members.value){const group=result.get(member.department_id)||[];group.push(member);result.set(member.department_id,group)}
 return result
})
const form=reactive({id:'',name:'',description:'',parent_id:''})
const filtered=computed(()=>rows.value.filter(row=>`${row.name} ${row.description}`.toLowerCase().includes(query.value.trim().toLowerCase())))
const expandedKeys=ref<string[]>(['company'])
const treeData=computed<OrganizationNode[]>(()=>{
 const ordered=[...rows.value].sort((a,b)=>Number(!!b.is_default)-Number(!!a.is_default))
 const nodes=new Map(ordered.map(row=>[row.id,{key:row.id,title:row.name,department:row,children:[]} as OrganizationNode]))
 const roots:OrganizationNode[]=[]
 for(const row of ordered){
  const node=nodes.get(row.id)!,parent=nodes.get(row.parent_id),ancestors=new Set([row.id])
  let ancestor=parent,cycle=false
  while(ancestor){if(ancestors.has(ancestor.key)){cycle=true;break}ancestors.add(ancestor.key);ancestor=nodes.get(ancestor.department?.parent_id||'')}
  if(parent&&!cycle)parent.children.push(node);else roots.push(node)
 }
 const matching=new Set(filtered.value.map(row=>row.id))
 function retain(nodes:OrganizationNode[]):OrganizationNode[]{return nodes.flatMap(node=>{if(!query.value.trim()||matching.has(node.key))return [node];const children=retain(node.children);return children.length?[{...node,children}]:[]})}
 return [{key:'company',title:company.name||t('workspace.company'),children:retain(roots)}]
})
const currentTitle=computed(()=>selected.value?.name||company.name||(canReadDepartments.value?t('workspace.company'):t('nav.users')))
const scopedMembers=computed(()=>{
 if(selected.value)return membersByDepartment.value.get(selected.value.id)||[]
 if(!rows.value.length)return members.value
 const visible=new Set(rows.value.map(row=>row.id))
 return members.value.filter(member=>visible.has(member.department_id))
})
const hasMemberFilters=computed(()=>Boolean(memberQuery.value.trim()||userStatus.value!=='all'||userRoleID.value))
const filteredMembers=computed(()=>{
 const keyword=memberQuery.value.trim().toLowerCase()
 return scopedMembers.value.filter(member=>{
  if(userStatus.value==='active'&&!member.is_active)return false
  if(userStatus.value==='inactive'&&member.is_active)return false
  if(userRoleID.value&&!(member.role_ids||[]).includes(userRoleID.value))return false
  if(!keyword)return true
  const roleText=(userRoleLabels.value.get(member.id)||[]).map(item=>item.name).join(' ')
  const deptName=departmentNames.value.get(member.department_id)||member.department_name||''
  return `${member.nickname} ${member.username} ${deptName} ${roleText}`.toLowerCase().includes(keyword)
 })
})
const membersMissing=computed(()=>rows.value.length>0&&membersLoaded.value&&!scopedMembers.value.length&&(selected.value?selected.value.member_count>0:rows.value.some(row=>row.member_count>0)))
const showMemberActions=computed(()=>canUpdateUser.value||canDeleteUser.value||canResetPasswords.value)
const memberColumns=computed(()=>[
 {title:t('workspace.memberName'),key:'name',width:210},
 {title:t('workspace.department'),key:'department',width:140},
 {title:t('workspace.rolesColumn'),key:'roles',width:200},
 {title:t('workspace.effectivePermissions'),key:'effective_permissions',width:100},
 {title:t('workspace.status'),key:'status',width:96},
 {title:t('workspace.lastLogin'),key:'last_login_at',width:160},
 ...(showMemberActions.value?[{title:t('workspace.actions'),key:'actions',width:148,fixed:'right' as const}]:[]),
])
const memberPagination=computed(()=>({current:memberPage.value,pageSize:15,showSizeChanger:false,hideOnSinglePage:true,showTotal:(count:number)=>t('planList.total',{count}),onChange:(page:number)=>{memberPage.value=page}}))
const userStatusTabs=computed(()=>[
 {key:'all' as const,label:t('workspace.allStatus')},
 {key:'active' as const,label:t('workspace.enabled')},
 {key:'inactive' as const,label:t('workspace.disabled')},
])

const permissionGroups=computed<PermissionGroup[]>(()=>{
 const groups=new Map<string,Map<string,PermissionResource>>()
 for(const item of permissions.value){
  const groupName=item.group||'其他'
  const resourceKey=item.resource||'other'
  if(!groups.has(groupName))groups.set(groupName,new Map())
  const resources=groups.get(groupName)!
  if(!resources.has(resourceKey))resources.set(resourceKey,{key:resourceKey,name:item.resource_name||resourceKey,items:[]})
  resources.get(resourceKey)!.items.push(item)
 }
 return Array.from(groups.entries()).map(([name,resources])=>({name,resources:Array.from(resources.values())}))
})
const accessRolePermissionCodes=computed(()=>{
 const codes=new Set<string>()
 for(const id of accessForm.role_ids){
  for(const permission of roles.value.find(role=>role.id===id)?.permissions||[])codes.add(permission)
 }
 return codes
})
const accessEffectivePermissionCodes=computed(()=>{
 const codes=new Set<string>(accessRolePermissionCodes.value)
 for(const [code,effect] of Object.entries(accessForm.effects)){
  if(effect==='allow')codes.add(code)
 }
 for(const [code,effect] of Object.entries(accessForm.effects)){
  if(effect==='deny')codes.delete(code)
 }
 return codes
})
const accessOverrideCount=computed(()=>Object.values(accessForm.effects).filter(effect=>effect==='allow'||effect==='deny').length)
const filteredAccessPermissionGroups=computed(()=>filterPermissionGroups(permissionGroups.value,accessPermissionQuery.value,item=>!accessOnlyChanged.value||accessForm.effects[item.code]==='allow'||accessForm.effects[item.code]==='deny'))

function filterPermissionGroups(groups:PermissionGroup[],searchText:string,predicate:(item:PermissionCatalogItem)=>boolean){
 const keyword=searchText.trim().toLowerCase()
 return groups.map(group=>({
  name:group.name,
  resources:group.resources.map(resource=>({
   ...resource,
   items:resource.items.filter(item=>predicate(item)&&(!keyword||`${group.name} ${resource.name} ${item.name||''} ${item.description||''} ${item.code}`.toLowerCase().includes(keyword))),
  })).filter(resource=>resource.items.length>0),
 })).filter(group=>group.resources.length>0)
}
function formatLastLogin(value?:string){
 if(!value)return t('workspace.neverLoggedIn')
 const date=new Date(value)
 if(Number.isNaN(date.getTime()))return value
 const pad=(n:number)=>String(n).padStart(2,'0')
 return `${date.getFullYear()}-${pad(date.getMonth()+1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}
function selectOrganizationNode(keys:(string|number)[]){
 const key=String(keys[0]??'')
 if(key==='company')selected.value=null
 else {const row=rows.value.find(row=>row.id===key);if(row)selected.value=row}
}
function memberInitial(member:DepartmentMember){return Array.from(member.nickname||member.username||'?')[0]}
watch([()=>selected.value?.id,memberQuery,userStatus,userRoleID],()=>{memberPage.value=1})
watch(filteredMembers,list=>{if((memberPage.value-1)*15>=list.length)memberPage.value=1})
watch(()=>addUserForm.department_id,departmentID=>{
 if(!departmentID)return
 const blocked=new Set(candidateUsers.value.filter(u=>u.is_superuser||u.department_id===departmentID).map(u=>u.id))
 addUserForm.user_ids=addUserForm.user_ids.filter(id=>!blocked.has(id))
})
const visibleExpandedKeys=computed(()=>query.value.trim()?['company',...rows.value.map(row=>row.id)]:expandedKeys.value)
watch(rows,(current,previous)=>{
 const valid=new Set(['company',...current.map(row=>row.id)]),known=new Set(previous.map(row=>row.id))
 expandedKeys.value=[...new Set([...expandedKeys.value.filter(key=>valid.has(key)),...current.filter(row=>!known.has(row.id)).map(row=>row.id)])]
 if(selected.value)selected.value=current.find(row=>row.id===selected.value?.id)||null
})
function expandNodes(keys:(string|number)[]){if(!query.value.trim())expandedKeys.value=keys.map(String)}
const parentOptions=computed(()=>{
 const descendants=new Set(form.id?[form.id]:[]);let changed=true
 while(changed){changed=false;for(const row of rows.value)if(descendants.has(row.parent_id)&&!descendants.has(row.id)){descendants.add(row.id);changed=true}}
 return [{value:'',label:t('workspace.root')},...rows.value.filter(row=>!descendants.has(row.id)).map(row=>({value:row.id,label:row.name}))]
})
const parentSelection=computed(()=>({value:form.parent_id,label:form.parent_id?rows.value.find(row=>row.id===form.parent_id)?.name||t('workspace.parentUnavailable'):t('workspace.root')}))
const parentValid=computed(()=>parentOptions.value.some(option=>option.value===form.parent_id)||!rows.value.some(row=>row.id===form.parent_id))
function selectParent(value:unknown){if(value&&typeof value==='object'&&'value' in value&&typeof value.value==='string'&&parentOptions.value.some(option=>option.value===value.value))form.parent_id=value.value}
const mutationIdentity=()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??''])
const scopeIdentity=()=>JSON.stringify([mutationIdentity(),auth.user?.is_superuser,[...(auth.user?.permissions??[])].sort()])
let disposed=false,loadRevision=0,mutationIdentityRevision=0,drawerRevision=0
watch(mutationIdentity,()=>{mutationIdentityRevision++},{flush:'sync'})
watch(createUserOpen,()=>{drawerRevision++},{flush:'sync'})
function beginMutation(){const scope=mutationIdentity(),epoch=mutationIdentityRevision;return()=>!disposed&&epoch===mutationIdentityRevision&&scope===mutationIdentity()}
function mutationError(error:unknown,current:()=>boolean){
 const acknowledged=isMutationAcknowledged(error)
 if(!current())return acknowledged
 if(acknowledged){message.info(apiErrorMessage(error));if(authorizationAvailable())void load()}
 else message.error(apiErrorMessage(error))
 return acknowledged
}
function clearUserDrawers(){
 drawerRevision++
 addUserOpen.value=false;createUserOpen.value=false;userDepartmentOpen.value=false;accessOpen.value=false
 editingUser.value=null
 Object.assign(addUserForm,{department_id:'',user_ids:[]})
 Object.assign(createUserForm,{username:'',nickname:'',password:'',department_id:'',role_ids:[]})
 Object.assign(userDepartmentForm,{department_id:''})
 accessForm.role_ids=[];accessForm.effects={};accessPermissionQuery.value='';accessOnlyChanged.value=false
 candidateUsers.value=[];candidatesLoading.value=false;candidatesError.value=''
 roles.value=[];permissions.value=[];rolesLoading.value=false
}
async function loadMembers(current:()=>boolean){
 members.value=[];membersError.value='';membersLoaded.value=false
 if(!canReadMembers.value){membersLoading.value=false;return}
 membersLoading.value=true
 try{
  const result:DepartmentMember[]=[]
  for(let offset=0;current();offset+=200){
   const response=await client.get<{users:DepartmentMember[]}>('/users',{params:{limit:200,offset}})
   if(!current())return
   const page=response.data.users||[]
   result.push(...page)
   if(page.length<200)break
  }
  if(current()){members.value=result;membersLoaded.value=true}
 }catch{if(current())membersError.value=t('workspace.memberLoadFailed')}
 finally{if(current())membersLoading.value=false}
}
let projectsRevision=0
async function loadAssignableProjects(){
 if(projectsLoading.value||assignableProjects.value.length||!authorizationAvailable())return
 const revision=++projectsRevision,scope=scopeIdentity(),current=()=>!disposed&&revision===projectsRevision&&authorizationAvailable()&&scope===scopeIdentity()
 projectsLoading.value=true
 try{
  const response=await client.get<{projects:ProjectOptionSource[]}>('/projects?scope=assignable')
  if(!current())return
  assignableProjects.value=response.data.projects||[]
  accessForm.project_ids=explicitProjectIDs(accessForm.project_ids,assignableProjects.value)
 }catch(error){
  if(current())message.error(apiErrorMessage(error))
 }finally{
  if(current())projectsLoading.value=false
 }
}
async function loadAccessCatalog(current:()=>boolean){
 if(!canReadRoles.value)return
 rolesLoading.value=true
 try{
  const [rolesResponse,permissionsResponse]=await Promise.all([
   client.get<{roles:RoleOption[]}>('/roles'),
   canReadPermissions.value?client.get<{permissions:PermissionCatalogItem[]}>('/permissions'):null,
  ])
  if(!current())return
  roles.value=rolesResponse.data.roles??[]
  permissions.value=permissionsResponse?.data.permissions??[]
 }catch(error){if(current())message.error(apiErrorMessage(error))}
 finally{if(current())rolesLoading.value=false}
}
async function load(){
 if(disposed||!authorizationAvailable())return
 const request=++loadRevision,scope=scopeIdentity(),current=()=>!disposed&&request===loadRevision&&authorizationAvailable()&&scope===scopeIdentity()
 loading.value=true
 const memberRequest=loadMembers(current)
 // 非超管具备 user.update 时预加载角色与权限目录，以便行内准确计算可委派权限范围；
 // 只读用户绝不加载角色或权限目录，超管在打开对应抽屉时再按需读取。
 const catalogRequest=!auth.user?.is_superuser&&auth.canAny(['user.update'])?loadAccessCatalog(current):Promise.resolve()
 try{
  const [organization,departments]=await Promise.all([
   auth.canAny(['organization.read','organization.update'])?client.get('/organization'):null,
   canLoadDepartments.value?client.get('/departments'):null,
  ])
  if(!current())return
  Object.assign(company,organization?.data.organization??{name:'',description:''});rows.value=departments?.data.departments??[]
 }catch(error){if(current())message.error(apiErrorMessage(error))}finally{if(request===loadRevision)loading.value=false}
 await Promise.all([memberRequest,catalogRequest])
}
async function loadCandidateUsers(revision:number,scope:string){
 const current=()=>!disposed&&revision===drawerRevision&&authorizationAvailable()&&scope===scopeIdentity()&&addUserOpen.value
 candidatesLoading.value=true;candidatesError.value=''
 try{
  const result:DepartmentMember[]=[]
  for(let offset=0;current();offset+=200){
   const response=await client.get<{users:DepartmentMember[]}>('/users',{params:{limit:200,offset}})
   if(!current())return
   const page=response.data.users||[]
   result.push(...page)
   if(page.length<200)break
  }
  if(current())candidateUsers.value=result
 }catch{if(current())candidatesError.value=t('workspace.userCandidatesLoadFailed')}
 finally{if(current())candidatesLoading.value=false}
}
function edit(row?:Department){Object.assign(form,{id:row?.id||'',name:row?.name||'',description:row?.description||'',parent_id:row?.parent_id||''});departmentOpen.value=true}
function editCompany(){Object.assign(companyForm,company);companyOpen.value=true}
function addDepartment(parentID=''){edit();form.parent_id=parentID;expandedKeys.value=[...new Set([...expandedKeys.value,'company',...(parentID?[parentID]:[])])]}
function openAddUser(departmentID=selected.value?.id||''){
 if(!canAddUser.value||saving.value)return
 const targetID=departmentID||rows.value[0]?.id||''
 if(!targetID)return
 const revision=++drawerRevision,scope=scopeIdentity()
 Object.assign(addUserForm,{department_id:targetID,user_ids:[]})
 candidateUsers.value=[];candidatesError.value=''
 addUserOpen.value=true
 void loadCandidateUsers(revision,scope)
}
function openCreateUser(departmentID=selected.value?.id||''){
 if(!canCreateUser.value||saving.value)return
 const targetID=auth.user?.is_superuser?(departmentID||rows.value[0]?.id||''):(auth.user?.department_id||'')
 if(!targetID)return
 Object.assign(createUserForm,{username:'',nickname:'',password:'',department_id:targetID,role_ids:[]})
 createUserOpen.value=true
 const revision=++drawerRevision,scope=scopeIdentity()
 void loadAccessCatalog(()=>!disposed&&revision===drawerRevision&&authorizationAvailable()&&scope===scopeIdentity()&&createUserOpen.value)
}
function closeAddUser(){if(!saving.value){drawerRevision++;addUserOpen.value=false;Object.assign(addUserForm,{department_id:'',user_ids:[]});candidatesError.value=''}}
function closeCreateUser(){if(!saving.value){drawerRevision++;createUserOpen.value=false;Object.assign(createUserForm,{username:'',nickname:'',password:'',department_id:'',role_ids:[]})}}
function openUserDepartment(item:DepartmentMember){
 if(!canChangeUserDepartment(item)||saving.value)return
 editingUser.value=item
 userDepartmentForm.department_id=item.department_id
 userDepartmentOpen.value=true
}
function closeUserDepartment(){if(!saving.value){userDepartmentOpen.value=false;editingUser.value=null;userDepartmentForm.department_id=''}}
const passwordTooLong=computed(()=>Array.from(userPasswordForm.next).length>128)
const passwordMismatch=computed(()=>Boolean(userPasswordForm.confirm)&&userPasswordForm.next!==userPasswordForm.confirm)
const passwordValid=computed(()=>Boolean(userPasswordForm.next&&userPasswordForm.confirm)&&!passwordTooLong.value&&!passwordMismatch.value)
function passwordTargetCurrent(){
 const target=passwordTarget.value
 if(!target||disposed||target.scope!==scopeIdentity())return false
 const member=members.value.find(row=>row.id===target.id)
 return !!member&&member.username===target.username&&member.department_id===target.department_id&&canResetUserPassword(member)
}
function clearUserPassword(){
 passwordTarget.value=null
 userPasswordForm.next=userPasswordForm.confirm=''
}
watch(passwordTargetCurrent,current=>{if(!current)clearUserPassword()},{flush:'sync'})
function openUserPassword(item:DepartmentMember){
 if(disposed||saving.value||passwordTarget.value||!canResetUserPassword(item))return
 const member=members.value.find(row=>row.id===item.id)
 if(!member||!canResetUserPassword(member)||member.username!==item.username||member.department_id!==item.department_id)return
 passwordTarget.value={id:member.id,username:member.username,department_id:member.department_id,scope:scopeIdentity()}
}
function closeUserPassword(){if(!saving.value)clearUserPassword()}
async function saveUserPassword(){
 if(saving.value)return
 const target=passwordTarget.value
 if(!target||!passwordTargetCurrent()){clearUserPassword();return}
 if(!passwordValid.value)return
 const identityCurrent=beginMutation()
 const current=()=>identityCurrent()&&passwordTarget.value===target&&passwordTargetCurrent()
 saving.value=true
 try{
  await client.put(`/users/${encodeURIComponent(target.id)}/password`,{new_password:userPasswordForm.next})
  if(!current())return
  clearUserPassword()
  message.success(t('workspace.passwordChanged'))
 }catch(error){
  // 403 会先触发权限复核并清空弹窗。仅向原操作者和原项目反馈本次结果，不恢复旧表单。
  if(!identityCurrent())return
  if(isMutationAcknowledged(error)){
   clearUserPassword()
   message.info(apiErrorMessage(error))
  }else if((error as {response?:{status?:number}})?.response?.status===403){
   clearUserPassword()
   message.error(t('workspace.passwordChangeDenied'))
  }else if(current())message.error(apiErrorMessage(error))
 }finally{
  if(passwordTarget.value===target)userPasswordForm.next=userPasswordForm.confirm=''
  saving.value=false
 }
}
function openAccess(item:DepartmentMember){
 if(!canManageUserAccess(item)||saving.value)return
 const revision=++drawerRevision,scope=scopeIdentity()
 editingUser.value=item
 accessForm.role_ids=[...(item.role_ids||[])]
 accessForm.project_ids=explicitProjectIDs(item.project_ids||[],assignableProjects.value)
 accessForm.effects={}
 accessPermissionQuery.value=''
 accessOnlyChanged.value=false
 for(const code of item.permission_overrides?.allow||[])accessForm.effects[code]='allow'
 for(const code of item.permission_overrides?.deny||[])accessForm.effects[code]='deny'
 accessOpen.value=true
 if(!roles.value.length||!permissions.value.length){
  void loadAccessCatalog(()=>!disposed&&revision===drawerRevision&&authorizationAvailable()&&scope===scopeIdentity()&&accessOpen.value)
 }
}
function closeAccess(){if(!saving.value){drawerRevision++;accessOpen.value=false;editingUser.value=null;accessForm.role_ids=[];accessForm.project_ids=[];accessForm.effects={};accessPermissionQuery.value='';accessOnlyChanged.value=false}}

async function submitAddUsers(){
 if(!authorizationAvailable()||!canAddUser.value||saving.value)return
 if(!addUserForm.department_id){message.warning(t('workspace.selectDepartment'));return}
 if(!addUserForm.user_ids.length){message.warning(t('workspace.selectUsersPlaceholder'));return}
 const identityCurrent=beginMutation(),revision=drawerRevision,current=()=>identityCurrent()&&revision===drawerRevision
 const targetID=addUserForm.department_id,userIDs=[...addUserForm.user_ids]
 saving.value=true
 let succeeded=0
 const remaining:string[]=[]
 try{
  for(const userID of userIDs){
   if(!current())return
   try{
    await client.put(`/users/${encodeURIComponent(userID)}/department`,{department_id:targetID})
    succeeded++
   }catch(error){
    remaining.push(userID)
    if(mutationError(error,current)&&current()){
     succeeded++
     remaining.pop()
    }
   }
  }
  if(!current())return
  if(!remaining.length){
   addUserOpen.value=false
   Object.assign(addUserForm,{department_id:'',user_ids:[]})
   message.success(t('workspace.usersAdded'))
  }else{
   addUserForm.user_ids=remaining
  }
  if(succeeded>0){
   await load()
   if(current())selected.value=rows.value.find(row=>row.id===targetID)||selected.value
  }
 }finally{saving.value=false}
}
async function submitCreateUser(){
 if(!authorizationAvailable()||!canCreateUser.value||saving.value)return
 const username=createUserForm.username.trim(),nickname=createUserForm.nickname.trim(),departmentID=auth.user?.is_superuser?createUserForm.department_id:(auth.user?.department_id||'')
 if(!departmentID){message.warning(t('workspace.selectDepartment'));return}
 if(!username||!createUserForm.password)return
 const identityCurrent=beginMutation(),revision=drawerRevision,current=()=>identityCurrent()&&revision===drawerRevision
 saving.value=true
 try{
  const response=await client.post<{warning?:string}>('/users',{username,nickname,password:createUserForm.password,department_id:departmentID,role_ids:[...createUserForm.role_ids]})
  if(!current())return
  if(response.data?.warning)message.warning(response.data.warning)
  else message.success(t('workspace.userCreated'))
  createUserOpen.value=false
  Object.assign(createUserForm,{username:'',nickname:'',password:'',department_id:'',role_ids:[]})
  await load()
  if(identityCurrent())selected.value=rows.value.find(row=>row.id===departmentID)||selected.value
 }catch(error){
  if(mutationError(error,current)&&current()){
   createUserOpen.value=false
   Object.assign(createUserForm,{username:'',nickname:'',password:'',department_id:'',role_ids:[]})
  }
 }finally{saving.value=false}
}
async function saveUserDepartment(){
 if(!authorizationAvailable()||!editingUser.value||saving.value)return
 if(!userDepartmentForm.department_id){message.warning(t('workspace.selectDepartment'));return}
 const target=editingUser.value,departmentID=userDepartmentForm.department_id
 const current=beginMutation()
 saving.value=true
 try{
  await client.put(`/users/${encodeURIComponent(target.id)}/department`,{department_id:departmentID})
  if(!current())return
  message.success(t('workspace.departmentUpdated'))
  userDepartmentOpen.value=false
  editingUser.value=null
  userDepartmentForm.department_id=''
  await load()
 }catch(error){
  if(mutationError(error,current)&&current()){
   userDepartmentOpen.value=false
   editingUser.value=null
   userDepartmentForm.department_id=''
  }
 }finally{saving.value=false}
}
async function saveAccess(){
 if(!authorizationAvailable()||!editingUser.value||saving.value)return
 const target=editingUser.value
 const allow=Object.entries(accessForm.effects).filter(([,effect])=>effect==='allow').map(([code])=>code)
 const deny=Object.entries(accessForm.effects).filter(([,effect])=>effect==='deny').map(([code])=>code)
 const current=beginMutation()
 saving.value=true
 try{
  await client.put(`/users/${encodeURIComponent(target.id)}/access`,{role_ids:[...accessForm.role_ids],project_ids:explicitProjectIDs(accessForm.project_ids,assignableProjects.value),allow,deny})
  if(!current())return
  message.success(t('workspace.accessSaved'))
  accessOpen.value=false
  editingUser.value=null
  await load()
 }catch(error){
  if(mutationError(error,current)&&current()){
   accessOpen.value=false
   editingUser.value=null
  }
 }finally{saving.value=false}
}
function toggleUser(item:DepartmentMember){
 if(!canToggleUser(item))return
 const nextActive=!item.is_active
 const current=beginMutation()
 Modal.confirm({
  title:`${nextActive?t('workspace.enableUser'):t('workspace.disableUser')} · ${item.nickname||item.username}`,
  content:nextActive?t('workspace.enableUserHint'):t('workspace.disableUserHint'),
  okType:nextActive?'primary':'danger',
  async onOk(){
   if(!current()||!authorizationAvailable())return
   try{
    await client.patch(`/users/${encodeURIComponent(item.id)}/status`,{active:nextActive})
    if(!current())return
    message.success(nextActive?t('workspace.userEnabled'):t('workspace.userDisabled'))
    await load()
   }catch(error){
    if(!mutationError(error,current))throw error
   }
  },
 })
}
function removeUser(item:DepartmentMember){
 if(!canRemoveUser(item))return
 const current=beginMutation()
 Modal.confirm({
  title:`${t('workspace.deleteUserTitle')} · ${item.nickname||item.username}`,
  content:t('workspace.deleteUserHint'),
  okType:'danger',
  async onOk(){
   if(!current()||!authorizationAvailable())return
   try{
    await client.delete(`/users/${encodeURIComponent(item.id)}`)
    if(!current())return
    message.success(t('workspace.userDeleted'))
    await load()
   }catch(error){
    if(!mutationError(error,current))throw error
   }
  },
 })
}
async function saveCompany(){
 if(!authorizationAvailable()||saving.value||!companyForm.name.trim())return
 const current=beginMutation();saving.value=true
 try{await client.put('/organization',{...companyForm});if(!current())return;companyOpen.value=false;message.success(t('workspace.saved'));await load()}
 catch(error){mutationError(error,current)}finally{saving.value=false}
}
async function saveDepartment(){
 if(!authorizationAvailable()||saving.value||!form.name.trim())return
 if(!parentValid.value){message.warning(t('workspace.invalidParent'));return}
 const current=beginMutation();saving.value=true
 try{const response=form.id?await client.put(`/departments/${form.id}`,form):await client.post('/departments',form);if(!current())return;const savedID=response.data.department?.id||form.id;departmentOpen.value=false;message.success(t('workspace.saved'));await load();if(current()&&savedID)selected.value=rows.value.find(row=>row.id===savedID)||null}
 catch(error){mutationError(error,current)}finally{saving.value=false}
}
function remove(row:Department){const current=beginMutation();Modal.confirm({title:`${t('workspace.remove')} · ${row.name}`,content:t('workspace.departmentDeleteHint'),okType:'danger',async onOk(){
 if(!current()||!authorizationAvailable())return
 try{await client.delete(`/departments/${row.id}`);if(!current())return;if(selected.value?.id===row.id)selected.value=null;await load()}
 catch(error){if(!mutationError(error,current))throw error}
}})}
watch([()=>auth.authorizationState,scopeIdentity],([state,scope],[previous,oldScope])=>{
 const scopeChanged=scope!==oldScope||!auth.user
 if(state==='checking'||state==='unavailable'||scopeChanged){
  loadRevision++;loading.value=false;rows.value=[];members.value=[];membersLoading.value=false;membersLoaded.value=false;membersError.value=''
  projectsRevision++;projectsLoading.value=false;assignableProjects.value=[]
  createUserSelectOpen.department=createUserSelectOpen.roles=false
  Modal.destroyAll()
  if(state==='unavailable'||scopeChanged){
   memberQuery.value=query.value='';userStatus.value='all';userRoleID.value=''
   Object.assign(company,{name:'',description:''});Object.assign(companyForm,{name:'',description:''})
   selected.value=null;companyOpen.value=departmentOpen.value=false
   clearUserDrawers()
  }
 }
 if(authorizationAvailable()&&(previous==='checking'||previous==='unavailable'||scopeChanged))void load()
},{flush:'sync'})
onBeforeUnmount(()=>{disposed=true;loadRevision++;drawerRevision++;clearUserPassword()})
onMounted(load)
</script>
<template><section class="organization-directory" :aria-label="t('workspace.organization')">
<div class="directory-workspace vben-card" :class="{'is-single-pane':!canReadDepartments}">
 <aside v-if="canReadDepartments" class="directory-nav" :aria-label="t('workspace.departments')">
  <div class="directory-nav-heading">
   <h2>{{t('workspace.organizationStructure')}}</h2><span>{{rows.length}}</span>
   <a-button class="directory-refresh" size="small" :loading="loading" @click="load"><RefreshCw :size="15" aria-hidden="true"/>{{t('workspace.refresh')}}</a-button>
  </div>
  <a-input-search v-model:value="query" class="directory-tree-search" :placeholder="t('workspace.departmentSearch')" :aria-label="t('workspace.departmentSearch')" allow-clear/>
  <a-spin :spinning="loading" class="directory-tree-area">
   <a-tree class="directory-tree" block-node :show-line="false" :tree-data="treeData" :selected-keys="[selected?.id||'company']" :expanded-keys="visibleExpandedKeys" :auto-expand-parent="false" @expand="expandNodes" @select="selectOrganizationNode">
    <template #switcherIcon="{expanded}"><ChevronRight :size="14" class="directory-chevron" :class="{'is-expanded':expanded}"/></template>
    <template #title="node">
     <div class="directory-tree-node" :class="{'is-company':!node.department}" :data-department-id="node.department?.id">
      <Building2 v-if="!node.department" :size="17" class="directory-node-icon" aria-hidden="true"/><FolderClosed v-else :size="16" class="directory-node-icon" aria-hidden="true"/>
      <span class="directory-node-name" :title="[node.title,node.department?.description||(!node.department?company.description:'')].filter(Boolean).join('\n')">{{node.title}}</span>
      <span v-if="node.department" class="directory-node-count" :aria-label="`${t('workspace.memberCount')} ${node.department.member_count??'—'}`">{{node.department.member_count??'—'}}</span>
      <span class="directory-node-actions" @click.stop @keydown.stop>
       <a-button v-if="auth.canAny(['department.create'])" type="text" size="small" :disabled="loading||saving" :aria-label="node.department?`${t('workspace.addChildDepartment')} ${node.title}`:t('workspace.createDepartment')" @click="addDepartment(node.department?.id||'')"><Plus :size="14"/></a-button>
       <a-dropdown v-if="node.department?auth.canAny(['department.update'])||canAddUserToDepartment(node.department)||canCreateUserInDepartment(node.department)||(!node.department.is_default&&auth.canAny(['department.delete'])):auth.canAny(['organization.update'])" :trigger="['click']">
        <a-button type="text" size="small" :disabled="loading||saving" :aria-label="`${t('workspace.more')} ${node.title}`"><MoreHorizontal :size="15"/></a-button>
        <template #overlay><a-menu>
         <a-menu-item v-if="node.department?auth.canAny(['department.update']):auth.canAny(['organization.update'])" key="edit" @click="node.department?edit(node.department):editCompany()">{{t('workspace.edit')}}</a-menu-item>
         <a-menu-item v-if="node.department&&canAddUserToDepartment(node.department)" key="add-user" @click="openAddUser(node.department.id)">{{t('workspace.addUser')}}</a-menu-item>
         <a-menu-item v-if="node.department&&canCreateUserInDepartment(node.department)" key="create-user" @click="openCreateUser(node.department.id)">{{t('workspace.createUser')}}</a-menu-item>
         <a-menu-item v-if="node.department&&!node.department.is_default&&auth.canAny(['department.delete'])" key="remove" danger @click="remove(node.department)">{{t('workspace.remove')}}</a-menu-item>
        </a-menu></template>
       </a-dropdown>
      </span>
     </div>
    </template>
   </a-tree>
   <p v-if="!loading&&!treeData[0]?.children.length" class="directory-tree-empty">{{query.trim()?t('workspace.noDepartmentMatch'):t('workspace.noDepartments')}}</p>
  </a-spin>
 </aside>
 <section class="directory-main" :aria-label="currentTitle">
  <div v-if="memberDirectoryAllowed||!canReadDepartments||canAddUserToDepartment(selected)||canCreateUserInDepartment(selected)" class="directory-member-toolbar">
   <div v-if="memberDirectoryAllowed" class="directory-member-filters">
    <a-input-search v-model:value="memberQuery" class="directory-member-search" :placeholder="t('workspace.memberSearchFull')" :aria-label="t('workspace.memberSearchFull')" allow-clear/>
    <div class="edo-segmented-tabs directory-status-tabs" role="group" :aria-label="t('workspace.status')">
     <button v-for="item in userStatusTabs" :key="item.key" type="button" class="edo-tab-item" :aria-pressed="userStatus===item.key" @click="userStatus=item.key">{{item.label}}</button>
    </div>
    <a-select :value="userRoleID||undefined" @update:value="userRoleID=String($event||'')" class="directory-role-filter" allow-clear show-search option-filter-prop="label" :placeholder="t('workspace.filterByRole')" :aria-label="t('workspace.filterByRole')" :options="userRoleOptions"/>
   </div>
   <div v-if="!canReadDepartments||canAddUserToDepartment(selected)||canCreateUserInDepartment(selected)" class="directory-member-actions">
    <a-button v-if="!canReadDepartments" :loading="loading||membersLoading" @click="load"><RefreshCw :size="15" aria-hidden="true"/>{{t('workspace.refresh')}}</a-button>
    <a-button v-if="canAddUserToDepartment(selected)" class="edo-button-soft" :disabled="loading||saving" @click="openAddUser(selected?.id||'')"><UserPlus :size="15" aria-hidden="true"/>{{t('workspace.addUser')}}</a-button>
    <a-button v-if="canCreateUserInDepartment(selected)" type="primary" :disabled="loading||saving" @click="openCreateUser(selected?.id||'')"><Plus :size="15" aria-hidden="true"/>{{t('workspace.createUser')}}</a-button>
   </div>
  </div>
  <div v-if="!memberDirectoryAllowed" class="directory-message"><a-alert :message="t('workspace.memberAccessDenied')" type="info" show-icon/></div>
  <div v-else-if="membersError" class="directory-message"><a-alert :message="membersError" type="warning" show-icon/></div>
  <div v-else-if="membersMissing" class="directory-message"><a-alert :message="t('workspace.membersUnavailable')" type="warning" show-icon/></div>
  <a-table v-else class="directory-member-table" :columns="memberColumns" :data-source="filteredMembers" row-key="id" :loading="membersLoading||loading" :pagination="memberPagination" :scroll="{x:860}">
   <template #bodyCell="{column,record}">
    <div v-if="column.key==='name'" class="directory-member" :data-member-id="record.id"><span class="directory-avatar" :class="{'is-disabled':record.is_active===false}" aria-hidden="true">{{memberInitial(record)}}</span><span><strong>{{record.nickname||record.username}}</strong><small>{{record.username}}</small></span></div>
    <template v-else-if="column.key==='department'">
     <button v-if="canReadDepartments&&rows.some(row=>row.id===record.department_id)" type="button" class="directory-department-link" @click="selectOrganizationNode([record.department_id])">{{rows.find(row=>row.id===record.department_id)?.name}}</button>
     <span v-else-if="record.department_name">{{record.department_name}}</span>
     <span v-else class="directory-muted">{{t('workspace.parentUnavailable')}}</span>
    </template>
    <div v-else-if="column.key==='roles'" class="directory-role-tags">
     <a-tag v-if="record.is_superuser" color="blue">{{t('workspace.superuser')}}</a-tag>
     <a-tag v-for="role in (userRoleLabels.get(record.id)||[])" :key="role.id">{{role.name}}</a-tag>
     <span v-if="!record.is_superuser&&!(userRoleLabels.get(record.id)||[]).length" class="directory-muted">—</span>
    </div>
    <span v-else-if="column.key==='effective_permissions'" class="directory-perm-count">{{record.is_superuser?t('workspace.allPermissions'):t('workspace.permissionCount',{count:(record.effective_permissions||[]).length})}}</span>
    <span v-else-if="column.key==='status'" class="directory-member-status" :class="{'is-active':record.is_active===true,'is-disabled':record.is_active===false}"><i v-if="typeof record.is_active==='boolean'" aria-hidden="true"/>{{record.is_active===true?t('workspace.enabled'):record.is_active===false?t('workspace.disabled'):'—'}}</span>
    <span v-else-if="column.key==='last_login_at'" class="directory-muted directory-time">{{formatLastLogin(record.last_login_at)}}</span>
    <div v-else-if="column.key==='actions'" class="directory-row-actions">
     <span v-if="record.is_superuser" class="directory-muted">{{t('workspace.protectedAccount')}}</span>
     <template v-else>
      <a-button v-if="canUpdateUser" type="link" size="small" :disabled="!canManageUserAccess(record)" :title="record.id===auth.user?.id?t('workspace.selfAccessDenied'):canManageUserAccess(record)?t('workspace.configureAccess'):t('workspace.outOfScopeAccess')" @click="openAccess(record)">{{t('workspace.configureAccess')}}</a-button>
      <a-dropdown v-if="canChangeUserDepartment(record)||canResetUserPassword(record)||canToggleUser(record)||canRemoveUser(record)" :trigger="['click']">
       <a-button type="text" size="small" :aria-label="`${t('workspace.more')} ${record.nickname||record.username}`"><MoreHorizontal :size="15"/></a-button>
       <template #overlay><a-menu>
        <a-menu-item v-if="canChangeUserDepartment(record)" key="department" @click="openUserDepartment(record)">{{t('workspace.changeDepartment')}}</a-menu-item>
        <a-menu-item v-if="canResetUserPassword(record)" key="password" @click="openUserPassword(record)">{{t('workspace.changePassword')}}</a-menu-item>
        <a-menu-item v-if="canToggleUser(record)" key="status" @click="toggleUser(record)">{{record.is_active?t('workspace.disableUser'):t('workspace.enableUser')}}</a-menu-item>
        <a-menu-divider v-if="(canChangeUserDepartment(record)||canResetUserPassword(record)||canToggleUser(record))&&canRemoveUser(record)"/>
        <a-menu-item v-if="canRemoveUser(record)" key="delete" danger @click="removeUser(record)">{{t('workspace.deleteUser')}}</a-menu-item>
       </a-menu></template>
      </a-dropdown>
     </template>
    </div>
   </template>
   <template #emptyText><div class="directory-empty"><UserRound :size="30" aria-hidden="true"/><p>{{!membersLoaded?t('workspace.loading'):hasMemberFilters?t('workspace.noMatchingMembers'):t('workspace.noMembers')}}</p></div></template>
  </a-table>
 </section>
</div>
<a-drawer v-model:open="companyOpen" :title="t('workspace.company')" width="min(560px,94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving"><a-form layout="vertical"><a-form-item :label="t('workspace.companyName')" required><a-input v-model:value="companyForm.name" :maxlength="96"/></a-form-item><a-form-item :label="t('workspace.companyDescription')"><a-textarea v-model:value="companyForm.description" :rows="3" :maxlength="255"/></a-form-item></a-form><template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="companyOpen=false">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" @click="saveCompany">{{t('workspace.save')}}</a-button></div></template></a-drawer>
<a-drawer v-model:open="departmentOpen" :title="form.id?t('workspace.edit'):t('workspace.createDepartment')" width="min(560px,94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving"><a-form :model="form" name="org-department" layout="vertical" :disabled="saving||!authorizationAvailable()"><a-form-item name="name" :label="t('workspace.departmentName')" required><a-input v-model:value="form.name" :maxlength="64"/></a-form-item><a-form-item name="parent_id" :label="t('workspace.parent')" :extra="t('workspace.departmentHint')" :validate-status="parentValid?'':'error'" :help="parentValid?undefined:t('workspace.invalidParent')"><a-select :value="parentSelection" label-in-value show-search option-filter-prop="label" :aria-label="t('workspace.parent')" :options="parentOptions" @change="selectParent"/></a-form-item><a-form-item name="description" :label="t('workspace.descriptionField')"><a-textarea v-model:value="form.description" :rows="3" :maxlength="255"/></a-form-item></a-form><template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="departmentOpen=false">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" :disabled="!authorizationAvailable()||!parentValid" @click="saveDepartment">{{t('workspace.save')}}</a-button></div></template></a-drawer>
<a-drawer :open="addUserOpen" :title="t('workspace.addUsersToDepartment')" width="min(560px,94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="closeAddUser">
 <a-alert type="warning" show-icon :message="t('workspace.departmentTransferImpact')" class="drawer-alert"/>
 <a-alert v-if="candidatesError" type="error" show-icon :message="candidatesError" class="drawer-alert"/>
 <a-form layout="vertical" :disabled="saving">
  <a-form-item :label="t('workspace.department')" required><a-select v-model:value="addUserForm.department_id" show-search option-filter-prop="label" :placeholder="t('workspace.selectDepartment')" :options="departmentOptions"/></a-form-item>
  <a-form-item :label="t('workspace.selectUsers')" required><a-select v-model:value="addUserForm.user_ids" mode="multiple" show-search option-filter-prop="label" :loading="candidatesLoading" :placeholder="t('workspace.selectUsersPlaceholder')" :not-found-content="t('workspace.noMovableUsers')" :options="movableUserOptions"/></a-form-item>
 </a-form>
 <template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="closeAddUser">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" :disabled="!addUserForm.department_id||!addUserForm.user_ids.length" @click="submitAddUsers">{{t('workspace.addUser')}}</a-button></div></template>
</a-drawer>
<a-drawer :open="createUserOpen" root-class-name="org-user-drawer" :title="t('workspace.createUser')" width="min(560px,94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="closeCreateUser">
 <a-form name="org-user" :model="createUserForm" layout="vertical" :disabled="saving||!authorizationAvailable()">
  <a-form-item name="username" :label="t('workspace.username')" required><a-input v-model:value="createUserForm.username" :maxlength="32" autocomplete="off"/></a-form-item>
  <a-form-item name="nickname" :label="t('workspace.nickname')"><a-input v-model:value="createUserForm.nickname" :maxlength="64"/></a-form-item>
  <a-form-item name="department_id" :label="t('workspace.department')" required :extra="auth.user?.is_superuser?undefined:t('workspace.createUserDepartmentHint')"><a-select v-model:value="createUserForm.department_id" show-search option-filter-prop="label" :disabled="!auth.user?.is_superuser||!authorizationAvailable()" :placeholder="t('workspace.selectDepartment')" :options="departmentOptions" :open="createUserSelectOpen.department" @dropdown-visible-change="(open:boolean)=>changeCreateUserSelectOpen('department',open)" @input-key-down="(event:KeyboardEvent)=>createUserSelectKeydown('department',event)"/></a-form-item>
  <a-form-item name="password" :label="t('workspace.initialPassword')" required><a-input-password v-model:value="createUserForm.password" :maxlength="128" autocomplete="new-password"/></a-form-item>
  <a-form-item v-if="knownCanReadRoles" name="role_ids" :label="t('workspace.roles')" :extra="t('workspace.roleHint')"><a-select v-model:value="createUserForm.role_ids" mode="multiple" show-search option-filter-prop="label" :loading="rolesLoading" :disabled="!authorizationAvailable()" :placeholder="t('workspace.selectRoles')" :options="delegableRoleOptions" :open="createUserSelectOpen.roles" @dropdown-visible-change="(open:boolean)=>changeCreateUserSelectOpen('roles',open)" @input-key-down="(event:KeyboardEvent)=>createUserSelectKeydown('roles',event)"/></a-form-item>
 </a-form>
 <template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="closeCreateUser">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" :disabled="!authorizationAvailable()||!createUserForm.username.trim()||!createUserForm.password||!createUserForm.department_id" @click="submitCreateUser">{{t('workspace.createUser')}}</a-button></div></template>
</a-drawer>
<a-modal v-if="passwordTarget" :open="true" :title="t('workspace.changePassword')" width="min(420px,94vw)" centered
 :closable="!saving" :mask-closable="!saving" :keyboard="!saving" :confirm-loading="saving"
 :ok-text="t('workspace.save')" :cancel-text="t('workspace.cancel')" :ok-button-props="{disabled:!passwordValid||saving}" :cancel-button-props="{disabled:saving}"
 @ok="saveUserPassword" @cancel="closeUserPassword">
 <p class="password-impact">{{t('workspace.passwordChangeImpact',{username:passwordTarget.username})}}</p>
 <a-form name="org-user-password" :model="userPasswordForm" layout="vertical" :disabled="saving" @finish="saveUserPassword">
  <a-form-item name="next" :label="t('workspace.newPassword')" required :validate-status="passwordTooLong?'error':undefined" :help="passwordTooLong?t('workspace.passwordTooLong'):undefined">
   <a-input-password v-model:value="userPasswordForm.next" autocomplete="new-password"/>
  </a-form-item>
  <a-form-item name="confirm" :label="t('workspace.confirmPassword')" required :validate-status="passwordMismatch?'error':undefined" :help="passwordMismatch?t('workspace.passwordMismatch'):undefined">
   <a-input-password v-model:value="userPasswordForm.confirm" autocomplete="new-password" @press-enter.prevent="saveUserPassword"/>
  </a-form-item>
 </a-form>
</a-modal>
<a-drawer :open="userDepartmentOpen" :title="`${t('workspace.changeDepartment')} · ${editingUser?.nickname||editingUser?.username||''}`" width="min(520px,94vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="closeUserDepartment">
 <a-alert type="warning" show-icon :message="t('workspace.departmentTransferImpact')" class="drawer-alert"/>
 <a-form layout="vertical" :disabled="saving||!authorizationAvailable()">
  <a-form-item :label="t('workspace.department')" required><a-select v-model:value="userDepartmentForm.department_id" show-search option-filter-prop="label" :placeholder="t('workspace.selectDepartment')" :options="departmentOptions"/></a-form-item>
 </a-form>
 <template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="closeUserDepartment">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" :disabled="!authorizationAvailable()||!userDepartmentForm.department_id" @click="saveUserDepartment">{{t('workspace.save')}}</a-button></div></template>
</a-drawer>
<a-drawer :open="accessOpen" :title="`${t('workspace.configureAccess')} · ${editingUser?.nickname||editingUser?.username||''}`" width="min(780px,96vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="closeAccess">
 <a-spin :spinning="rolesLoading">
  <section class="access-role-section">
   <header>
    <div>
     <h3>{{t('workspace.roles')}}</h3>
     <small>{{t('workspace.roleHint')}}</small>
    </div>
   </header>
   <a-select v-model:value="accessForm.role_ids" mode="multiple" style="width:100%" :disabled="saving||!authorizationAvailable()" :options="delegableRoleOptions" :placeholder="t('workspace.selectRoles')"/>
  </section>
  <section class="access-role-section">
   <header>
    <div>
     <h3>{{t('workspace.projectAccess')}}</h3>
     <small>{{t('workspace.projectAccessHint')}}</small>
    </div>
   </header>
   <a-select v-model:value="accessForm.project_ids" mode="multiple" show-search option-filter-prop="label" style="width:100%" :disabled="saving||!authorizationAvailable()" :loading="projectsLoading" :options="projectOptions" :placeholder="t('workspace.selectProjects')" @dropdown-visible-change="(open:boolean)=>{if(open)void loadAssignableProjects()}"/>
  </section>
  <section class="access-impact-summary">
   <article>
    <strong>{{accessRolePermissionCodes.size}}</strong>
    <span>{{t('workspace.roleInherited')}}</span>
   </article>
   <article>
    <strong>{{accessOverrideCount}}</strong>
    <span>{{t('workspace.personalOverrides')}}</span>
   </article>
   <article>
    <strong>{{accessEffectivePermissionCodes.size}}</strong>
    <span>{{t('workspace.finalEffective')}}</span>
   </article>
  </section>
  <a-collapse class="override-collapse" :bordered="false">
   <a-collapse-panel key="overrides" :header="`${t('workspace.permissionExceptions')} · ${accessOverrideCount}`">
    <div class="permission-editor-toolbar">
     <a-input v-model:value="accessPermissionQuery" :placeholder="t('workspace.searchPermissions')" allow-clear>
      <template #prefix><Search :size="14"/></template>
     </a-input>
     <a-switch v-model:checked="accessOnlyChanged" :checked-children="t('workspace.onlyOverrides')" :un-checked-children="t('workspace.allStatus')"/>
     <span>{{t('workspace.permissionCount',{count:accessEffectivePermissionCodes.size})}}</span>
    </div>
    <div v-for="group in filteredAccessPermissionGroups" :key="group.name" class="override-group">
     <h3>{{group.name}}</h3>
     <div v-for="resource in group.resources" :key="resource.key" class="override-resource">
      <h4>{{resource.name}}</h4>
      <div v-for="item in resource.items" :key="item.code" class="override-row" :class="accessForm.effects[item.code]||'inherit'">
       <span>
        <b>
         {{item.name||item.code}}
         <a-tag v-if="item.scope==='project'" color="blue">{{t('workspace.projectScope')}}</a-tag>
         <a-tag v-if="accessRolePermissionCodes.has(item.code)" color="processing">{{t('workspace.roleInherited')}}</a-tag>
         <a-tag v-if="item.dangerous" color="error">高风险</a-tag>
        </b>
        <small v-if="item.description">{{item.description}}</small>
        <code>{{item.code}}</code>
       </span>
       <a-radio-group :value="accessForm.effects[item.code]||'inherit'" size="small" button-style="solid" :disabled="saving||!authorizationAvailable()" @update:value="(value:string)=>{accessForm.effects[item.code]=value as 'inherit'|'allow'|'deny'}">
        <a-radio-button value="inherit">{{t('workspace.overrideInherit')}}</a-radio-button>
        <a-radio-button value="allow" :disabled="!canDelegatePermission(item.code)">{{t('workspace.overrideAllow')}}</a-radio-button>
        <a-radio-button value="deny">{{t('workspace.overrideDeny')}}</a-radio-button>
       </a-radio-group>
      </div>
     </div>
    </div>
   </a-collapse-panel>
  </a-collapse>
 </a-spin>
 <template #footer><div class="drawer-actions"><a-button :disabled="saving" @click="closeAccess">{{t('workspace.cancel')}}</a-button><a-button type="primary" :loading="saving" :disabled="!authorizationAvailable()" @click="saveAccess">{{t('workspace.saveAccess')}}</a-button></div></template>
</a-drawer>
</section></template>
<style scoped>
:global(.org-user-drawer .ant-select-selection-placeholder){color:var(--edo-muted)}
:global(.org-user-drawer .ant-select-single.ant-select-open .ant-select-selection-item){color:var(--edo-muted)}
.directory-workspace{display:grid;grid-template-columns:288px minmax(0,1fr);min-height:520px;overflow:hidden}
.directory-workspace.is-single-pane{grid-template-columns:minmax(0,1fr)}
.directory-nav{min-width:0;border-right:1px solid var(--edo-border);background:color-mix(in srgb,var(--edo-surface-soft) 60%,var(--edo-surface))}
.directory-nav-heading{display:flex;align-items:center;flex-wrap:wrap;gap:8px;padding:20px 18px 14px}
.directory-nav-heading h2{margin:0;font-size:14px;font-weight:600}
.directory-nav-heading>span{padding:0 7px;border-radius:9px;color:var(--edo-muted);background:var(--edo-surface);font-size:12px;font-variant-numeric:tabular-nums}
.directory-refresh{margin-inline-start:auto}
.password-impact{overflow-wrap:anywhere;color:var(--edo-text);margin:0 0 16px}
.directory-tree-search{display:block;width:calc(100% - 32px);margin:0 16px 14px}
.directory-tree-area{display:block;padding:0 10px 20px}
.directory-nav :deep(.directory-tree){background:transparent;color:var(--edo-text)}
.directory-nav :deep(.ant-tree-treenode){padding:0 0 3px;align-items:stretch;width:100%}
.directory-nav :deep(.ant-tree-node-content-wrapper){min-width:0;flex:1;padding:0;border-radius:6px}
.directory-nav :deep(.ant-tree-title){display:block}
.directory-nav :deep(.ant-tree-node-content-wrapper:hover){background:var(--edo-surface-soft)}
.directory-nav :deep(.ant-tree-node-content-wrapper.ant-tree-node-selected){background:var(--edo-primary-soft);color:var(--edo-primary)}
.directory-nav :deep(.ant-tree-indent-unit){width:18px}
.directory-nav :deep(.ant-tree-switcher){display:flex;align-items:center;justify-content:center;width:20px;line-height:36px;color:var(--edo-muted)}
.directory-chevron{transition:transform .16s ease}
.directory-chevron.is-expanded{transform:rotate(90deg)}
.directory-tree-node{display:flex;align-items:center;gap:7px;min-height:36px;padding:0 7px;font-size:13px}
.directory-tree-node.is-company{font-weight:600}
.directory-node-icon{flex:none;color:var(--edo-muted)}
.directory-nav :deep(.ant-tree-node-selected .directory-node-icon){color:var(--edo-primary)}
.directory-node-name{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.directory-node-count{flex:none;min-width:14px;text-align:right;color:var(--edo-muted);font-size:12px;font-variant-numeric:tabular-nums}
.directory-node-actions{display:flex;flex:none;gap:0}
.directory-node-actions :deep(.ant-btn){display:inline-flex;box-sizing:border-box;flex:0 0 auto;align-items:center;justify-content:center;width:23px;min-width:23px;height:26px;margin:0;padding:0;overflow:hidden;color:var(--edo-muted)}
.directory-node-actions :deep(.ant-btn:hover){color:var(--edo-primary);background:var(--edo-surface)}
.directory-tree-empty{padding:12px 10px;color:var(--edo-muted);font-size:12px}
.directory-main{min-width:0}
.directory-member-toolbar{display:flex;align-items:center;flex-wrap:wrap;gap:10px 12px;padding:12px 24px}
.directory-member-actions{display:flex;align-items:center;flex-wrap:wrap;gap:6px;min-width:0;margin-inline-start:auto}
.directory-member-filters{display:flex;align-items:center;flex-wrap:wrap;gap:10px;min-width:0;max-width:100%}
.directory-member-search{width:240px;max-width:100%}
.directory-role-filter{width:180px;max-width:100%}
.directory-status-tabs{flex:none}
.directory-message{margin:0 24px 24px}
.directory-member-table{padding:0 24px 24px}
.directory-main :deep(.ant-table-thead>tr>th){padding:10px 14px;background:var(--edo-surface-soft);color:var(--edo-muted);font-size:12px;font-weight:500}
.directory-main :deep(.ant-table-tbody>tr>td){padding:12px 14px;vertical-align:middle}
.directory-member{display:flex;align-items:center;gap:10px;min-width:0}
.directory-avatar{display:flex;align-items:center;justify-content:center;flex:none;width:32px;height:32px;border-radius:50%;background:var(--edo-primary-soft);color:var(--edo-primary);font-size:13px;font-weight:500}
.directory-avatar.is-disabled{background:var(--edo-surface-soft);color:var(--edo-muted)}
.directory-member>span:last-child{min-width:0}
.directory-member strong,.directory-member small{display:block;overflow-wrap:anywhere}
.directory-member strong{font-size:13px;font-weight:500;color:var(--edo-text)}
.directory-member small{margin-top:2px;color:var(--edo-muted);font-size:12px}
.directory-department-link{padding:0;border:0;background:transparent;color:var(--edo-primary);font-size:13px;cursor:pointer;overflow-wrap:anywhere;text-align:left}
.directory-department-link:hover{text-decoration:underline}
.directory-role-tags{display:flex;flex-wrap:wrap;gap:4px}
.directory-role-tags :deep(.ant-tag){margin-inline-end:0}
.directory-perm-count{font-size:12px;font-variant-numeric:tabular-nums;color:var(--edo-text)}
.directory-time{font-size:12px;font-variant-numeric:tabular-nums;white-space:nowrap}
.directory-row-actions{display:inline-flex;align-items:center;gap:4px;white-space:nowrap}
.directory-row-actions :deep(.ant-btn-link){padding-inline:4px}
.directory-muted{color:var(--edo-muted);font-size:12px}
.directory-member-status{display:inline-flex;align-items:center;gap:6px;font-size:12px;white-space:nowrap}
.directory-member-status i{width:6px;height:6px;border-radius:50%;background:var(--edo-muted)}
.directory-member-status.is-active i{background:#22a673}
.directory-member-status.is-disabled{color:var(--edo-muted)}
.directory-empty{padding:38px 12px;color:var(--edo-muted);font-size:13px}
.directory-empty svg{display:block;margin:0 auto 10px;opacity:.6}
.directory-empty p{margin:0}
.directory-department-link:focus-visible{outline:2px solid var(--edo-primary);outline-offset:4px;border-radius:2px}
.drawer-alert{margin-bottom:16px}
.drawer-actions{display:flex;justify-content:flex-end;gap:8px}
.access-role-section{padding:14px 16px;border:1px solid var(--edo-border);border-radius:9px;background:var(--edo-surface-soft)}
.access-role-section>header{margin-bottom:12px}
.access-role-section h3,.access-role-section small{display:block;margin:0}
.access-role-section h3{font-size:14px;font-weight:600;margin-bottom:4px}
.access-role-section small{color:var(--edo-muted);font-size:12px}
.access-impact-summary{display:grid;grid-template-columns:repeat(3,1fr);margin:14px 0;border:1px solid var(--edo-border);border-radius:9px}
.access-impact-summary article{padding:11px 14px;border-right:1px solid var(--edo-border)}
.access-impact-summary article:last-child{border-right:0}
.access-impact-summary strong,.access-impact-summary span{display:block}
.access-impact-summary strong{font-size:18px;font-variant-numeric:tabular-nums}
.access-impact-summary span{color:var(--edo-muted);font-size:11px}
.override-collapse{margin-bottom:8px}
.permission-editor-toolbar{display:grid;grid-template-columns:minmax(200px,1fr) auto auto;align-items:center;margin:10px 0 14px;gap:10px}
.permission-editor-toolbar>span{color:var(--edo-muted);font-size:12px;white-space:nowrap}
.override-group{margin:12px 0;padding:14px;border:1px solid var(--edo-border);border-radius:9px}
.override-group>h3{margin:0 0 10px;font-size:14px;font-weight:600}
.override-resource{padding:10px 0;border-top:1px solid var(--edo-border)}
.override-resource h4{margin:0 0 8px;color:var(--edo-muted);font-size:12px;font-weight:600}
.override-row{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:9px 0;border-top:1px dashed var(--edo-border)}
.override-row.allow{border-left:3px solid #28a875;padding-left:10px}
.override-row.deny{border-left:3px solid #ef5865;padding-left:10px}
.override-row span b,.override-row span small,.override-row span code{display:block}
.override-row b{color:var(--edo-text);font-size:13px;font-weight:500}
.override-row b :deep(.ant-tag){margin-inline-start:6px}
.override-row small{margin-top:2px;color:var(--edo-muted);font-size:12px}
.override-row code{margin-top:3px;color:var(--edo-muted);font-size:11px;opacity:.75}
@media(max-width:1050px){.directory-workspace{grid-template-columns:256px minmax(0,1fr)}.directory-member-toolbar{padding:12px 18px}.directory-member-table{padding:0 18px 18px}}
@media(max-width:760px){.directory-workspace{grid-template-columns:minmax(0,1fr);min-height:0}.directory-nav{max-height:290px;overflow-y:auto;border-right:0;border-bottom:1px solid var(--edo-border)}.directory-nav-heading{padding-top:16px}.directory-member-toolbar{padding:12px 16px}.directory-member-search,.directory-role-filter{flex:1;min-width:160px;width:auto}.directory-member-table{padding:0 12px 16px}.directory-message{margin:0 16px 16px}.permission-editor-toolbar{grid-template-columns:1fr}.override-row{flex-direction:column;align-items:flex-start}}
@media(prefers-reduced-motion:reduce){.directory-chevron{transition:none}}
</style>
