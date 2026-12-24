<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import {computed,nextTick,reactive,ref} from 'vue'
import {composeDeliveryValidation,type ComposeDeliveryForm} from '@/utils/composeDelivery'
import YamlCodeEditor from '@/components/YamlCodeEditor.vue'
import {readKubeYaml} from '@/utils/kubernetesYaml'
const emit=defineEmits<{'build-created':[item: CreatedResource,index:number]}>()
const form=defineModel<ComposeDeliveryForm>({required:true})
const props=defineProps<{builds:Array<{id:string;name:string;kind:string;is_active:boolean;image_registry_id?:string}>;disabled?:boolean}>()
const touched=reactive<Record<string,boolean>>({}),submitted=ref(false),summary=ref<HTMLElement>()
const validation=computed(()=>composeDeliveryValidation(form.value))
const errors=computed(()=>validation.value.errors)
const yamlError=computed(()=>error('compose_yaml')||(touched.readServices&&validation.value.matched.length>32?'匹配到超过 32 个服务，请手动选择需要构建的服务。':undefined))
const options=computed(()=>props.builds.filter(item=>item.is_active&&item.kind==='dockerfile'&&item.image_registry_id).map(item=>({value:item.id,label:item.name})))
function error(key:string){return (submitted.value||touched[key])?errors.value[key]:undefined}
function blur(key:string){touched[key]=true}
function validate(){submitted.value=true;const valid=Object.keys(errors.value).length===0;if(!valid)void nextTick(()=>summary.value?.focus());return valid}
function format(){blur('compose_yaml');const parsed=readKubeYaml(form.value.compose_yaml);if(!parsed.issues.length&&parsed.formatted)form.value.compose_yaml=parsed.formatted}
function readServices(){
 if(props.disabled)return
 blur('tag_variable')
 blur('compose_yaml')
 touched.readServices=true
 const {matched}=validation.value
 if(errors.value.tag_variable||yamlError.value||!matched.length)return
 const previous=new Map(form.value.services.map(item=>[item.service,item]))
 form.value.services=matched.map(({service,image})=>previous.get(service)??{
  service,build_plan_id:'',image_name:image.replace(/:[^/:]+$/,'').split('/').at(-1)||service,
 })
}
defineExpose({validate})
</script>
<template>
<section class="compose-fields" aria-label="Docker Compose 与 Tag 配置">
 <a-alert type="info" show-icon message="Docker Compose 保存在 EDO，部署按 compose.yaml 中配置的镜像和服务执行 docker compose up -d。"/>
 <div v-if="submitted&&Object.keys(errors).length" ref="summary" role="alert" tabindex="-1" class="error-summary">请修正下方标出的配置。<span v-if="errors.services">{{ errors.services }}</span></div>
 <div class="compose-grid">
  <a-form-item required :validate-status="error('tag_variable')?'error':undefined" :help="error('tag_variable')">
   <template #label><span>YAML 中的镜像标签变量 <a-tooltip title="填写 image 中引用的变量，例如 ${EDO_IMAGE_TAG}。发布时会替换为本次构建的镜像标签。" :trigger="['hover','focus','click']"><button type="button" class="configuration-help" aria-label="镜像标签变量说明">?</button></a-tooltip></span></template>
   <a-input v-model:value="form.tag_variable" :disabled="disabled" aria-label="YAML 中的镜像标签变量" @blur="blur('tag_variable')"/>
  </a-form-item>
  <a-form-item label="部署超时（秒）" required :validate-status="error('timeout_seconds')?'error':undefined" :help="error('timeout_seconds')"><a-input-number v-model:value="form.timeout_seconds" :min="60" :max="3600" :disabled="disabled" aria-label="部署超时（秒）"/></a-form-item>
 </div>
 <a-form-item label="docker-compose.yaml" required :validate-status="yamlError?'error':undefined" :help="yamlError">
  <div class="yaml-actions"><a-button :disabled="disabled" @click="format">格式化</a-button><a-button :disabled="disabled" @click="readServices">读取服务列表</a-button></div>
  <YamlCodeEditor v-model="form.compose_yaml" :readonly="disabled" fullscreen collapsible default-collapsed label="docker-compose.yaml" @format="format"/>
 </a-form-item>
 <fieldset class="service-bindings"><legend>服务与镜像构建</legend>
  <p>每个服务关联构建方案和输出镜像名称。同一构建方案与镜像名称可供多个服务共用，只构建一次。</p>
  <div v-for="(binding,index) in form.services" :key="index" class="service-binding">
   <a-form-item :label="`服务 ${index+1}`" required :validate-status="error(`service_${index}`)?'error':undefined" :help="error(`service_${index}`)"><a-input v-model:value="binding.service" :disabled="disabled" :aria-label="`Docker Compose 服务 ${index+1}`" @blur="blur(`service_${index}`)"/></a-form-item>
   <a-form-item :label="`构建方案 ${index+1}`" required :validate-status="error(`build_${index}`)?'error':undefined" :help="error(`build_${index}`)"><div class="edo-resource-picker"><a-select v-model:value="binding.build_plan_id" :disabled="disabled" :options="options" show-search option-filter-prop="label" :aria-label="`镜像构建方案 ${index+1}`" @blur="blur(`build_${index}`)"/>
    <ResourceCreateButton resource="build-plans" kind="dockerfile" :disabled="disabled" :context="String(index)" @created="emit('build-created',$event,index)"/>
   </div></a-form-item>
   <a-form-item :label="`镜像名称 ${index+1}`" required :validate-status="error(`image_${index}`)?'error':undefined" :help="error(`image_${index}`)"><a-input v-model:value="binding.image_name" :disabled="disabled" :aria-label="`输出镜像名称 ${index+1}`" placeholder="相对镜像仓库命名空间" @blur="blur(`image_${index}`)"/></a-form-item>
   <a-button danger :disabled="disabled||form.services.length===1" :aria-label="`移除服务 ${index+1}`" @click="form.services.splice(index,1)">移除</a-button>
  </div>
  <a-button :disabled="disabled||form.services.length>=32" @click="form.services.push({service:'',build_plan_id:'',image_name:''})">添加服务</a-button>
  <p v-if="!options.length" role="status">请先在“构建方案”中创建并启用带镜像仓库的 Dockerfile 构建方案。</p>
 </fieldset>

 <a-form-item label="健康检查地址（可选）" :validate-status="error('health_url')?'error':undefined" :help="error('health_url')||'从目标主机访问；检查失败时本次发布失败并尝试恢复上一镜像。'"><a-input v-model:value="form.health_url" :disabled="disabled" aria-label="健康检查地址（可选）" placeholder="http://127.0.0.1:8080/health" @blur="blur('health_url')"/></a-form-item>
 <a-checkbox v-model:checked="form.adopt_existing" :disabled="disabled">接管已有 Docker Compose 项目，部署前核对原服务和工作目录</a-checkbox>
 <a-checkbox v-model:checked="form.use_sudo" :disabled="disabled">使用 sudo 执行 Docker</a-checkbox>
 <p class="pull-hint">镜像仓库及构建方式沿用各自构建方案。敏感配置使用项目变量、密钥或环境文件；不要在 Docker Compose 中填写明文密码。保存只创建草稿，启用和发布仍在流水线页面操作。</p>
