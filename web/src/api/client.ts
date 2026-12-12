import axios, { type InternalAxiosRequestConfig } from 'axios'

export interface ReadyResponse {
  status: 'ok' | 'degraded' | 'failed'
  message?: string
  request_id?: string
  checks: Record<'database' | 'redis' | 'nats', 'ok' | 'failed'> & { builder: 'ok' | 'unavailable' }
}

export interface User {
	project_id?: string
  id: string
  username: string
  nickname: string
  department_id?: string
  department_name?: string
  is_superuser: boolean
  must_change_password?: boolean
  last_login_at?: string
  permissions: string[]
}

interface UserResponse {
  user: User
}

export interface LoginProvider {
  id: string
  type: 'ldap' | 'generic_oauth' | 'feishu' | 'dingtalk' | 'email' | 'google' | 'github' | 'gitlab'
  display_name: string
}

const client = axios.create({
  baseURL: '/api/v1',
  timeout: 10_000,
  withCredentials: true,
})

let authorizedProject: string | undefined
let authorizationFresh = true, authorizationEpoch = 0
const requestEpochs = new WeakMap<object, number>()
export function setAuthorizationFreshness(fresh: boolean) {
  if (!fresh) authorizationEpoch++
  authorizationFresh = fresh
}
const selectedProject = () => typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') ?? ''
const projectChangedMessage = '项目已切换，请刷新页面后重试'
// 就绪探测为公开接口，不读取项目或用户授权数据。
const readinessPath = '/health/ready'
const readinessRequest = (config: InternalAxiosRequestConfig) => config.method === 'get' && config.url === readinessPath
const contextRequest = (config: InternalAxiosRequestConfig) => readinessRequest(config) || /^\/?auth(?:\/|$)/.test(config.url ?? '') || config.method === 'get' && config.url === '/projects'

