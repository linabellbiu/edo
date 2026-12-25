interface DockerPortMapping {
  host_ip: string
  host_port?: number
  container_port?: number
  protocol: 'tcp' | 'udp'
}

interface DockerEnvironmentVariable {
  name: string
  value: string
}

interface DockerVolumeMount {
  type: 'volume'
  source: string
  target: string
  read_only: boolean
}

interface DockerHealthCheck {
  enabled: boolean
  command: string[]
  interval_seconds: number
  timeout_seconds: number
  retries: number
  start_period_seconds: number
}

export interface DockerContainerConfig {
  port_mappings: Array<{ host_ip?: string; host_port: number; container_port: number; protocol?: string }>
  environment_variables: Record<string, string>
  volume_mounts: DockerVolumeMount[]
  network: string
  deployment_script?: string
  force_update?: boolean
  update_script?: string
  command?: string[]
  health_check: DockerHealthCheck
  restart_policy: string
}

export interface DockerDeploymentDraft {
  docker_port_mappings: DockerPortMapping[]
  docker_environment_variables: DockerEnvironmentVariable[]
  docker_volume_mounts: DockerVolumeMount[]
  docker_command: string[]
  docker_deployment_script: string
  docker_force_update: boolean
  docker_update_script: string
  docker_health_enabled: boolean
  docker_health_command: string
  docker_health_interval: number
  docker_health_timeout: number
  docker_health_retries: number
  docker_health_start_period: number
}

export function emptyDockerPort(): DockerPortMapping {
  return { host_ip: '127.0.0.1', host_port: undefined, container_port: undefined, protocol: 'tcp' }
}

function emptyDockerHealthCheck(): DockerHealthCheck {
  return { enabled: false, command: [], interval_seconds: 30, timeout_seconds: 5, retries: 3, start_period_seconds: 10 }
}

function commandLines(value: string) {
  return value.split('\n').map(item => item.trim()).filter(Boolean)
}

export function dockerDeploymentDraft(dockerConfig?: DockerContainerConfig): DockerDeploymentDraft {
  const healthCheck = dockerConfig?.health_check || emptyDockerHealthCheck()
  const dockerPorts = (dockerConfig?.port_mappings || []).map(item => ({
    host_ip: item.host_ip || '127.0.0.1', host_port: item.host_port, container_port: item.container_port,
    protocol: item.protocol === 'udp' ? 'udp' as const : 'tcp' as const,
  }))
  return {
    docker_port_mappings: dockerPorts.length ? dockerPorts : [emptyDockerPort()],
    docker_environment_variables: Object.entries(dockerConfig?.environment_variables || {}).map(([name, value]) => ({ name, value })),
    docker_volume_mounts: (dockerConfig?.volume_mounts || []).map(item => ({
      type: 'volume' as const, source: item.source, target: item.target, read_only: item.read_only,
    })),
    docker_command: [...(dockerConfig?.command || [])],
    docker_deployment_script: dockerConfig?.deployment_script || '',
    docker_force_update: dockerConfig?.force_update ?? true,
    docker_update_script: dockerConfig?.update_script || '',
    docker_health_enabled: healthCheck.enabled,
    docker_health_command: (healthCheck.command || []).join('\n'),
    docker_health_interval: healthCheck.interval_seconds || 30,
    docker_health_timeout: healthCheck.timeout_seconds || 5,
    docker_health_retries: healthCheck.retries || 3,
    docker_health_start_period: healthCheck.start_period_seconds ?? 10,
  }
}