</section>
</template>
<style scoped>
.configuration-help{border:1px solid var(--edo-border);border-radius:50%;background:transparent;color:var(--edo-muted);width:20px;height:20px;padding:0;cursor:help}.configuration-help:focus-visible{outline:2px solid var(--edo-primary);outline-offset:2px}.yaml-actions{display:flex;gap:8px;margin-bottom:10px}.compose-fields{display:grid;grid-template-columns:minmax(0,1fr);min-width:0;gap:16px;grid-column:1/-1}.compose-fields>*{min-width:0}.compose-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:0 16px}.service-bindings{border:0;padding:0;min-width:0}.service-bindings legend{font-size:14px;margin-bottom:6px}.service-bindings p,.pull-hint{color:var(--edo-muted);line-height:1.6;font-size:13px;margin:0 0 12px}.service-binding{display:grid;grid-template-columns:minmax(80px,1fr) minmax(130px,1.3fr) minmax(100px,1fr) auto;gap:12px;align-items:start}.service-binding>button{margin-top:30px}.error-summary{color:var(--edo-danger,#d43d48);padding:12px;background:color-mix(in srgb,var(--edo-danger,#d43d48) 8%,var(--edo-surface));border-radius:6px}.error-summary:focus-visible{outline:2px solid var(--edo-primary);outline-offset:2px}@media(max-width:600px){.compose-grid,.service-binding{grid-template-columns:minmax(0,1fr)}.service-binding{border-bottom:1px solid var(--edo-border);padding-bottom:16px;margin-bottom:16px;gap:0}.service-binding>button{margin-top:0;justify-self:start}}
</style>
