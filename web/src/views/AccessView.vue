<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { Modal, message } from 'ant-design-vue'
import { isAxiosError } from 'axios'
import { v4 as uuidv4 } from 'uuid'
import {
  Building2, ChevronRight, Plus, RefreshCw, Search, Shield, UserRound, UsersRound,
} from 'lucide-vue-next'

import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged, type ResourceRecord } from '@/api/resources'
import PageToolbar from '@/components/PageToolbar.vue'
import ResourceTable from '@/components/ResourceTable.vue'
import ClusterRbacDrawer from '@/components/ClusterRbacDrawer.vue'
import { useAuthStore } from '@/stores/auth'
import MemberAccessDrawer from '@/components/MemberAccessDrawer.vue'
import { permissionRows } from '@/utils/memberPermissions'
import { directProjectChange, explicitProjectIDs, isUserProjectsConflict, projectSelectOptions, type ProjectOptionSource } from '@/utils/projectOptions'

const {t}=useI18n()
interface Permission {
 scope?:'project'|'platform'
  code: string
  group: string
  resource: string
  resource_name: string
  action: string
  action_name: string
  name: string
  description: string
  dangerous: boolean
}

interface PermissionResource {
  key: string
  name: string
  items: Permission[]
}

interface PermissionGroup {
  name: string
  resources: PermissionResource[]
}

interface Role extends ResourceRecord {
  id: string
  name: string
  display_name: string
  description: string
  permissions: string[]
  in_use: boolean
  visible_member_count?: number
  updated_at: string
}

interface ManagedUser extends ResourceRecord {
  id: string
  username: string
  nickname: string
  department_id: string
  department_name: string
  is_superuser: boolean
  is_active: boolean
  role_ids: string[]
  role_names: Record<string, string>
  project_ids: string[]
  inherited_project_ids?: string[]
  permission_overrides: { allow: string[]; deny: string[] }
  effective_permissions: string[]
  last_login_at?: string
}

interface AuditLog extends ResourceRecord {
  id: string
  action: string
  resource_type: string
  resource_id?: string
  result: string
  client_ip: string
  created_at: string
}

interface AuditPage {
  audit_logs: AuditLog[]
  has_more: boolean
  next_cursor: string
}

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const users = ref<ManagedUser[]>([])
const projects = ref<ProjectOptionSource[]>([])
const roles = ref<Role[]>([])
const permissions = ref<Permission[]>([])
const audits = ref<AuditLog[]>([])
const auditPageSize = 100
const auditCursorStack = ref<string[]>([''])
const auditNextCursor = ref('')
const auditHasMore = ref(false)
const auditLoading = ref(false)
const auditError = ref('')
const auditTable = ref<HTMLElement>()
const auditLayout = ref<Record<string, string>>()
const auditPage = computed(() => auditCursorStack.value.length)
let auditRevision = 0
let auditDisposed = false
let auditController: AbortController | undefined
const mutationIdentity = () => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id,
  typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') ?? ''])
let mutationIdentityRevision = 0
watch(mutationIdentity, () => { mutationIdentityRevision++ }, { flush: 'sync' })
function beginMutation() {
  const identity = mutationIdentity(), revision = mutationIdentityRevision
  return () => !auditDisposed && revision === mutationIdentityRevision && identity === mutationIdentity()
}
function mutationError(error: unknown, current: () => boolean) {
  const acknowledged = isMutationAcknowledged(error)
  if (!current()) return acknowledged
  if (acknowledged) {
    message.info(apiErrorMessage(error))
    if (authorizationReady.value) void (active.value === 'audit' ? loadAuditPage(restoreAuditPosition()) : refresh())
  } else message.error(apiErrorMessage(error))
  return acknowledged
}
const loading = ref(false)
const saving = ref(false)
const roleQuery = ref('')
const rolePermissionQuery = ref('')
const rolePermissionFilter = ref<'all' | 'checked' | 'unchecked'>('all')
const rolePermissionGroup = ref('')
const rolePermissionResource = ref('')
const rolePermissionDetails = ref(false)
const rolePermissionList = ref<HTMLElement>()
const rolePermissionFilters = ['all', 'checked', 'unchecked'] as const

const roleFormOpen = ref(false)
const accessOpen = ref(false)
const memberDrawerOpen = ref(false)
const clusterRbacOpen = ref(false),clusterRbacRoleID = ref('')
function openClusterRbac(role:Role){clusterRbacRoleID.value=role.id;clusterRbacOpen.value=true}
const editingRoleID = ref('')
const editingUser = ref<ManagedUser | null>(null)
const roleEditorMode = ref<'create' | 'basic' | 'permissions'>('create')
const memberContext = reactive({ id: '', name: '' })

const roleForm = reactive({
  name: '',
  display_name: '',
  description: '',
  permissions: [] as string[],
})
const accessForm = reactive({
  role_ids: [] as string[],
  project_ids: [] as string[],
  effects: {} as Record<string, 'inherit' | 'allow' | 'deny'>,
})

const authorizationReady = computed(() => auth.authorizationState !== 'checking' && auth.authorizationState !== 'unavailable')
const knownPermission = (codes: string[]) => Boolean(auth.user?.is_superuser || codes.some(code => auth.permissions.has(code)))
const tabs = computed(() => [
  ...(knownPermission(['role.read', 'role.create', 'role.update', 'role.delete'])
    ? [{ key: 'roles', label: '角色与权限' }]
    : []),
  ...(knownPermission(['audit.read']) ? [{ key: 'audit', label: '审计日志' }] : []),
])

const active = computed(() =>
  tabs.value.some((item) => item.key === route.query.view)
    ? String(route.query.view)
    : tabs.value[0]?.key || '',
)

const auditScope = computed(() => JSON.stringify([
  auth.user?.id,
  auth.user?.department_id,
  auth.user?.project_id,
  auth.user?.is_superuser,
  [...auth.permissions].sort(),
]))
const auditContext = computed(() => JSON.stringify([route.query.view, active.value, auditScope.value]))
interface AuditPosition { position: string; cursors: string[]; savedAt: number }
interface AuditPositions { scope: string; positions: AuditPosition[] }
const auditPositionKey = 'edo.audit.positions'
const auditPositionTTL = 30 * 60_000
const auditPositionLimit = 40, auditPositionCursorLimit = 1000, auditPositionByteLimit = 256 * 1024
let auditPositionsMemory: AuditPositions | undefined
let lastAuditScope = auditScope.value
const auditRouteWrites = new Map<string, number>()

