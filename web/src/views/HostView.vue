<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, reactive, ref, watch } from 'vue'
import { subscribeHostEvents } from '@/composables/useHostEvents'
import { Modal, message } from 'ant-design-vue'
import {
  Boxes,
  CheckCircle2,
  ChevronDown,
  CircleOff,
  ArrowUpRight,
  Link2,
  Folder,
  FolderOpen,
  Gauge,
  MoreHorizontal,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Server,
  Trash2,
} from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter, type LocationQueryRaw } from 'vue-router'

import '@/styles/kubernetes-workspace.css'
import client from '@/api/client'
import { changeBandwidthMembers, listBandwidthHosts, listBandwidthPools, type BandwidthHost, type BandwidthPool } from '@/api/hostBandwidth'
import { refreshHostTopologies } from '@/api/kubernetesTopology'
import HostRuntimeDot from '@/components/HostRuntimeDot.vue'
import { hostRuntimeState } from '@/utils/hostRuntime'
import { hostGroupDescendants, hostGroupOptions, hostGroupTree } from '@/utils/hostGroups'
import {
  capabilityOf,
  environmentIDsOf,
  listEnvironments,
  listHosts,
  listHostStatuses,
  listClusterRows,
  mergeInventory,
  mergeHostStatuses,
  setClusterHosts,
  type HostCapabilityKind,
  type InfrastructureEnvironment,
  type InfrastructureHost,
  type InfrastructureCluster,
} from '@/api/infrastructure'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import SessionPopoutLink from '@/components/SessionPopoutLink.vue'
import HostDrawer from '@/components/HostDrawer.vue'
import HostBandwidthDrawer from '@/components/HostBandwidthDrawer.vue'
import HostProjectsModal from '@/components/projects/HostProjectsModal.vue'
import HostResourceSummary from '@/components/HostResourceSummary.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import ResourceRowActions from '@/components/ResourceRowActions.vue'
import { useResourceList } from '@/utils/resourceList'
import EdoPagination from '@/components/EdoPagination.vue'
import { pageRows } from '@/utils/pagination'
import KubernetesClusterDrawer from '@/components/KubernetesClusterDrawer.vue'
import ClusterInventory from '@/components/ClusterInventory.vue'
import KubeHostRoleBadge from '@/components/KubeHostRoleBadge.vue'
import K3sProvisionDrawer from '@/components/K3sProvisionDrawer.vue'
import K3sUninstallDrawer from '@/components/K3sUninstallDrawer.vue'
import type { K3sInstallation } from '@/api/k3s'
import RuntimeBrandIcon from '@/components/RuntimeBrandIcon.vue'
import RuntimeResourcePanel from '@/components/RuntimeResourcePanel.vue'
import { useAuthStore } from '@/stores/auth'
import { hostSupportsTerminal, useHostTerminalsStore } from '@/stores/hostTerminals'
import { formatDateTime } from '@/utils/time'
import { clusterForHost, clusterHostIDs, hostsForCluster } from '@/utils/infrastructureRelations'

type ClusterOption = InfrastructureCluster
type HostWorkflow={id:string;name:string;application_id:string;application_name:string;is_active:boolean}
type HostGroupKey = string
type HostStatusFilter = 'all' | 'ready' | 'warning' | 'inactive'
type GroupFormMode = 'create' | 'details' | 'hosts'
type DetailTab = 'info' | 'resources'

const auth = useAuthStore()
function openHostTerminal(host: InfrastructureHost) {
  const current = hosts.value.find(item => item.id === host.id)
  if (!current || current !== host || hostLoadError.value || !hostSupportsTerminal(current)) return
  const result = useHostTerminalsStore().open(current)
  if (result.error) message.warning(result.error)
}
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const hosts = ref<InfrastructureHost[]>([])
const environments = ref<InfrastructureEnvironment[]>([])
const clusters = ref<ClusterOption[]>([])
const clusterLoadError = ref('')
const hostLoadError = ref('')
const hostWorkflows=ref<Record<string,HostWorkflow[]>>({})
const workflowLoadError=ref('')
const canReadWorkflows=computed(()=>auth.canAny(['workflow.read']))
const workflowLink=(flow:HostWorkflow)=>({path:'/pipeline-plans/editor',query:{application:flow.application_id,workflow:flow.id}})
const environmentLoadError = ref('')
const relationOpen = ref(false)
const relationHost = ref<InfrastructureHost>()
const relationClusterID = ref('')
const relationSaving = ref(false)
const relationError = ref('')
const projectHostID = ref('')
const projectHost = computed(() => hosts.value.find(host => host.id === projectHostID.value))
const canAssignProjects = computed(() => ['cluster.update', 'project.resource.read', 'project.resource.assign'].every(code => auth.canAny([code])))
const bandwidthOpen = ref(false)
const canManageBandwidth = computed(() => auth.canAny(['host_bandwidth.manage']))
watch(relationClusterID, () => { relationError.value = '' })
const selectedID = ref('')
const selectedGroupKey = ref<HostGroupKey>('all')
const groupQuery = ref('')
const groupsOpen = ref(false)
const expandedGroupKeys = ref<string[]>([])
const searchQuery = ref('')
const statusFilter = ref<HostStatusFilter>('all')
const loading = ref(false)
const refreshingInventory = ref(false)
const resourceRevision = ref(0)
const drawerOpen = ref(false)
const detailOpen = ref(false)
const detailTab = ref<DetailTab>('info')
const resourceNode = ref('overview')
const resourceHostID = ref('')
const clusterCreateOpen = ref(false)
const clusterProvisionOpen = ref(false)
const k3sUninstallOpen = ref(false)
// 保留详情路由和选中主机，操作期间只显示一个抽屉，避免层级取决于首次挂载顺序。
const detailVisible = computed(() => detailOpen.value && !drawerOpen.value && !relationOpen.value && !k3sUninstallOpen.value)
const k3sUninstallHostID = ref('')
const k3sUninstallHost = computed(() => hosts.value.find(host => host.id === k3sUninstallHostID.value))
const editingHost = ref<InfrastructureHost>()
const groupDrawerOpen = ref(false)
const groupSaving = ref(false)
const groupMode = ref<GroupFormMode>('create')
const editingGroupID = ref('')
const groupForm = reactive({ parent_id: '', name: '', description: '', host_ids: [] as string[] })
let stopEvents: (() => void) | undefined
let suspended = false
let statusRefreshing = false
let statusErrorShown = false
let initialized = false
let mounted = true
let inventoryRead = 0
let statusRead = 0
let inventoryController: AbortController | undefined
let statusController: AbortController | undefined

// 旧版自动环境仅供已有部署兼容，不作为用户创建的主机分组展示。
const legacyLocalEnvironmentID = 'edo-local-environment'
const ungroupedGroupKey = 'ungrouped'
const canReadGroups = computed(() => auth.canAny(['deployment.read']))
const canReadHosts = computed(() => auth.canAny(['cluster.read', 'deployment.read']))
const canReadResources = computed(() => auth.canAny(['cluster.read']))
const authorizedResourceContext = ref('')
const resourcePanelMounted = computed(() => canReadResources.value || auth.authorizationState === 'checking' && authorizedResourceContext.value === hostReadContext() && Boolean(authorizedResourceContext.value))
watch([() => auth.authorizationState, hostReadContext, detailOpen, detailTab], ([state]) => {
  if ((state ?? 'ready') === 'ready' && canReadResources.value && detailOpen.value && detailTab.value === 'resources') authorizedResourceContext.value = hostReadContext()
  else if (state !== 'checking' || !detailOpen.value || detailTab.value !== 'resources' || authorizedResourceContext.value !== hostReadContext()) authorizedResourceContext.value = ''
}, { immediate: true, flush: 'sync' })
watch(() => auth.authorizationState, state => {
  if (state === 'checking' || state === 'unavailable') {
    inventoryRead++; statusRead++; inventoryController?.abort(); statusController?.abort()
    loading.value = false; statusRefreshing = false
  } else if (state === 'ready' && mounted && !suspended && !stopEvents) void refresh()
}, { flush: 'sync' })
const canUninstallK3s = computed(() => auth.canAny(['cluster.read']) && auth.canAny(['kubernetes.k3s.uninstall']))
const canReadClusters = computed(() => auth.canAny(['cluster.read', 'kubernetes.node.read', 'kubernetes.workload.read', 'kubernetes.config.read', 'kubernetes.namespace_policy.read', 'kubernetes.service_account.read', 'kubernetes.storage.read', 'kubernetes.network.read', 'kubernetes.rbac.read', 'kubernetes.rbac.update']))
const canManageKubernetes = computed(() => auth.canAny(['kubernetes.node.read', 'kubernetes.workload.read', 'kubernetes.config.read', 'kubernetes.namespace_policy.read', 'kubernetes.service_account.read', 'kubernetes.storage.read', 'kubernetes.network.read']))
const activeWorkspace = computed(() => route.query.view === 'clusters' && (canReadClusters.value || canReadHosts.value) ? 'clusters' : 'hosts')
const selected = computed(() => hosts.value.find(host => host.id === selectedID.value))
const selectedCluster = computed(() => selected.value ? clusterForHost(selected.value, clusters.value) : undefined)
const hostGroups = computed(() => environments.value.filter(environment => environment.id !== legacyLocalEnvironmentID))
const selectedGroup = computed(() => hostGroups.value.find(environment => environment.id === selectedGroupKey.value))
const selectedGroupTitle = computed(() => selectedGroupKey.value === ungroupedGroupKey ? '未分组' : selectedGroup.value?.name || '全部主机')
const environmentNames = computed(() => new Map(hostGroups.value.map(environment => [environment.id, environment.name])))
const normalizedSearch = computed(() => searchQuery.value.trim().toLocaleLowerCase())
const tableColumns = [
  { title: '主机名称', key: 'name', width: 180 },
  { title: '连接信息', key: 'connection', width: 170 },
  { title: '系统资源', key: 'resources', width: 250 },
  { title: '所属分组', key: 'groups', width: 120 },
  { title: '主机能力', key: 'capabilities', width: 112 },
  { title: '关联流水线', key: 'workflows', width: 200 },
  { title: '关联集群', key: 'cluster', width: 160 },
  { title: '操作', key: 'actions', fixed: 'right' as const, width: 112 },
]

const selectedEnvironmentSummary = computed(() => {
  if (!selected.value || !canReadGroups.value) return canReadGroups.value ? '' : '无主机组查看权限'
  const environmentIDs = environmentIDsOf(selected.value).filter(id => id !== legacyLocalEnvironmentID)
  const names = environmentIDs
    .map(id => environmentNames.value.get(id))
    .filter((name): name is string => Boolean(name))
  if (names.length === environmentIDs.length && names.length) {
    return t('environment.hostAssociation.linked', { names: names.join(t('environment.hostAssociation.separator')) })
  }
  if (environmentIDs.length) return t('environment.hostAssociation.countOnly', { count: environmentIDs.length })
  return t('environment.hostAssociation.none')
})

const searchAndStatusHosts = computed(() => hosts.value.filter(host => {
  const query = normalizedSearch.value
  if (query) {
    const groupNames = canReadGroups.value
      ? environmentIDsOf(host).map(id => environmentNames.value.get(id) || '').join(' ')
      : ''
    const searchable = [host.name, host.address, host.ssh_username, groupNames, clusterForHost(host, clusters.value)?.name].join(' ').toLocaleLowerCase()
    if (!searchable.includes(query)) return false
  }
  const state = hostRuntimeState(host).className
  if (statusFilter.value === 'ready') return state === 'ready'
  if (statusFilter.value === 'inactive') return state === 'inactive'
  if (statusFilter.value === 'warning') return state !== 'ready' && state !== 'inactive'
  return true
}))

