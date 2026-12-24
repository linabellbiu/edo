import { computed, inject, onBeforeUnmount, provide, ref, watch, type InjectionKey } from 'vue'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import type { ApplicationOperationCollections, ApplicationOperationResources } from '@/types/applicationOperationResources'

const resourcePermissions: Record<keyof ApplicationOperationCollections, string | string[]> = {
  repositories: 'repository.read', build_plans: 'build_plan.read', image_registries: 'image_registry.read',
  deployment_plans: 'deployment_plan.read', environments: 'deployment.read', clusters: 'cluster.read', delivery_variables: 'delivery_variable.read',
  databases: 'application_database.read', hosts: ['deployment.read', 'cluster.read'], notification_channels: 'notification.read',
  docker_endpoints: 'cluster.read',
}

export function createApplicationOperationResources(applicationID: () => string, ownerProjectID: () => string) {
  const auth = useAuthStore(), snapshot = ref<ApplicationOperationResources>(), loading = ref(false), error = ref(''), projectRevision = ref(0), loadedIdentity = ref('')
  let controller: AbortController | undefined, disposed = false, revision = 0
  function project() { try { return localStorage.getItem('edo.project') || '' } catch { return '' } }
  function identity() {
    return JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser, [...(auth.user?.permissions || [])].sort(), auth.authorizationState, project(), applicationID(), ownerProjectID(), projectRevision.value])
  }
  function allowed() { return !disposed && auth.authorizationState === 'ready' && Boolean(applicationID() && project()) && ownerProjectID() === project() && auth.user?.project_id === project() && auth.canAny(['workflow.read']) && auth.canAny(['application.read']) }
  const currentSnapshot = computed(() => allowed() && loadedIdentity.value === identity() ? snapshot.value : undefined)
  function restricts(expectedApplicationID?: string) {
    if (expectedApplicationID !== undefined && expectedApplicationID !== applicationID()) return Boolean(expectedApplicationID)
    const owner = ownerProjectID() || currentSnapshot.value?.owner_project_id
    return Boolean(applicationID() && owner !== project())
  }
  async function reload() {
    controller?.abort(); const request = ++revision, scope = identity(), app = applicationID(), accessProject = project(), owner = ownerProjectID()
    snapshot.value = undefined; loadedIdentity.value = ''; error.value = ''; loading.value = false
    if (!allowed()) return
    const current = new AbortController(); controller = current; loading.value = true
    const valid = () => !current.signal.aborted && request === revision && allowed() && identity() === scope
    try {
      const { data } = await client.get<ApplicationOperationResources>(`/applications/${encodeURIComponent(app)}/operation-resources`, { signal: current.signal, headers: { 'X-EDO-Project-ID': accessProject } })
      if (!valid()) return
      if (data.application_id !== app || data.access_project_id !== accessProject || data.owner_project_id !== accessProject || data.owner_project_id !== owner) {
        error.value = '应用资源范围已变化，请重新读取。'; return
      }
      snapshot.value = data; loadedIdentity.value = scope
    } catch (cause) { if (valid()) error.value = apiErrorMessage(cause) }
    finally { if (controller === current) { controller = undefined; loading.value = false } }
  }
  function rows<K extends keyof ApplicationOperationCollections>(key: K, expectedApplicationID?: string): ApplicationOperationCollections[K] {
    const data = currentSnapshot.value
    const permission = resourcePermissions[key]
    if (!data || expectedApplicationID !== undefined && expectedApplicationID !== data.application_id || !auth.canAny(Array.isArray(permission) ? permission : [permission])) return [] as ApplicationOperationCollections[K]
    // 保留本项目中已引用但移出独立目录的资源，拒绝其他项目的引用。
    return (data[key] || []).filter(item => !('project_id' in item) || item.project_id === project()) as ApplicationOperationCollections[K]
  }
  function changed(event: Event) { if (event.type !== 'storage' || !(event as StorageEvent).key || (event as StorageEvent).key === 'edo.project') projectRevision.value++ }
  watch(identity, () => { void reload() }, { immediate: true, flush: 'sync' })
  if (typeof window !== 'undefined') { window.addEventListener('edo:projects-changed', changed); window.addEventListener('storage', changed) }
  onBeforeUnmount(() => { disposed = true; revision++; controller?.abort(); snapshot.value = undefined; if (typeof window !== 'undefined') { window.removeEventListener('edo:projects-changed', changed); window.removeEventListener('storage', changed) } })
  return { snapshot: currentSnapshot, applicable: computed(allowed), loading, error, reload, rows, restricts }
}

type ApplicationOperationContext = ReturnType<typeof createApplicationOperationResources>
const contextKey: InjectionKey<ApplicationOperationContext> = Symbol('application-operation-resources')
export function provideApplicationOperationResources(applicationID: () => string, ownerProjectID: () => string) {
  const context = createApplicationOperationResources(applicationID, ownerProjectID)
  provide(contextKey, context)
  return context
}
export function useApplicationOperationResources() { return inject(contextKey, undefined) }
export function mergeApplicationResourceOptions<T extends { id: string }>(local: readonly T[], assigned: readonly T[] = [], restrictToAssigned = false): T[] {
  if (restrictToAssigned) return [...assigned]
  const byID = new Map(local.map(item => [item.id, item]))
  for (const item of assigned) if (!byID.has(item.id)) byID.set(item.id, item)
  return [...byID.values()]
}