function validAuditCursors(value: unknown): value is string[] {
  if (!Array.isArray(value) || !value.length || value.length > auditPositionCursorLimit || value[0] !== '') return false
  return value.slice(1).every((cursor, index) => typeof cursor === 'string' && /^[1-9]\d{0,18}$/.test(cursor)
    && BigInt(cursor) <= 9223372036854775807n && (index === 0 || BigInt(value[index]) > BigInt(cursor)))
}

function clearAuditPositions() {
  auditPositionsMemory = { scope: auditScope.value, positions: [] }
  try { window.sessionStorage?.removeItem(auditPositionKey) } catch { /* 不可用的会话存储不影响权限清场。 */ }
}

function readAuditPositions(): AuditPositions {
  const now = Date.now(), scope = auditScope.value
  if (!auditPositionsMemory || auditPositionsMemory.scope !== scope) {
    try {
      const raw = window.sessionStorage?.getItem(auditPositionKey)
      if (raw && new TextEncoder().encode(raw).byteLength <= auditPositionByteLimit) {
        const value = JSON.parse(raw)
        if (value?.scope === scope && Array.isArray(value.positions) && value.positions.length <= auditPositionLimit
          && Object.keys(value).sort().join() === 'positions,scope'
          && value.positions.every((item: AuditPosition) => item && Object.keys(item).sort().join() === 'cursors,position,savedAt'
            && typeof item.position === 'string' && /^[a-f0-9]{24}$/.test(item.position) && validAuditCursors(item.cursors)
            && Number.isSafeInteger(item.savedAt) && item.savedAt <= now)
          && new Set(value.positions.map((item: AuditPosition) => item.position)).size === value.positions.length) auditPositionsMemory = value
      }
    } catch { /* 损坏或禁用的存储只丢弃浏览位置，不保留审计正文。 */ }
    if (!auditPositionsMemory || auditPositionsMemory.scope !== scope) clearAuditPositions()
  }
  const cache = auditPositionsMemory!, retained = cache.positions.filter(item => now - item.savedAt < auditPositionTTL)
  if (retained.length !== cache.positions.length) {
    cache.positions = retained
    try {
      if (retained.length) window.sessionStorage?.setItem(auditPositionKey, JSON.stringify(cache))
      else window.sessionStorage?.removeItem(auditPositionKey)
    } catch { /* 过期位置在内存中同样不可恢复。 */ }
  }
  return auditPositionsMemory!
}

function replaceAuditPosition(position?: string) {
  if (route.query.audit_position === position) return
  const context = auditContext.value, key = JSON.stringify([context, position ?? null])
  const query = { ...route.query }
  if (position) query.audit_position = position
  else delete query.audit_position
  auditRouteWrites.set(key, (auditRouteWrites.get(key) || 0) + 1)
  void router.replace({ query, hash: route.hash }).catch(() => { /* 导航取消不改变已经鉴权取得的当前页。 */ }).finally(() => {
    const remaining = (auditRouteWrites.get(key) || 1) - 1
    if (remaining) auditRouteWrites.set(key, remaining)
    else auditRouteWrites.delete(key)
  })
}

function restoreAuditPosition(): string[] {
  const position = route.query.audit_position
  const entry = typeof position === 'string' && /^[a-f0-9]{24}$/.test(position)
    ? readAuditPositions().positions.find(item => item.position === position) : undefined
  if (!entry) { replaceAuditPosition(); return [''] }
  return [...entry.cursors]
}

function saveAuditPosition(cursors: string[]) {
  if (cursors.length === 1 || !validAuditCursors(cursors)) { replaceAuditPosition(); return }
  const cache = readAuditPositions(), existing = cache.positions.find(item => item.position === route.query.audit_position)
    || cache.positions.find(item => JSON.stringify(item.cursors) === JSON.stringify(cursors))
  let position = existing?.position
  if (!position) {
    try { position = Array.from(window.crypto.getRandomValues(new Uint8Array(12)), value => value.toString(16).padStart(2, '0')).join('') }
    catch { replaceAuditPosition(); return }
    if (cache.positions.some(item => item.position === position)) { replaceAuditPosition(); return }
  }
  const entry = { position, cursors: [...cursors], savedAt: Date.now() }
  const positions = [...cache.positions.filter(item => item.position !== position), entry].slice(-auditPositionLimit)
  const next = { scope: auditScope.value, positions }
  while (new TextEncoder().encode(JSON.stringify(next)).byteLength > auditPositionByteLimit && positions.length > 1) positions.shift()
  if (new TextEncoder().encode(JSON.stringify(next)).byteLength > auditPositionByteLimit) { replaceAuditPosition(); return }
  auditPositionsMemory = next
  try { window.sessionStorage?.setItem(auditPositionKey, JSON.stringify(next)) } catch { /* 当前组件仍保留有界游标，刷新时安全回到首页。 */ }
  replaceAuditPosition(position)
}

const canReadUsers = computed(() => canAny(['user.read', 'user.create', 'user.update', 'user.delete']))
const delegableRoleOptions = computed(() => roles.value.map((item) => {
  const disabled = !item.permissions.every((permission) => canDelegatePermission(permission))
  return {
    value: item.id,
    label: disabled ? `${item.display_name}（超出可委派范围）` : item.display_name,
    disabled,
  }
}))
const projectOptions = computed(() => projectSelectOptions(projects.value))
const roleMap = computed(() => new Map(roles.value.map((item) => [item.id, item])))
const permissionScopes = computed(() => new Map(permissions.value.map((item) => [item.code, item.scope])))

const filteredRoles = computed(() => {
  const keyword = roleQuery.value.trim().toLocaleLowerCase()
  if (!keyword) return roles.value
  return roles.value.filter((item) => `${item.display_name} ${item.name} ${item.description}`.toLocaleLowerCase().includes(keyword))
})

const associatedUsers = computed(() => users.value.filter((item) => item.role_ids.includes(memberContext.id)))

const accessRows = computed(() => permissionRows(
  permissions.value, roles.value, accessForm.role_ids, accessForm.effects, editingUser.value || {},
))

const permissionGroups = computed<PermissionGroup[]>(() => {
  const groups = new Map<string, Map<string, PermissionResource>>()
  for (const permission of permissions.value) {
    const groupName = permission.group || t('roleEditor.other')
    const resourceKey = permission.resource || permission.code.split('.')[0] || 'other'
    const group = groups.get(groupName) ?? new Map<string, PermissionResource>()
    const resource = group.get(resourceKey) ?? {
      key: resourceKey,
      name: permission.resource_name || resourceKey,
      items: [],
    }
    resource.items.push(permission)
    group.set(resourceKey, resource)
    groups.set(groupName, group)
  }
  return Array.from(groups, ([name, resources]) => ({
    name,
    resources: Array.from(resources.values()),
  }))
})

