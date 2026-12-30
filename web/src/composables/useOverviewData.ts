import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import { observeChanges } from '@/utils/deliveryEvents'
import { useAuthStore } from '@/stores/auth'

const overviewEvents: Record<string, string[]> = {
  '/deployments/overview': ['deployments', 'release_plans'],
  '/pipeline-runs/overview': ['pipeline_runs', 'release_plans'],
  '/deployments/overview/applications': ['applications', 'deployments'],
  '/hosts/statuses': ['hosts'],
  '/kubernetes/clusters/connection-statuses': ['clusters'],
  '/docker/containers/overview': ['docker_containers'],
}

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
  let active = false
  let unsubscribe: (() => void) | undefined
  function subscribe() {
    unsubscribe?.()
    unsubscribe = active && scope.value && auth.authorizationReady
      ? observeChanges(overviewEvents[path] ?? [], load) : undefined
  }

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
      const response = await client.get<T>(path, { signal: current.signal, params: days ? { days: days() } : path === '/hosts/statuses' || path === '/kubernetes/clusters/connection-statuses' ? { summary: true } : undefined })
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
    subscribe()
  }, { flush: 'sync' })
  onMounted(() => {
    active = true
    subscribe()
  })
  onBeforeUnmount(() => {
    active = false
    cancel()
    unsubscribe?.()
  })
  return { data, error, loading, load }
}