const filteredHosts = computed(() => {
  if (!canReadGroups.value || selectedGroupKey.value === 'all') return searchAndStatusHosts.value
  if (selectedGroupKey.value === ungroupedGroupKey) return searchAndStatusHosts.value.filter(isUngroupedHost)
  const ids = hostGroupDescendants(hostGroups.value, selectedGroupKey.value)
  return searchAndStatusHosts.value.filter(host => environmentIDsOf(host).some(id => ids.has(id)))
})

const { pagination: hostPagination, changePage: changeHostPage } = useResourceList(() => filteredHosts.value, undefined, 'hosts')
const pagedHosts = computed(() => pageRows(filteredHosts.value, hostPagination.value))

const bandwidthPoolID = ref<string>()
const bandwidthPools = ref<BandwidthPool[]>([])
const bandwidthPoolError = ref('')
const bandwidthPoolLoading = ref(false)
const bandwidthReady = ref(false)
const bandwidthBusy = ref(false)
const assignmentTarget = ref<string>()
const checkedHostIDs = ref<string[]>([])
let poolReader: AbortController | undefined
let poolWriter: AbortController | undefined

// 带宽目录仅供勾选关联，不写入常规主机、详情、终端或运行资源的数据源。
const bandwidthOnly = computed(() => canManageBandwidth.value && !canReadHosts.value)
const assignmentRequested = ref(false)
const assignmentDirectory = ref<BandwidthHost[]>()
const assignmentHosts = computed(() => assignmentDirectory.value ?? [])
const assignmentSearch = ref('')
const useAssignmentList = computed(() => {
  if (bandwidthOnly.value) return true
  if (!assignmentRequested.value) return false
  const visible = new Set(hosts.value.map(host => host.id))
  return assignmentHosts.value.some(host => !visible.has(host.id))
})
const assignmentColumns = computed(() => [
  { title: t('hostBandwidth.host'), key: 'host' },
  { title: t('hostBandwidth.address'), key: 'address' },
  { title: t('hostBandwidth.assignedPool'), key: 'pool' },
])
const filteredAssignmentHosts = computed(() => {
  const query = assignmentSearch.value.trim().toLocaleLowerCase()
  return assignmentHosts.value.filter(host => !query || [host.name, host.address].join(' ').toLocaleLowerCase().includes(query))
})
const { pagination: assignmentPage, changePage: changeAssignmentPage } = useResourceList(
  () => filteredAssignmentHosts.value, undefined, 'host-bandwidth-assignment',
)
const pagedAssignmentHosts = computed(() => pageRows(filteredAssignmentHosts.value, assignmentPage.value))
watch(assignmentSearch, () => changeAssignmentPage({ current: 1 }))

const hostColumns = computed(() => {
  if (!canManageBandwidth.value) return tableColumns
  return [...tableColumns.slice(0, 2),
    { title: t('hostBandwidth.assignedPool'), key: 'bandwidth', width: 140 },
    ...tableColumns.slice(2)]
})
const poolByHost = computed(() => {
  const result = new Map<string, BandwidthPool>()
  for (const pool of bandwidthPools.value) {
    for (const member of pool.members) result.set(member.host_id, pool)
  }
  return result
})
const idlePools = computed(() => bandwidthPools.value.filter(pool => !pool.legacy && pool.mode === 'none' && pool.state === 'disabled'))
const currentTarget = computed(() => idlePools.value.find(pool => pool.id === assignmentTarget.value))
const eligibleHostIDs = computed(() => {
  // 进入关联流程后以服务端目录为准，即使复用普通主机表，也不依赖其 SSH 字段是否可见。
  if (assignmentDirectory.value) {
    return new Set(assignmentDirectory.value.filter(host => !host.primary_id && !poolByHost.value.has(host.id)).map(host => host.id))
  }
  return new Set(hosts.value.filter(host =>
    host.is_active && !poolByHost.value.has(host.id) &&
    (host.is_builtin ? host.mode === 'local' :
      host.mode === 'ssh' && host.credential_configured && host.ssh_host_key_fingerprint && host.capabilities.some(cap => cap.kind === 'ssh')),
  ).map(host => host.id))
})
const filteredEligibleIDs = computed(() => {
  const rows = useAssignmentList.value ? filteredAssignmentHosts.value : filteredHosts.value
  return rows.map(host => host.id).filter(id => eligibleHostIDs.value.has(id))
})
const poolAccess = computed(() => canManageBandwidth.value && auth.authorizationState === 'ready' && activeWorkspace.value === 'hosts')
const selectionLocked = computed(() => !poolAccess.value || !bandwidthReady.value || bandwidthBusy.value || bandwidthPoolLoading.value ||
  !useAssignmentList.value && (loading.value || !!hostLoadError.value))
const poolFull = computed(() => checkedHostIDs.value.length + (currentTarget.value?.members.length ?? 0) > 500)

// 主机表只渲染当前页，已选 ID 跨页保留。刷新后仅保留仍可操作的主机。
watch(eligibleHostIDs, eligible => {
  checkedHostIDs.value = checkedHostIDs.value.filter(id => eligible.has(id))
})
function checkHosts(keys: (string | number)[]) {
  if (selectionLocked.value) return
  checkedHostIDs.value = [...new Set(keys.map(String).filter(id => eligibleHostIDs.value.has(id)))]
}
function selectFilteredHosts() {
  checkHosts([...checkedHostIDs.value, ...filteredEligibleIDs.value])
}
const hostRowSelection = computed(() => canManageBandwidth.value ? {
  columnWidth: 44, preserveSelectedRowKeys: true, selectedRowKeys: checkedHostIDs.value, onChange: checkHosts,
  getCheckboxProps: (host: Pick<BandwidthHost, 'id' | 'name'>) => {
    const pool = poolByHost.value.get(host.id)
    return {
      disabled: selectionLocked.value || !eligibleHostIDs.value.has(host.id),
      'aria-label': host.name,
      title: pool ? t('hostBandwidth.linkedHost', { name: pool.name })
        : 'primary_id' in host && host.primary_id ? t('hostBandwidth.occupied')
        : !eligibleHostIDs.value.has(host.id) ? t('hostBandwidth.unavailableHost') : host.name,
    }
  },
} : undefined)

function clearAssignment() {
  checkedHostIDs.value = []
  assignmentTarget.value = undefined
  assignmentRequested.value = false
  assignmentSearch.value = ''
  changeAssignmentPage({ current: 1 })
  if (!bandwidthOnly.value) assignmentDirectory.value = undefined
}
function resetBandwidth() {
  poolReader?.abort()
  poolWriter?.abort()
  poolReader = poolWriter = undefined
  clearAssignment()
  assignmentDirectory.value = undefined
  bandwidthOpen.value = bandwidthReady.value = bandwidthPoolLoading.value = bandwidthBusy.value = false
  bandwidthPoolID.value = undefined
  bandwidthPools.value = []
  bandwidthPoolError.value = ''
}
function openBandwidthManager(id?: string) {
  if (!poolAccess.value || bandwidthBusy.value) return
  bandwidthPoolID.value = id
  bandwidthOpen.value = true
}
async function refreshBandwidthPools() {
  if (!poolAccess.value || suspended || !mounted || bandwidthBusy.value) return
  const context = hostReadContext()
  poolReader?.abort()
  const current = poolReader = new AbortController()
  bandwidthPoolLoading.value = true
  const valid = () => !current.signal.aborted && context === hostReadContext() && poolAccess.value
  try {
    const [list, directory] = await Promise.all([
      listBandwidthPools(current.signal),
      bandwidthOnly.value || assignmentRequested.value ? listBandwidthHosts(current.signal) : undefined,
    ])
    if (!valid()) return
    if (directory && (bandwidthOnly.value || assignmentRequested.value)) assignmentDirectory.value = directory
    bandwidthPools.value = list
    bandwidthReady.value = true
    bandwidthPoolError.value = ''
    if (assignmentTarget.value && !currentTarget.value) assignmentTarget.value = undefined
  } catch (error) {
    if (!valid()) return
    bandwidthReady.value = false
    bandwidthPools.value = []
    assignmentDirectory.value = undefined
    checkedHostIDs.value = []
    bandwidthPoolError.value = apiErrorMessage(error)
  } finally {
    if (poolReader === current) bandwidthPoolLoading.value = false
  }
}
async function startAssignment(poolID: string) {
  if (!poolAccess.value || !bandwidthOpen.value || bandwidthBusy.value || !poolID) return
  bandwidthOpen.value = false
  assignmentRequested.value = true
  assignmentTarget.value = poolID
  await refreshBandwidthPools()
}
async function assignBandwidth() {
  const pool = currentTarget.value
  const ids = [...checkedHostIDs.value]
  if (selectionLocked.value || !pool || !ids.length || poolFull.value) return
  if (ids.some(id => !eligibleHostIDs.value.has(id))) {
    message.warning(t('hostBandwidth.selectionChanged'))
    return
  }
  const context = hostReadContext()
  const current = poolWriter = new AbortController()
  bandwidthBusy.value = true
  const valid = () => !current.signal.aborted && context === hostReadContext() && poolAccess.value
  try {
    const updated = await changeBandwidthMembers(pool.id, pool.version, ids, 'add', current.signal)
    if (!valid()) return
    bandwidthPools.value = bandwidthPools.value.map(value => value.id === updated.id ? updated : value)
    clearAssignment()
    message.success(t('hostBandwidth.assignedCount', { count: ids.length }))
    bandwidthPoolID.value = updated.id
    bandwidthOpen.value = true
  } catch (error) {
    if (!valid()) return
    if (isMutationAcknowledged(error)) {
      clearAssignment()
      message.info(apiErrorMessage(error))
    } else message.error(apiErrorMessage(error))
    // 请求结果不确定或版本已变化时先核对归属，不能直接重放写入。
    bandwidthBusy.value = false
    await refreshBandwidthPools()
  } finally {
    if (poolWriter === current) bandwidthBusy.value = false
  }
}
watch(poolAccess, allowed => {
  if (!allowed) resetBandwidth()
  else if (!loading.value && (initialized || bandwidthOnly.value)) void refreshBandwidthPools()
}, { flush: 'sync' })


const clusterInventory = ref<{ connectionClusters: ClusterOption[] }>()

const hostEventScope = computed(() => {
  const scope: Record<string, string[]> = {}
  if (auth.authorizationState && auth.authorizationState !== 'ready') return scope
  const onClusters = activeWorkspace.value === 'clusters'
  const hostIDs = new Set<string>(), clusterIDs = new Set<string>()
  if (onClusters) {
    for (const cluster of clusterInventory.value?.connectionClusters ?? []) {
      clusterIDs.add(cluster.id)
      if (canReadHosts.value) {
        for (const host of hostsForCluster(cluster, hosts.value)) hostIDs.add(host.id)
      }
    }
  } else {
    for (const host of pagedHosts.value) {
      hostIDs.add(host.id)
      const cluster = clusterForHost(host, clusters.value)
      if (cluster) clusterIDs.add(cluster.id)
    }
  }
  if (detailVisible.value && selected.value) {
    hostIDs.add(selected.value.id)
    if (selectedCluster.value) clusterIDs.add(selectedCluster.value.id)
  }
  if (canReadHosts.value) {
    scope.hosts = [...hostIDs]
    if (!onClusters) scope.host_resources = scope.hosts
    else if (detailVisible.value && selected.value && detailTab.value === 'info') scope.host_resources = [selected.value.id]
  }
  if (canReadClusters.value) scope.clusters = [...clusterIDs]
  return scope
})

