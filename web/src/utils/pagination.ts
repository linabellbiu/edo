export const pageSizes = [10, 20, 50, 100]

export function pageRows<T>(rows: readonly T[], page: { current: number; pageSize: number }): T[] {
  const start = (page.current - 1) * page.pageSize
  return rows.slice(start, start + page.pageSize)
}

function preferenceKey(userID: string | undefined, projectID: string | undefined, key: string) {
  return userID && projectID && key ? 'edo.pageSize.' + JSON.stringify([userID, projectID, key]) : ''
}

export function readPageSize(userID: string | undefined, projectID: string | undefined, key: string, fallback = 10) {
  const name = preferenceKey(userID, projectID, key)
  if (!name) return fallback
  try {
    const size = Number(localStorage.getItem(name))
    if (pageSizes.includes(size)) return size
  } catch { /* 禁用本地存储时沿用列表默认值。 */ }
  return fallback
}

export function savePageSize(userID: string | undefined, projectID: string | undefined, key: string, size: number) {
  const name = preferenceKey(userID, projectID, key)
  if (!name || !pageSizes.includes(size)) return
  try { localStorage.setItem(name, String(size)) } catch { /* 存储不可用时仍可翻页。 */ }
}