const selectedRolePermissions = computed(() => new Set(roleForm.permissions))
// 先按勾选状态和搜索过滤，保留空目录的位置。切换目录只改变展示范围。
const matchedRoleGroups = computed(() => {
  const keyword = rolePermissionQuery.value.trim().toLocaleLowerCase()
  const filter = rolePermissionFilter.value
  return permissionGroups.value.map(group => {
    const resources = group.resources.map(resource => ({
      ...resource,
      items: resource.items.filter(item => {
        if (filter !== 'all' && selectedRolePermissions.value.has(item.code) !== (filter === 'checked')) return false
        return !keyword || [group.name, resource.name, permissionTitle(item), item.description, item.code, item.action_name]
          .some(value => value?.toLocaleLowerCase().includes(keyword))
      }),
    }))
    return { name: group.name, resources, count: resources.reduce((sum, resource) => sum + resource.items.length, 0) }
  })
})

const rolePermissionDirectory = computed(() => {
  const groups = matchedRoleGroups.value
  const entries = [{ group: '', resource: '', label: t('roleEditor.allGroups'), count: groups.reduce((sum, group) => sum + group.count, 0), expandable: false }]
  for (const group of groups) {
    const expandable = group.resources.length > 1
    entries.push({ group: group.name, resource: '', label: group.name, count: group.count, expandable })
    if (group.name === rolePermissionGroup.value && expandable) {
      for (const resource of group.resources) {
        entries.push({ group: group.name, resource: resource.key, label: resource.name, count: resource.items.length, expandable: false })
      }
    }
  }
  return entries.map((entry, value) => ({ ...entry, value }))
})
const activeRoleDirectory = computed(() => rolePermissionDirectory.value.find(entry =>
  entry.group === rolePermissionGroup.value && entry.resource === rolePermissionResource.value))

function selectRoleDirectory(index: number) {
  const entry = rolePermissionDirectory.value[index]
  if (!entry) return
  rolePermissionGroup.value = entry.group
  rolePermissionResource.value = entry.resource
}

const visibleRolePermissionGroups = computed(() => matchedRoleGroups.value
  .filter(group => !rolePermissionGroup.value || group.name === rolePermissionGroup.value)
  .map(group => ({
    name: group.name,
    resources: group.resources.filter(resource => resource.items.length &&
      (!rolePermissionResource.value || resource.key === rolePermissionResource.value)),
  }))
  .filter(group => group.resources.length))

watch([rolePermissionQuery, rolePermissionFilter, rolePermissionGroup, rolePermissionResource], () => {
  if (rolePermissionList.value) rolePermissionList.value.scrollTop = 0
})

function resetRolePermissionFilters() {
  rolePermissionQuery.value = ''
  rolePermissionFilter.value = 'all'
  rolePermissionGroup.value = ''
  rolePermissionResource.value = ''
}

const roleColumns = [
  { key: 'display_name', label: '名称' },
  { key: 'name', label: '技术标识' },
  { key: 'description', label: '说明' },
  { key: 'visible_member_count', label: '关联用户' },
  { key: 'permissions', label: '权限数量' },
  { key: 'updated_at', label: '更新时间' },
]
const auditColumns = [
  { key: 'action', label: '动作' },
  { key: 'resource_type', label: '资源' },
  { key: 'resource_id', label: '资源 ID' },
  { key: 'result', label: '结果' },
  { key: 'client_ip', label: '来源 IP' },
  { key: 'created_at', label: '时间' },
]

function canAny(required: string[]) {
  return authorizationReady.value && auth.canAny(required)
}

function canDelegatePermission(permission: string) {
  if (!authorizationReady.value) return false
  if (auth.user?.is_superuser) return true
  // 项目权限不在账号配置里判定：能否使用取决于该用户是否有项目访问范围。
  if (permissionScopes.value.get(permission) === 'project') return true
  return auth.permissions.has(permission)
}

function canManageUserAccess(item: ManagedUser) {
  if (!authorizationReady.value) return false
  if (auth.user?.is_superuser) return true
  if (item.id === auth.user?.id) return false
  const rolesDelegable = item.role_ids.every((id) => roleMap.value.get(id)?.permissions.every(canDelegatePermission))
  return rolesDelegable && item.permission_overrides.allow.every(canDelegatePermission)
}

function canManageRolePermissions(item: Role) {
  return authorizationReady.value && Boolean(auth.user?.is_superuser || item.permissions.every(canDelegatePermission))
}

function auditResult(value: unknown) {
  if (value === 'succeeded') return { label: '成功', color: 'success' }
  if (value === 'failed') return { label: '失败', color: 'error' }
  if (value === 'denied') return { label: '拒绝', color: 'warning' }
  return { label: '未知', color: 'default' }
}

let accessRevision = 0
async function refresh() {
  if (!authorizationReady.value || auditDisposed) return
  if (active.value === 'audit') {
    await loadAuditPage([''])
    return
  }
  loading.value = true
  const revision = ++accessRevision, context = auditScope.value
  const current = () => !auditDisposed && authorizationReady.value && revision === accessRevision && context === auditScope.value
  try {
    const canLoadUsers = canAny(['user.read', 'user.create', 'user.update', 'user.delete'])
    const canLoadRoles = canAny(['role.read', 'role.create', 'role.update', 'role.delete'])
    const canLoadPermissions = canAny(['role.read', 'role.create', 'role.update', 'role.delete', 'user.update'])
    const canAssignProjects = canAny(['user.update'])
    const [userResponse, roleResponse, permissionResponse, projectResponse] =
      await Promise.all([
        canLoadUsers ? loadAllUsers(current) : null,
        canLoadRoles ? client.get<{ roles: Role[] }>('/roles') : null,
        canLoadPermissions ? client.get<{ permissions: Permission[] }>('/permissions') : null,
        canAssignProjects ? client.get<{ projects: ProjectOptionSource[] }>('/projects?scope=assignable') : null,
      ])
    if (!current()) return
    users.value = userResponse || []
    roles.value = roleResponse?.data.roles || []
    permissions.value = permissionResponse?.data.permissions || []
    projects.value = projectResponse?.data.projects || []
  } catch (error) {
    if (current()) message.error(apiErrorMessage(error))
  } finally {
    if (revision === accessRevision) loading.value = false
  }
}

function preserveAuditLayout() {
  if (auditLayout.value) return
  const bounds = auditTable.value?.querySelector('table')?.getBoundingClientRect()
  if (bounds && bounds.width > 0 && bounds.height > 0) {
    auditLayout.value = { '--audit-table-width': `${bounds.width}px`, '--audit-table-height': `${bounds.height}px` }
  }
}

