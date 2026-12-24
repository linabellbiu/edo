import type {InfrastructureHost} from '@/api/infrastructure'

// 只有主机上就绪的 Docker 能力与当前授权目录中的端点匹配时，才可作为部署目标。
export function deploymentDockerRuntime(
 host: Pick<InfrastructureHost, 'id' | 'is_active' | 'capabilities' | 'is_builtin' | 'mode'> | undefined,
 endpoints: ReadonlyMap<string, {host_id?: string; is_active: boolean}>,
) {
 if (!host?.is_active) return ''
 const id = host.capabilities.find(cap => cap.kind === 'docker' && cap.status === 'ready')?.runtime_id
 if (!id) return ''
 const endpoint = endpoints.get(id)
 // 已获授权的内置本地主机只有能力记录，运行时没有独立端点行。
 if (!endpoint && host.is_builtin && host.mode === 'local') return id
 return endpoint?.is_active && (!endpoint.host_id || endpoint.host_id === host.id) ? id : ''
}

// 候选列表展示不可用原因；是否可保存及执行仍由原目标校验决定。
export function deploymentHostUnavailableReason(host:Pick<InfrastructureHost,'is_active'|'mode'|'capabilities'>,kind:string,requireExecution=false):string {
 if(!host.is_active)return '主机已停用'
 if(requireExecution||kind==='script'||kind==='compose_stack'){
  const capability=host.capabilities.find(item=>item.kind===(host.mode==='local'?'local_exec':'ssh'))
  if(!capability||capability.status!=='ready')return host.mode==='local'?'本地执行能力未就绪':'SSH 连接未就绪'
 }
 if(['docker','compose','compose_stack'].includes(kind)){
  const capability=host.capabilities.find(item=>item.kind==='docker')
  if(!capability)return '未配置 Docker 能力'
  if(capability.status!=='ready'||!capability.runtime_id)return 'Docker 连接未就绪'
 }
 return '所需运行连接不可用'
}
