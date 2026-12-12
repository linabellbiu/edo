export interface MemberPermission {
  code: string
  scope?: string
  group?: string
  resource?: string
  resource_name?: string
  action?: string
  action_name?: string
  name?: string
  description?: string
  dangerous?: boolean
  unknown?: boolean
}

export interface MemberRole {
  id: string
  display_name: string
  name?: string
  permissions: string[]
}

export type Effect = 'inherit' | 'allow' | 'deny'

export interface PermissionRow {
  item: MemberPermission
  roles: string[]
  beforeRoles: string[]
  effect: Effect
  beforeEffect: Effect
  allowed: boolean
  beforeAllowed: boolean
  changed: boolean
}

function roleSources(roles: MemberRole[], ids: string[]) {
  const selected = new Set(ids)
  const sources = new Map<string, Map<string, string>>()
  for (const role of roles) {
    if (!selected.has(role.id)) continue
    for (const code of role.permissions || []) {
      if (!sources.has(code)) sources.set(code, new Map())
      sources.get(code)!.set(role.id, role.display_name || role.name || role.id)
    }
  }
  return sources
}

// 仅预览账号配置。独立授权的项目还需按该项目的角色和个人设置判定。
export function permissionRows(
  catalog: MemberPermission[],
  roles: MemberRole[],
  roleIds: string[],
  effects: Record<string, Effect>,
  original: {role_ids?: string[]; permission_overrides?: {allow: string[]; deny: string[]}},
): PermissionRow[] {
  const before = roleSources(roles, original.role_ids || [])
  const current = roleSources(roles, roleIds)
  const saved = new Map<string, Effect>()
  for (const code of original.permission_overrides?.allow || []) saved.set(code, 'allow')
  for (const code of original.permission_overrides?.deny || []) saved.set(code, 'deny')
  const draft = new Map(Object.entries(effects))

  // 目录外的既有授权和待撤销项也要可见，不能根据权限编码推断作用范围。
  const items = new Map(catalog.map(item => [item.code, item]))
  const include = (code: string) => {
    if (!items.has(code)) items.set(code, {code, unknown: true})
  }
  for (const source of [before, current, saved]) {
    for (const code of source.keys()) include(code)
  }
  for (const [code, effect] of draft) {
    if (effect !== 'inherit') include(code)
  }

  return Array.from(items.values(), item => {
    const previous = before.get(item.code) || new Map<string, string>()
    const next = current.get(item.code) || new Map<string, string>()
    const beforeEffect = saved.get(item.code) || 'inherit'
    const effect = draft.get(item.code) || 'inherit'
    return {
      item,
      roles: [...new Set(next.values())],
      beforeRoles: [...new Set(previous.values())],
      effect,
      beforeEffect,
      allowed: effect === 'allow' || (effect === 'inherit' && next.size > 0),
      beforeAllowed: beforeEffect === 'allow' || (beforeEffect === 'inherit' && previous.size > 0),
      changed: beforeEffect !== effect || previous.size !== next.size || [...previous.keys()].some(id => !next.has(id)),
    }
  })
}

export function matchesPermission(row: PermissionRow, query: string): boolean {
  const keyword = query.trim().toLowerCase()
  if (!keyword) return true
  const {item} = row
  return [
    item.name, item.code, item.group, item.resource, item.resource_name, item.action, item.action_name,
    item.description, ...row.roles, ...row.beforeRoles,
  ].some(value => value?.toLowerCase().includes(keyword))
}