function resetAuditPagination(preservePosition = false, preserveLayout = false) {
  auditRevision += 1
  auditController?.abort()
  auditController = undefined
  if (!preserveLayout) auditLayout.value = undefined
  audits.value = []
  if (!preservePosition) auditCursorStack.value = ['']
  auditNextCursor.value = ''
  auditHasMore.value = false
  auditLoading.value = false
  auditError.value = ''
}

async function loadAuditPage(cursors: string[]) {
  if (auditDisposed || active.value !== 'audit' || !canAny(['audit.read'])) return
  auditController?.abort()
  const controller = new AbortController()
  auditController = controller
  const revision = ++auditRevision
  const context = auditContext.value
  const nextStack = [...cursors]
  const cursor = nextStack.at(-1) || ''
  const isCurrent = () => !auditDisposed && revision === auditRevision && !controller.signal.aborted
    && context === auditContext.value && active.value === 'audit' && canAny(['audit.read'])
  auditLoading.value = true
  auditError.value = ''
  try {
    const response = await client.get<AuditPage>(
      `/audit-logs?limit=${auditPageSize}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`,
      { signal: controller.signal },
    )
    if (!isCurrent()) return
    const nextCursor = typeof response.data.next_cursor === 'string' ? response.data.next_cursor : ''
    audits.value = response.data.audit_logs || []
    auditCursorStack.value = nextStack
    auditNextCursor.value = nextCursor
    auditHasMore.value = Boolean(response.data.has_more && nextCursor)
    if (isCurrent()) saveAuditPosition(nextStack)
  } catch (error) {
    if (!isCurrent()) return
    if (isAxiosError(error) && (error.response?.status === 401 || error.response?.status === 403)) {
      clearAuditPositions()
      resetAuditPagination()
      replaceAuditPosition()
    }
    auditError.value = apiErrorMessage(error)
    message.error(auditError.value)
  } finally {
    if (revision === auditRevision) {
      auditLoading.value = false
      auditController = undefined
      auditLayout.value = undefined
    }
  }
}

async function nextAuditPage() {
  if (auditLoading.value || !auditHasMore.value || !auditNextCursor.value) return
  await loadAuditPage([...auditCursorStack.value, auditNextCursor.value])
}

async function previousAuditPage() {
  if (auditLoading.value || auditCursorStack.value.length <= 1) return
  await loadAuditPage(auditCursorStack.value.slice(0, -1))
}

async function loadAllUsers(current: () => boolean = () => true) {
  const pageSize = 200
  const result: ManagedUser[] = []
  for (let offset = 0; ; offset += pageSize) {
    const response = await client.get<{ users: ManagedUser[] }>(`/users?limit=${pageSize}&offset=${offset}`)
    if (!current()) return []
    const page = response.data.users || []
    result.push(...page)
    if (page.length < pageSize) return result
  }
}

function selectTab(key: string) {
  const query: typeof route.query = { ...route.query, view: key }
  if (key !== 'audit') delete query.audit_position
  void router.replace({ query })
}

function resetRole() {
  Object.assign(roleForm, {
    name: '',
    display_name: '',
    description: '',
    permissions: [],
  })
  editingRoleID.value = ''
}

function loadRoleForm(item: Role) {
  Object.assign(roleForm, {
    name: item.name,
    display_name: item.display_name,
    description: item.description || '',
    permissions: [...item.permissions],
  })
  editingRoleID.value = item.id
}

function generateRoleName() {
  return uuidv4()
}

function regenerateRoleName() {
  if (!authorizationReady.value || editingRoleID.value) return
  roleForm.name = generateRoleName()
}

function createRole() {
  resetRole()
  roleForm.name = generateRoleName()
  roleEditorMode.value = 'create'
  rolePermissionDetails.value = false
  resetRolePermissionFilters()
  roleFormOpen.value = true
}

function editRoleBasic(item: Role) {
  loadRoleForm(item)
  roleEditorMode.value = 'basic'
  roleFormOpen.value = true
}

function editRolePermissions(item: Role) {
  loadRoleForm(item)
  roleEditorMode.value = 'permissions'
  rolePermissionDetails.value = false
  resetRolePermissionFilters()
  roleFormOpen.value = true
}

async function saveRole() {
  if (!authorizationReady.value) return
  const current = beginMutation()
  saving.value = true
  try {
    let warning = ''
    if (!editingRoleID.value) {
      const response = await client.post<{ warning?: string }>('/roles', roleForm)
      if (!current()) return
      warning = response.data.warning || ''
    } else if (roleEditorMode.value === 'basic') {
      await client.patch(`/roles/${editingRoleID.value}/basic`, {
        name: roleForm.name,
        display_name: roleForm.display_name,
        description: roleForm.description,
      })
    } else {
      await client.put(`/roles/${editingRoleID.value}/permissions`, { permissions: roleForm.permissions })
    }
    if (!current()) return
    if (warning) message.warning(warning)
    else message.success(!editingRoleID.value ? '角色已创建' : roleEditorMode.value === 'basic' ? '角色基本信息已更新' : '角色权限已更新')
    roleFormOpen.value = false
    resetRole()
    await refresh()
  } catch (error) {
    mutationError(error, current)
  } finally {
    saving.value = false
  }
}

function removeRole(item: Role) {
  const current = beginMutation()
  const visibleCount = item.visible_member_count
  Modal.confirm({
    title: `删除角色“${item.display_name}”？`,
    content: item.in_use
      ? visibleCount === undefined || visibleCount === 0
        ? '该角色仍关联用户，请先调整关联用户的角色。'
        : `该角色仍关联 ${visibleCount} 名当前可见用户，请先调整这些用户的角色。`
      : '角色当前未关联用户；删除后无法恢复。',
    okText: '删除',
    okType: 'danger',
    cancelText: '取消',
    okButtonProps: { disabled: item.in_use },
    async onOk() {
      if (!current() || !authorizationReady.value) return
      try {
        const response = await client.delete<{ warning?: string }>(`/roles/${item.id}`)
        if (!current()) return
        if (response.data.warning) message.warning(response.data.warning)
        else message.success('角色已删除')
        await refresh()
      } catch (error) {
        if (!mutationError(error, current)) throw error
      }
    },
  })
}

function openMembers(item: Role) {
  if (!canReadUsers.value) {
    message.warning('需要用户查看权限才能查看关联成员')
    return
  }
  Object.assign(memberContext, { id: item.id, name: item.display_name })
  memberDrawerOpen.value = true
}

