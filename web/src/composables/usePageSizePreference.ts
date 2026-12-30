import { toValue, watch, type MaybeRefOrGetter, type Ref } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { readPageSize, savePageSize } from '@/utils/pagination'

export function usePageSizePreference(key: MaybeRefOrGetter<string>, size: Ref<number>, defaultSize = 10) {
  const auth = useAuthStore()
  watch([() => auth.user?.id, () => auth.user?.project_id, () => toValue(key)], ([userID, projectID, name], _, onCleanup) => {
    if (!name) return
    size.value = readPageSize(userID, projectID, name, defaultSize)
    onCleanup(watch(size, value => savePageSize(userID, projectID, name, value), { flush: 'sync' }))
  }, { immediate: true, flush: 'sync' })
}