function resourceScopeDenied(config: InternalAxiosRequestConfig, data: unknown) {
  if (!data || typeof data !== 'object' || !('code' in data)) return false
  // 令牌与应用创建人或项目不匹配时，保留表单和原始提示供用户更换凭据。
  if (data.code === 'credential_scope_denied') return /^\/?(?:applications|repositories)(?:[/?#]|$)/.test(config.url ?? '')
  if (!/^\/?kubernetes\/clusters\/[^/?#]+(?:[/?#]|$)/.test(config.url ?? '')) return false
  // 集群自身的 RBAC 拒绝不会因重读 EDO 项目权限而恢复，保留在对应页面处理。
  return data.code === 'kubernetes_resource_forbidden' || data.code === 'kubernetes_rbac_forbidden'
}

client.interceptors.request.use(config => {
  if (readinessRequest(config)) return config
  if (!contextRequest(config)) {
    if (!authorizationFresh) throw new axios.AxiosError('正在重新核验权限，请稍后重试', 'EDO_AUTHORIZATION_PENDING', config)
    requestEpochs.set(config, authorizationEpoch)
  }
  const project = selectedProject()
  const requestedProject = config.headers.has('X-EDO-Project-ID') ? String(config.headers.get('X-EDO-Project-ID') ?? '') : project
  if (!contextRequest(config) && (requestedProject !== project || authorizedProject !== undefined && project !== authorizedProject)) {
    throw new axios.AxiosError(projectChangedMessage, 'EDO_PROJECT_CHANGED', config)
  }
  // 已打开的编辑器和确认框可以固定项目，不能在发送时被新选择覆盖。
  if (project && !config.headers.has('X-EDO-Project-ID')) config.headers.set('X-EDO-Project-ID', project)
  return config
})

function responseProjectChanged(config?: InternalAxiosRequestConfig) {
  if (!config || contextRequest(config)) return false
  const project = String(config.headers.get('X-EDO-Project-ID') ?? '')
  return project !== selectedProject() || authorizedProject !== undefined && project !== authorizedProject
}

function responseAuthorizationChanged(config?: InternalAxiosRequestConfig) {
  return Boolean(config && !contextRequest(config) && (!authorizationFresh || requestEpochs.get(config) !== authorizationEpoch))
}

client.interceptors.response.use(response => {
  if (responseAuthorizationChanged(response.config)) {
    if (['post', 'put', 'patch', 'delete'].includes(response.config.method?.toLowerCase() ?? '') && Number.isInteger(response.status) && response.status >= 200 && response.status < 300) {
      // 只保留已收到2xx的事实，不能把旧正文或请求参数交回失效的页面。
      throw new axios.AxiosError('请求已受理，请重新查看结果，勿重复提交。', 'EDO_MUTATION_ACKNOWLEDGED')
    }
    throw new axios.AxiosError('授权状态已更新，请重新读取', 'EDO_AUTHORIZATION_CHANGED', response.config)
  }
  if (responseProjectChanged(response.config)) throw new axios.AxiosError(projectChangedMessage, 'EDO_PROJECT_CHANGED', response.config)
  return response
}, error => {
  // 页面重载主动中止的读取不属于授权失败，也不能触发再次核验。
  if (axios.isCancel(error) || axios.isAxiosError(error) && ['EDO_AUTHORIZATION_PENDING', 'EDO_PROJECT_CHANGED'].includes(error.code ?? '')) throw error
  if (axios.isAxiosError(error) && responseAuthorizationChanged(error.config)) throw new axios.AxiosError('授权状态已更新，请重新读取', 'EDO_AUTHORIZATION_CHANGED', error.config)
  if (axios.isAxiosError(error) && responseProjectChanged(error.config)) throw new axios.AxiosError(projectChangedMessage, 'EDO_PROJECT_CHANGED', error.config)
  if (axios.isAxiosError(error) && error.response?.status === 403 && error.config && !contextRequest(error.config) && !resourceScopeDenied(error.config, error.response.data) && typeof window !== 'undefined') {
    // 只通知当前范围重新核验权限；原请求仍失败，尤其不能自动重放写操作。
    const readPath = error.config.method === 'get' ? error.config.url?.split(/[?#]/, 1)[0] : undefined
    window.dispatchEvent(new CustomEvent('edo:permissions-stale', { detail: { project: selectedProject(), ...(readPath && { readPath }) } }))
  }
  return Promise.reject(error)
})

export async function getReadyStatus(): Promise<ReadyResponse> {
  const response = await client.get<ReadyResponse>(readinessPath, {
    validateStatus: (status) => status === 200 || status === 503,
  })
  if (!response.data?.checks || !['ok', 'degraded', 'failed'].includes(response.data.status)) {
    throw new Error('就绪接口未返回有效状态')
  }
  return response.data
}

export async function login(username: string, password: string): Promise<User> {
  const response = await client.post<UserResponse>('/auth/login', { username, password })
  return response.data.user
}

export async function loginLDAP(providerID: string, username: string, password: string): Promise<User> {
  const response = await client.post<UserResponse>(`/auth/ldap/${encodeURIComponent(providerID)}/login`, { username, password })
  return response.data.user
}

export async function getLoginProviders(): Promise<LoginProvider[]> {
  const response = await client.get<{ providers: LoginProvider[] }>('/auth/providers')
  return response.data.providers
}

export async function getCurrentUser(): Promise<User> {
  const project = selectedProject()
  const response = await client.get<UserResponse>('/auth/me', { headers: { 'X-EDO-Project-ID': project } })
  if (project !== selectedProject() || (response.data.user.project_id ?? '') !== project) {
    throw new axios.AxiosError(projectChangedMessage, 'EDO_PROJECT_CHANGED', response.config)
  }
  authorizedProject = project
  return response.data.user
}

export async function logout(): Promise<void> {
  try {
    await client.post('/auth/logout')
  } finally {
    authorizedProject = undefined
  }
}

export default client
