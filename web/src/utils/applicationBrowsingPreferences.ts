export type ApplicationStatusFilter = 'all' | 'running' | 'inactive'
export type ApplicationRefreshMode = 'off' | 'auto' | '5s' | '10s' | '30s' | '1m' | '5m' | '15m' | '30m' | '1h' | '2h' | '1d'

export interface ApplicationBrowsingPreferences {
  filter: ApplicationStatusFilter
  refreshMode: ApplicationRefreshMode
}

export const APPLICATION_STATUS_FILTERS: readonly ApplicationStatusFilter[] = ['all', 'running', 'inactive']
export const APPLICATION_REFRESH_OPTIONS: readonly { value: ApplicationRefreshMode; intervalMs: number | null }[] = [
  { value: 'off', intervalMs: null },
  { value: 'auto', intervalMs: null },
  { value: '5s', intervalMs: 5_000 },
  { value: '10s', intervalMs: 10_000 },
  { value: '30s', intervalMs: 30_000 },
  { value: '1m', intervalMs: 60_000 },
  { value: '5m', intervalMs: 300_000 },
  { value: '15m', intervalMs: 900_000 },
  { value: '30m', intervalMs: 1_800_000 },
  { value: '1h', intervalMs: 3_600_000 },
  { value: '2h', intervalMs: 7_200_000 },
  { value: '1d', intervalMs: 86_400_000 },
]

const volatilePreferences = new Map<string, ApplicationBrowsingPreferences>()

export function isApplicationRefreshMode(value: unknown): value is ApplicationRefreshMode {
  return APPLICATION_REFRESH_OPTIONS.some(option => option.value === value)
}

export function applicationRefreshInterval(mode: ApplicationRefreshMode): number | null {
  return APPLICATION_REFRESH_OPTIONS.find(option => option.value === mode)?.intervalMs ?? null
}

function preferenceKey(userID?: string, projectID?: string): string {
  return userID && projectID ? `edo.applications.preferences.v1:${encodeURIComponent(userID)}:${encodeURIComponent(projectID)}` : ''
}

function sanitize(value: unknown): ApplicationBrowsingPreferences {
  const candidate = value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
  return {
    filter: APPLICATION_STATUS_FILTERS.includes(candidate.filter as ApplicationStatusFilter) ? candidate.filter as ApplicationStatusFilter : 'all',
    refreshMode: isApplicationRefreshMode(candidate.refreshMode) ? candidate.refreshMode : 'auto',
  }
}

export function readApplicationBrowsingPreferences(userID?: string, projectID?: string): ApplicationBrowsingPreferences {
  const key = preferenceKey(userID, projectID)
  if (!key) return sanitize(undefined)
  const temporary = volatilePreferences.get(key)
  if (temporary) return { ...temporary }
  try {
    const raw = localStorage.getItem(key)
    return raw && raw.length <= 4_096 ? sanitize(JSON.parse(raw)) : sanitize(undefined)
  } catch {
    return sanitize(undefined)
  }
}

export function writeApplicationBrowsingPreferences(userID: string | undefined, projectID: string | undefined, value: ApplicationBrowsingPreferences): void {
  const key = preferenceKey(userID, projectID)
  if (!key) return
  const preferences = sanitize(value)
  try {
    localStorage.setItem(key, JSON.stringify(preferences))
    volatilePreferences.delete(key)
  } catch {
    // 浏览器禁用存储或空间不足时，本次会话仍保留当前身份和项目下的选择。
    volatilePreferences.set(key, preferences)
  }
}
