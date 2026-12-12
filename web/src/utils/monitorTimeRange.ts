import { computed, ref, watch } from 'vue'

export const usageRanges = [5, 15, 30, 60, 180, 360, 720, 1440, 4320, 10080] as const
export type UsageMinutes = typeof usageRanges[number]
type MonitorScope = 'system' | 'node'

export function usagePreference(user?: string, project?: string, scope?: MonitorScope) {
  const prefix = scope ? `edo.${scope}.usage.minutes` : 'edo.usage.minutes'
  const key = user && project ? `${prefix}:${encodeURIComponent(user)}:${encodeURIComponent(project)}` : ''
  return {
    read(): UsageMinutes {
      try {
        const value = key && localStorage.getItem(key)
        return usageRanges.find(minutes => String(minutes) === value) ?? 15
      } catch { return 15 }
    },
    write(minutes: UsageMinutes) {
      try { if (key) localStorage.setItem(key, String(minutes)) } catch { /* 不影响本次选择 */ }
    },
  }
}

export function useMonitorMinutes(auth: { user: { id: string; project_id?: string } | null }, scope: MonitorScope) {
  const preference = () => usagePreference(auth.user?.id, auth.user?.project_id, scope)
  const minutes = ref(preference().read())
  watch([() => auth.user?.id, () => auth.user?.project_id], () => {
    minutes.value = preference().read()
  }, { flush: 'sync' })
  return computed({
    get: () => minutes.value,
    set(value: UsageMinutes) {
      minutes.value = value
      preference().write(value)
    },
  })
}
