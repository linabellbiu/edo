import { watch, type Ref } from 'vue'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'

// 详情仍由原接口校验权限，读写期间的变化合并为一次补读。
export function useInfrastructureEvents(
  resource: 'k3s_installations' | 'cluster_rbac' | 'deployment_runtime' | 'docker_containers',
  target: () => string | undefined,
  context: Ref<string>,
  reload: () => Promise<void>,
  blocked: () => boolean = () => false,
  initial = true,
) {
  watch([target, context], ([id, identity], _, onCleanup) => {
    if (!id) return
    let dirty = false, reading = false, disposed = false
    function flush() {
      if (disposed || !dirty || reading || document.hidden || blocked() || target() !== id || context.value !== identity) return
      dirty = false
      reading = true
      void reload().finally(() => { reading = false; flush() })
    }
    function invalidate() { dirty = true; flush() }
    const stop = watch(blocked, flush)
    document.addEventListener('visibilitychange', flush)
    const unsubscribe = subscribeDeliveryEvents({
      initial: initial ? invalidate : () => {},
      state() {},
      event(event) {
        if (event.type === 'resync') return invalidate()
        const changes = event.changes?.filter(change => change.resource === resource)
        if (!changes?.length) {
          // 事件积压时服务端可合并为资源级通知。
          if (event.resources?.includes(resource)) invalidate()
        } else if (resource === 'docker_containers' || changes.some(change => !change.id || change.id === id)) invalidate()
      },
    })
    onCleanup(() => {
      disposed = true
      unsubscribe()
      stop()
      document.removeEventListener('visibilitychange', flush)
    })
  }, { immediate: true })
}
