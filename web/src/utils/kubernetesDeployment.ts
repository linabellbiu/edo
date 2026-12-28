import type {KubernetesDeploymentServiceType,KubernetesDeploymentSettings,WorkflowNode} from '@/types/pipeline'
import {kubernetesCommonOptionsError} from '@/utils/kubernetesCommonOptions'

export function defaultKubernetesDeployment():KubernetesDeploymentSettings {
 return {template:'web',replicas:1,cpu_request:'200m',memory_request:'300Mi',cpu_limit:'1',memory_limit:'1Gi',node_port:false,service_type:'ClusterIP',ports:[{name:'http',enabled:false,port:8080,target_port:8080}]}
}
export function kubernetesServiceType(config?:Pick<KubernetesDeploymentSettings,'service_type'|'node_port'>):KubernetesDeploymentServiceType {
 return config?.service_type||(config?.node_port?'NodePort':'ClusterIP')
}
export function kubernetesServiceUsesNodePort(config?:Pick<KubernetesDeploymentSettings,'service_type'|'node_port'>):boolean {
 return ['NodePort','LoadBalancer'].includes(kubernetesServiceType(config))
}
export function kubernetesDeploymentServiceError(config:KubernetesDeploymentSettings):string {
 if(config.service_type&&!['ClusterIP','NodePort','LoadBalancer','ExternalName'].includes(config.service_type))return '请选择有效的服务类型'
 const name=config.external_name
 if(name!==undefined&&(typeof name!=='string'||new TextEncoder().encode(name).length>254))return '外部域名最长 254 个字符'
 if(kubernetesServiceType(config)!=='ExternalName')return ''
 const host=(name||'').replace(/\.$/,'')
 const ipv4=/^(0|[1-9]\d{0,2})(\.(0|[1-9]\d{0,2})){3}$/.test(host)&&host.split('.').every(value=>Number(value)<=255)
 if(!host||host.length>253||host.split('.').some(label=>label.length>63)||!/^([a-z0-9]([-a-z0-9]*[a-z0-9])?)(\.([a-z0-9]([-a-z0-9]*[a-z0-9])?))*$/.test(host)||ipv4)return '请输入小写 DNS 域名，例如 api.example.com，不能填写 IP、协议、端口或路径'
 return ''
}
export function kubernetesResourceName(value:string){return value.toLowerCase().replace(/[^a-z0-9-]+/g,'-').replace(/^-+|-+$/g,'').slice(0,63).replace(/-+$/g,'')}

// 与 Kubernetes 的 DNS-1123 校验及 EDO 同名 Service 模板约束保持一致。
export function kubernetesDeploymentTargetNameError(field: 'namespace' | 'workload_name', value: string, template = false): string {
 const namespace = field === 'namespace'
 const label = namespace ? '命名空间' : 'Deployment 名称'
 if (!value) return `请输入${label}`
 const dnsLabel = namespace || template
 const parts = dnsLabel ? [value] : value.split('.')
 const limit = dnsLabel ? 63 : 253
 const valid = value.length <= limit && parts.every(part => !/[^a-z0-9-]/.test(part) && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(part))
 if (valid) return ''
 if (dnsLabel) return `${label}须为 1–63 位小写英文字母、数字或连字符（-），以字母或数字开头和结尾`
 return `${label}须为 1–253 位小写英文字母、数字、连字符（-）或点（.），各段以字母或数字开头和结尾`
}

function resolvedBuildImageName(applicationName:string, configured?:string) {
 const application=applicationName.trim()
 const raw=configured?.trim()||application
 const image=application?raw.replaceAll('${EDO_APPLICATION_NAME}',application):raw
 return image.includes('${')?'':image
}

export function kubernetesContainerDefault(applicationName:string,build?:WorkflowNode){
 const image=resolvedBuildImageName(applicationName,build?.config.image_name)
 return kubernetesResourceName((image.split('/').at(-1)||'').split(/[:@]/)[0]||'')
}