function editAccess(item: ManagedUser) {
  editingUser.value = item
  accessForm.role_ids = [...item.role_ids]
  accessForm.project_ids = explicitProjectIDs(item.project_ids || [], projects.value)
  accessForm.effects = {}
  item.permission_overrides.allow.forEach((permission) => {
    accessForm.effects[permission] = 'allow'
  })
  item.permission_overrides.deny.forEach((permission) => {
    accessForm.effects[permission] = 'deny'
  })
  accessOpen.value = true
}

async function saveAccess() {
  if (!authorizationReady.value) return
  if (!editingUser.value || saving.value) return
  const target = editingUser.value
  const current = beginMutation()
  saving.value = true
  try {
    const allow = Object.entries(accessForm.effects)
      .filter(([, effect]) => effect === 'allow')
      .map(([permission]) => permission)
    const deny = Object.entries(accessForm.effects)
      .filter(([, effect]) => effect === 'deny')
      .map(([permission]) => permission)
    const changes = directProjectChange(target.project_ids, accessForm.project_ids, projects.value)
    await client.put(`/users/${encodeURIComponent(target.id)}/access`, { role_ids: [...accessForm.role_ids], ...changes, allow, deny })
    if (!current()) return
    message.success('用户权限已更新')
    accessOpen.value = false
    editingUser.value = null
    await refresh()
  } catch (error) {
    if (current() && isUserProjectsConflict(error)) {
      accessOpen.value = false
      editingUser.value = null
      users.value = []
      message.warning(t('memberAccess.projectsConflict'))
      await refresh()
    } else if (mutationError(error, current) && current()) {
      accessOpen.value = false
      editingUser.value = null
    }
  } finally {
    saving.value = false
  }
}

function roleResourceChecked(resource: PermissionResource) {
  const delegable = resource.items.filter((item) => canDelegatePermission(item.code))
  return delegable.length > 0 && delegable.every((item) => selectedRolePermissions.value.has(item.code))
}

function roleResourceIndeterminate(resource: PermissionResource) {
  const delegable = resource.items.filter((item) => canDelegatePermission(item.code))
  const count = delegable.filter((item) => selectedRolePermissions.value.has(item.code)).length
  return count > 0 && count < delegable.length
}

function toggleRoleResource(resource: PermissionResource, checked: boolean) {
  const selected = new Set(roleForm.permissions)
  resource.items.filter((item) => canDelegatePermission(item.code))
    .forEach((item) => checked ? selected.add(item.code) : selected.delete(item.code))
  roleForm.permissions = Array.from(selected)
}

function toggleRolePermission(code: string, checked: boolean) {
  if (!canDelegatePermission(code)) return
  const selected = new Set(roleForm.permissions)
  if (checked) selected.add(code)
  else selected.delete(code)
  roleForm.permissions = Array.from(selected)
}

function permissionTitle(permission: Permission) {
  return permission.name || `${permission.action_name || permission.action}${permission.resource_name || permission.resource}`
}

watch(
  active,
  (value, previous) => {
    if (!authorizationReady.value) return
    if (value && route.query.view !== value) selectTab(value)
    if (previous === 'audit' && value && value !== 'audit') void refresh()
  },
  { immediate: true },
)
function closeAccessEditors() {
  roleFormOpen.value = accessOpen.value = false
  memberDrawerOpen.value = clusterRbacOpen.value = false
  editingUser.value = null
  Modal.destroyAll()
}
watch(() => JSON.stringify([auditContext.value, route.query.audit_position ?? null, auth.authorizationState, mutationIdentity()]), () => {
  const scopeChanged = lastAuditScope !== auditScope.value
  lastAuditScope = auditScope.value
  if (scopeChanged) clearAuditPositions()
  const selectedProject = typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') ?? ''
  const sameAuditScope = !scopeChanged && active.value === 'audit' && auth.user
    && selectedProject === (auth.user.project_id ?? '') && auth.authorizationState !== 'unavailable'
  // 同一身份的短暂核验只暂停操作；真正失权、断线或切换范围仍关闭旧编辑上下文。
  if (scopeChanged || !auth.user || selectedProject !== (auth.user.project_id ?? '') || auth.authorizationState === 'unavailable') closeAccessEditors()
  if (!authorizationReady.value) {
    // 正文仍立即清场，只保留尺寸，避免短暂核验使横向和页面滚动被浏览器归零。
    if (sameAuditScope) preserveAuditLayout()
    resetAuditPagination(!scopeChanged, Boolean(sameAuditScope))
    accessRevision++
    loading.value = false
    users.value = []; roles.value = []; permissions.value = []
    memberDrawerOpen.value = clusterRbacOpen.value = false
    Modal.destroyAll()
    return
  }
  const internalWrite = JSON.stringify([auditContext.value, route.query.audit_position ?? null])
  if (!scopeChanged && auditRouteWrites.has(internalWrite)) return
  resetAuditPagination(false, Boolean(sameAuditScope))
  if (active.value === 'audit' && canAny(['audit.read'])) {
    if (scopeChanged) replaceAuditPosition()
    void loadAuditPage(scopeChanged ? [''] : restoreAuditPosition())
  } else {
    replaceAuditPosition()
    void refresh()
  }
}, { flush: 'sync' })
onBeforeUnmount(() => {
  auditDisposed = true
  accessRevision++
  resetAuditPagination()
})
onMounted(() => {
  if (active.value === 'audit') return loadAuditPage(restoreAuditPosition())
  replaceAuditPosition()
  return refresh()
})
</script>