const ungroupedHostCount = computed(() => searchAndStatusHosts.value.filter(isUngroupedHost).length)
const groupTree = computed(() => {
  const groups = hostGroupTree(hostGroups.value, groupQuery.value)
  if ('未分组'.includes(groupQuery.value.trim())) groups.push({ key: ungroupedGroupKey, title: '未分组', children: [] })
  return groups
})
const parentGroupOptions = computed(() => [{ value: '', label: '顶层主机组' }, ...hostGroupOptions(hostGroups.value, editingGroupID.value)])
const expandedGroups = computed(() => groupQuery.value.trim() ? hostGroups.value.map(group => group.id) : expandedGroupKeys.value)
watch(hostGroups, (groups, previous) => {
  const existing = new Set((previous || []).map(group => group.id))
  expandedGroupKeys.value = [...new Set([...expandedGroupKeys.value.filter(id => groups.some(group => group.id === id)), ...groups.filter(group => !existing.has(group.id)).map(group => group.id)])]
})
function selectGroupNode(keys: (string | number)[]) { if (keys.length) selectGroup(String(keys[0])) }
function groupByID(id: string) { return hostGroups.value.find(group => group.id === id) }
const groupTitle = computed(() => {
  if (groupMode.value === 'details') return `编辑分组“${groupForm.name}”`
  if (groupMode.value === 'hosts') return `调整“${groupForm.name}”的主机`
  return '新建主机分组'
})
const groupHostOptions = computed(() => hosts.value.map(host => ({
  value: host.id,
  label: host.name,
  location: hostAddress(host),
  capabilities: host.capabilities.map(item => capabilityName(item.kind)).join(' + ') || '未配置能力',
  isActive: host.is_active,
})))

function groupHostCount(environmentID: string) {
  return searchAndStatusHosts.value.filter(host => environmentIDsOf(host).includes(environmentID)).length
}

function isUngroupedHost(host: InfrastructureHost) {
  return !environmentIDsOf(host).some(id => id !== legacyLocalEnvironmentID)
}

function groupNamesOf(host: InfrastructureHost) {
  if (!canReadGroups.value) return []
  return environmentIDsOf(host)
    .map(id => environmentNames.value.get(id))
    .filter((name): name is string => Boolean(name))
}

function hostHasRuntimeNode(host: InfrastructureHost, node: string) {
  const separator = node.indexOf(':')
  if (separator < 1) return false
  const kind = node.slice(0, separator)
  const runtimeID = node.slice(separator + 1)
  if ((kind !== 'docker' && kind !== 'kubernetes') || !runtimeID) return false
  return host.capabilities.some(capability => capability.kind === kind && capability.runtime_id === runtimeID)
}

function syncRouteState() {
  if (!initialized) return
  const requested = typeof route.query.host === 'string' ? route.query.host : ''
  const requestedNode = typeof route.query.node === 'string' ? route.query.node : ''
  const resourcesRequested = route.query.view === 'resources' || Boolean(requestedNode)
  if (resourcesRequested) {
    if (!canReadResources.value) {
      const query = { ...route.query }
      delete query.view
      delete query.node
      void router.replace({ path: route.path, query })
      return
    }
    const requestedHost = hosts.value.find(item => item.id === requested)
    const host = requestedHost && (!requestedNode || requestedNode === 'overview' || hostHasRuntimeNode(requestedHost, requestedNode))
      ? requestedHost
      : undefined
    selectedID.value = host?.id || ''
    resourceHostID.value = requested || ''
    resourceNode.value = requestedNode || 'overview'
    if (host) selectedGroupKey.value = 'all'
    detailTab.value = 'resources'
    detailOpen.value = true
    return
  }
  const host = hosts.value.find(item => item.id === requested)
  if (host) {
    selectedID.value = host.id
    resourceHostID.value = host.id
    selectedGroupKey.value = 'all'
    detailTab.value = 'info'
    detailOpen.value = true
    return
  }
  if (requested) {
    selectedID.value = ''
    resourceHostID.value = ''
    detailOpen.value = false
    const query = { ...route.query }
    delete query.host
    void router.replace({ path: route.path, query })
    return
  }
  selectedID.value = ''
  resourceHostID.value = ''
  detailOpen.value = false
}

async function refresh() {
  if (loading.value) return
  const read = ++inventoryRead
  const context = hostReadContext()
  statusRead += 1
  statusController?.abort()
  statusRefreshing = false
  inventoryController?.abort()
  inventoryController = new AbortController()
  const signal = inventoryController.signal
  loading.value = true
  try {
    const [hostResult, environmentResult, clusterResult, workflowResult] = await Promise.allSettled([
      canReadHosts.value ? listHosts(signal) : Promise.resolve([]),
      canReadGroups.value ? listEnvironments(signal) : Promise.resolve([]),
      canReadClusters.value ? client.get<{ clusters: ClusterOption[] }>('/kubernetes/clusters', { signal }).then(response => response.data.clusters ?? []) : Promise.resolve([]),
      canReadWorkflows.value && canReadHosts.value ? client.get<{host_workflows:Record<string,HostWorkflow[]>}>('/hosts/workflows',{signal}).then(response=>response.data.host_workflows) : Promise.resolve({}),
      refreshBandwidthPools(),
    ])
    if (!mounted || read !== inventoryRead || context !== hostReadContext()) return
    hostWorkflows.value=workflowResult.status==='fulfilled'?workflowResult.value:{}
    workflowLoadError.value=workflowResult.status==='rejected'?apiErrorMessage(workflowResult.reason):''
    hosts.value = hostResult.status === 'fulfilled' ? hostResult.value : []
    resourceRevision.value += 1
    hostLoadError.value = hostResult.status === 'rejected' ? apiErrorMessage(hostResult.reason) : ''
    environments.value = environmentResult.status === 'fulfilled' ? environmentResult.value : []
    environmentLoadError.value = environmentResult.status === 'rejected' ? apiErrorMessage(environmentResult.reason) : ''
    clusters.value = clusterResult.status === 'fulfilled' ? clusterResult.value : []
    clusterLoadError.value = clusterResult.status === 'rejected' ? apiErrorMessage(clusterResult.reason) : ''
    if (!canReadGroups.value) selectedGroupKey.value = 'all'
    else if (selectedGroupKey.value !== 'all' && selectedGroupKey.value !== ungroupedGroupKey && !hostGroups.value.some(item => item.id === selectedGroupKey.value)) {
      selectedGroupKey.value = 'all'
    }
    initialized = true
    const routeGroup = typeof route.query.group === 'string' ? hostGroups.value.find(group => group.id === route.query.group) : undefined
    if (routeGroup) { selectedGroupKey.value = routeGroup.id; if (route.query.edit_group === '1' && auth.canAny(['deployment.update'])) editGroup(routeGroup, 'details') }
    if (route.query.create_group === '1' && canReadGroups.value && auth.canAny(['deployment.create'])) createGroup()
    if (!hostLoadError.value) syncRouteState()
    else detailOpen.value = false
    const error = hostLoadError.value || clusterLoadError.value || environmentLoadError.value
    if (error) message.error(error)
  } catch (error) {
    if (mounted && read === inventoryRead && context === hostReadContext()) message.error(apiErrorMessage(error))
  } finally {
    if (mounted && read === inventoryRead) loading.value = false
  }
}

async function refreshStatuses(readResources = false, ids?: string[]) {
  if (!canReadHosts.value || document.hidden || loading.value || statusRefreshing || suspended) return
  statusRefreshing = true
  const read = ++statusRead
  const context = hostReadContext()
  statusController?.abort()
  statusController = new AbortController()
  try {
    const signal = statusController.signal
    const latest = readResources ? await listHosts(signal, ids) : undefined
    const statuses = latest ?? await listHostStatuses(signal, ids)
    if (!mounted || read !== statusRead || context !== hostReadContext() || !canReadHosts.value) return
    const merged = latest ? mergeInventory(hosts.value, latest, ids, (_, row) => row) : mergeHostStatuses(hosts.value, statuses, ids)
    if (!merged) {
      await refresh()
      return
    }
    hosts.value = merged
    syncRouteState()
    statusErrorShown = false
  } catch (error) {
    if (!mounted || read !== statusRead || context !== hostReadContext()) return
    if (!statusErrorShown) message.error(apiErrorMessage(error))
    statusErrorShown = true
  } finally {
    if (mounted && read === statusRead) statusRefreshing = false
  }
}

async function refreshClusterStatuses(ids?: string[]): Promise<void> {
  if (!canReadClusters.value || !mounted || suspended) return
  const read = inventoryRead, context = hostReadContext()
  const current = () => mounted && !suspended && read === inventoryRead && context === hostReadContext() && canReadClusters.value
  try {
    const updates = await listClusterRows<ClusterOption>(inventoryController?.signal, ids)
    if (!current()) return
    const merged = ids ? mergeInventory(clusters.value, updates, ids, (_, row) => row) : updates
    if (!merged) return refreshClusterStatuses()
    clusters.value = merged
    clusterLoadError.value = ''
  } catch (error) {
    if (current()) clusterLoadError.value = apiErrorMessage(error)
  }
}

function connectHostEvents() {
  stopEvents?.()
  // 仅有带宽权限的账号没有主机或集群事件订阅，需单独读取关联目录。
  if (poolAccess.value && !canReadHosts.value && !canReadClusters.value) void refreshBandwidthPools()
  stopEvents = subscribeHostEvents({
    scope: () => hostEventScope.value,
    initial: refresh,
    blocked: () => loading.value || !canReadHosts.value && !canReadClusters.value,
    hosts: refreshStatuses,
    clusters: refreshClusterStatuses,
  })
}

async function refreshFromToolbar() {
  if (loading.value || refreshingInventory.value) return
  refreshingInventory.value = true
  try {
    await refresh()
    if (mounted && !suspended) refreshHostTopologies()
  } finally {
    refreshingInventory.value = false
  }
}

function create() {
  selectedGroupKey.value = 'all'
  editingHost.value = undefined
  drawerOpen.value = true
}

async function hostSaved() {
  await refresh()
}

function hostAddress(host: InfrastructureHost) {
  if (host.is_builtin) return host.address || '本地'
  if (!host.address) return '—'
  const address = host.address.includes(':') ? `[${host.address}]` : host.address
  return `${address}:${host.ssh_port}`
}

function provisionContext() {
  return JSON.stringify([auth.user?.id??'',auth.user?.project_id??'',typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??'',auth.user?.is_superuser??false,[...(auth.user?.permissions??[])].sort(),route.path,route.query.view??'',route.query.cluster??''])
}