export function kubernetesDeploymentPortError(config:KubernetesDeploymentSettings):string {
 if(!Array.isArray(config.ports)||config.ports.length>32)return '最多添加 32 个端口'
 if(kubernetesServiceType(config)==='ExternalName')return ''
 const usesNodePort=kubernetesServiceUsesNodePort(config)
 const names=new Set<string>(),services=new Set<string>(),nodes=new Set<number>()
 for(const [index,port]of config.ports.entries()){
  const prefix=`端口 ${index+1}：`
  if(!port.name||port.name.length>15||!/[a-z]/.test(port.name)||!/^([a-z0-9])([-a-z0-9]*[a-z0-9])?$/.test(port.name)||port.name.includes('--'))return prefix+'名称应为 1–15 位小写字母、数字或单连字符，且至少包含一个字母'
  if(names.has(port.name))return prefix+'端口名称重复'
  names.add(port.name)
  if(!['TCP','UDP','SCTP'].includes(port.protocol||'TCP'))return prefix+'请选择有效协议'
  if(!Number.isInteger(port.port)||port.port<1||port.port>65535||!Number.isInteger(port.target_port)||port.target_port<1||port.target_port>65535)return prefix+'服务端口和容器端口应为 1–65535'
  if(usesNodePort&&port.node_port!==undefined&&port.node_port!==0&&(!Number.isInteger(port.node_port)||port.node_port<30000||port.node_port>32767))return prefix+'节点端口应为 30000–32767，或留空自动分配'
  if(usesNodePort&&port.node_port){if(nodes.has(port.node_port))return prefix+'节点端口重复';nodes.add(port.node_port)}
  if(port.enabled){const key=`${port.port}/${port.protocol||'TCP'}`;if(services.has(key))return prefix+'服务端口与协议重复';services.add(key)}
 }
 return ''
}

export function kubernetesDeploymentRuntimeError(config:KubernetesDeploymentSettings):string {
 const hpa=config.hpa
 if(hpa?.enabled){
  if(!Number.isInteger(hpa.min_replicas)||!Number.isInteger(hpa.max_replicas)||hpa.min_replicas<1||hpa.max_replicas>100||hpa.min_replicas>hpa.max_replicas)return 'HPA 最小和最大副本数应为 1–100，最大值不能小于最小值'
  if(hpa.cpu_utilization===undefined&&hpa.memory_utilization===undefined)return 'HPA 至少配置一项 CPU 或内存目标利用率'
  for(const value of [hpa.cpu_utilization,hpa.memory_utilization])if(value!==undefined&&(!Number.isInteger(value)||value<1||value>1000))return 'HPA 目标利用率应为 1–1000%'
 }
 const serviceError=kubernetesDeploymentServiceError(config);if(serviceError)return serviceError
 const portsError=kubernetesDeploymentPortError(config);if(portsError)return portsError
 const optionsError=kubernetesCommonOptionsError(config.options);if(optionsError)return optionsError
 const validArguments=(values?:string[])=>!values||(values.length<=64&&values.reduce((total,value)=>total+new TextEncoder().encode(value).length,0)<=32768&&values.every(value=>new TextEncoder().encode(value).length<=4096&&!/[\0\r\n]/.test(value)))
 if(!validArguments(config.command)||!validArguments(config.args))return '启动命令或参数无效，每行填写一个参数，最多 64 项'
 if(config.working_dir&&(new TextEncoder().encode(config.working_dir).length>4096||!config.working_dir.startsWith('/')||/[\0\r\n]/.test(config.working_dir)||config.working_dir!=='/'&&(/\/$/.test(config.working_dir)||config.working_dir.split('/').slice(1).some(value=>!value||value==='.'||value==='..'))))return '容器工作目录必须是规范的绝对路径'
 if(config.image_pull_policy&&!['Always','IfNotPresent','Never'].includes(config.image_pull_policy))return '请选择有效的镜像拉取策略'
 if(config.termination_grace_period_seconds!==undefined&&(!Number.isInteger(config.termination_grace_period_seconds)||config.termination_grace_period_seconds<0||config.termination_grace_period_seconds>3600))return '终止宽限期应为 0–3600 秒'
 if(config.strategy&&!['RollingUpdate','Recreate'].includes(config.strategy))return '请选择有效的发布策略'
 const validRollout=(value?:string)=>!value||/^\d{1,4}%?$/.test(value)&&Number(value.replace('%',''))<=(value.endsWith('%')?100:1000)
 if(!validRollout(config.max_surge)||!validRollout(config.max_unavailable)||config.strategy==='Recreate'&&(config.max_surge||config.max_unavailable)||config.max_surge&&config.max_unavailable&&Number(config.max_surge.replace('%',''))===0&&Number(config.max_unavailable.replace('%',''))===0)return '滚动发布数量或比例无效，额外副本和不可用副本不能同时为零'
 for(const probe of [config.readiness_probe,config.liveness_probe,config.startup_probe]){
  if(!probe)continue
  if(!['http','tcp'].includes(probe.kind)||!Number.isInteger(probe.port)||probe.port<1||probe.port>65535)return '健康探针端口应为 1–65535'
  if(probe.kind==='http'&&(probe.path&&(new TextEncoder().encode(probe.path).length>2048||!probe.path.startsWith('/')||/[\0\r\n]/.test(probe.path))||probe.scheme&&!['HTTP','HTTPS'].includes(probe.scheme)))return 'HTTP 探针路径必须以 / 开头，并选择 HTTP 或 HTTPS'
  if(probe.kind==='tcp'&&(probe.path||probe.scheme))return 'TCP 探针不使用 HTTP 路径或协议'
  for(const [value,max] of [[probe.initial_delay_seconds,3600],[probe.period_seconds,3600],[probe.timeout_seconds,3600],[probe.failure_threshold,100]] as Array<[number|undefined,number]>)if(value!==undefined&&(!Number.isInteger(value)||value<0||value>max))return '健康探针等待、间隔及超时应在 0–3600 秒内，失败次数应在 0–100 内'
 }
 return ''
}