<template>
  <section>
    <div v-if="tabs.length" class="access-tabs edo-segmented-tabs edo-page-tabs" role="group" aria-label="访问控制页面">
      <button
        v-for="tab in tabs"
        :key="tab.key"
        type="button"
        class="edo-tab-item"
        :aria-pressed="active === tab.key"
        :disabled="!authorizationReady"
        @click="selectTab(tab.key)"
      >{{ tab.label }}</button>
    </div>

    <div class="vben-card access-list-card">
      <PageToolbar>
      <a-button :loading="loading || auditLoading" :disabled="!authorizationReady" @click="refresh">
        <RefreshCw :size="15" />刷新
      </a-button>
      <a-button
        v-if="active === 'roles' && canAny(['role.create'])"
        type="primary"
        @click="createRole"
      >
        <Plus :size="15" />创建角色
      </a-button>
    </PageToolbar>
    <div v-if="active === 'roles'" class="access-filter-bar compact">
      <a-input v-model:value="roleQuery" allow-clear placeholder="搜索角色名称、标识或说明">
        <template #prefix><Search :size="15" /></template>
      </a-input>
      <span>显示 {{ filteredRoles.length }} / {{ roles.length }} 个角色</span>
    </div>

      <ResourceTable
        v-if="active === 'roles'"
        :rows="filteredRoles"
        :columns="roleColumns"
        :loading="loading"
        empty-text="没有符合筛选条件的角色"
      >
        <template #cell-visible_member_count="{ row, value }">
          <template v-if="canReadUsers && value !== undefined">
            <a-button type="link" @click="openMembers(row as Role)">{{t('workspace.platformCount',{count:value||0})}}</a-button>
          </template>
          <span v-else>无权查看</span>
        </template>
        <template #cell-permissions="{ value }">
          {{ Array.isArray(value) ? value.length : 0 }} 项
        </template>
        <template #detail-permissions="{ value }">
          {{ Array.isArray(value) ? value.length : 0 }} 项
        </template>
        <template #actions="{ row }">
          <a-button
            v-if="canAny(['role.update'])"
            type="link"
            @click="editRoleBasic(row as Role)"
          >基本信息</a-button>
          <a-button
            v-if="canAny(['role.update'])"
            type="link"
            :disabled="!canManageRolePermissions(row as Role)"
            :title="canManageRolePermissions(row as Role) ? '配置角色权限' : '该角色包含超出你可委派范围的权限'"
            @click="editRolePermissions(row as Role)"
          >权限配置</a-button>
          <a-button v-if="canAny(['kubernetes.rbac.read','kubernetes.rbac.update'])" type="link" @click="openClusterRbac(row as Role)">集群授权</a-button>
          <a-button
            v-if="canAny(['role.delete'])"
            type="link"
            danger
            :disabled="Boolean(row.in_use)"
            :title="row.in_use ? '仍被成员或集群授权使用，不能删除' : '删除角色'"
            @click="removeRole(row as Role)"
          >删除</a-button>
        </template>
      </ResourceTable>

      <template v-else-if="active === 'audit'">
        <a-alert v-if="auditError" type="error" :message="auditError" show-icon class="audit-error" />
        <div ref="auditTable" class="audit-table" :style="auditLayout">
          <ResourceTable :rows="audits" :columns="auditColumns" :loading="auditLoading || !authorizationReady" :pagination="false" keep-header>
            <template #cell-result="{ value }">
              <a-tag :color="auditResult(value).color">{{ auditResult(value).label }}</a-tag>
            </template>
          </ResourceTable>
        </div>
        <div class="audit-pagination" aria-label="审计日志分页">
          <span class="edo-meta"><span class="edo-tag">第 {{ auditPage }} 页</span>本页 {{ audits.length }} 条（每页 {{ auditPageSize }} 条）</span>
          <a-space>
            <a-button :disabled="!authorizationReady || auditLoading || auditPage <= 1" @click="previousAuditPage">上一页</a-button>
            <a-button :disabled="!authorizationReady || auditLoading || !auditHasMore" @click="nextAuditPage">下一页</a-button>
          </a-space>
        </div>
      </template>
    </div>

    <a-drawer
      v-model:open="roleFormOpen"
      width="min(760px, 100vw)"
      destroy-on-close
    >
      <template #title>
        <span class="edo-meta">
          {{ roleEditorMode === 'create' ? t('roleEditor.create') : t(roleEditorMode === 'basic' ? 'roleEditor.edit' : 'roleEditor.configure') }}
          <span v-if="roleEditorMode !== 'create' && roleForm.display_name" class="edo-tag"><Shield :size="13" aria-hidden="true" />{{ roleForm.display_name }}</span>
        </span>
      </template>
      <a-form class="role-editor" layout="vertical" :disabled="!authorizationReady || saving">
        <section v-if="roleEditorMode !== 'permissions'" class="role-basic-form">
          <a-form-item :label="t('roleEditor.id')" for="role-id" required>
            <div class="role-name-field">
              <a-input id="role-id" v-model:value="roleForm.name" :disabled="!authorizationReady || saving || Boolean(editingRoleID)" :placeholder="t('roleEditor.idExample')" />
              <a-button
                v-if="!editingRoleID"
                :aria-label="t('roleEditor.regenerate')"
                :title="t('roleEditor.regenerate')"
                @click="regenerateRoleName"
              >
                <template #icon><RefreshCw :size="14" /></template>
              </a-button>
            </div>
          </a-form-item>
          <a-form-item :label="t('roleEditor.name')" for="role-display-name" required>
            <a-input id="role-display-name" v-model:value="roleForm.display_name" :placeholder="t('roleEditor.nameExample')" />
          </a-form-item>
          <a-form-item :label="t('roleEditor.description')" for="role-description" class="role-description">
            <a-textarea id="role-description" v-model:value="roleForm.description" :auto-size="{ minRows: 1, maxRows: 3 }" :placeholder="t('roleEditor.noteExample')" />
          </a-form-item>
        </section>

        <section v-if="roleEditorMode !== 'basic'" class="permission-editor">
          <div class="permission-editor-toolbar">
            <a-input v-model:value="rolePermissionQuery" allow-clear :placeholder="t('roleEditor.search')" :aria-label="t('roleEditor.search')">
              <template #prefix><Search :size="15" /></template>
            </a-input>
            <div class="edo-segmented-tabs" role="group" :aria-label="t('roleEditor.filter')">
              <button
                v-for="filter in rolePermissionFilters" :key="filter" type="button" class="edo-tab-item"
                :aria-pressed="rolePermissionFilter === filter" @click="rolePermissionFilter = filter"
              >{{ t('roleEditor.' + filter) }}</button>
            </div>
            <a-button type="link" :aria-expanded="rolePermissionDetails" @click="rolePermissionDetails = !rolePermissionDetails">
              {{ t(rolePermissionDetails ? 'roleEditor.collapse' : 'roleEditor.expand') }}
            </a-button>
          </div>
          <div class="permission-browser">
            <nav class="permission-directory" :aria-label="t('roleEditor.directory')">
              <button
                v-for="entry in rolePermissionDirectory" :key="JSON.stringify([entry.group, entry.resource])"
                type="button" :aria-pressed="activeRoleDirectory === entry"
                :aria-expanded="entry.expandable ? entry.group === rolePermissionGroup : undefined"
                :class="{ 'directory-child': entry.resource }"
                @click="selectRoleDirectory(entry.expandable && activeRoleDirectory === entry ? 0 : entry.value)"
              >
                <span>{{ entry.label }}</span>
                <ChevronRight v-if="entry.expandable" :size="13" aria-hidden="true" />
                <small>{{ entry.count }}</small>
              </button>
            </nav>
            <a-select
              class="permission-directory-select" :aria-label="t('roleEditor.directory')"
              :value="activeRoleDirectory?.value" :options="rolePermissionDirectory"
              @change="selectRoleDirectory"
            >
              <template #option="{ label, count, resource }">{{ resource ? '↳ ' : '' }}{{ label }} ({{ count }})</template>
            </a-select>
            <div ref="rolePermissionList" class="permission-list">
              <a-empty v-if="!visibleRolePermissionGroups.length" :description="t('memberAccess.noResults')">
                <a-button v-if="rolePermissionQuery || rolePermissionGroup || rolePermissionFilter !== 'all'" type="link" @click="resetRolePermissionFilters">
                  {{ t('memberAccess.clear') }}
                </a-button>
              </a-empty>
              <template v-for="group in visibleRolePermissionGroups" :key="group.name">
                <section v-for="resource in group.resources" :key="resource.key" class="permission-resource">
                  <header>
                    <a-checkbox
                      :checked="roleResourceChecked(resource)"
                      :indeterminate="roleResourceIndeterminate(resource)"
                      :disabled="saving || !resource.items.some(item => canDelegatePermission(item.code))"
                      @change="toggleRoleResource(resource, Boolean($event.target.checked))"
                    >{{ resource.name }}</a-checkbox>
                    <a-tag>{{ t(resource.items[0]?.scope === 'project' ? 'workspace.projectScope' : 'workspace.platformScope') }}</a-tag>
                    <small>{{ resource.items.filter(item => selectedRolePermissions.has(item.code)).length }} / {{ resource.items.length }}</small>
                  </header>
                  <div class="permission-options">
                    <a-checkbox
                      v-for="item in resource.items"
                      :key="item.code"
                      :checked="selectedRolePermissions.has(item.code)"
                      :disabled="saving || !canDelegatePermission(item.code)"
                      :title="canDelegatePermission(item.code) ? item.description : t('memberAccess.limited')"
                      @change="toggleRolePermission(item.code, Boolean($event.target.checked))"
                    >
                      <span>{{ permissionTitle(item) }}</span>
                      <a-tag v-if="item.dangerous" color="error">{{ t('memberAccess.risk') }}</a-tag>
                      <template v-if="rolePermissionDetails">
                        <small v-if="item.description && item.description !== permissionTitle(item)">{{ item.description }}</small>
                        <code>{{ item.code }}</code>
                      </template>
                    </a-checkbox>
                  </div>
                </section>
              </template>
            </div>
          </div>
        </section>
      </a-form>
      <template #footer>
        <div class="edo-drawer-actions role-editor-actions">
          <div v-if="roleEditorMode !== 'basic'" class="permission-summary">
            <span aria-live="polite">{{ t('roleEditor.selected', { count: selectedRolePermissions.size }) }}</span>
            <span v-if="roleEditorMode === 'permissions'">{{ t('roleEditor.impact') }}</span>
          </div>
          <a-button :disabled="saving" @click="roleFormOpen = false">{{ t('roleEditor.cancel') }}</a-button>
          <a-button type="primary" :loading="saving" :disabled="!authorizationReady" @click="saveRole">
            {{ t(roleEditorMode === 'permissions' ? 'roleEditor.savePermissions' : roleEditorMode === 'basic' ? 'roleEditor.saveBasic' : 'roleEditor.create') }}
          </a-button>
        </div>
      </template>
    </a-drawer>

    <MemberAccessDrawer v-if="accessOpen && editingUser" :key="editingUser.id" :member="editingUser" :rows="accessRows"
      v-model:role-ids="accessForm.role_ids" v-model:project-ids="accessForm.project_ids"
      :original-projects="explicitProjectIDs(editingUser.project_ids || [], projects)"
      :role-options="delegableRoleOptions" :project-options="projectOptions" :can-delegate="canDelegatePermission"
      :disabled="!authorizationReady" :saving="saving" :loading="loading" :catalog-ready="permissions.length > 0"
      @effect="(code, effect) => { accessForm.effects[code] = effect }"
      @retry="refresh" @close="accessOpen = false" @save="saveAccess" />

    <ClusterRbacDrawer v-model:open="clusterRbacOpen" :role-id="clusterRbacRoleID" />
    <a-drawer v-model:open="memberDrawerOpen" width="620">
      <template #title><span class="edo-meta">关联成员<span class="edo-tag"><Shield :size="13" aria-hidden="true" />{{ memberContext.name }}</span></span></template>
      <div class="member-drawer-heading">
        <span><UsersRound :size="18" /></span>
        <div><strong>{{ associatedUsers.length }} 名用户</strong><small>正在使用此角色</small></div>
      </div>
      <a-empty v-if="associatedUsers.length === 0" description="暂无关联用户" />
      <div v-else class="member-list">
        <article v-for="item in associatedUsers" :key="item.id">
          <span class="member-avatar"><UserRound :size="17" /></span>
          <div>
            <strong>{{ item.nickname || item.username }}</strong>
            <small><span class="edo-meta">{{ item.username }}<span class="edo-tag"><Building2 :size="13" aria-hidden="true" />{{ item.department_name || '未分配部门' }}</span></span></small>
          </div>
          <a-tag :color="item.is_active ? 'success' : 'default'">{{ item.is_active ? '启用' : '停用' }}</a-tag>
          <a-button
            v-if="!item.is_superuser && canAny(['user.update']) && canManageUserAccess(item)"
            type="link"
            @click="memberDrawerOpen = false; editAccess(item)"
          >配置权限</a-button>
        </article>
      </div>
    </a-drawer>
  </section>
