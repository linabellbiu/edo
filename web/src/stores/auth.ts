import axios from 'axios'
import { computed, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { openLiveSocket } from '@/utils/liveSocket'

import {
  default as client,
  getCurrentUser,
  setAuthorizationFreshness,
  login as loginRequest,
  loginLDAP as loginLDAPRequest,
  logout as logoutRequest,
  type User,
} from '@/api/client'

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const loaded = ref(false)
  const loadFailed = ref(false)
  const authorizationState = ref<'checking' | 'ready' | 'unavailable'>('checking')
  const authorizationReady = computed(() => authorizationState.value === 'ready')
  watch(authorizationReady, setAuthorizationFreshness, { immediate: true, flush: 'sync' })
  const permissions = computed(() => new Set(user.value?.permissions ?? []))
  const identityRevision = ref(0)
  let revision = 0
  let permissionRevision = 0
  let loadPromise: Promise<void> | null = null
  let refresh: { subject: User; project: string; revision: number; cancelled: boolean; promise: Promise<void> } | undefined
  let schedulePermissionSync: (() => void) | undefined
  let stopSync: (() => void) | undefined
  const selectedProject = () => localStorage.getItem('edo.project') ?? ''

  function clearAuditPositions() {
    // 审计页可能已卸载，身份失效也必须清除本功能的浏览位置。
    try { window.sessionStorage?.removeItem('edo.audit.positions') } catch { /* 禁用存储不影响身份清理。 */ }
  }

  const profileContext = (profile: User) => JSON.stringify([
    profile.id, profile.department_id, profile.project_id, profile.is_superuser, profile.must_change_password === true, [...new Set(profile.permissions)].sort(),
  ])
  function applyProfile(profile: User) {
    if (user.value && profileContext(user.value) !== profileContext(profile)) {
      clearAuditPositions()
      // 低频校准也可能先于通知发现真实撤权，立即作废旧请求。
      suspendAuthorization()
    }
    user.value = profile
    authorizationState.value = 'ready'
  }

  function suspendAuthorization() {
    permissionRevision++
    authorizationState.value = 'checking'
  }

  function invalidateSession() {
    revision++
    permissionRevision++
    authorizationState.value = 'checking'
    loadPromise = null
    loadFailed.value = false
    refresh = undefined
    clearAuditPositions()
    user.value = null
    identityRevision.value++
  }

  // 普通列表可以等待当前范围核验完成，再发一次全新的读取；不复用旧响应。
  function waitForAuthorization(signal: AbortSignal): Promise<boolean> {
    const subject = user.value, project = selectedProject(), request = revision
    const current = () => !signal.aborted && request === revision && Boolean(subject && user.value &&
      user.value.id === subject.id && user.value.department_id === subject.department_id &&
      (user.value.project_id ?? '') === project && selectedProject() === project)
    if (!current() || authorizationState.value !== 'checking') return Promise.resolve(current() && authorizationReady.value)
    return new Promise(resolve => {
      const finish = (ready: boolean) => {
        stop()
        signal.removeEventListener('abort', abort)
        resolve(ready)
      }
      const abort = () => finish(false)
      const stop = watch([user, authorizationState], () => {
        if (!current() || authorizationState.value !== 'checking') finish(current() && authorizationReady.value)
      }, { flush: 'sync' })
      signal.addEventListener('abort', abort, { once: true })
    })
  }

  async function ensureLoaded() {
    // 网络失败不代表已退出，允许下一次只读核验复用正在进行的请求。
    if (loaded.value && !loadFailed.value) return
    if (loadPromise) return loadPromise

    const request = revision
    const pending = (async () => {
      try {
        await restoreProject(request)
        if (request !== revision) return
        const profile = await getCurrentUser()
        if (request !== revision) return
        applyProfile(profile)
        loaded.value = true
        loadFailed.value = false
      } catch (error) {
        if (request !== revision) return
        if (axios.isAxiosError(error) && [401, 403].includes(error.response?.status ?? 0)) clearAuditPositions()
        if (axios.isAxiosError(error) && error.response?.status === 401) {
          user.value = null
          loaded.value = true
          loadFailed.value = false
          return
        }
        user.value = null
        loaded.value = true
        loadFailed.value = true
      }
    })().finally(() => {
      if (loadPromise === pending) loadPromise = null
    })
    loadPromise = pending
    return pending
  }

  async function restoreProject(request: number) {
    try {
      const {data}=await client.get<{projects:Array<{id:string;is_active:boolean}>}>('/projects')
      if (request !== revision) return
      const active=data.projects.filter(item=>item.is_active)
      const saved=localStorage.getItem('edo.project')
      if(!active.some(item=>item.id===saved)) {
        if(active[0])localStorage.setItem('edo.project',active[0].id)
        else localStorage.removeItem('edo.project')
      }
    } catch (error) {
      // 初始口令待修改时，服务端仍允许读取身份并进入改密页。
      if (axios.isAxiosError(error) && error.response?.status === 403 && error.response.data?.code === 'password_change_required') return
      throw error
    }
  }

  async function establishSession(authenticate: () => Promise<unknown>) {
    invalidateSession()
    const request = revision
    await authenticate()
    if (request !== revision) return
    await restoreProject(request)
    if (request !== revision) return
    const profile = await getCurrentUser()
    if (request !== revision) return
    applyProfile(profile)
    loaded.value = true
    loadFailed.value = false
  }

  async function login(username: string, password: string) {
    await establishSession(() => loginRequest(username, password))
  }

  async function loginLDAP(providerID: string, username: string, password: string) {
    await establishSession(() => loginLDAPRequest(providerID, username, password))
  }

  async function logout() {
    invalidateSession()
    const request = revision
    try {
      await logoutRequest()
    } finally {
      if (request !== revision) return
      loaded.value = true
      loadFailed.value = false
    }
  }

  async function loginEmail(providerID: string, email: string, code: string) {
    await establishSession(() => client.post(`/auth/email/${encodeURIComponent(providerID)}/login`, { email, code }))
  }

  async function refreshPermissions() {
    const subject = user.value, project = selectedProject(), request = revision
    if (!subject) return
    if ((subject.project_id ?? '') !== project) { suspendAuthorization(); return }
    if (refresh?.subject === subject && refresh.project === project && refresh.revision === request) return refresh.promise
    const operation = { subject, project, revision: request, cancelled: false, promise: Promise.resolve() }
    const current = () => !operation.cancelled && request === revision && user.value === subject && selectedProject() === project
    const pending = (async () => {
      // 每轮最多一次尾随；持续拒绝合并到延后校准，不能形成无界请求循环。
      for (let attempt = 0; attempt < 2 && current(); attempt++) {
        const snapshot = permissionRevision
        try {
          const profile = await getCurrentUser()
          if (!current()) return
          // 请求期间收到新的拒绝，只串行核验最新权限，不应用旧快照或并发重放。
          if (snapshot !== permissionRevision) {
            if (attempt === 1) schedulePermissionSync?.()
            continue
          }
          // 身份变化必须重新登录，不能把新身份与旧页面的资源范围混合。
          if (profile.id !== subject.id || profile.department_id !== subject.department_id) {
            invalidateSession()
            loaded.value = true
            return
          }
          applyProfile(profile)
          loadFailed.value = false
          return
        } catch (error) {
          if (!current()) return
          if (axios.isAxiosError(error) && error.response?.status === 401) {
            invalidateSession()
            loaded.value = true
            loadFailed.value = false
          } else if (snapshot !== permissionRevision) {
            if (attempt === 1) schedulePermissionSync?.()
            continue
          } else if (axios.isAxiosError(error) && error.response?.status === 403) {
            clearAuditPositions()
            // 当前项目授权失效时清掉旧权限，但不退出仍可访问其他项目的会话。
            if (subject.permissions.length || subject.is_superuser) {
              user.value = { ...subject, permissions: [], is_superuser: false }
              window.dispatchEvent(new Event('edo:projects-changed'))
            }
            authorizationState.value = 'ready'
          } else {
            authorizationState.value = 'unavailable'
          }
          // 网络失败不伪造撤权或登出；后续请求仍由服务端逐项鉴权。
          throw error
        }
      }
    })().finally(() => {
      if (refresh?.promise === pending) refresh = undefined
    })
    operation.promise = pending
    refresh = operation
    return pending
  }

  function startPermissionSync() {
    stopSync?.()
    // 改密前不订阅业务授权通知，避免预期中的拒绝隐藏改密表单。
    if (user.value?.must_change_password) return () => {}
    let disposed = false, lastAttempt = -Infinity
    let closeSocket: (() => void) | undefined, socketEpoch = 0
    let retry: number | undefined
    const sync = () => {
      if (disposed || !user.value || document.hidden || retry !== undefined) return
      const delay = 1000 - (Date.now() - lastAttempt)
      if (delay > 0) {
        // 拒绝通知不能被短期去重直接丢弃；合并成一次延后核验。
        if (retry === undefined) retry = window.setTimeout(() => { retry = undefined; sync() }, delay)
        return
      }
      lastAttempt = Date.now()
      void refreshPermissions().catch(() => { /* 原业务请求保留错误反馈，后台校准不重复弹窗。 */ })
    }
    const schedule = () => {
      if (!disposed && retry === undefined) retry = window.setTimeout(() => { retry = undefined; sync() }, 1000)
    }
    schedulePermissionSync = schedule
    const rejectedReads = new Map<string, number>()
    let lastProfile = ''
    const denied = (event: Event) => {
      const detail = (event as CustomEvent<{ project: string; readPath?: string }>).detail
      if (detail?.project !== selectedProject()) return
      const profile = user.value && profileContext(user.value)
      if (profile && profile !== lastProfile) {
        rejectedReads.clear()
        lastProfile = profile
      }
      if (profile && detail.readPath && authorizationReady.value && !document.hidden) {
        // 同一权限范围完成核验后，重挂页面仍可能被拒绝。保留局部错误并后台复核，
        // 避免再次卸载页面触发相同读取。真实授权变化仍由 applyProfile 立即作废。
        const now = Date.now()
        const previous = rejectedReads.get(detail.readPath)
        if (previous !== undefined && now >= previous && now - previous < 15_000) {
          sync()
          return
        }
        rejectedReads.delete(detail.readPath)
        if (rejectedReads.size >= 64) rejectedReads.delete(rejectedReads.keys().next().value!)
        rejectedReads.set(detail.readPath, now)
      }
      suspendAuthorization()
      // 在途核验会在响应后处理最新修订；合并突发拒绝，不另起并发请求。
      if (refresh?.subject === user.value && refresh.project === selectedProject() && refresh.revision === revision) return
      sync()
    }
    window.addEventListener('edo:permissions-stale', denied)
    window.addEventListener('focus', sync)
    document.addEventListener('visibilitychange', sync)
    // 只校准当前用户权限，不依赖业务通知权限，也不轮询业务列表。
    const interval = window.setInterval(sync, 60_000)
    const stopIdentity = watch([() => user.value?.id ?? '', identityRevision], ([id]) => {
      rejectedReads.clear()
      const epoch = ++socketEpoch
      closeSocket?.()
      if (disposed || !id) return
      let initialResyncPending = true
      closeSocket = openLiveSocket({
        path: '/api/v1/auth/events/ws', protocol: 'edo-auth-v1',
        onState(state) {
          if (disposed || epoch !== socketEpoch) return
          // 首次建连期间先保持 checking，待服务端首条 resync 核验完成后再一次性挂载业务页，
          // 避免页面先渲染又被紧随其后的初始 resync 隐藏闪烁。
          if (state === 'connecting' && initialResyncPending) {
            if (authorizationState.value === 'ready') suspendAuthorization()
            return
          }
          // 首次建连未收到 resync 就断线时，立即通过 REST 校准恢复，避免停留在 checking。
          if (state === 'disconnected' && initialResyncPending) {
            initialResyncPending = false
            sync()
            return
          }
          // 实时通道只负责推送撤权事件，断线不代表权限失效；权威判定仍是服务端逐请求鉴权。
          // 因此断线时保留最近一次 REST 核验得到的权限快照，不让一次网络抖动把整站判为不可用。
          // 服务端确认订阅并复核会话后会紧接着发送 resync，由它统一发起核验。
          // 握手时再发一次会让初始 resync 作废同一轮在途请求。
          // 通知流被主动停止后不再有撤权推送，权限快照无法再被校准，标记为不可用直到手动重试。
          if (state === 'stopped') {
            initialResyncPending = false
            authorizationState.value = 'unavailable'
          }
        },
        onEvent(data) {
          if (disposed || epoch !== socketEpoch) return false
          if (!data || typeof data !== 'object' || !('type' in data)) return false
          const type = (data as { type: unknown }).type
          if (type === 'heartbeat') return
          if (type !== 'resync' && type !== 'changed') return false
          initialResyncPending = false
          suspendAuthorization()
          if (refresh?.subject === user.value && refresh.project === selectedProject() && refresh.revision === revision) return
          sync()
        },
        onDenied() {
          if (disposed || epoch !== socketEpoch) return
          invalidateSession()
          loaded.value = true
          loadFailed.value = false
        },
      })
    }, { immediate: true, flush: 'sync' })
    const stop = () => {
      if (disposed) return
      disposed = true
      socketEpoch++
      stopIdentity()
      closeSocket?.()
      if (stopSync === stop) stopSync = undefined
      if (schedulePermissionSync === schedule) schedulePermissionSync = undefined
      if (refresh) { refresh.cancelled = true; refresh = undefined }
      window.clearInterval(interval)
      if (retry !== undefined) window.clearTimeout(retry)
      window.removeEventListener('edo:permissions-stale', denied)
      window.removeEventListener('focus', sync)
      document.removeEventListener('visibilitychange', sync)
    }
    stopSync = stop
    return stop
  }

  async function retryAuthorization() {
    if (!user.value) return
    suspendAuthorization()
    identityRevision.value++
    try { await refreshPermissions() } catch { /* 页面保留明确的不可用状态与重试入口。 */ }
  }

  function canAny(required: string[]) {
    if (required.length === 0) return true
    if (!user.value || user.value.must_change_password || (user.value.project_id ?? '') !== selectedProject()) return false
    if (user.value?.is_superuser) return true
    return required.some((permission) => permissions.value.has(permission))
  }

  return { user, loaded, loadFailed, permissions, authorizationState, authorizationReady, ensureLoaded, refreshPermissions, retryAuthorization, waitForAuthorization, startPermissionSync, login, loginLDAP, loginEmail, logout, canAny }
})
