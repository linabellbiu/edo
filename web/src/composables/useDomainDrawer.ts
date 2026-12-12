import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'

// Nginx 网关配置和主机证书同步都需要在目标主机上操作文件。
export function canWriteGatewayHost(auth: ReturnType<typeof useAuthStore>) {
  return ['cluster.read','host.terminal.open','terminal.file.read','terminal.file.upload','terminal.file.edit']
    .every(code => auth.canAny([code]))
}

// 每次打开对应一个独立抽屉实例。项目、身份或权限变化后，旧请求不得填回表单。
export function useDomainDrawer<T>(path: string, close: () => void, apply: (data: T, reset: boolean) => void) {
  const auth = useAuthStore()
  const identity = () => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id,
    auth.user?.is_superuser, [...(auth.user?.permissions ?? [])].sort(), localStorage.getItem('edo.project')])
  const scope = identity(), project = auth.user?.project_id
  const loading = ref(false), saving = ref(false), error = ref(''), stale = ref(false)
  const controller = new AbortController()
  const options = { signal: controller.signal, headers: { 'X-EDO-Project-ID': project } }
  const busy = computed(() => loading.value || saving.value || !auth.authorizationReady)
  function current() {
    return !controller.signal.aborted && scope === identity() && Boolean(project) && project === localStorage.getItem('edo.project')
  }
  function invalidate() {
    if (current() && auth.authorizationState !== 'unavailable') return
    controller.abort()
    close()
  }
  watch([identity, () => auth.authorizationState], invalidate, { flush: 'sync' })
  window.addEventListener('edo:projects-changed', invalidate)
  window.addEventListener('storage', invalidate)
  onBeforeUnmount(() => {
    controller.abort()
    window.removeEventListener('edo:projects-changed', invalidate)
    window.removeEventListener('storage', invalidate)
  })

  async function load(reset = true) {
    if (!current() || saving.value || loading.value) return
    loading.value = true
    try {
      for (let attempt = 0; attempt < 2 && current(); attempt++) {
        if (!auth.authorizationReady && !await auth.waitForAuthorization(controller.signal)) return
        try {
          const { data } = await client.get<T>(path, options)
          if (current()) {
            apply(data, reset)
            stale.value = false
            error.value = ''
          }
          return
        } catch (cause) {
          if (attempt || !isAxiosError(cause) || !['EDO_AUTHORIZATION_CHANGED', 'EDO_AUTHORIZATION_PENDING'].includes(cause.code ?? '')) throw cause
        }
      }
    } catch (cause) {
      if (current()) { error.value = apiErrorMessage(cause); stale.value = true }
    } finally { loading.value = false }
  }

  async function save<R>(write: (config: typeof options) => Promise<R>, done: (result: R) => void) {
    if (!current() || busy.value || stale.value) return
    saving.value = true
    error.value = ''
    try {
      const result = await write(options)
      if (current()) { saving.value = false; done(result) }
    } catch (cause) {
      if (current()) {
        error.value = apiErrorMessage(cause)
        stale.value = isMutationAcknowledged(cause) || isAxiosError(cause) && (!cause.response || cause.response.data?.code === 'application_domain_version')
      }
    } finally { saving.value = false }
  }
  return { load, save, busy, saving, loading, error, stale, current }
}