</template>

<style scoped>
.audit-error {
  margin-bottom: 12px;
}
.audit-table :deep(.table-scroll) { min-height: var(--audit-table-height, 0px); }
.audit-table :deep(.resource-table) { min-width: var(--audit-table-width, 0px); }

.audit-pagination {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 12px;
  color: var(--edo-muted);
}

.access-tabs { margin-bottom: 14px; }
.access-tabs > .edo-tab-item,
.access-tabs > .edo-tab-item + .edo-tab-item::before { transition: none; }

.member-drawer-heading > span,
.member-avatar {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: 9px;
  color: var(--edo-primary);
  background: var(--edo-primary-soft);
}

.access-list-card .access-filter-bar {
  margin-bottom: 0;
  border-bottom: 1px solid var(--edo-border);
}

.access-filter-bar {
  display: grid;
  grid-template-columns: minmax(260px, 520px) 1fr;
  align-items: center;
  margin-bottom: 12px;
  padding: 12px;
  gap: 9px;
}

.access-filter-bar > span {
  color: var(--edo-muted);
  font-size: 12px;
  text-align: right;
  white-space: nowrap;
}

.field-hint {
  color: var(--edo-muted);
  font-size: 11px;
}

.role-editor {
  display: flex;
  flex-direction: column;
  height: 100%;
  gap: 12px;
}

