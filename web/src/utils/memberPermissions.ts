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
export type PermissionOverrides = {allow: string[]; deny: string[]}
export interface AccountAccess {
  role_ids?: string[]
  permission_overrides?: PermissionOverrides
  inherited_role_ids?: string[]
  inherited_permission_overrides?: PermissionOverrides
}

export function effectiveRoleIDs(account: AccountAccess) {
  return [...new Set([...(account.role_ids || []), ...(account.inherited_role_ids || [])])]
}

export interface PermissionRow {
  item: MemberPermission
  roles: string[]
  beforeRoles: string[]
  departmentRoles: string[]
  departmentEffect: Effect
  baseAllowed: boolean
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

export function ruleEffects(rules?: PermissionOverrides): Record<string, Effect> {
  const effects: Record<string, Effect> = {}
  for (const code of rules?.allow || []) effects[code] = 'allow'
  for (const code of rules?.deny || []) effects[code] = 'deny'
  return effects
}

// 部门继承项只用于计算预览，编辑与保存只处理目标自身的角色和规则。
export function permissionRows(
  catalog: MemberPermission[],
  roles: MemberRole[],
  roleIds: string[],
  effects: Record<string, Effect>,
  original: AccountAccess,
): PermissionRow[] {
  const before = roleSources(roles, original.role_ids || [])
  const current = roleSources(roles, roleIds)
  const department = roleSources(roles, original.inherited_role_ids || [])
  const departmentRules = new Map(Object.entries(ruleEffects(original.inherited_permission_overrides)))
  const saved = new Map(Object.entries(ruleEffects(original.permission_overrides)))
  const draft = new Map(Object.entries(effects))

  // 目录外的既有授权和待撤销项也要可见，不能根据权限编码推断作用范围。
  const items = new Map(catalog.map(item => [item.code, item]))
  const include = (code: string) => {
    if (!items.has(code)) items.set(code, {code, unknown: true})
  }
  for (const source of [before, current, saved, department, departmentRules]) {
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
    const departmentRoles = [...new Set(department.get(item.code)?.values())]
    const departmentEffect = departmentRules.get(item.code) || 'inherit'
    const inherited = departmentRoles.length > 0 || departmentEffect === 'allow'
    const allowed = (direct: Effect, roleCount: number) =>
      departmentEffect !== 'deny' && direct !== 'deny' && (direct === 'allow' || inherited || roleCount > 0)
    return {
      item,
      roles: [...new Set(next.values())],
      beforeRoles: [...new Set(previous.values())],
      departmentRoles,
      departmentEffect,
      baseAllowed: allowed('inherit', next.size),
      effect,
      beforeEffect,
      allowed: allowed(effect, next.size),
      beforeAllowed: allowed(beforeEffect, previous.size),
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
    item.description, ...row.roles, ...row.beforeRoles, ...row.departmentRoles,
  ].some(value => value?.toLowerCase().includes(keyword))
}