export interface WorkflowBuildImageName { node_id: string; node_name: string; image_name: string }

// workflowBuildImageNames 按与后端一致的规则静态列出镜像构建任务的产物名称：
// 显式配置优先，留空时使用应用名，仍然依赖运行期变量的名称不参与选择。
export function workflowBuildImageNames(
  applicationName: string,
  nodes: Array<{ id: string; name: string; type?: string; config: { image_name?: string; build_plan_id?: string; inline_build?: { kind?: string } } }>,
  buildPlans?: Array<{ id: string; kind?: string }>,
): WorkflowBuildImageName[] {
  const result: WorkflowBuildImageName[] = []
  const seen = new Set<string>()
  for (const node of nodes) {
    if (node.type !== 'build') continue
    const plan = node.config.inline_build || buildPlans?.find(item => item.id === node.config.build_plan_id)
    if ((plan?.kind || '') !== 'dockerfile') continue
    const image = resolvedBuildImageName(applicationName, node.config.image_name)
    if (!image || seen.has(image)) continue
    seen.add(image)
    result.push({ node_id: node.id, node_name: node.name, image_name: image })
  }
  return result
}

export interface WorkflowBuildArtifactName { node_id: string; node_name: string; name: string }

// workflowBuildArtifactNames 静态列出自定义构建的命名产物：暂存构建物的名称是部署时使用的变量来源。
// 名称按变量名规则校验，非法或重复的名称不提供选择，由后端静态检查阻断启用。
export function workflowBuildArtifactNames(
  nodes: Array<{ id: string; name: string; config: { build_outputs?: Array<{ name?: string }> } }>,
): WorkflowBuildArtifactName[] {
  const result: WorkflowBuildArtifactName[] = []
  const seen = new Set<string>()
  for (const node of nodes) {
    for (const output of node.config.build_outputs||[]) {
      const name = (output.name||'').trim()
      if (!/^[A-Za-z_][A-Za-z0-9_]{0,31}$/.test(name) || seen.has(name)) continue
      seen.add(name)
      result.push({ node_id: node.id, node_name: node.name, name })
    }
  }
  return result
}
