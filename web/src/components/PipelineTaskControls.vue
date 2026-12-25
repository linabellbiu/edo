<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import client from '@/api/client'
import { useApplicationOperationResources, mergeApplicationResourceOptions } from '@/composables/useApplicationOperationResources'
import ComposeTaskFields from '@/components/ComposeTaskFields.vue'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import type { WorkflowNode, WorkflowNodeConfig } from '@/types/pipeline'
const props=defineProps<{node:WorkflowNode;disabled:boolean;buildNodes:WorkflowNode[];scriptBuild?:boolean;applicationID?:string;applicationName?:string}>()
const emit=defineEmits<{change:[config:Partial<WorkflowNodeConfig>]}>()
const auth=useAuthStore(),projectVariables=ref<Array<{name:string;is_secret:boolean;usage?:string;kind?:string;auto_deploy?:boolean}>>([]),projectDatabases=ref<Array<{id:string;name:string}>>([]),projectEnvironments=ref<Array<{id:string;name:string}>>([]),error=ref('')
const operationResources=useApplicationOperationResources()
const variables=computed(()=>[...new Map([...(operationResources?.restricts(props.applicationID)?[]:projectVariables.value),...(operationResources?.rows('delivery_variables',props.applicationID)||[])].map(item=>[item.name,item])).values()])
const databases=computed(()=>mergeApplicationResourceOptions(projectDatabases.value,operationResources?.rows('databases',props.applicationID),operationResources?.restricts(props.applicationID)))
const environments=computed(()=>mergeApplicationResourceOptions(projectEnvironments.value,operationResources?.rows('environments',props.applicationID),operationResources?.restricts(props.applicationID)))
let revision=0,disposed=false
let controller:AbortController|undefined
const selectedProject=ref(readSelectedProject())
function readSelectedProject(){return typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')||''}
function project(){const selected=readSelectedProject();return selected&&selected===auth.user?.project_id?selected:''}
function context(){return JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,[...(auth.user?.permissions||[])].sort(),readSelectedProject(),props.applicationID,props.node.type,operationResources?.restricts(props.applicationID)])}
const canEdit=computed(()=>!props.disabled&&!!selectedProject.value&&!!project()&&auth.canAny(['workflow.update']))
function change(config:Partial<WorkflowNodeConfig>){if(!props.disabled&&project()&&auth.canAny(['workflow.update']))emit('change',config)}
async function load(){
 const request=++revision,identity=context(),projectID=project();controller?.abort();controller=new AbortController();const signal=controller.signal
 projectVariables.value=[];projectDatabases.value=[];projectEnvironments.value=[];error.value=''
 if(!projectID||!auth.canAny(['workflow.read'])||props.node.type==='build'||operationResources?.restricts(props.applicationID))return
 const options={headers:{'X-EDO-Project-ID':projectID},signal}
 try{
  const [v,d,e]=await Promise.all([auth.canAny(['delivery_variable.read'])?client.get('/delivery-variables',options):Promise.resolve({data:{variables:[]}}),auth.canAny(['application_database.read'])?client.get('/application-databases',options):Promise.resolve({data:{databases:[]}}),auth.canAny(['deployment.read'])?client.get('/environments',options):Promise.resolve({data:{environments:[]}})])
  if(disposed||signal.aborted||request!==revision||identity!==context())return
  projectVariables.value=v.data.variables.filter((item:{project_id:string})=>item.project_id===projectID).map((item:{name:string;is_secret:boolean;usage?:string;kind?:string;auto_deploy?:boolean})=>({name:item.name,is_secret:item.is_secret,...(item.usage?{usage:item.usage}:{}),...(item.kind?{kind:item.kind}:{}),...(item.auto_deploy?{auto_deploy:true}:{})}))
  projectDatabases.value=d.data.databases.filter((item:{project_id:string})=>item.project_id===projectID);projectEnvironments.value=e.data.environments.filter((item:{project_id:string})=>item.project_id===projectID)
 }catch(cause){if(!disposed&&!signal.aborted&&request===revision&&identity===context())error.value=apiErrorMessage(cause)}
}
function variableCreated(item:CreatedResource){
 const usage=props.node.type==='deploy'?'deploy':'build'
 if(!canEdit.value||item.project_id!==project()||item.usage!==usage||!item.is_active||item.kind?.startsWith('config_'))return
 projectVariables.value=[{name:item.name,is_secret:!!item.is_secret,usage,kind:item.kind},...projectVariables.value.filter(row=>row.name!==item.name)]
 change({variable_names:[...new Set([...(props.node.config.variable_names||[]),item.name])]})
}
function databaseCreated(item:CreatedResource){
 const migration=props.node.config.migration
 if(!canEdit.value||item.project_id!==project()||!migration||!item.is_active||props.applicationID&&item.application_id!==props.applicationID)return
 projectDatabases.value=[item,...projectDatabases.value.filter(row=>row.id!==item.id)]
 change({migration:{...migration,database_id:item.id}})
}
function projectChanged(event:Event){if(event.type==='storage'&&(event as StorageEvent).key!==null&&(event as StorageEvent).key!=='edo.project')return;selectedProject.value=readSelectedProject();void load()}
watch(context,()=>{selectedProject.value=readSelectedProject();void load()},{immediate:true,flush:'sync'})
onMounted(()=>{window.addEventListener('storage',projectChanged);window.addEventListener('edo:projects-changed',projectChanged)})
onBeforeUnmount(()=>{disposed=true;revision++;controller?.abort();projectVariables.value=[];projectDatabases.value=[];projectEnvironments.value=[];window.removeEventListener('storage',projectChanged);window.removeEventListener('edo:projects-changed',projectChanged)})
const variableOptions=computed(()=>{
 const available=variables.value.filter(item=>!item.kind?.startsWith('config_')&&(!item.usage||item.usage===(props.node.type==='deploy'?'deploy':'build'))&&(props.node.type!=='deploy'||!item.auto_deploy||props.node.config.variable_names?.includes(item.name)))
 return available.map(item=>({
  value:item.name,label:item.name,secret:item.is_secret,
  format:item.kind==='env_file'?'env_file':item.kind==='env_text'?'environment':undefined,
 }))
})
const tool=computed(()=>props.node.config.migration?'migration':props.node.config.check?.tool||'script')
const sqlDialects=['mysql','postgres','ansi','tsql','bigquery','snowflake','oracle'].map(value=>({value,label:value}))
const selectedDialect=computed(()=>sqlDialects.find(item=>item.value===props.node.config.check?.dialect)?.value)
function chooseTool(value:string){
 if(value==='migration'){change({check:undefined,cache:undefined,variable_names:[],toolchain_language:undefined,toolchain_version:undefined,migration:{database_id:'',directory:'migrations'},reports:[],script:'echo 数据库迁移由 EDO 执行',runtime_image:'alpine:3.22',timeout_seconds:600});return}
 const images:Record<string,string>={sqlfluff:'sqlfluff/sqlfluff:4.4.0',trivy:'aquasec/trivy:0.76.1',gitleaks:'zricethezav/gitleaks:v8.30.1'}
 change({migration:undefined,cache:undefined,toolchain_language:undefined,toolchain_version:undefined,check:value==='script'?undefined:{tool:value,dialect:value==='sqlfluff'?'mysql':undefined,path:'.'},runtime_image:images[value]||'alpine:3.22',script:value==='script'?'echo 检查开始':'echo 由 EDO 生成检查命令',reports:[]})
}
function updateReport(index:number,update:Record<string,unknown>){const reports=JSON.parse(JSON.stringify(props.node.config.reports||[]));Object.assign(reports[index]!,update);change({reports})}
function updateCache(update:Record<string,unknown>){change({cache:{key:'dependencies',lock_files:[],paths:[],...props.node.config.cache,...update}})}
</script>
<template>
 <section class="task-controls">
  <a-alert v-if="error" type="warning" :message="error" show-icon/>
  <template v-if="node.type==='shell'">
   <a-form-item label="任务用途"><a-select :value="tool" :disabled="!canEdit" :options="[{value:'script',label:'自定义脚本'},{value:'sqlfluff',label:'SQL 质量检查'},{value:'trivy',label:'漏洞与配置扫描'},{value:'gitleaks',label:'密钥泄漏扫描'},{value:'migration',label:'数据库变更'}]" @update:value="chooseTool(String($event))"/></a-form-item>
   <template v-if="node.config.check">
    <a-form-item v-if="tool==='sqlfluff'" label="SQL 方言"><a-select :value="selectedDialect" placeholder="请选择 SQL 方言" :disabled="!canEdit" :options="sqlDialects" @update:value="change({check:{...node.config.check,dialect:String($event)}})"/></a-form-item>
    <a-form-item label="检查路径"><a-input :value="node.config.check.path" :disabled="!canEdit" placeholder="仓库内目录或文件，例如 sql" @update:value="change({check:{...node.config.check,path:String($event)}})"/></a-form-item>
    <a-form-item v-if="tool!=='trivy'" label="规则配置文件（可选）"><a-input :value="node.config.check.config_path" :disabled="!canEdit" @update:value="change({check:{...node.config.check,config_path:String($event)}})"/></a-form-item>
    <p>使用固定版本的检查工具。发现问题后会保存报告，未通过时停止后续阶段。</p>
   </template>
   <template v-if="node.config.migration">
    <a-form-item label="应用数据库" required><div class="edo-resource-picker"><a-select :value="node.config.migration.database_id" :options="databases.map(v=>({value:v.id,label:v.name}))" :disabled="!canEdit" @update:value="change({migration:{...node.config.migration,database_id:String($event)}})"/>
      <ResourceCreateButton resource="database" :disabled="!canEdit" :application-id="applicationID" :context="node.id" @created="databaseCreated"/>
    </div></a-form-item>
    <a-form-item label="迁移目录" required><a-input :value="node.config.migration.directory" :disabled="!canEdit" placeholder="migrations" @update:value="change({migration:{...node.config.migration,directory:String($event)}})"/></a-form-item>
    <a-alert type="info" show-icon message="使用 Goose SQL 迁移文件；执行前需要其他成员审核，已登记的脚本不能修改。"/>
   </template>
   <a-form-item v-if="tool!=='script'" label="超时（秒）"><a-input-number :value="node.config.timeout_seconds||600" :min="30" :max="7200" :disabled="!canEdit" @update:value="change({timeout_seconds:Number($event||600)})"/></a-form-item>
  </template>
  <a-form-item v-if="['shell','deploy'].includes(node.type)&&!node.config.migration" :label="node.type==='deploy'?'额外引用共享变量与密钥':'引用当前项目变量与密钥'" :extra="node.type==='deploy'?'应用环境配置自动使用，无需在此重复选择。':undefined">
   <div class="edo-resource-picker">
   <a-select mode="tags" :value="node.config.variable_names||[]" :disabled="!canEdit" :options="variableOptions" placeholder="选择或输入变量名称" @update:value="change({variable_names:$event as string[]})">
    <template #option="{label,value,format,secret}">
     <span class="edo-meta">{{ label || value }}
      <span v-if="format" class="edo-tag">{{ format }}</span>
      <span v-if="secret" class="edo-tag" data-tone="warning">密钥</span>
     </span>
    </template>
   </a-select>
   <ResourceCreateButton resource="variable" :disabled="!canEdit" :context="node.id" :usage="node.type==='deploy'?'deploy':'build'" @created="variableCreated"/>
   </div>
  </a-form-item>
  <a-form-item v-if="node.type==='shell'&&!node.config.migration" label="变量适用主机组"><a-select allow-clear :value="node.config.variable_environment_id||undefined" :disabled="!canEdit" :options="environments.map(v=>({value:v.id,label:v.name}))" @update:value="change({variable_environment_id:String($event||'')})"/></a-form-item>
  <ComposeTaskFields v-if="node.type==='deploy'" :node="node" :applicationID="applicationID" :applicationName="applicationName" :build-nodes="buildNodes" :disabled="!canEdit" @change="change"/>
  <a-form-item v-if="node.type==='deploy'&&!node.config.compose&&!node.config.deployment_script&&node.config.deployment_input_version!==1" label="构建制品来源"><a-select allow-clear :value="node.config.artifact_node_id||undefined" :disabled="!canEdit" placeholder="上游只有一个构建时自动选择" :options="buildNodes.map(v=>({value:v.id,label:v.name}))" @update:value="change({artifact_node_id:String($event||'')})"/></a-form-item>
  <a-form-item v-if="node.type==='build'&&scriptBuild" label="汇总的上游构建" help="用于多镜像等制品汇总；所选构建会沿用本次下游主机的目标架构。"><a-select mode="multiple" :value="node.config.artifact_node_ids||[]" :disabled="!canEdit" :options="buildNodes.filter(v=>v.id!==node.id).map(v=>({value:v.id,label:v.name}))" @update:value="change({artifact_node_ids:$event as string[]})"/></a-form-item>
  <template v-if="(node.type==='shell'||(node.type==='build'&&scriptBuild))&&!node.config.migration&&!node.config.check">
   <a-divider>检查报告</a-divider>
   <div v-for="(report,index) in node.config.reports||[]" :key="index" class="report-fields">
    <a-select :value="report.format" :disabled="!canEdit" :options="['junit','cobertura','lcov','sarif'].map(value=>({value,label:value}))" @update:value="updateReport(index,{format:String($event)})"/>
    <a-input :value="report.paths.join('\n')" :disabled="!canEdit" placeholder="报告路径，如 reports/junit.xml" @update:value="updateReport(index,{paths:String($event).split(/[,\n]/).map(v=>v.trim()).filter(Boolean)})"/>
    <a-checkbox :checked="report.required" :disabled="!canEdit" @change="updateReport(index,{required:$event.target.checked})">报告必须存在</a-checkbox>
    <a-input-number v-if="['cobertura','lcov'].includes(report.format)" :value="report.minimum_coverage" :min="0" :max="100" :disabled="!canEdit" placeholder="最低覆盖率 %" @update:value="updateReport(index,{minimum_coverage:$event??undefined})"/>
    <a-select v-if="report.format==='sarif'" :value="report.fail_severity||''" :disabled="!canEdit" :options="[{value:'',label:'仅展示'},{value:'warning',label:'警告即拦截'},{value:'error',label:'错误即拦截'}]" @update:value="updateReport(index,{fail_severity:String($event)})"/>
    <a-button danger :disabled="!canEdit" @click="change({reports:node.config.reports?.filter((_,i)=>i!==index)})">删除报告</a-button>
   </div>
   <a-button :disabled="!canEdit" @click="change({reports:[...(node.config.reports||[]),{format:'junit',paths:['reports/junit.xml'],required:true}]})">添加报告</a-button>
   <template v-if="!node.config.inline_build"><a-divider>依赖缓存</a-divider>
   <a-switch :checked="!!node.config.cache" :disabled="!canEdit" @change="change({cache:$event?{key:'dependencies',lock_files:[],paths:[]}:undefined})"/>
   <template v-if="node.config.cache">
    <a-form-item label="缓存名称"><a-input :value="node.config.cache.key" :disabled="!canEdit" @update:value="updateCache({key:String($event)})"/></a-form-item>
    <a-form-item label="依赖锁文件"><a-select mode="tags" :value="node.config.cache.lock_files" :disabled="!canEdit" :options="['go.sum','package-lock.json','pnpm-lock.yaml','yarn.lock'].map(value=>({value,label:value}))" @update:value="updateCache({lock_files:$event})"/></a-form-item>
    <a-form-item label="缓存目录"><a-select mode="tags" :value="node.config.cache.paths" :disabled="!canEdit" placeholder="例如 .cache/npm；不能填写源码目录" @update:value="updateCache({paths:$event})"/></a-form-item>
   </template></template>
  </template>
 </section>
</template>
<style scoped>.task-controls{display:grid;gap:12px;margin-top:20px}.report-fields{display:grid;gap:10px;padding:12px;border:1px solid var(--edo-border);border-radius:6px}.task-controls p{color:var(--edo-muted);font-size:12px}</style>