export function validateDockerConfig(form: DockerDeploymentDraft) {
  const ports = form.docker_port_mappings.filter(item => item.host_port != null || item.container_port != null)
  for (const port of ports) {
    if (!Number.isInteger(port.host_port) || !Number.isInteger(port.container_port) ||
      Number(port.host_port) < 1 || Number(port.host_port) > 65535 ||
      Number(port.container_port) < 1 || Number(port.container_port) > 65535) return '端口映射必须同时填写 1 至 65535 的宿主机端口和容器端口'
    if (!port.host_ip.trim() || /[\s\0]/.test(port.host_ip)) return '端口监听地址格式无效'
  }
  const variables = new Set<string>()
  for (const item of form.docker_environment_variables) {
    const name = item.name.trim()
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || variables.has(name) || item.value.includes('\0')) return '环境变量名称无效、重复或内容不安全'
    variables.add(name)
  }
  const mountTargets = new Set<string>()
  for (const item of form.docker_volume_mounts) {
    const source = item.source.trim()
    const target = item.target.trim()
    if (!/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/.test(source) || !target.startsWith('/') || target === '/' || mountTargets.has(target)) return '命名卷标识必须合法，容器绝对路径不能重复'
    mountTargets.add(target)
  }
  const dockerCommand = form.docker_deployment_script.trim()
  const updateCommand = form.docker_update_script.trim()
  if (/(?:^|[;&|\n])\s*docker\s+(?:container\s+)?run\b/.test(updateCommand)) {
    return '更新命令只在部署前执行，docker run 请填写在自定义 Docker 命令中'
  }
  if (updateCommand.includes('\0') || new TextEncoder().encode(updateCommand + dockerCommand).length > 256 * 1024) {
    return 'Docker 命令不能包含空字符，部署和更新命令合计不能超过 256 KiB'
  }
  if (dockerCommand.includes('\0')) return '自定义 Docker 命令不能包含空字符'
  if (dockerCommand && !dockerCommand.includes('${EDO_IMAGE}')) return '自定义 Docker 命令必须使用 ${EDO_IMAGE} 引用流水线镜像'
  if (dockerCommand && (ports.length || form.docker_environment_variables.length || form.docker_volume_mounts.length || form.docker_health_enabled)) {
    return '自定义 Docker 命令会替代容器参数，请清空端口、环境变量、命名卷和自定义健康检查'
  }
  if (form.docker_health_enabled) {
    const healthCommand = commandLines(form.docker_health_command)
    if (!healthCommand.length || healthCommand.length > 32) return '启用健康检查后，请按每行一个参数填写检查命令'
    if (![form.docker_health_interval, form.docker_health_timeout, form.docker_health_retries, form.docker_health_start_period].every(Number.isInteger) ||
      form.docker_health_interval < 2 || form.docker_health_interval > 3600 ||
      form.docker_health_timeout < 1 || form.docker_health_timeout > 300 || form.docker_health_timeout >= form.docker_health_interval ||
      form.docker_health_retries < 1 || form.docker_health_retries > 20 ||
      form.docker_health_start_period < 0 || form.docker_health_start_period > 3600) return '健康检查时间或重试次数超出允许范围'
  }
  return ''
}

export function dockerConfigPayload(form: DockerDeploymentDraft): DockerContainerConfig {
  return {
    port_mappings: form.docker_port_mappings
      .filter(item => item.host_port != null || item.container_port != null)
      .map(item => ({
        host_ip: item.host_ip.trim(), host_port: Number(item.host_port), container_port: Number(item.container_port), protocol: item.protocol,
      })),
    environment_variables: Object.fromEntries(form.docker_environment_variables.map(item => [item.name.trim(), item.value])),
    volume_mounts: form.docker_volume_mounts.map(item => ({
      type: 'volume', source: item.source.trim(), target: item.target.trim(), read_only: item.read_only,
    })),
    network: 'bridge',
    deployment_script: form.docker_deployment_script.trim(),
    force_update: form.docker_force_update,
    update_script: form.docker_update_script.trim(),
    command: form.docker_deployment_script.trim() ? [] : [...form.docker_command],
    health_check: form.docker_health_enabled
      ? {
          enabled: true, command: commandLines(form.docker_health_command), interval_seconds: form.docker_health_interval,
          timeout_seconds: form.docker_health_timeout, retries: form.docker_health_retries,
          start_period_seconds: form.docker_health_start_period,
        }
      : emptyDockerHealthCheck(),
    restart_policy: 'unless-stopped',
  }
}