.role-basic-form {
  display: grid;
  grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr);
  gap: 8px 14px;
}

.role-editor .role-basic-form :deep(.ant-form-item) {
  min-width: 0;
  margin-bottom: 0;
}

.role-editor .role-basic-form :deep(.ant-form-item-label) {
  padding-bottom: 3px;
}

.role-description {
  grid-column: 1 / -1;
}

.permission-editor {
  flex: 1;
  min-height: 220px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.permission-editor-toolbar {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 10px;
}

.permission-editor-toolbar :deep(.ant-btn) {
  padding-inline: 2px;
  font-size: 13px;
}

.permission-browser {
  display: grid;
  grid-template-columns: 158px minmax(0, 1fr);
  grid-template-rows: minmax(0, 1fr);
  flex: 1;
  min-height: 0;
  border: 1px solid var(--edo-border);
  border-radius: 8px;
  overflow: hidden;
}

.permission-directory,
.permission-list {
  min-width: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
}

.permission-directory {
  padding: 6px;
  border-right: 1px solid var(--edo-border);
  background: var(--edo-surface-soft);
}

.permission-directory button {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  min-height: 34px;
  margin-bottom: 2px;
  padding: 5px 9px;
  border: 0;
  border-radius: 6px;
  color: var(--edo-text);
  background: transparent;
  text-align: left;
  font: inherit;
  font-size: 13px;
  overflow-wrap: anywhere;
  cursor: pointer;
}

.permission-directory small, .permission-resource header small {
  margin-left: auto;
  flex-shrink: 0;
  font-size: 12px;
  color: var(--edo-muted);
  font-variant-numeric: tabular-nums;
  font-weight: 400;
}

.permission-directory .directory-child {
  padding-left: 21px;
  min-height: 29px;
  font-size: 12px;
  color: var(--edo-muted);
}

.permission-directory button[aria-expanded="true"] {
  font-weight: 600;
}

.permission-directory button[aria-expanded="true"] svg {
  transform: rotate(90deg);
}

.permission-directory button:hover {
  background: var(--edo-nav-hover-bg);
}

.permission-directory button[aria-pressed="true"] {
  color: var(--edo-nav-selected-color);
  background: var(--edo-nav-selected-bg);
  font-weight: 600;
}

.permission-directory button[aria-pressed="true"] small {
  color: inherit;
}

.permission-directory button:focus-visible {
  outline: 2px solid var(--edo-tabs-focus-ring);
  outline-offset: -2px;
}

.permission-directory-select.ant-select {
  display: none;
}

.permission-list {
  padding: 8px;
}

.permission-resource + .permission-resource {
  margin-top: 5px;
}

.permission-resource > header {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 34px;
  padding: 4px 10px;
  background: var(--edo-surface-soft);
  border-radius: 5px;
  font-weight: 600;
}

.permission-resource :deep(.ant-checkbox-wrapper) {
  font-size: 13px;
  overflow-wrap: anywhere;
}

.permission-resource :deep(.ant-tag) {
  margin: 0;
  font-weight: 400;
  font-size: 11px;
  line-height: 17px;
  padding-inline: 5px;
}

.permission-options {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 2px 6px;
  padding: 4px 0;
}

.permission-options :deep(.ant-checkbox-wrapper) {
  min-width: 0;
  margin-inline-start: 0;
  min-height: 32px;
  padding: 5px 8px 5px 10px;
  border-radius: 5px;
}

.permission-options :deep(.ant-checkbox-wrapper:not(.ant-checkbox-wrapper-disabled):hover) {
  background: var(--edo-tabs-hover-bg);
}

.permission-options :deep(.ant-checkbox-wrapper-checked) {
  background: var(--edo-primary-soft);
}

.permission-options :deep(.ant-tag) {
  margin-inline-start: 5px;
}

.permission-options small,
.permission-options code {
  display: block;
  margin-top: 2px;
  color: var(--edo-muted);
  font-size: 12px;
  line-height: 1.5;
}

.permission-options code {
  font-size: 11px;
}

.permission-summary {
  flex: 1;
  display: flex;
  flex-wrap: wrap;
  gap: 3px 12px;
  color: var(--edo-muted);
  font-size: 12px;
}

.permission-summary > :first-child {
  color: var(--edo-text);
  font-weight: 500;
}

.member-drawer-heading {
  display: flex;
  align-items: center;
  margin-bottom: 16px;
  padding: 14px;
  border: 1px solid var(--edo-border);
  border-radius: 9px;
  gap: 10px;
}

.member-drawer-heading strong,
.member-drawer-heading small,
.member-list strong,
.member-list small {
  display: block;
}

.member-drawer-heading small,
.member-list small {
  color: var(--edo-muted);
  font-size: 11px;
}

.member-list {
  display: grid;
  gap: 8px;
}

.member-list article {
  display: grid;
  grid-template-columns: 36px minmax(0, 1fr) auto auto;
  align-items: center;
  padding: 11px 12px;
  border: 1px solid var(--edo-border);
  border-radius: 8px;
  gap: 10px;
}

.member-avatar {
  width: 34px;
  height: 34px;
}

.role-name-field {
  display: flex;
  align-items: center;
  gap: 8px;
}

.role-name-field :deep(.ant-input),
.role-name-field :deep(.ant-input-affix-wrapper) {
  flex: 1;
  min-width: 0;
}

h3 {
  margin: 24px 0 12px;
}

@media (max-width: 680px) {
  .role-basic-form,
  .access-filter-bar {
    grid-template-columns: 1fr;
  }

  .access-filter-bar > span {
    text-align: left;
  }

  .permission-editor-toolbar {
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 6px;
  }

  .permission-editor-toolbar > :first-child {
    grid-column: 1 / -1;
  }

  .permission-directory {
    display: none;
  }

  .permission-browser {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto minmax(0, 1fr);
  }

  .permission-directory-select.ant-select {
    display: block;
    margin: 8px 8px 0;
  }

  .permission-editor {
    min-height: 290px;
    gap: 6px;
  }

  .permission-options :deep(.ant-checkbox-wrapper) {
    min-height: 36px;
  }

  .member-list article {
    grid-template-columns: 34px minmax(0, 1fr) auto;
  }

  .member-list article :deep(.ant-btn) {
    grid-column: 2 / -1;
    justify-self: start;
  }
}

@media (max-width: 520px) {
  .permission-options { grid-template-columns: minmax(0, 1fr); }
  .permission-summary:has(> :nth-child(2)) { flex-basis: 100%; }
  .permission-editor-toolbar .edo-segmented-tabs > .edo-tab-item { padding-inline: 8px; }
}
</style>
