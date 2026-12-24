import type { InfrastructureHostOption } from '@/api/infrastructure'

// 主机状态汇总当前可见的运行时，具体部署方式的执行能力单独校验。
export type HostRuntimeSource = Pick<InfrastructureHostOption, 'is_active' | 'capabilities'>

export function hostRuntimeState(host: HostRuntimeSource) {
  if (!host.is_active) return { className: 'inactive', label: '已停用', color: 'default' }
  const runtimes = host.capabilities.filter(capability =>
    (capability.kind === 'docker' || capability.kind === 'kubernetes') && capability.runtime_id,
  )
  if (runtimes.some(capability => capability.status === 'unreachable')) {
    return { className: 'unavailable', label: '运行时不可达', color: 'error' }
  }
  if (runtimes.some(capability => capability.status !== 'ready')) {
    return { className: 'unchecked', label: '等待后台检测', color: 'warning' }
  }
  if (runtimes.length > 0) return { className: 'ready', label: '运行时已连接', color: 'success' }
  return { className: 'neutral', label: '未关联运行时', color: 'default' }
}
