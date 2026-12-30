export const pageSizes = [10, 20, 50, 100]

// 详情和多选会让可见范围超过一页。限制单次查询长度，显式空集合不能变成无筛选请求。
export function idBatches(ids: readonly string[]) {
  const values = [...new Set(ids.filter(Boolean))]
  const batches: string[][] = []
  for (let i = 0; i < values.length; i += 100) batches.push(values.slice(i, i + 100))
  return batches
}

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