function hostReadContext() {
  return JSON.stringify([auth.user?.id, auth.user?.project_id, auth.user?.department_id, auth.user?.is_superuser,
    [...(auth.user?.permissions ?? [])].sort(), typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project')])
}

async function clusterCreated(cluster: Pick<ClusterOption, 'id'>) {
  const context=provisionContext()
  await refresh()
  if (!mounted || drawerOpen.value || context!==provisionContext()) return
  void router.replace({ path: '/hosts', query: { view: 'clusters', cluster: cluster.id } })
}

async function clusterProvisionCompleted(installation: K3sInstallation) {
  const id = installation.cluster_id || installation.cluster?.id
  if (id) await clusterCreated({ id })
  else await refresh()
}

function showK3sUninstall(host: InfrastructureHost) {
  return canUninstallK3s.value && host.mode === 'ssh' && !host.is_builtin
}

function openK3sUninstall(host: InfrastructureHost) {
  const current = hosts.value.find(item => item.id === host.id)
  if (!current || !showK3sUninstall(current) || !current.is_active || hostLoadError.value || !auth.user?.id || auth.user.project_id !== localStorage.getItem('edo.project')) return
  if (current.address !== host.address || current.ssh_username !== host.ssh_username || current.ssh_port !== host.ssh_port) return
  k3sUninstallHostID.value = current.id
  k3sUninstallOpen.value = true
}

function manageCluster(cluster: InfrastructureCluster) {
  if (canManageKubernetes.value) void router.push({ path: '/kubernetes', query: { cluster: cluster.id, view: 'overview' } })
  else void router.push({ path: '/hosts', query: { view: 'clusters', cluster: cluster.id } })
}

function editHostCluster(host: InfrastructureHost) {
  if (clusterLoadError.value || hostLoadError.value || !auth.canAny(['cluster.update']) || !canReadHosts.value) return
  relationHost.value = host
  relationClusterID.value = clusterForHost(host, clusters.value)?.id || ''
  relationError.value = ''
  relationOpen.value = true
}

async function saveHostCluster() {
  const host = relationHost.value
  if (!host || !relationOpen.value || relationSaving.value || clusterLoadError.value || hostLoadError.value || !auth.canAny(['cluster.update']) || !canReadHosts.value) return
  const current = clusterForHost(host, clusters.value)
  const target = clusters.value.find(cluster => cluster.id === relationClusterID.value)
  if (relationClusterID.value && !target) {
    relationError.value = '所选集群已不可用，请刷新后重试'
    message.error(relationError.value)
    return
  }
  if (current?.id === target?.id) {
    relationOpen.value = false
    return
  }
  relationSaving.value = true
  relationError.value = ''
  try {
    if (target) await setClusterHosts(target.id, clusterHostIDs(target, hosts.value, host.id, true))
    else if (current) await setClusterHosts(current.id, clusterHostIDs(current, hosts.value, host.id, false))
    message.success(target ? '集群关联已更新' : '已解除集群关联')
    relationOpen.value = false
    await refresh()
  } catch (error) {
    relationError.value = apiErrorMessage(error)
    message.error(relationError.value)
  } finally {
    relationSaving.value = false
  }
}

function edit(host: InfrastructureHost) {
  editingHost.value = host
  drawerOpen.value = true
}

function openDetails(host: InfrastructureHost) {
  if (useAssignmentList.value || !canReadHosts.value || !hosts.value.some(item => item.id === host.id)) return
  selectedID.value = host.id
  resourceHostID.value = host.id
  detailTab.value = 'info'
  detailOpen.value = true
  const query: LocationQueryRaw = { ...route.query, host: host.id }
  delete query.view
  delete query.node
  void router.replace({ path: route.path, query })
}

function closeDetails() {
  detailOpen.value = false
  detailTab.value = 'info'
  resourceNode.value = 'overview'
  resourceHostID.value = ''
  const query = { ...route.query }
  delete query.host
  delete query.view
  delete query.node
  void router.replace({ path: route.path, query })
}

function remove(host: InfrastructureHost) {
  Modal.confirm({
    title: '删除主机',
    content: `确定删除主机“${host.name}”吗？仍被部署配置引用的主机不能删除。`,
    okText: '删除',
    okType: 'danger',
    cancelText: '取消',
    async onOk() {
      try {
        await client.delete(`/hosts/${host.id}`)
        message.success('主机已删除')
        if (selectedID.value === host.id) closeDetails()
        await refresh()
      } catch (error) {
        message.error(apiErrorMessage(error))
        return Promise.reject(error)
      }
    },
  })
}

async function toggle(host: InfrastructureHost) {
  try {
    await client.patch(`/hosts/${host.id}/status`, { active: !host.is_active })
    message.success(host.is_active ? '主机已停用' : '主机已启用')
    await refresh()
  } catch (error) {
    message.error(apiErrorMessage(error))
  }
}

function openRuntime(host: InfrastructureHost, kind: 'docker' | 'kubernetes') {
  const current = hosts.value.find(item => item.id === host.id)
  if (hostLoadError.value || !current?.is_active || !host.is_active || !canReadResources.value) return
  const capability = capabilityOf(host, kind)
  if (capability?.runtime_id !== capabilityOf(current, kind)?.runtime_id) return
  if (!capability?.runtime_id) {
    message.info(kind === 'docker' ? '该主机尚未建立 Docker 运行时' : '该主机尚未关联 Kubernetes 集群')
    return
  }
  if (kind === 'kubernetes') {
    const cluster = clusters.value.find(item => item.id === capability.runtime_id)
    if (cluster) manageCluster(cluster)
    return
  }
  selectedID.value = host.id
  resourceHostID.value = host.id
  resourceNode.value = `${kind}:${capability.runtime_id}`
  detailTab.value = 'resources'
  detailOpen.value = true
  void router.replace({
    path: '/hosts',
    query: { ...route.query, host: host.id, view: 'resources', node: resourceNode.value },
  })
}

function openStandaloneRuntime(node: string) {
  selectedID.value = ''
  resourceHostID.value = ''
  resourceNode.value = node
  detailTab.value = 'resources'
  detailOpen.value = true
  const query: LocationQueryRaw = { ...route.query, view: 'resources', node }
  delete query.host
  void router.replace({ path: '/hosts', query })
}

function updateResourceNode(node: string) {
  resourceNode.value = node
  const query: LocationQueryRaw = { ...route.query, view: 'resources', node }
  if (resourceHostID.value) query.host = resourceHostID.value
  else delete query.host
  void router.replace({ path: '/hosts', query })
}

function handleHostAction(host: InfrastructureHost, action: string) {
  if (action === 'details') openDetails(host)
  else if (action === 'edit') edit(host)
  else if (action === 'toggle') void toggle(host)
  else if (action === 'delete') remove(host)
  else if (action === 'uninstall-k3s') openK3sUninstall(host)
  else if (action === 'docker' || action === 'kubernetes') openRuntime(host, action)
}

function selectGroup(key: HostGroupKey) {
  selectedGroupKey.value = key
  if (detailOpen.value) closeDetails()
}

function resetGroupForm() {
  editingGroupID.value = ''
  groupMode.value = 'create'
  Object.assign(groupForm, { parent_id: '', name: '', description: '', host_ids: [] })
}

function createGroup(parentID: unknown = '') {
  resetGroupForm()
  groupForm.parent_id = typeof parentID === 'string' ? parentID : ''
  groupDrawerOpen.value = true
}

function editGroup(environment: InfrastructureEnvironment, mode: Exclude<GroupFormMode, 'create'>) {
  editingGroupID.value = environment.id
  groupMode.value = mode
  Object.assign(groupForm, {
    name: environment.name,
    parent_id: environment.parent_id || '',
    description: environment.description || '',
    host_ids: environment.hosts.map(host => host.id),
  })
  groupDrawerOpen.value = true
}

async function saveGroup() {
  if (groupSaving.value) return
  if (groupMode.value !== 'hosts' && !groupForm.name.trim()) {
    message.error('请输入分组名称')
    return
  }
  groupSaving.value = true
  try {
    let response: { data: { environment: InfrastructureEnvironment } }
    if (!editingGroupID.value) {
      response = await client.post<{ environment: InfrastructureEnvironment }>('/environments', {
        name: groupForm.name.trim(),
        parent_id: groupForm.parent_id,
        description: groupForm.description.trim(),
        host_ids: groupForm.host_ids,
      })
    } else if (groupMode.value === 'details') {
      response = await client.patch<{ environment: InfrastructureEnvironment }>(`/environments/${editingGroupID.value}`, {
        name: groupForm.name.trim(),
        parent_id: groupForm.parent_id,
        description: groupForm.description.trim(),
      })
    } else {
      response = await client.put<{ environment: InfrastructureEnvironment }>(`/environments/${editingGroupID.value}/hosts`, {
        host_ids: groupForm.host_ids,
      })
    }
    selectedGroupKey.value = response.data.environment.id
    message.success(editingGroupID.value ? (groupMode.value === 'hosts' ? '分组主机已更新' : '分组信息已更新') : '分组已创建')
    groupDrawerOpen.value = false
    resetGroupForm()
    await refresh()
  } catch (error) {
    message.error(apiErrorMessage(error))
  } finally {
    groupSaving.value = false
  }
}

async function toggleGroup(environment: InfrastructureEnvironment) {
  try {
    await client.patch(`/environments/${environment.id}/status`, { active: !environment.is_active })
    message.success(environment.is_active ? '分组已停用' : '分组已启用')
    await refresh()
  } catch (error) {
    message.error(apiErrorMessage(error))
  }
}

function removeGroup(environment: InfrastructureEnvironment) {
  Modal.confirm({
    title: '删除主机分组',
    content: `确定删除分组“${environment.name}”吗？这不会删除组内主机；仍被部署配置引用的分组不能删除。`,
    okText: '删除',
    okType: 'danger',
    cancelText: '取消',
    async onOk() {
      try {
        await client.delete(`/environments/${environment.id}`)
        if (selectedGroupKey.value === environment.id) selectedGroupKey.value = 'all'
        message.success('分组已删除')
        await refresh()
      } catch (error) {
        message.error(apiErrorMessage(error))
        return Promise.reject(error)
      }
    },
  })
}

function handleGroupAction(environment: InfrastructureEnvironment, action: string) {
  if (action === 'details') editGroup(environment, 'details')
  else if (action === 'hosts') editGroup(environment, 'hosts')
  else if (action === 'toggle') void toggleGroup(environment)
  else if (action === 'delete') removeGroup(environment)
  else if (action === 'child') createGroup(environment.id)
}

function capabilityName(kind: HostCapabilityKind) {
  if (kind === 'ssh') return 'SSH 命令部署'
  if (kind === 'docker') return 'Docker'
  if (kind === 'local_exec') return '直接终端执行'
  return 'Kubernetes'
}

function capabilityDescription(host: InfrastructureHost, kind: HostCapabilityKind) {
  const capability = capabilityOf(host, kind)
  if (!capability) return ''
  if (kind === 'ssh') return capability.status === 'ready' ? '已验证，可执行部署方案脚本' : 'SSH 连接尚未验证'
  if (kind === 'local_exec') return capability.status === 'ready' ? '可在本地执行已保存的部署脚本' : '当前运行方式不支持终端执行'
  if (capability.status === 'unreachable') return '运行时不可达'
  if (capability.status === 'ready') return capability.version || '运行时已连接'
  if (capability.runtime_id) return '正在检查'
  return kind === 'kubernetes' ? '已识别节点，尚未关联集群' : '尚未建立运行时'
}

function formatTime(value?: string) {
  return formatDateTime(value, 'zh-CN')
}

watch(() => route.query.create, value => {
  if (!auth.canAny(['cluster.create'])) return
  if (value === '1') create()
  else if (value === 'kubernetes') clusterCreateOpen.value = true
  else return
  const query = { ...route.query }
  delete query.create
  void router.replace({ path: route.path, query })
}, { immediate: true })
watch(() => [route.query.host, route.query.view, route.query.node], syncRouteState)
watch(hostReadContext, () => {
  resetBandwidth()
  projectHostID.value = ''
  inventoryRead += 1
  statusRead += 1
  inventoryController?.abort()
  statusController?.abort()
  loading.value = false
  statusRefreshing = false
  initialized = false
  hosts.value = []
  hostWorkflows.value={}
  workflowLoadError.value=''
  environments.value = []
  clusters.value = []
  selectedID.value = ''
  resourceHostID.value = ''
  detailOpen.value = false
  relationOpen.value = false
  drawerOpen.value = false
  groupDrawerOpen.value = false
  k3sUninstallOpen.value = false
  k3sUninstallHostID.value = ''
  if (mounted && !suspended) {
    if (stopEvents) connectHostEvents()
    else void refresh()
  }
})

onMounted(connectHostEvents)
onDeactivated(() => { suspended = true; resetBandwidth(); stopEvents?.(); stopEvents = undefined })
onActivated(() => { if (suspended) { suspended = false; connectHostEvents() } })

onBeforeUnmount(() => {
  mounted = false
  resetBandwidth()
  inventoryRead += 1
  statusRead += 1
  inventoryController?.abort()
  statusController?.abort()
  stopEvents?.()
})
</script>

<template>
  <section class="host-page">
    <ClusterInventory v-if="activeWorkspace === 'clusters'" ref="clusterInventory" :clusters="clusters" :hosts="hosts" :loading="loading" :refreshing="refreshingInventory" :error="clusterLoadError" :host-error="hostLoadError" @refresh="manual => manual ? refreshFromToolbar() : refresh()" @provision="clusterProvisionOpen = true" />

    <div v-else class="host-workspace" :class="{ 'scope-workspace': canReadGroups && !useAssignmentList }">
      <aside v-if="canReadGroups && !useAssignmentList" class="host-group-tree scope-sidebar" aria-label="主机组">
        <header class="scope-heading">
          <h3>主机组</h3>
          <button type="button" class="scope-toggle" :aria-expanded="groupsOpen" aria-controls="host-group-options" @click="groupsOpen = !groupsOpen">
            <span class="edo-meta"><span :title="selectedGroupTitle">{{ selectedGroupTitle }}</span></span>
            <ChevronDown aria-hidden="true" :size="14" :class="{ expanded: groupsOpen }" />
          </button>
          <a-button data-kit-id="host-group-create" v-if="auth.canAny(['deployment.create'])" class="group-create" type="text" size="small" aria-label="新建主机组" @click="createGroup()"><Plus :size="15" /></a-button>
        </header>
        <div id="host-group-options" class="scope-options" :class="{ 'is-open': groupsOpen }">
          <a-input v-model:value="groupQuery" allow-clear placeholder="搜索主机组" aria-label="搜索主机组">
            <template #prefix><Search aria-hidden="true" :size="14" /></template>
          </a-input>
          <div class="scope-scroll">
            <button type="button" class="all-hosts" :class="{ active: selectedGroupKey === 'all' }" :aria-pressed="selectedGroupKey === 'all'" @click="selectGroup('all')">
              <span class="host-group-icon"><Server :size="15" aria-hidden="true" /></span>
              <span class="host-group-name">全部主机</span>
              <span class="host-group-count">{{ hostLoadError ? '—' : hosts.length }}</span>
            </button>
            <a-alert v-if="environmentLoadError" type="error" message="主机组加载失败" />
            <a-tree v-else block-node :show-line="false" :tree-data="groupTree" :selected-keys="[selectedGroupKey]" :expanded-keys="expandedGroups" :auto-expand-parent="false" @select="selectGroupNode" @expand="expandedGroupKeys = $event.map(String)">
              <template #title="{ key, title, children }">
                <span class="host-group-node">
                  <span v-if="!children?.length" class="host-group-icon"><Folder :size="15" aria-hidden="true" /></span>
                  <span class="host-group-name" :title="title">{{ title }}</span>
                  <small v-if="key === ungroupedGroupKey" class="host-group-count">{{ hostLoadError ? '—' : ungroupedHostCount }}</small>
                  <a-button v-if="key !== ungroupedGroupKey && auth.canAny(['deployment.create'])" type="text" size="small" :aria-label="`为${title}添加下级主机组`" @click.stop="createGroup(String(key))"><Plus :size="13" /></a-button>
                  <a-dropdown v-if="key !== ungroupedGroupKey && auth.canAny(['deployment.update', 'deployment.delete'])" :trigger="['click']"><a-button type="text" size="small" :aria-label="`${title}主机组操作`" @click.stop><MoreHorizontal :size="14"/></a-button><template #overlay><a-menu @click="groupByID(String(key)) && handleGroupAction(groupByID(String(key))!, String($event.key))"><a-menu-item v-if="auth.canAny(['deployment.update'])" key="details">编辑信息</a-menu-item><a-menu-item v-if="auth.canAny(['deployment.update'])" key="hosts">调整主机</a-menu-item><a-menu-item v-if="auth.canAny(['deployment.delete'])" key="delete" danger>删除主机组</a-menu-item></a-menu></template></a-dropdown>
                </span>
              </template>
            </a-tree>
            <p v-if="!loading && !environmentLoadError && !groupTree.length">{{ groupQuery ? '没有匹配的主机组' : '暂无主机组' }}</p>
          </div>
        </div>
      </aside>
      <main class="host-table-panel vben-card">
        <a-alert v-if="!useAssignmentList && (hostLoadError || environmentLoadError || clusterLoadError)" class="inventory-error" type="error" show-icon :message="hostLoadError ? '主机列表加载失败' : clusterLoadError ? '集群关联加载失败' : '主机分组加载失败'" :description="hostLoadError || clusterLoadError || environmentLoadError"><template #action><a-button size="small" @click="refresh">重试</a-button></template></a-alert>
        <header class="table-toolbar">
          <div v-if="useAssignmentList" class="table-toolbar-copy">
            <strong>{{ t('hostBandwidth.assignmentList') }}</strong>
            <small>{{ t('hostBandwidth.hostsCount', { count: filteredAssignmentHosts.length }) }}</small>
          </div>
          <div v-else class="table-toolbar-copy">
            <strong>{{ selectedGroupTitle }}</strong>
            <small>显示 {{ filteredHosts.length }} / {{ hosts.length }} 台主机</small>
          </div>
          <div v-if="useAssignmentList" class="table-filters">
            <a-input v-model:value="assignmentSearch" allow-clear :placeholder="t('hostBandwidth.search')" class="host-search" :aria-label="t('hostBandwidth.search')">
              <template #prefix><Search :size="15" /></template>
            </a-input>
          </div>
          <div v-else class="table-filters">
            <a-dropdown v-if="selectedGroup && auth.canAny(['deployment.update', 'deployment.delete'])" :trigger="['click']"><a-button size="small">分组操作<MoreHorizontal :size="14" /></a-button><template #overlay><a-menu @click="handleGroupAction(selectedGroup!, String($event.key))"><a-menu-item v-if="auth.canAny(['deployment.update'])" key="details">编辑信息</a-menu-item><a-menu-item v-if="auth.canAny(['deployment.update'])" key="hosts">调整主机</a-menu-item><a-menu-item v-if="auth.canAny(['deployment.update'])" key="toggle">{{ selectedGroup.is_active ? '停用分组' : '启用分组' }}</a-menu-item><a-menu-item v-if="auth.canAny(['deployment.delete'])" key="delete" danger>删除分组</a-menu-item></a-menu></template></a-dropdown>
            <a-input v-model:value="searchQuery" allow-clear placeholder="搜索名称、地址、分组或集群" class="host-search" aria-label="搜索主机" data-kit-id="host-search">
              <template #prefix><Search :size="15" /></template>
            </a-input>
            <a-segmented
              v-model:value="statusFilter"
              :options="[
                { label: '全部', value: 'all' },
                { label: '正常', value: 'ready' },
                { label: '待检查', value: 'warning' },
                { label: '停用', value: 'inactive' },
              ]"
            />
          </div>
          <div class="table-actions">
            <a-button v-if="useAssignmentList && canReadHosts" :disabled="bandwidthBusy" @click="clearAssignment">{{ t('hostBandwidth.backToHosts') }}</a-button>
            <a-button v-if="useAssignmentList" :disabled="!poolAccess || bandwidthBusy" :loading="bandwidthPoolLoading" @click="refreshBandwidthPools"><RefreshCw :size="15" />{{ t('hostBandwidth.refresh') }}</a-button>
            <a-button v-else :disabled="loading" :class="{ 'is-busy': refreshingInventory }" :aria-busy="refreshingInventory" @click="refreshFromToolbar"><RefreshCw :size="15" aria-hidden="true" />刷新</a-button>
            <a-button v-if="canManageBandwidth" data-kit-id="host-bandwidth" :disabled="!poolAccess || bandwidthBusy" @click="openBandwidthManager()">
              <Gauge :size="15" aria-hidden="true" />{{ t('hostBandwidth.title') }}
            </a-button>
            <a-button data-kit-id="host-create" v-if="!useAssignmentList && auth.canAny(['cluster.create'])" type="primary" @click="create"><Plus :size="15" />添加主机</a-button>
          </div>
        </header>

        <a-alert v-if="canManageBandwidth && bandwidthPoolError" class="inventory-error" type="warning" show-icon
          :message="t('hostBandwidth.loadPoolsFailed')" :description="bandwidthPoolError">
          <template #action><a-button size="small" :loading="bandwidthPoolLoading" @click="refreshBandwidthPools">{{ t('hostBandwidth.retry') }}</a-button></template>
        </a-alert>
        <div v-if="canManageBandwidth && (checkedHostIDs.length || assignmentTarget)" data-kit-id="host-bandwidth-assign" class="bandwidth-assignment">
          <strong aria-live="polite">{{ t('hostBandwidth.selectedCount', { count: checkedHostIDs.length }) }}</strong>
          <a-button type="link" size="small" :disabled="selectionLocked || !filteredEligibleIDs.length" @click="selectFilteredHosts">
            {{ t('hostBandwidth.selectFiltered', { count: filteredEligibleIDs.length }) }}
          </a-button>
          <a-button v-if="checkedHostIDs.length" type="text" size="small" :disabled="bandwidthBusy" @click="checkedHostIDs = []">
            {{ t('hostBandwidth.clearSelection') }}
          </a-button>
          <a-button v-else type="text" size="small" :disabled="bandwidthBusy" @click="clearAssignment">
            {{ t('hostBandwidth.cancelAssignment') }}
          </a-button>
          <template v-if="idlePools.length">
            <a-select v-model:value="assignmentTarget" class="assignment-target" :disabled="selectionLocked" show-search option-filter-prop="label"
              :placeholder="t('hostBandwidth.assignTo')" :aria-label="t('hostBandwidth.assignTo')"
              :options="idlePools.map(pool => ({ value: pool.id, label: pool.name + ' (' + pool.total_mbps + ' Mbps)' }))" />
            <a-button type="primary" :loading="bandwidthBusy" :disabled="selectionLocked || !currentTarget || !checkedHostIDs.length || poolFull" @click="assignBandwidth">
              {{ t('hostBandwidth.assignSelected', { count: checkedHostIDs.length }) }}
            </a-button>
            <small :class="{ 'assignment-warning': poolFull }">{{ t(poolFull ? 'hostBandwidth.poolLimitExceeded' : 'hostBandwidth.assignmentNote') }}</small>
          </template>
          <span v-else-if="bandwidthReady && !bandwidthPoolLoading">{{ t(bandwidthPools.length ? 'hostBandwidth.noIdlePool' : 'hostBandwidth.createFirst') }}</span>
        </div>
        <div data-kit-id="host-bandwidth-hosts">
        <template v-if="useAssignmentList">
          <a-table class="host-table resource-list-table assignment-hosts" row-key="id" table-layout="fixed" size="middle"
            :columns="assignmentColumns" :data-source="pagedAssignmentHosts" :pagination="false" :row-selection="hostRowSelection" :scroll="{ x: 520 }">
            <template #bodyCell="{ column, record }: { column: { key: string }, record: BandwidthHost }">
              <div v-if="column.key === 'host'" class="two-line-cell">
                <strong>{{ record.name }}</strong><small>{{ t('hostBandwidth.transport.' + record.transport) }}</small>
              </div>
              <span v-else-if="column.key === 'address'">{{ record.address || '—' }}</span>
              <span v-else>{{ poolByHost.get(record.id)?.name || t(record.primary_id ? 'hostBandwidth.occupied' : 'hostBandwidth.unassigned') }}</span>
            </template>
          </a-table>
          <EdoPagination :current="assignmentPage.current" :page-size="assignmentPage.pageSize" :total="filteredAssignmentHosts.length"
            @change="(current, pageSize) => changeAssignmentPage({ current, pageSize })" />
        </template>
        <a-table v-else
          :columns="hostColumns"
          :row-selection="hostRowSelection"
          :data-source="pagedHosts"
          :pagination="false"
          :scroll="{ x: canManageBandwidth ? 1488 : 1304 }"
          table-layout="fixed"
          row-key="id"
          size="middle"
          class="host-table resource-list-table"
        >
          <template #bodyCell="{ column, record }: { column: { key: string }, record: InfrastructureHost }">
            <template v-if="column.key === 'name'">
              <div class="host-identity">
                <span class="host-icon" :class="{ inactive: !record.is_active }"><Server :size="18" /></span>
                <div class="host-identity-copy">
                  <div class="host-name-line">
                    <button type="button" class="host-name" :title="record.name" @click="openDetails(record)"><strong>{{ record.name }}</strong></button>
                    <HostRuntimeDot :host="record" :name="record.name" interactive />
                  </div>
                  <small class="edo-meta">
                    <span class="edo-tag">{{ record.is_builtin ? '本地' : 'SSH' }}</span>
                    <span v-if="record.architecture">{{ record.architecture.toUpperCase() }}</span>
                  </small>
                </div>
              </div>
            </template>
            <template v-else-if="column.key === 'connection'">
              <div class="two-line-cell">
                <strong>{{ hostAddress(record) }}</strong>
                <small>{{ record.is_builtin ? '当前 EDO 运行环境' : `SSH 用户：${record.ssh_username}` }}</small>
              </div>
            </template>
            <template v-else-if="column.key === 'bandwidth'">
              <button v-if="poolByHost.has(record.id)" type="button" class="bandwidth-link"
                :title="poolByHost.get(record.id)?.name" :disabled="bandwidthBusy"
                @click="openBandwidthManager(poolByHost.get(record.id)?.id)">{{ poolByHost.get(record.id)?.name }}</button>
              <span v-else class="muted-text">{{ bandwidthReady ? t('hostBandwidth.unassigned') : '—' }}</span>
            </template>
            <template v-else-if="column.key === 'resources'">
              <HostResourceSummary :host="record" :revision="resourceRevision" compact />
            </template>
            <template v-else-if="column.key === 'groups'">
              <span v-if="!canReadGroups" class="muted-text">无主机组查看权限</span>
              <a-popover v-else-if="groupNamesOf(record).length" :trigger="['hover','focus','click']">
                <template #content><div class="host-group-popover"><a-tag v-for="name in groupNamesOf(record)" :key="name">{{ name }}</a-tag></div></template>
                <button type="button" class="group-tags" :aria-label="`所属分组：${groupNamesOf(record).join('、')}`"><a-tag>{{ groupNamesOf(record)[0] }}</a-tag><span v-if="groupNamesOf(record).length>1" class="muted-text">+{{ groupNamesOf(record).length-1 }}</span></button>
              </a-popover>
              <span v-else class="muted-text">—</span>
            </template>
            <template v-else-if="column.key === 'capabilities'">
              <div v-if="record.capabilities.length" class="capability-icons">
                <template v-for="capability in record.capabilities" :key="capability.kind">
                  <button v-if="capability.kind === 'docker'" type="button" class="capability-shortcut" :class="capability.status" :disabled="!canReadResources || !record.is_active || !capability.runtime_id || Boolean(hostLoadError)" :aria-label="`查看 ${record.name} 的 Docker 容器`" :title="`Docker：${capabilityDescription(record, capability.kind)}`" @click="openRuntime(record, 'docker')"><RuntimeBrandIcon kind="docker" /></button>
                  <template v-else-if="capability.kind === (record.mode === 'local' ? 'local_exec' : 'ssh')"><button type="button" class="capability-shortcut host-terminal-shortcut" :class="capability.status" :disabled="!auth.canAny(['host.terminal.open']) || !hostSupportsTerminal(record) || Boolean(hostLoadError)" :aria-label="`打开 ${record.name} 的主机终端`" :title="auth.canAny(['host.terminal.open']) ? `主机终端：${record.name}` : '没有打开主机终端的权限'" @click="openHostTerminal(record)"><RuntimeBrandIcon :kind="capability.kind" /></button><SessionPopoutLink kind="terminal" :path="`/api/v1/terminals/hosts/${encodeURIComponent(record.id)}/ws`" :title="`主机终端：${record.name}`" :disabled="!auth.canAny(['host.terminal.open']) || !hostSupportsTerminal(record) || Boolean(hostLoadError)" /></template>
                  <span v-else :class="capability.status" :title="`${capabilityName(capability.kind)}：${capabilityDescription(record, capability.kind)}`"><RuntimeBrandIcon :kind="capability.kind" /></span>
                </template>
              </div>
              <span v-else class="muted-text">未配置</span>
            </template>
            <template v-else-if="column.key === 'architecture'">{{ record.architecture ? record.architecture.toUpperCase() : '—' }}</template>
            <template v-else-if="column.key === 'workflows'">
              <span v-if="!canReadWorkflows" class="muted-text">无流水线查看权限</span>
              <a-tooltip v-else-if="workflowLoadError" :title="workflowLoadError"><span class="muted-text">关联读取失败</span></a-tooltip>
              <div v-else-if="hostWorkflows[record.id]?.length" class="host-workflows">
                <router-link v-for="flow in hostWorkflows[record.id].slice(0,1)" :key="flow.id" :to="workflowLink(flow)" :title="`${flow.application_name} / ${flow.name}${flow.is_active?'':'（已停用）'}`">{{flow.application_name}} / {{flow.name}}</router-link>
                <a-popover v-if="hostWorkflows[record.id].length>1" :trigger="['click']" title="关联流水线"><template #content><div class="host-workflow-popover"><router-link v-for="flow in hostWorkflows[record.id]" :key="flow.id" :to="workflowLink(flow)">{{flow.application_name}} / {{flow.name}}{{flow.is_active?'':'（已停用）'}}</router-link></div></template><a-button type="link" size="small">共 {{hostWorkflows[record.id].length}} 条流水线</a-button></a-popover>
              </div>
              <span v-else class="muted-text">—</span>
            </template>
            <template v-else-if="column.key === 'cluster'">
              <span v-if="clusterLoadError" class="muted-text">读取失败</span>
              <div v-else-if="clusterForHost(record, clusters)" class="host-cluster-cell"><button type="button" class="host-cluster-link" @click="manageCluster(clusterForHost(record, clusters)!)"><RuntimeBrandIcon kind="kubernetes" /><span>{{ clusterForHost(record, clusters)?.name }}</span><ArrowUpRight :size="12" /></button><KubeHostRoleBadge :cluster="clusterForHost(record, clusters)!.id" :host="record.id" /></div>
              <span v-else class="muted-text">—</span>
            </template>
            <template v-else-if="column.key === 'updated_at'">{{ formatTime(record.updated_at) }}</template>
            <template v-else-if="column.key === 'actions'">
              <ResourceRowActions :more="auth.canAny(['cluster.update', 'cluster.delete']) || showK3sUninstall(record)">
                <a-button type="link" size="small" @click="openDetails(record)">详情</a-button>
                <template #more>
                      <a-menu-item v-if="auth.canAny(['cluster.update'])" @click="handleHostAction(record, 'edit')">编辑主机</a-menu-item>
                      <a-menu-item v-if="canAssignProjects" :disabled="!record.is_active || Boolean(hostLoadError)" @click="projectHostID = record.id">{{ t('projectInfrastructureAuthorization.authorizeProjects') }}</a-menu-item>
                      <a-menu-item v-if="auth.canAny(['cluster.update']) && !record.is_builtin" :disabled="Boolean(clusterLoadError || hostLoadError)" @click="editHostCluster(record)">关联集群</a-menu-item>
                      <a-menu-item v-if="auth.canAny(['cluster.update']) && !record.is_builtin" @click="handleHostAction(record, 'toggle')">{{ record.is_active ? '停用主机' : '启用主机' }}</a-menu-item>
                      <a-menu-item v-if="showK3sUninstall(record)" :disabled="!record.is_active || Boolean(hostLoadError)" @click="openK3sUninstall(record)" danger>卸载 K3s</a-menu-item>
                      <a-menu-divider v-if="auth.canAny(['cluster.delete']) && !record.is_builtin" />
                      <a-menu-item v-if="auth.canAny(['cluster.delete']) && !record.is_builtin" @click="handleHostAction(record, 'delete')" danger>删除主机</a-menu-item>
                </template>
              </ResourceRowActions>
            </template>
          </template>
          <template #emptyText><a-empty :description="hostLoadError ? '主机列表加载失败' : loading ? '正在读取主机' : '当前筛选条件下没有主机'" /></template>
        </a-table>
        <EdoPagination v-if="!useAssignmentList" :current="hostPagination.current" :page-size="hostPagination.pageSize" :total="filteredHosts.length"
          @change="(current, pageSize) => changeHostPage({ current, pageSize })" />
        </div>
      </main>
    </div>

    <ResourceDetailDrawer :open="detailVisible" class="host-detail-drawer" :title="selected ? selected.name : '运行资源'" :width="detailTab === 'resources' ? 'min(1440px, 96vw)' : 'min(960px, 94vw)'" @close="closeDetails">
      <template v-if="selected && detailTab === 'info'" #actions>
        <a-space>
          <a-button v-if="auth.canAny(['cluster.update'])" @click="edit(selected)"><Pencil :size="14" />编辑</a-button>
          <a-button
            v-if="auth.canAny(['cluster.delete']) && selected.is_builtin"
            danger
            disabled
            title="内置本地主机不能删除，可按需关闭它的主机能力"
          ><Trash2 :size="14" />删除</a-button>
          <a-dropdown v-if="!selected.is_builtin && (auth.canAny(['cluster.update', 'cluster.delete']) || showK3sUninstall(selected))" placement="bottomRight">
            <a-button>更多<MoreHorizontal :size="14" /></a-button>
            <template #overlay>
              <a-menu @click="handleHostAction(selected, String($event.key))">
                <a-menu-item v-if="auth.canAny(['cluster.update'])" key="toggle">{{ selected.is_active ? '停用主机' : '启用主机' }}</a-menu-item>
                <a-menu-item v-if="showK3sUninstall(selected)" key="uninstall-k3s" :disabled="!selected.is_active || Boolean(hostLoadError)" danger>卸载 K3s</a-menu-item>
                <a-menu-divider v-if="auth.canAny(['cluster.delete'])" />
                <a-menu-item v-if="auth.canAny(['cluster.delete'])" key="delete" danger>删除主机</a-menu-item>
              </a-menu>
            </template>
          </a-dropdown>
        </a-space>
      </template>

      <template v-if="detailVisible && detailTab === 'info' && selected">
        <section class="resource-detail-section">
          <h4>{{ t('resourceList.basic') }}</h4>
          <dl class="resource-facts">
            <div class="resource-facts-wide"><dt>系统资源</dt><dd><HostResourceSummary :host="selected" :revision="resourceRevision" /></dd></div>
            <div><dt>连接地址</dt><dd>{{ hostAddress(selected) }}</dd></div>
            <div v-if="!selected.is_builtin"><dt>SSH 用户</dt><dd>{{ selected.ssh_username || '—' }}</dd></div>
            <div><dt>认证方式</dt><dd>{{ selected.is_builtin ? '本地连接' : selected.ssh_auth_type === 'password' ? 'SSH 密码' : 'SSH 私钥' }}</dd></div>
            <div><dt>主机架构</dt><dd>{{ selected.architecture ? selected.architecture.toUpperCase() : '尚未检测' }}</dd></div>
            <div><dt>{{ t('resourceList.updated') }}</dt><dd>{{ formatTime(selected.updated_at) }}</dd></div>
            <div><dt>所属主机组</dt><dd>{{ selectedEnvironmentSummary }}</dd></div>
            <div v-if="!selected.is_builtin" class="resource-facts-wide"><dt>主机指纹</dt><dd>{{ selected.ssh_host_key_fingerprint || '—' }}</dd></div>
          </dl>
        </section>

        <section class="capability-section resource-detail-section">
          <header><h4>{{ selected.is_builtin ? '本地主机能力' : '主机能力' }}</h4></header>
          <div class="capability-cards">
            <article v-for="capability in selected.capabilities.filter(item => item.kind !== 'kubernetes')" :key="capability.kind">
              <span class="runtime-logo" :class="capability.kind"><RuntimeBrandIcon :kind="capability.kind" /></span>
              <div><strong>{{ capabilityName(capability.kind) }}</strong><small>{{ capabilityDescription(selected, capability.kind) }}</small></div>
              <component :is="capability.status === 'ready' ? CheckCircle2 : CircleOff" class="capability-state" :class="[capability.status, { unavailable: capability.status === 'unreachable' }]" />
              <a-button v-if="auth.canAny(['cluster.read']) && (capability.kind === 'docker' || capability.kind === 'kubernetes')" size="small" :disabled="!capability.runtime_id" @click="openRuntime(selected, capability.kind)">查看资源</a-button>
            </article>
            <a-empty v-if="!selected.capabilities.some(item => item.kind !== 'kubernetes')" description="未配置主机能力" />
          </div>
        </section>
        <section v-if="!selected.is_builtin && canReadClusters" class="resource-detail-section host-cluster-section">
          <header><h4>关联集群</h4><a-button v-if="auth.canAny(['cluster.update'])" size="small" :disabled="Boolean(clusterLoadError || hostLoadError)" @click="editHostCluster(selected)"><Link2 :size="14" />{{ selectedCluster ? '更改关联集群' : '关联集群' }}</a-button></header>
          <a-alert v-if="clusterLoadError" type="error" message="集群关联加载失败" :description="clusterLoadError" />
          <button v-else-if="selectedCluster" type="button" class="associated-cluster" @click="manageCluster(selectedCluster)"><span class="runtime-logo kubernetes"><RuntimeBrandIcon kind="kubernetes" /></span><span><strong>{{ selectedCluster.name }}</strong><small>{{ selectedCluster.api_server }}</small><KubeHostRoleBadge :cluster="selectedCluster.id" :host="selected.id" /></span><a-tag :color="selectedCluster.is_active ? 'success' : undefined">{{ selectedCluster.is_active ? '已启用' : '已停用' }}</a-tag><ArrowUpRight :size="16" /></button>
          <p v-else class="muted-text association-empty">未关联集群</p>
        </section>
      </template>
      <template v-else-if="detailTab === 'resources' && resourcePanelMounted">
        <RuntimeResourcePanel
          v-if="detailVisible"
          :hosts="hosts"
          :host-id="resourceHostID"
          :node="resourceNode"
          @update:node="updateResourceNode"
        />
      </template>
    </ResourceDetailDrawer>

    <a-drawer v-model:open="groupDrawerOpen" :title="groupTitle" width="min(620px, 100vw)">
      <a-form layout="vertical">
        <a-form-item v-if="groupMode !== 'hosts'" label="主机组名称" required :extra="'名称全局唯一'">
          <a-input v-model:value="groupForm.name" :maxlength="128" placeholder="例如：上海测试、海外生产" />
        </a-form-item>
        <a-form-item v-if="groupMode !== 'hosts'" label="上级主机组"><a-select v-model:value="groupForm.parent_id" show-search option-filter-prop="label" :options="parentGroupOptions" :disabled="groupSaving" /></a-form-item>
        <a-form-item v-if="groupMode !== 'hosts'" label="分组说明">
          <a-textarea v-model:value="groupForm.description" :rows="3" :maxlength="500" placeholder="说明该分组的用途、区域或约束" />
        </a-form-item>
        <a-form-item v-if="groupMode !== 'details'" label="组内主机（可多选）">
          <a-select v-model:value="groupForm.host_ids" mode="multiple" allow-clear placeholder="选择一个或多个主机" :options="groupHostOptions">
            <template #option="{ label, location, capabilities, isActive }">
              <span class="host-option"><strong>{{ label }}<em v-if="!isActive">已停用</em></strong><small>位置：{{ location }}；能力：{{ capabilities }}</small></span>
            </template>
          </a-select>
          <div class="field-hint">一台主机可加入多个分组；移除正被部署引用或正在发布的主机时，服务端会拒绝操作。</div>
        </a-form-item>
      </a-form>
      <template #footer>
        <div class="drawer-actions"><a-button @click="groupDrawerOpen = false">取消</a-button><a-button type="primary" :loading="groupSaving" @click="saveGroup">保存</a-button></div>
      </template>
    </a-drawer>

    <HostBandwidthDrawer v-if="bandwidthOpen && canManageBandwidth" :pool-id="bandwidthPoolID" :disabled="auth.authorizationState !== 'ready'"
      @assign="startAssignment" @changed="refreshBandwidthPools" @close="bandwidthOpen = false" />
    <HostProjectsModal v-if="projectHost?.is_active && canAssignProjects" :key="projectHost.id" :host="projectHost"
      :disabled="auth.authorizationState !== 'ready' || Boolean(hostLoadError)" @close="projectHostID = ''" />
    <HostDrawer v-model:open="drawerOpen" :host="editingHost" :clusters="clusters"
      :can-test="auth.authorizationState === 'ready' && auth.canAny(['cluster.execute'])" @saved="hostSaved" />
    <KubernetesClusterDrawer v-model:open="clusterCreateOpen" :hosts="hosts" :clusters="clusters" :can-associate="auth.canAny(['cluster.update']) && canReadHosts && !hostLoadError && !clusterLoadError" :can-test="auth.canAny(['cluster.execute'])" @created="clusterCreated" />
    <K3sProvisionDrawer v-model:open="clusterProvisionOpen" :hosts="hosts" @completed="clusterProvisionCompleted" />
    <K3sUninstallDrawer v-model:open="k3sUninstallOpen" :host="k3sUninstallHost" @completed="refresh" />

    <a-drawer :open="relationOpen" :title="relationHost && clusterForHost(relationHost, clusters) ? '更改关联集群' : '关联集群'" width="min(520px, 100vw)" :closable="!relationSaving" :mask-closable="!relationSaving" :keyboard="!relationSaving" @close="!relationSaving && (relationOpen = false)">
      <div v-if="relationHost" class="host-association-summary"><Server :size="20" /><div><strong>{{ relationHost.name }}</strong><small>{{ relationHost.address }}</small></div></div>
      <a-form layout="vertical"><a-form-item label="Kubernetes 集群"><a-select v-model:value="relationClusterID" :disabled="relationSaving" :options="[{ value: '', label: '不关联集群' }, ...clusters.map(cluster => ({ value: cluster.id, label: `${cluster.name}${cluster.is_active ? '' : '（已停用）'}` }))]" /></a-form-item></a-form>
      <p class="field-hint">保存时核对主机与集群节点信息，不匹配无法关联。解除关联不改变集群节点和资源。</p>
      <a-alert v-if="relationHost && clusterForHost(relationHost, clusters) && relationClusterID && relationClusterID !== clusterForHost(relationHost, clusters)?.id" type="warning" show-icon :message="`保存后，EDO 中的关联将从“${clusterForHost(relationHost, clusters)?.name}”更改为所选集群。`" />
      <a-alert v-if="relationError" type="error" show-icon :message="relationError" />
      <template #footer><div class="drawer-actions"><a-button :disabled="relationSaving" @click="relationOpen = false">取消</a-button><a-button type="primary" :loading="relationSaving" @click="saveHostCluster">{{ relationClusterID ? '校验并保存' : '解除关联' }}</a-button></div></template>
    </a-drawer>
  </section>
</template>

<style scoped>
.host-workflows{display:grid;gap:4px;min-width:0}.host-workflows>a{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.host-workflows>.ant-btn{padding:0;width:fit-content;height:auto}.host-workflow-popover{display:grid;gap:8px;max-width:min(420px,80vw);max-height:280px;overflow:auto;overflow-wrap:anywhere}
.inventory-error{margin:14px}
.host-cluster-link{display:inline-flex;align-items:center;gap:6px;max-width:100%;padding:0;border:0;background:transparent;color:var(--edo-primary);font-size:12px;cursor:pointer;text-align:left}.host-cluster-link :deep(svg){width:15px;height:15px;flex:none}.host-cluster-link:hover{text-decoration:underline}.associated-cluster{display:flex;align-items:center;gap:12px;width:100%;padding:12px 0;border:0;background:transparent;color:var(--edo-text);cursor:pointer;text-align:left}.associated-cluster>span:nth-child(2){flex:1;min-width:0}.associated-cluster strong,.associated-cluster small{display:block}.associated-cluster small{margin-top:4px;color:var(--edo-muted);font-size:12px;overflow-wrap:anywhere}.associated-cluster:hover strong{color:var(--edo-primary)}.association-empty{margin:0;padding:10px 0}.host-association-summary{display:flex;align-items:center;gap:12px;margin-bottom:24px;padding-bottom:18px;border-bottom:1px solid var(--edo-border)}.host-association-summary strong,.host-association-summary small{display:block}.host-association-summary small{margin-top:4px;color:var(--edo-muted);font-size:12px}.drawer-actions{display:flex;justify-content:flex-end;gap:8px}
.host-table-panel{min-width:0;overflow:hidden}
.assignment-hosts :deep(td) { overflow-wrap: anywhere; }
.bandwidth-assignment { display: flex; align-items: center; gap: 6px 10px; flex-wrap: wrap; padding: 9px 14px; border-bottom: 1px solid var(--edo-border); background: var(--edo-primary-soft); font-size: 13px; }
.bandwidth-assignment .assignment-target { width: 230px; min-width: 0; max-width: 100%; margin-left: auto; }
.bandwidth-assignment small { flex-basis: 100%; color: var(--edo-muted); font-size: 12px; }
.bandwidth-assignment .assignment-warning { color: var(--edo-danger, #cf3a45); }
.bandwidth-link { display: block; width: 100%; min-width: 0; padding: 0; border: none; background: transparent; color: var(--host-link); font: inherit; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-align: left; cursor: pointer; }
.bandwidth-link:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 1px; }
@media (max-width: 640px) {
  .bandwidth-assignment .assignment-target { width: 100%; }
  .bandwidth-assignment .ant-btn-primary { width: 100%; }
}
.table-toolbar{display:grid;min-height:64px;align-items:center;grid-template-columns:auto minmax(360px,1fr) auto;gap:14px;padding:10px 14px;border-bottom:1px solid var(--edo-border)}.table-toolbar-copy strong,.table-toolbar-copy small{display:block;white-space:nowrap}.table-toolbar-copy small{margin-top:2px;color:var(--edo-muted);font-size:11px}.table-filters{display:flex;min-width:0;align-items:center;justify-content:center;gap:10px}.host-search{max-width:320px}.table-actions{display:flex;align-items:center;gap:8px}.host-table :deep(.ant-table-thead>tr>th){font-size:12px}.host-table :deep(.ant-table-cell){vertical-align:middle}.host-name{display:flex;min-width:0;align-items:center;gap:10px;padding:0;border:0;color:var(--edo-text);background:transparent;cursor:pointer;text-align:left}.host-name:hover strong{color:var(--edo-primary)}.host-name strong,.two-line-cell strong,.two-line-cell small{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.two-line-cell small{margin-top:2px;color:var(--edo-muted);font-size:11px}.host-icon{display:grid;width:36px;height:36px;flex:0 0 36px;place-items:center;border-radius:10px;color:var(--edo-primary);background:var(--edo-primary-soft)}.host-icon.inactive{color:var(--edo-muted);background:var(--edo-surface-soft)}.group-tags{display:flex;overflow:hidden;flex-wrap:wrap;gap:4px}.group-tags :deep(.ant-tag){max-width:120px;overflow:hidden;margin:0;text-overflow:ellipsis}.muted-text{color:var(--edo-muted)}.capability-icons{display:flex;align-items:center;gap:6px}.capability-icons>span{position:relative;display:grid;width:27px;height:27px;place-items:center;border-radius:8px;color:var(--edo-muted);background:var(--edo-surface-soft)}.capability-icons>span.ready{color:var(--edo-primary)}.capability-icons>span.unreachable{color:#ef5656}.capability-icons>span::after{position:absolute;right:1px;bottom:1px;width:6px;height:6px;border:1px solid var(--edo-surface);border-radius:50%;background:#d99b25;content:''}.capability-icons>span.ready::after{background:#28b66e}.capability-icons>span.unreachable::after{background:#ef5656}.capability-icons :deep(svg){width:16px;height:16px}.drawer-title{display:flex;align-items:center;gap:9px}.detail-summary{padding:0 2px 16px}.detail-summary span,.detail-summary p{color:var(--edo-muted)}.detail-summary p{margin:4px 0 0}.host-facts{display:grid;grid-template-columns:1fr 1fr;gap:12px}.host-facts>div{min-width:0;padding:14px 16px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface-soft)}.host-facts small,.host-facts strong{display:block}.host-facts small{margin-bottom:5px;color:var(--edo-muted)}.host-facts .fingerprint{grid-column:1/-1}.host-facts code{overflow-wrap:anywhere;color:var(--edo-muted)}.capability-section{margin-top:28px}.capability-section>header h4,.capability-section>header p{margin:0}.capability-section>header p{margin-top:3px;color:var(--edo-muted)}.capability-cards{display:grid;grid-template-columns:1fr;gap:10px;margin-top:14px}.capability-cards article{display:grid;min-height:80px;align-items:center;grid-template-columns:42px minmax(0,1fr) 20px auto;gap:12px;padding:13px;border:1px solid var(--edo-border);border-radius:11px;background:var(--edo-surface-soft)}.runtime-logo{display:grid;width:42px;height:42px;place-items:center;border-radius:11px;background:var(--edo-surface)}.runtime-logo :deep(svg){width:25px;height:25px}.runtime-logo.ssh,.runtime-logo.local_exec{color:var(--edo-muted)}.runtime-logo.docker{color:#2496ed}.runtime-logo.kubernetes{color:#326ce5}.capability-cards article strong,.capability-cards article small{display:block}.capability-cards article small{margin-top:3px;color:var(--edo-muted)}.capability-state{width:18px}.capability-state.ready{color:#28b66e}.capability-state.unchecked{color:#d99b25}.capability-state.unavailable{color:#ef5656}.host-option strong,.host-option small{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.host-option small{color:var(--edo-muted);font-size:11px}.field-hint{margin-top:7px;color:var(--edo-muted);font-size:12px}@media(max-width:1100px){.table-toolbar{grid-template-columns:1fr auto}.table-filters{grid-column:1/-1;grid-row:2;justify-content:flex-start}.host-search{max-width:none;flex:1}}@media(max-width:820px){.table-toolbar{grid-template-columns:1fr}.table-filters{grid-column:auto;grid-row:auto;flex-direction:column;align-items:stretch}.table-actions{justify-content:flex-end}.host-facts{grid-template-columns:1fr}.host-facts .fingerprint{grid-column:auto}}@media(max-width:560px){.table-toolbar{padding:10px}.table-actions{justify-content:stretch}.table-actions .ant-btn{flex:1}.capability-cards article{grid-template-columns:38px minmax(0,1fr) 18px}.capability-cards article>.ant-btn{grid-column:2/-1}.host-detail-drawer :deep(.ant-drawer-content-wrapper){width:100%!important}}
.host-option strong em{margin-left:7px;color:var(--edo-muted);font-size:11px;font-style:normal;font-weight:400}
@media (min-width:821px) and (max-width:1550px){.table-toolbar{grid-template-columns:1fr auto}.table-filters{grid-column:1/-1;grid-row:2;justify-content:flex-start}.host-search{max-width:none;flex:1}}

.table-toolbar{grid-template-columns:auto minmax(0,1fr) auto}.table-filters{flex-wrap:wrap;justify-content:flex-start}.host-table :deep(.resource-row-actions .ant-btn-link){border:1px solid var(--edo-border);color:var(--edo-text);padding:0 10px}.capability-section{margin-top:0}.capability-cards{gap:0;margin-top:12px}.capability-cards article{min-height:58px;grid-template-columns:28px minmax(0,1fr) 18px auto;gap:10px;padding:10px 0;border:0;border-bottom:1px solid var(--edo-border);border-radius:0;background:transparent}.runtime-logo{width:28px;height:28px;border-radius:5px}.runtime-logo :deep(svg){width:19px;height:19px}.capability-cards article small{font-size:12px}.two-line-cell small{font-size:12px}.host-icon{width:28px;height:28px;flex-basis:28px;border-radius:5px}
@media(max-width:1100px){.table-toolbar{grid-template-columns:1fr auto}.table-filters{grid-column:1/-1;grid-row:2}}@media(max-width:640px){.table-toolbar{grid-template-columns:1fr}.table-actions{flex-wrap:wrap}.table-filters{grid-column:auto;grid-row:auto}}
</style>

<style scoped>
.host-workflows{display:grid;gap:4px;min-width:0}.host-workflows>a{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.host-workflows>.ant-btn{padding:0;width:fit-content;height:auto}.host-workflow-popover{display:grid;gap:8px;max-width:min(420px,80vw);max-height:280px;overflow:auto;overflow-wrap:anywhere}
.host-cluster-cell{display:flex;align-items:flex-start;flex-direction:column;gap:2px}
.host-page{--host-link:#3859cc}
:global([data-theme="dark"] .host-page){--host-link:#a5b7ff}
.host-page .host-cluster-link{color:var(--host-link)}
.host-page :deep(.host-node-roles .ant-tag-processing){color:var(--host-link)}
.host-table :deep(.ant-table-thead>tr>th){background:var(--edo-surface-soft);color:var(--edo-text);border-right:1px solid var(--edo-border)}
.host-table :deep(.ant-table-tbody>tr>td){border-right:1px solid var(--edo-border)}
.host-table :deep(.ant-table-tbody>tr:last-child>td){border-bottom:1px solid var(--edo-border)}
.host-name strong{white-space:normal;overflow-wrap:anywhere}
.visually-hidden{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
.capability-icons>.capability-shortcut{position:relative;display:grid;width:34px;height:34px;place-items:center;padding:0;border:0;border-radius:6px;background:transparent;cursor:pointer;transition:background-color .15s}
.capability-icons>.capability-shortcut:hover:not(:disabled){background:var(--edo-primary-soft)}
.capability-icons>.capability-shortcut:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px}
.capability-icons>.capability-shortcut:disabled{opacity:.48;cursor:not-allowed;background:transparent}
.capability-shortcut :deep(svg){fill:#2496ed}
.host-terminal-shortcut :deep(svg){fill:var(--edo-primary)}
.capability-shortcut::after{position:absolute;right:2px;bottom:2px;width:6px;height:6px;border:1px solid var(--edo-surface);border-radius:50%;background:var(--edo-muted);content:''}
.capability-shortcut.ready::after{background:var(--edo-success,#28b66e)}
.capability-shortcut.unreachable::after{background:var(--edo-error,#ef5656)}
.capability-shortcut.unchecked::after{background:var(--edo-warning,#d99b25)}
.host-detail-drawer :deep(.resource-detail-content){padding:16px 20px}
@media(prefers-reduced-motion:reduce){.capability-icons>.capability-shortcut{transition:none}}
@media(max-width:640px){.host-detail-drawer :deep(.resource-detail-content){padding:12px}}
</style>

<style scoped>
.host-workflows{display:grid;gap:4px;min-width:0}.host-workflows>a{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.host-workflows>.ant-btn{padding:0;width:fit-content;height:auto}.host-workflow-popover{display:grid;gap:8px;max-width:min(420px,80vw);max-height:280px;overflow:auto;overflow-wrap:anywhere}
.host-group-tree .group-create { margin-left: auto; }
.host-group-tree :deep(.ant-btn) {
  display: inline-grid;
  place-items: center;
  flex: 0 0 24px;
  width: 24px;
  height: 24px;
  overflow: hidden;
  padding: 0;
  border-radius: var(--scope-row-radius);
  color: var(--kube-muted);
}
.host-group-tree :deep(.ant-btn:hover) { background: var(--kube-hover); color: var(--kube-link); }
.host-group-tree .scope-scroll > p { margin: 0; padding: 8px 0; color: var(--kube-muted); font-size: 12px; }
.host-group-tree :deep(.ant-tree) { background: transparent; color: inherit; }
.host-group-tree :deep(.ant-tree-treenode:not([aria-hidden="true"])), .all-hosts {
  display: flex;
  align-items: center;
  width: 100%;
  min-height: var(--scope-row-height);
  padding: var(--scope-row-padding);
  border: 0;
  border-radius: var(--scope-row-radius);
  background: transparent;
  color: var(--kube-text);
  font-size: 13px;
  font-weight: 600;
  text-align: left;
}
.host-group-tree :deep(.ant-tree-treenode:hover), .all-hosts:hover { background: var(--kube-hover); }
.host-group-tree :deep(.ant-tree-treenode.ant-tree-treenode-selected), .all-hosts.active { background: var(--kube-selected); color: var(--kube-link); }
.host-group-tree :deep(.ant-tree-switcher) { width: 24px; line-height: 28px; margin-right: 6px; color: inherit; }
.host-group-tree :deep(.ant-tree-switcher-noop) { display: none; }
.host-group-tree :deep(.ant-tree-indent) { max-width: 35%; overflow: hidden; }
.host-group-tree :deep(.ant-tree-indent-unit) { width: 16px; }
.host-group-tree :deep(.ant-tree-node-content-wrapper) { flex: 1; min-width: 0; padding: 0; background: transparent !important; color: inherit; }
.host-group-tree :deep(.ant-tree-title) { display: block; }
.host-group-node, .all-hosts { display: flex; min-width: 0; align-items: center; cursor: pointer; }
.host-group-icon { display: grid; place-items: center; flex: 0 0 24px; min-height: 28px; margin-right: 6px; }
.host-group-name { flex: 1; min-width: 0; padding: 0 2px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.host-group-count { margin-left: auto; color: var(--kube-muted); font-size: 12px; font-weight: 400; font-variant-numeric: tabular-nums; }
.all-hosts:focus-visible, .host-group-tree :deep(.ant-tree-treenode:focus-within) { outline: 2px solid var(--kube-focus); outline-offset: -2px; }
</style>

<style scoped>
.host-table :deep(.ant-table-thead>tr>th){height:40px;padding:9px 12px}
.host-table :deep(.ant-table-tbody>tr:not(.ant-table-expanded-row)>td){height:64px;padding:8px 12px;line-height:20px}
.host-identity{display:flex;min-width:0;align-items:center;gap:8px}
.host-identity-copy{min-width:0;flex:1}
.host-name-line{display:flex;min-width:0;align-items:center}
.host-identity-copy>small{margin-top:2px;color:var(--edo-muted);font-size:12px;line-height:20px}
.host-table .host-name{max-width:calc(100% - 24px);font:inherit}
.host-table .host-name strong{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;overflow-wrap:normal}
.host-table .host-name:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px;border-radius:3px}
.host-table .two-line-cell strong{font-weight:500}
.host-table .group-tags{max-width:100%;align-items:center;flex-wrap:nowrap;padding:0;border:0;color:inherit;background:transparent;font:inherit;cursor:pointer;gap:4px}
.host-table .group-tags :deep(.ant-tag){min-width:0;max-width:100%;flex:0 1 auto;text-overflow:ellipsis;white-space:nowrap}
.host-table .group-tags>.muted-text{flex-shrink:0;font-size:12px}
.host-table .group-tags:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px;border-radius:3px}
.host-group-popover{display:flex;flex-wrap:wrap;gap:6px;max-width:min(360px,80vw)}
.host-group-popover :deep(.ant-tag){max-width:100%;margin:0;white-space:normal;overflow-wrap:anywhere}
.host-table .host-workflows{gap:2px;line-height:20px}.host-table .host-workflows>a,.host-table .host-workflows>.ant-btn{color:var(--host-link)}
.host-table .host-workflows>.ant-btn{line-height:20px;font-size:12px}
.host-table .host-cluster-cell{min-width:0}
.host-table .host-cluster-link{max-width:100%}.host-table .host-cluster-link>span{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
</style>
