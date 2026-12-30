import { getCurrentInstance, onActivated, onDeactivated, ref, watch, type Ref } from 'vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'

// 详情仍由原接口校验权限，读写期间的变化合并为一次补读。
export function useInfrastructureEvents(
  resource: 'k3s_installations' | 'cluster_rbac' | 'deployment_runtime' | 'docker_containers',
  target: () => string | undefined,
  context: Ref<string>,
  reload: () => Promise<void>,
  blocked: () => boolean = () => false,
  initial = true,
  rows?: () => readonly string[],
) {
  const active = ref(true)
  if (getCurrentInstance()) {
    onDeactivated(() => { active.value = false })
    onActivated(() => { active.value = true })
  }
  watch([target, context, active], ([id, identity, enabled], previous, onCleanup) => {
    if (!id || !enabled) return
    let dirty = false, reading = false, disposed = false
    function flush() {
      if (disposed || !dirty || reading || document.hidden || blocked() || target() !== id || context.value !== identity) return
      dirty = false
      reading = true
      void reload().finally(() => { reading = false; flush() })
    }
    function invalidate() { dirty = true; flush() }
    const stop = watch(blocked, flush)
    const keys = () => rows ? [id, ...rows().map(key => id + '/' + key)] : [id]
    const unsubscribe = subscribeDeliveryEvents({
      scope: () => ({ [resource]: keys() }),
      initial: initial || previous[2] === false ? invalidate : () => {},
      state() {},
      event(event) {
        if (event.type === 'resync') return invalidate()
        const changes = event.changes?.filter(change => change.resource === resource)
        if (!changes?.length) {
          // 事件积压时服务端可合并为资源级通知。
          if (event.resources?.includes(resource)) invalidate()
        } else if (changes.some(change => !change.id || keys().includes(change.id))) invalidate()
      },
    })
    onCleanup(() => {
      disposed = true
      unsubscribe()
      stop()
    })
  }, { immediate: true })
}
