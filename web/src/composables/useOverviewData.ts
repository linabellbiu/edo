import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'

// 每个区域独立刷新，授权变化时清空旧数据，等价资料重读不重置页面。
export function useOverviewData<T>(path: string, enabled: () => boolean, days?: () => number) {
  const auth = useAuthStore()
  const data = shallowRef<T>()
  const error = ref('')
  const loading = ref(false)
  const scope = computed(() => {
    const user = auth.user
    return user && enabled() ? JSON.stringify([user.id, user.project_id, user.department_id, user.is_superuser, [...new Set(user.permissions)].sort(), days?.()]) : ''
  })
  let controller: AbortController | undefined
  let active = false, timer = 0

  function cancel() {
    controller?.abort()
    controller = undefined
    loading.value = false
  }
  async function load() {
    if (!active || !scope.value || !auth.authorizationReady || controller) return
    const current = new AbortController()
    controller = current
    loading.value = true
    try {
      const response = await client.get<T>(path, { signal: current.signal, params: days ? { days: days() } : undefined })
      if (current.signal.aborted) return
      data.value = response.data
      error.value = ''
    } catch (cause) {
      if (current.signal.aborted) return
      if ((cause as { response?: { status?: number } }).response?.status === 403) data.value = undefined
      error.value = apiErrorMessage(cause)
    } finally {
      if (controller === current) {
        controller = undefined
        loading.value = false
      }
    }
  }
  watch([scope, () => auth.authorizationState], ([value, state], [previous]) => {
    cancel()
    if (value !== previous || state === 'unavailable') {
      data.value = undefined
      error.value = ''
    }
    if (state === 'ready') void load()
  }, { flush: 'sync' })
  onMounted(() => {
    active = true
    void load()
    timer = window.setInterval(() => { if (!document.hidden) void load() }, 60_000)
  })
  onBeforeUnmount(() => {
    active = false
    cancel()
    window.clearInterval(timer)
  })
  return { data, error, loading, load }
}
