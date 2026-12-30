<script setup lang="ts">
import { computed, defineAsyncComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import axios from 'axios'
import { Plus, RefreshCw, Search, ArrowLeft, Filter } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter, onBeforeRouteLeave, onBeforeRouteUpdate, type LocationQueryRaw } from 'vue-router'
import client from '@/api/client'
import { identityOf, kubeKey as resourceKey, kubeTypes, listKubeResources, listKubeResourceScopes, namespaceSelection, mapNamespaceRequests, mergeNamespaceOverviews, resourceURL, withFreshKubeResource, kubeErrorMessage, kubeSnapshotPending, KubeResourceChanged, streamKubeEvents, KubeWatchError, usageFor, formatKubeCPU, formatKubeMemory, podSpec, type KubeWatchEvent, type KubeWatchResources, type KubeOverview as OverviewData, type KubeCluster, type KubeObject, type KubeResourceDetail, type KubeType } from '@/api/kubernetes'
import { readKubeSnapshotMeta, type KubeServicePortSource, type KubeSnapshotMeta } from '@/api/kubernetes'
import { resourceColumns, resourceCells, resourceStatus, resourceSearchText, matchesLabelFilter, relatedPodMatch, relatedWorkloadServices, type KubeReference } from '@/utils/kubernetesPresentation'
import KubeNamespaceTree from '@/components/KubeNamespaceTree.vue'
import KubeDeliveryDrawer from '@/components/KubeDeliveryDrawer.vue'
import KubeNamespaceRelated from '@/components/KubeNamespaceRelated.vue'
import KubeSyncStatus from '@/components/KubeSyncStatus.vue'
import '@/styles/kubernetes.css'
import EdoPagination from '@/components/EdoPagination.vue'
import ResourceTable from '@/components/ResourceTable.vue'
import KubeSelect from '@/components/KubeSelect.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import KubeResourceActions from '@/components/KubeResourceActions.vue'
import KubeResourceCell from '@/components/KubeResourceCell.vue'
import { vCopyFullText } from '@/directives/copyFullText'
import KubeResourceDetails from '@/components/KubeResourceDetails.vue'
import KubeIngressProxy from '@/components/KubeIngressProxy.vue'
import KubeDetailTabs from '@/components/KubeDetailTabs.vue'
import KubeWorkloadSummary from '@/components/KubeWorkloadSummary.vue'
import WorkloadScalePanel from '@/components/WorkloadScalePanel.vue'
import KubeResourceEditor from '@/components/KubeResourceEditor.vue'
import KubeConfigEntries from '@/components/KubeConfigEntries.vue'
import KubeOverview from '@/components/KubeOverview.vue'
import KubeNodeJoinDrawer from '@/components/KubeNodeJoinDrawer.vue'
import KubeNodeUsage from '@/components/KubeNodeUsage.vue'
import KubeNodeInfo from '@/components/KubeNodeInfo.vue'
import KubeNodeTopology from '@/components/KubeNodeTopology.vue'
import { getClusterNodeTopology } from '@/api/kubernetesTopology'
import type { NodeTopologyData } from '@/utils/kubernetesTopology'
import KubeNodeMonitor from '@/components/KubeNodeMonitor.vue'
import K3sProvisionDrawer from '@/components/K3sProvisionDrawer.vue'
import type { K3sInstallation } from '@/api/k3s'
import SessionAction from '@/components/SessionAction.vue'
import ContainerLogDrawer from '@/components/ContainerLogDrawer.vue'
import TerminalDrawer from '@/components/TerminalDrawer.vue'
import { useAuthStore } from '@/stores/auth'
import {readKubeListState,kubeListQuery,kubeListQueryKeys,withoutKubeListQuery,sortKubeRows,kubeSortableColumns,reloadKubeWindow,podContainerChoices,readKubeWorkspacePreferences,writeKubeWorkspacePreferences,readKubeScopeQuery,kubeScopeQuery,withKubeCluster,kubeObjectCluster,mergeClusterOverviews,type KubeListPage,type KubeListState,type KubeWorkspacePreferences} from '@/utils/kubernetesWorkspace'
import { formatDateTime } from '@/utils/time'
import { revisionOwnedPods, supportsWorkloadImageEdit, type WorkloadExplorerSelection, type WorkloadRevision } from '@/utils/kubernetesWorkloadExplorer'

const KubeWorkloadExplorer = defineAsyncComponent(() => import('@/components/KubeWorkloadExplorer.vue'))
const KubeResourceDiagnostics = defineAsyncComponent(() => import('@/components/KubeResourceDiagnostics.vue'))
const KubeYamlManifest = defineAsyncComponent(() => import('@/components/KubeYamlManifest.vue'))
const KubeYamlDrawer = defineAsyncComponent(() => import('@/components/KubeYamlDrawer.vue'))
const KubeWorkloadImages = defineAsyncComponent(() => import('@/components/KubeWorkloadImages.vue'))
const yamlOpen=ref(false),yamlContext=ref<{cluster:string;type:KubeType;object:KubeObject}>()
const yamlRef=ref<{confirmLeave:()=>Promise<boolean>}>()
function editYaml(){if(detail.value&&detailType.value&&detailType.value.update&&detail.value.kind!=='Secret'&&can(`${detailType.value.permission}.update`)){yamlContext.value={cluster:detailCluster.value,type:detailType.value,object:JSON.parse(JSON.stringify(detail.value))};yamlOpen.value=true}}

function linkApplication(object:KubeObject){void router.push({path:'/applications',query:{delivery_kind:'kubernetes',cluster:clusterOf(object),namespace:object.metadata.namespace||'default',workload:object.metadata.name,container:object.spec?.template?.spec?.containers?.[0]?.name||''}})}
const auth = useAuthStore(), route = useRoute(), router=useRouter(), { t } = useI18n()
const workspaceScopeKey=(user?:{project_id?:string;department_id?:string}|null)=>user?.project_id||user?.department_id||'platform'
const workspacePreferences=ref(readKubeWorkspacePreferences(auth.user?.id,workspaceScopeKey(auth.user)))
let preferenceOwner=JSON.stringify([auth.user?.id??'',workspaceScopeKey(auth.user)])
function rememberWorkspace(patch:Partial<KubeWorkspacePreferences>){
  const user=auth.user
  const scopeKey=workspaceScopeKey(user)
  if(!user?.id||preferenceOwner!==JSON.stringify([user.id,scopeKey]))return
  try{if(typeof localStorage!=='undefined'&&(localStorage.getItem('edo.project')??'')!==(user.project_id??''))return}catch{return}
  workspacePreferences.value={...workspacePreferences.value,...patch}
  writeKubeWorkspacePreferences(user.id,scopeKey,workspacePreferences.value)
}
function rememberedListState(query:Record<string,unknown>){return readKubeListState({...query,limit:query.limit??String(workspacePreferences.value.pageSize??10)})}
const group = computed(() => ['nodes','namespaces','workloads','config','storage','network'].includes(String(route.query.view)) ? String(route.query.view) : 'overview')
const compactResourceList = computed(() => ['namespaces', 'network', 'config', 'storage'].includes(group.value))
const resourceSearchHint = computed(() => t(group.value === 'namespaces' ? 'k8s.namespaceSearchResources' : compactResourceList.value ? 'k8s.resourceSearch' : group.value === 'nodes' ? 'k8s.nodeSearch' : 'k8s.search'))
const fromOverview = computed(() => group.value!=='overview'&&route.query.from==='overview')
const can = (permission:string) => auth.canAny([permission])
const overview=ref<OverviewData|null>(null),overviewLoading=ref(false),overviewError=ref(''),joinOpen=ref(false)
const overviewSnapshotPending=ref(false),listSnapshotState=ref<'pending'|'stale'|''>(''),detailSnapshotPending=ref(false)
const overviewSnapshot=ref<KubeSnapshotMeta>({}),detailSnapshot=ref<KubeSnapshotMeta>({})
const provisionOpen=ref(false),provisionAction=ref<'create'|'join'>('create')
function openProvision(action:'create'|'join'){provisionAction.value=action;provisionOpen.value=true}
function provisionContext(){return JSON.stringify([auth.user?.id??'',auth.user?.project_id??'',typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??'',auth.user?.is_superuser??false,[...(auth.user?.permissions??[])].sort(),cluster.value])}
async function provisionCompleted(installation:K3sInstallation){const context=provisionContext();const loaded=await loadClusters(true);if(!loaded||!mounted||context!==provisionContext())return;if(installation.action==='create'&&installation.cluster_id){scopeSelections.value={...scopeSelections.value,[installation.cluster_id]:['*']};selectedClusters.value=[installation.cluster_id];storeScope()}refreshAll()}
const nodeRemoval=ref<{cluster:string;object:KubeObject}>(),nodeName=ref(''),agentStopped=ref(false)
const nodeRemovalResult=ref<{status:'submitting'|'succeeded'|'failed';message:string}>()
let overviewRevision=0,overviewController:AbortController|undefined,lastOverviewAttempt=0,overviewPending=false
function selectResource(value:string){
  const type=kubeTypes.find(item=>item.resource===value)
  if(!type||contextDisabled.value||!can(`${type.permission}.read`))return
  rememberPendingList();rememberList();cancelListPersist()
  const key=resourceContextKey(type)
  const query:LocationQueryRaw={...withoutKubeListQuery(route.query),...listContexts.get(key)&&kubeListQuery(listContexts.get(key)!),view:type.group,resource:value}
  if(group.value==='overview')query.from='overview'
  void router.push({query})
}
function resourceTabKey(event:KeyboardEvent,resource:string){
 if(!['ArrowLeft','ArrowRight','Home','End'].includes(event.key)||contextDisabled.value)return
 event.preventDefault();const index=types.value.findIndex(item=>item.resource===resource),last=types.value.length-1
 const next=event.key==='Home'?0:event.key==='End'?last:(index+(event.key==='ArrowRight'?1:-1)+types.value.length)%types.value.length
 const target=types.value[next];if(!target)return;selectResource(target.resource)
 const buttons=(event.currentTarget as HTMLElement).parentElement?.querySelectorAll<HTMLButtonElement>('[role="tab"]');buttons?.[next]?.focus()
}
function backToOverview(){
  if(!fromOverview.value||contextDisabled.value)return
  rememberList();cancelListPersist()
  const target={query:{...withoutKubeListQuery(route.query),view:'overview',resource:undefined,from:undefined}}
  if(router.options.history.state.back===router.resolve(target).fullPath)router.back()
  else void router.push(target)
}
const types = computed(() => kubeTypes.filter(item=>item.group===group.value && can(`${item.permission}.read`)))
const namespaceResourceTypes = computed(() => kubeTypes.filter(type => type.group === 'namespaces' && type.namespaced && can(`${type.permission}.read`)))
const activeType = computed(() => types.value.find(item=>item.resource===route.query.resource) ?? types.value[0])
const resourceTabBar = ref<HTMLElement>()
const resourceCountWidths = computed(() => types.value.map(({ resource }) => {
  const count = overview.value?.counts[resource]
  return count?.state === 'ok' ? String(count.count).length : 0
}).join(','))
watch([resourceTabBar, () => activeType.value?.resource, resourceCountWidths], ([bar]) => {
  const selected = bar?.querySelector<HTMLButtonElement>('[aria-selected="true"]')
  if (!bar || !selected || bar.scrollWidth <= bar.clientWidth) return
  const { left, right } = selected.getBoundingClientRect()
  const start = bar.getBoundingClientRect().left + bar.clientLeft
  if (left < start) bar.scrollLeft += Math.floor(left - start)
  else if (right > start + bar.clientWidth) bar.scrollLeft += Math.ceil(right - start - bar.clientWidth)
}, { flush: 'post' })
const namespaceScoped = computed(() => group.value==='overview'||Boolean(activeType.value?.namespaced))
const deliveryDrawerOpen=ref(false)
const canInspectDelivery=computed(()=>group.value==='workloads'&&(can('kubernetes.helm.read')||can('kubernetes.rollout.read')))
const showResourceToolbar = computed(()=>fromOverview.value
  ||group.value==='nodes'&&can('kubernetes.node.create')
  ||group.value!=='overview'&&Boolean(activeType.value?.create&&can(`${activeType.value.permission}.create`)))
const clusters = ref<KubeCluster[]>([]), selectedClusters=ref<string[]>([])
const scopeSelections=ref<Record<string,string[]>>({...workspacePreferences.value.scopes})
const selectionReady=ref(false), cluster=computed(()=>selectedClusters.value[0]??'')
const selectedNamespaces=computed(()=>scopeSelections.value[cluster.value]??[])
const namespaceCatalogs=ref<Record<string,{names:string[];ready?:boolean;error?:string;loading?:boolean}>>({})
const namespaces=computed(()=>namespaceCatalogs.value[cluster.value]?.names??[])
const namespaceLoading=computed(()=>Boolean(namespaceCatalogs.value[cluster.value]?.loading))
const namespaceError=computed(()=>namespaceCatalogs.value[cluster.value]?.error??'')
const namespaceDirectoryReady=computed(()=>Boolean(namespaceCatalogs.value[cluster.value]?.ready))
const activeClusters=computed(()=>selectedClusters.value.flatMap(id=>clusters.value.find(item=>item.id===id&&item.is_active)??[]))
const singleCluster=computed(()=>activeClusters.value.length===1?activeClusters.value[0]:undefined)
function clusterOf(object?:KubeObject){return kubeObjectCluster(object)||(singleCluster.value?.id??'')}
function clusterName(id:string){return clusters.value.find(item=>item.id===id)?.name??id}
function scopeError(id:string,error:string){return selectedClusters.value.length>1?`${clusterName(id)}：${error}`:error}
function kubeKey(object:KubeObject){return JSON.stringify([clusterOf(object),resourceKey(object)])}
const detailCluster=ref(''),detailClusterInfo=computed(()=>clusters.value.find(item=>item.id===detailCluster.value))

const initialList=rememberedListState(route.query)
const rows = ref<KubeObject[]>([]), query = ref(initialList.query), labelFilter=ref(initialList.label), statusFilter=ref(initialList.status), lastRefreshed=ref(''), continuation = ref<Record<string,Record<string,string>>>({}), loading = ref(false), error = ref(''), autoRefresh = ref(workspacePreferences.value.autoRefresh??true), busy = ref('')
const sortKey=ref(initialList.sort),sortOrder=ref<'asc'|'desc'>(initialList.order),currentPage=ref(initialList.page),pageSize=ref(initialList.limit)
const loadedPages=ref(1)
const resourcePanel=ref<HTMLElement>(),lastViewedRow=ref(''),editorRef=ref<InstanceType<typeof KubeResourceEditor>>()
const listContexts=new Map<string,KubeListState>(),listWindows=new Map<string,number>(),listSnapshots=new Map<string,{path:string;position:unknown}>();let restoringList=false,listPersistTimer:ReturnType<typeof setTimeout>|undefined
const presented=computed<KubeObject[]>(()=>rows.value.map(object=>({...object,id:kubeKey(object),name:object.metadata.name,namespace:object.metadata.namespace??'—',cells:resourceCells(object,t),state:resourceStatus(object,t)})))
const statusOptions=computed(()=>[...new Map(presented.value.map(row=>[row.state.key,{value:row.state.key,label:`${row.state.text} (${presented.value.filter(item=>item.state.key===row.state.key).length})`}])).values()])
const displayRows=computed(()=>sortKubeRows(presented.value.filter(row=>(!statusFilter.value||row.state.key===statusFilter.value)&&matchesLabelFilter(row,labelFilter.value)&&(!query.value.trim()||resourceSearchText(row,t).includes(query.value.trim().toLowerCase()))),sortKey.value,sortOrder.value))
const filtersActive=computed(()=>Boolean(query.value||labelFilter.value||statusFilter.value))
const resourceSearchInput = ref<{focus: () => void}>()
function clearFilters() {
  query.value = ''
  labelFilter.value = ''
  statusFilter.value = ''
  if (compactResourceList.value) resourceSearchInput.value?.focus()
}
const clusterInfo = computed(() => clusters.value.find(item=>item.id===cluster.value))
const hasRowActions=computed(()=>{const type=activeType.value;if(!type)return false;return compactResourceList.value||type.group==='workloads'||type.update&&can(`${type.permission}.update`)||type.delete&&can(`${type.permission}.delete`)||type.resource==='nodes'&&can('kubernetes.node.delete')})
const columns = computed(() => activeType.value?[...(selectedClusters.value.length>1?[{key:'cluster',label:t('k8s.cluster')}]:[]),...resourceColumns(activeType.value,t)].map(column=>({...column,sortable:kubeSortableColumns.includes(column.key)})):[])
const hasLabelsColumn = computed(() => columns.value.some(column => column.key === 'labels'))
const detail = ref<KubeObject>(),detailType=ref<KubeType>(),detailOrigin=ref(''),detailHistory=ref<Array<{object:KubeObject;type:KubeType;tab:string;templateSection?:'containers'|'storage'|'scheduling';templateIdentity?:string;templateContainerKey?:string}>>([]),detailOpen = ref(false), detailLoading = ref(false), detailError = ref(''),detailSyncError=ref(''), detailTab = ref('basic'), events = ref<KubeObject[]>([]), eventsError = ref(false), relatedPods = ref<KubeObject[]>([]),relatedLoading=ref(false),relatedError=ref(''),relatedPartial=ref(false),relatedLoaded=ref(false)
const namespaceRelatedResource = ref('')
const workloadSelections=ref<Record<string,WorkloadExplorerSelection>>({})
const eventsLoading=ref(false)
const templateContainerSelections=ref<Record<string,string>>({})
const templateIdentity=computed(()=>detail.value?.metadata?.uid?`${detailCluster.value}/${detail.value.metadata.uid}`:'')
function rememberTemplateContainer(key:string,identity=templateIdentity.value){
  if(!detail.value||detail.value.kind==='Pod'||!detailType.value||!templateIdentity.value||identity!==templateIdentity.value||!can(`${detailType.value.permission}.read`))return
  const spec=podSpec(detail.value),groups={app:'containers',init:'initContainers',ephemeral:'ephemeralContainers'}
  const valid=Object.entries(groups).some(([kind,field])=>(spec[field]??[]).some((container:KubeObject)=>`${kind}/${container.name}`===key))
  if(valid)templateContainerSelections.value[templateIdentity.value]=key
}
const detailRefresh=ref(0),templateSection=ref<'containers'|'storage'|'scheduling'>('containers')
const workloadDetail=computed(()=>detailType.value?.group==='workloads')
const needsRelatedPods=computed(()=>hasRelatedPods.value&&(detailTab.value==='pods'||workloadDetail.value&&detailTab.value==='basic'))
const workloadSelectionKey=computed(()=>detailCluster.value+(detail.value?.metadata.uid??''))
const workloadSelection=computed(()=>workloadSelections.value[workloadSelectionKey.value])
const podResourceType=kubeTypes.find(type=>type.resource==='pods')!
const imageEdit=ref<{cluster:string;type:KubeType;object:KubeObject}>()
const imageEditor=ref<{confirmLeave:()=>Promise<boolean>}>()
const manifestObject=ref<KubeObject>()
const workloadActor=()=>JSON.stringify([auth.user?.id,auth.user?.project_id,typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??''])
function servicePortSource(object: KubeObject): KubeServicePortSource | undefined {
  const metadata = object.metadata
  if (object.kind !== 'Service' || !metadata?.uid || !metadata.name || !metadata.namespace || !clusterOf(object) || !can('kubernetes.network.read')) return
  return {
    cluster: clusterOf(object), scope: JSON.stringify([workloadActor(), auth.user?.is_superuser, auth.user?.permissions]),
    name: metadata.name, namespace: metadata.namespace, uid: metadata.uid, resourceVersion: metadata.resourceVersion,
  }
}
const workloadScope=computed(()=>JSON.stringify([detailCluster.value,detail.value?.metadata.uid,workloadActor(),can('kubernetes.workload.read')]))
watch(workloadScope,()=>{imageEdit.value=undefined;manifestObject.value=undefined},{flush:'sync'})
const canEditWorkloadImage=computed(()=>Boolean(imageEdit.value&&detailOpen.value&&!detailError.value&&!detailSyncError.value&&can('kubernetes.workload.read')&&can('kubernetes.workload.update')))
const detailPresented=computed(()=>detailOpen.value&&!editorOpen.value&&!yamlOpen.value&&!stream.value.open)
const secretValues = ref<Record<string,string>>(), editorOpen = ref(false), editorLoading=ref(false), editorContext = ref<{cluster:string;namespace:string;type:KubeType;object?:KubeObject}>()
const stream = ref({open:false,terminal:false,files:false,path:'',title:''}), scaleOpen=ref(false), scaleValue=ref<number|null>(null), scaleTarget=ref<{object:KubeObject;type:KubeType;cluster:string;actor:string}>(), selectedContainer=ref<Record<string,string>>({})
const scaleDesired = computed(() => scaleTarget.value?.object.spec?.replicas as number | undefined)
const scaleStatus = computed(() => scaleTarget.value?.object.status)
const scaleReady = computed(() => scaleStatus.value?.readyReplicas ?? (scaleStatus.value?.observedGeneration ? 0 : undefined))
const scaleUnavailable = computed(() => scaleStatus.value?.unavailableReplicas ?? (
  scaleTarget.value?.object.kind === 'Deployment' && scaleStatus.value?.observedGeneration ? 0 : undefined
))
watch([cluster, workloadActor], () => { scaleOpen.value = false; scaleTarget.value = undefined }, { flush:'sync' })
let clusterRevision=0,clusterController:AbortController|undefined
const namespaceRequests=new Map<string,AbortController>()
let revision=0, detailRevision=0, controller:AbortController|undefined,detailController:AbortController|undefined, mounted=true
let editRevision=0,editController:AbortController|undefined,editBusyKey=''
let secretController:AbortController|undefined
let detailSyncing=false,listRefreshing=false,lastRelatedSync=0
const watchHealthy=ref(false),watchDegraded=ref(false)
let watchMounted=false,watchRevision=0,watchController:AbortController|undefined,watchReconnect:ReturnType<typeof setTimeout>|undefined,watchFlush:ReturnType<typeof setTimeout>|undefined,watchRetry=0,watchThrottle:ReturnType<typeof setTimeout>|undefined
const watchDirty=new Set<'list'|'overview'|'namespaces'|'detail'|'related'|'services'|'namespaceResources'>()
const queryScopes=computed(()=>activeClusters.value.map(item=>({cluster:item.id,namespaces:namespaceScoped.value?scopeSelections.value[item.id]??[]:['*']})).filter(item=>item.namespaces.length))
const scopeQuery=computed(()=>kubeScopeQuery({clusters:selectedClusters.value,scopes:scopeSelections.value}))
function resourceContextKey(type:KubeType|undefined){return JSON.stringify([selectedClusters.value,type?.resource,type?.namespaced?selectedClusters.value.map(id=>scopeSelections.value[id]??[]):'*',namespaceBrowseIdentity()])}

const namespace=computed(()=>selectedNamespaces.value.length===1&&selectedNamespaces.value[0]!=='*'?selectedNamespaces.value[0]!:'')
const hasContinuation=computed(()=>Object.values(continuation.value).some(cursor=>Object.keys(cursor).length>0))
const contextKey = computed(()=>resourceContextKey(activeType.value))
const contextDisabled=computed(()=>editorOpen.value||yamlOpen.value||joinOpen.value||provisionOpen.value||Boolean(nodeRemoval.value)||Boolean(busy.value))
const knownNamespaces=computed(()=>[...new Set([...namespaces.value,...selectedNamespaces.value.filter(name=>name!=='*')])].sort())
const nodeView = computed(() => route.query.node_view === 'topology' ? 'topology' : 'list')
const showNodeTopology = computed(() => group.value === 'nodes' && activeType.value?.resource === 'nodes' && nodeView.value === 'topology')
const topologyPage = ref(1)
const topologyClusters = computed(() => activeClusters.value.slice((topologyPage.value - 1) * pageSize.value, topologyPage.value * pageSize.value))
function changeTopologyPage(next: number, size: number) { topologyPage.value=next; pageSize.value=size }
watch(()=>activeClusters.value.map(item=>item.id).join(','),()=>{topologyPage.value=1})
const topologies=ref<Record<string,{data:NodeTopologyData|null;loading:boolean;error:string}>>({}),topologyLoading=ref(false)
const topologyRefreshing = ref(false)
function staleSnapshotMessage(collectedAt?:string){return collectedAt?`${t('k8s.snapshotStale')} (${formatDateTime(collectedAt)})`:t('k8s.snapshotStale')}
const panelSyncError=computed(()=>{
  if(showNodeTopology.value)return ''
  if(group.value==='overview')return overview.value?overviewError.value:''
  return (rows.value.length?error.value:'')||(activeType.value?.resource==='nodes'?overviewError.value:'')
})
const panelSyncMessage=computed(()=>{
  if(panelSyncError.value)return panelSyncError.value
  if(listLoadingClusters.value.length&&!loading.value&&group.value!=='overview')return t('k8s.clustersLoading',{count:listLoadingClusters.value.length})
  if(group.value==='overview')return overview.value&&overviewSnapshot.value.stale?staleSnapshotMessage(overviewSnapshot.value.collectedAt):''
  return !showNodeTopology.value&&listSnapshotState.value==='stale'?staleSnapshotMessage(lastRefreshed.value):''
})
const detailSyncMessage=computed(()=>detailSyncError.value||(detailSnapshot.value.stale?staleSnapshotMessage(detailSnapshot.value.collectedAt):''))
let topologyRevision = 0, topologyController: AbortController | undefined
function setNodeView(value: string) {
  if (contextDisabled.value || !['list','topology'].includes(value)) return
  void router.push({ query: { ...route.query, node_view: value === 'topology' ? 'topology' : undefined } })
}
async function loadTopology(silent = false, affected?: Set<string>) {
  if (!showNodeTopology.value || !activeClusters.value.length) return
  if (topologyLoading.value) { if (!silent) topologyRefreshing.value = true;return }
  const request = new AbortController(), current = ++topologyRevision, ids=topologyClusters.value.map(item=>item.id).filter(id=>!affected||affected.has(id))
  topologyController?.abort(); topologyController = request
  topologyLoading.value = true;topologyRefreshing.value = !silent
  for(const id of ids)topologies.value[id]={data:topologies.value[id]?.data??null,loading:true,error:topologies.value[id]?.error??''}
  const isCurrent=()=>mounted&&current===topologyRevision&&!request.signal.aborted
  try{
    await mapNamespaceRequests(ids,async id=>{
      try{const data=await getClusterNodeTopology(id,request.signal);if(isCurrent())topologies.value[id]={data,loading:false,error:''}}
      catch(reason){if(isCurrent())topologies.value[id]={data:topologies.value[id]?.data??null,loading:false,error:kubeErrorMessage(reason)}}
    },request.signal)
  }catch(reason){if(isCurrent())throw reason}finally{if(isCurrent()){topologyLoading.value=false;topologyRefreshing.value=false}}
}
watch(() => JSON.stringify([topologyClusters.value.map(item=>item.id),showNodeTopology.value,namespaceBrowseIdentity()]), () => {
  topologyRevision++;topologyController?.abort();topologyLoading.value=false;topologyRefreshing.value=false;topologies.value={}
  if(showNodeTopology.value)void loadTopology(true)
})
watch(showNodeTopology, (show, previous) => { if (!show && previous) { void refresh(); void refreshOverview() } })
onBeforeUnmount(() => { topologyRevision++; topologyController?.abort() })
function namespaceBrowseIdentity(){return JSON.stringify([workloadActor(),auth.user?.is_superuser,auth.user?.permissions])}
const browsedCluster=ref<string>()
const visibleCatalog=computed(()=>namespaceScoped.value?(browsedCluster.value ?? cluster.value):'')
function cancelNamespaceBrowse(){
  const id=visibleCatalog.value
  if(id){namespaceRequests.get(id)?.abort();namespaceRequests.delete(id)}
  browsedCluster.value=undefined
}
async function browseNamespaces(id:string){
  cancelNamespaceBrowse();browsedCluster.value=id
  if(id&&!contextDisabled.value)await loadNamespaceCatalog(id)
}
watch(namespaceBrowseIdentity,()=>{cancelNamespaceBrowse();resetNamespaceRead();namespaceCatalogs.value={};if(selectionReady.value&&preferenceOwner===JSON.stringify([auth.user?.id??'',workspaceScopeKey(auth.user)]))void loadClusters(true)},{flush:'sync'})
onBeforeUnmount(cancelNamespaceBrowse)
function selectCluster(id:string,checked=true){
  if(contextDisabled.value||!clusters.value.some(item=>item.id===id&&item.is_active))return
  if(checked){scopeSelections.value={...scopeSelections.value,[id]:scopeSelections.value[id]??['*']};selectedClusters.value=[...new Set([...selectedClusters.value,id])]}
  else selectedClusters.value=selectedClusters.value.filter(item=>item!==id)
  storeScope();void loadNamespaces()
}
function selectNamespaces(names:string[],id=cluster.value){
  if(contextDisabled.value||!clusters.value.some(item=>item.id===id&&item.is_active))return
  const selection=namespaceSelection(names)
  scopeSelections.value={...scopeSelections.value,[id]:selection}
  selectedClusters.value=selection.length?[...new Set([...selectedClusters.value,id])]:selectedClusters.value.filter(item=>item!==id)
  storeScope();void loadNamespaces()
}
function storeScope(resetList=true){
  if(!mounted||!selectionReady.value)return
  rememberWorkspace({cluster:cluster.value,clusters:[...selectedClusters.value],scopes:{...scopeSelections.value}})
  const query={...(resetList?withoutKubeListQuery(route.query):route.query),...scopeQuery.value}
  if(JSON.stringify(readKubeScopeQuery(route.query))!==JSON.stringify(readKubeScopeQuery(query)))void router.replace({query})
}
function applyScopeQuery(){
  const explicit=readKubeScopeQuery(route.query)
  if(!explicit)return
  const ids=explicit.clusters.filter(id=>clusters.value.some(item=>item.id===id&&item.is_active))
  scopeSelections.value={...scopeSelections.value,...Object.fromEntries(ids.map(id=>[id,explicit.scopes[id]??scopeSelections.value[id]??[clusters.value.find(item=>item.id===id)!.default_namespace??'default']]))}
  if(JSON.stringify(ids)!==JSON.stringify(selectedClusters.value))selectedClusters.value=ids
}
async function loadClusters(preserveSelection=false) {
  clusterController?.abort();const request=new AbortController(),current=++clusterRevision;clusterController=request
  const identity=namespaceBrowseIdentity()
  const isCurrent=()=>mounted&&!request.signal.aborted&&current===clusterRevision&&identity===namespaceBrowseIdentity()
  try {
    const {data}=await client.get<{clusters:KubeCluster[]}>('/kubernetes/clusters',{signal:request.signal})
    if(!isCurrent())return false
    clusters.value=data.clusters
    const visible=(id:string)=>clusters.value.some(item=>item.id===id&&item.is_active)
    if(!preserveSelection&&!selectionReady.value){
      const explicit=readKubeScopeQuery(route.query)
      if(explicit)applyScopeQuery()
      else{
        const saved=workspacePreferences.value.clusters
        const ids=saved!==undefined?saved.filter(visible):visible(workspacePreferences.value.cluster??'')?[workspacePreferences.value.cluster!]:clusters.value.filter(item=>item.is_active).slice(0,1).map(item=>item.id)
        scopeSelections.value={...scopeSelections.value,...Object.fromEntries(ids.map(id=>[id,scopeSelections.value[id]??[clusters.value.find(item=>item.id===id)!.default_namespace??'default']]))}
        selectedClusters.value=ids
      }
      selectionReady.value=true;storeScope(false)
    }else{selectedClusters.value=selectedClusters.value.filter(visible);storeScope(false)}
    void loadNamespaces()
    return true
  }catch(err){if(isCurrent())error.value=kubeErrorMessage(err);return false}
}
function resetNamespaceRead(){
  for(const request of namespaceRequests.values())request.abort()
  namespaceRequests.clear()
  for(const catalog of Object.values(namespaceCatalogs.value))catalog.loading=false
}
async function loadNamespaceCatalog(id:string,manual=false){
  if(!id||!namespaceScoped.value||!clusters.value.some(item=>item.id===id&&item.is_active))return
  if(namespaceRequests.has(id)){if(!manual||namespaceCatalogs.value[id]?.loading)return;namespaceRequests.get(id)!.abort();namespaceRequests.delete(id)}
  const request=new AbortController(),identity=namespaceBrowseIdentity()
  namespaceRequests.set(id,request)
  namespaceCatalogs.value[id]={...namespaceCatalogs.value[id],names:namespaceCatalogs.value[id]?.names??[],loading:manual}
  const isCurrent=()=>mounted&&namespaceRequests.get(id)===request&&!request.signal.aborted&&identity===namespaceBrowseIdentity()&&clusters.value.some(item=>item.id===id&&item.is_active)
  try{
    const {data}=await client.get<{namespaces:string[]}>(`/kubernetes/clusters/${encodeURIComponent(id)}/namespaces`,{signal:request.signal})
    if(isCurrent())namespaceCatalogs.value[id]={names:data.namespaces,ready:true,loading:false}
  }catch(err){if(isCurrent()&&!kubeSnapshotPending(err))namespaceCatalogs.value[id]={...namespaceCatalogs.value[id]!,loading:false,error:kubeErrorMessage(err)}}
  finally{if(namespaceRequests.get(id)===request){namespaceRequests.delete(id);if(namespaceCatalogs.value[id])namespaceCatalogs.value[id]!.loading=false;scheduleWatchFlush()}}
}
async function loadNamespaces(manual=false,id?:string){
  await loadNamespaceCatalog(id??visibleCatalog.value,manual)
}
type ClusterListBucket=KubeListPage&{pages:number;error?:string;pending?:boolean}
const listBuckets=ref<Record<string,ClusterListBucket>>({}),listLoadingClusters=ref<string[]>([])
const overviewBuckets=ref<Record<string,{data:OverviewData;meta:KubeSnapshotMeta}>>({}),overviewFailures=ref<Record<string,string>>({})
function rowOverview(object:KubeObject){return overviewBuckets.value[clusterOf(object)]?.data??null}
function publishList(){
  const buckets=queryScopes.value.flatMap(scope=>listBuckets.value[scope.cluster]??[])
  const items=[...new Map(buckets.flatMap(bucket=>bucket.items).map(item=>[kubeKey(item),item])).values()]
  if(items.length!==rows.value.length||items.some((item,index)=>item!==rows.value[index]))rows.value=items
  continuation.value=Object.fromEntries(queryScopes.value.map(scope=>[scope.cluster,listBuckets.value[scope.cluster]?.cursor??{}]))
  error.value=queryScopes.value.flatMap(scope=>listBuckets.value[scope.cluster]?.error?[scopeError(scope.cluster,listBuckets.value[scope.cluster]!.error!)]:[]).join('；')
  lastRefreshed.value=buckets.map(bucket=>bucket.collectedAt).filter((value):value is string=>Boolean(value)).sort()[0]??''
  listSnapshotState.value=buckets.some(bucket=>bucket.pending||bucket.stale)?rows.value.length?'stale':'pending':''
  loadedPages.value=Math.max(1,...buckets.map(bucket=>bucket.pages));listWindows.set(contextKey.value,loadedPages.value)
}
async function refresh(silent=false,more=false,affected?: Set<string>){
  if(showNodeTopology.value){if(!silent&&!more)await loadTopology();return}
  const type=activeType.value,scopes=queryScopes.value.filter(scope=>!affected||affected.has(scope.cluster)).map(scope=>({...scope,namespaces:[...scope.namespaces]}))
  if(group.value==='overview'||!type||!scopes.length)return
  if(silent&&(listRefreshing||loading.value||contextDisabled.value||detailOpen.value))return
  controller?.abort();const request=new AbortController(),current=++revision,context=contextKey.value;controller=request
  listRefreshing=true;listLoadingClusters.value=scopes.map(scope=>scope.cluster)
  if(!silent&&!rows.value.length)loading.value=true
  const isCurrent=()=>mounted&&current===revision&&!request.signal.aborted&&context===contextKey.value
  const minimum=currentPage.value*pageSize.value
  try{
    await mapNamespaceRequests(scopes.map(scope=>scope.cluster),async id=>{
      const selection=scopes.find(scope=>scope.cluster===id)!.namespaces,previous=listBuckets.value[id]
      if(more&&!Object.keys(previous?.cursor??{}).length)return
      try{
        const result=more?await listKubeResourceScopes(id,type,selection,previous?.cursor,request.signal):await reloadKubeWindow(cursor=>listKubeResourceScopes(id,type,selection,cursor,request.signal),previous?.pages??loadedPages.value,request.signal,minimum)
        if(!isCurrent())return
        const items=result.items.map(item=>withKubeCluster(item,id))
        listBuckets.value[id]={...result,items:more?[...previous?.items??[],...items]:items,pages:more?(previous?.pages??1)+1:'pages' in result?Number(result.pages):1}
      }catch(err){
        if(!isCurrent())return
        const forbidden=axios.isAxiosError(err)&&[401,403].includes(err.response?.status??0)
        listBuckets.value[id]={items:forbidden?[]:previous?.items??[],cursor:previous?.cursor??{},pages:previous?.pages??1,collectedAt:previous?.collectedAt,stale:Boolean(previous?.items.length),pending:kubeSnapshotPending(err),error:kubeSnapshotPending(err)?'':kubeErrorMessage(err)}
      }finally{if(isCurrent()){listLoadingClusters.value=listLoadingClusters.value.filter(value=>value!==id);publishList();loading.value=false}}
    },request.signal)
  }catch(reason){if(isCurrent())throw reason}finally{if(isCurrent()){listLoadingClusters.value=[];loading.value=false;listRefreshing=false;scheduleWatchFlush()}}
}
async function refreshOverview(silent=false,replacePending=false,affected?: Set<string>){
  if(showNodeTopology.value||overviewPending&&!replacePending)return
  const scopes=queryScopes.value.map(scope=>({...scope,namespaces:[...scope.namespaces]}))
  if(!scopes.length)return
  lastOverviewAttempt=Date.now();const current=++overviewRevision
  overviewController?.abort();const request=new AbortController();overviewController=request;overviewPending=true
  if(!silent&&!overview.value)overviewLoading.value=true
  const isCurrent=()=>mounted&&current===overviewRevision&&!request.signal.aborted
  const publish=()=>{
    const entries=scopes.flatMap(scope=>{const item=overviewBuckets.value[scope.cluster];return item?[{cluster:scope.cluster,...item}]:[]})
    overview.value=mergeClusterOverviews(entries,scopes.length)
    overviewError.value=scopes.flatMap(scope=>overviewFailures.value[scope.cluster]?[scopeError(scope.cluster,overviewFailures.value[scope.cluster]!)]:[]).join('；')
    overviewSnapshot.value={collectedAt:entries.map(entry=>entry.meta.collectedAt).filter((value):value is string=>Boolean(value)).sort()[0],stale:entries.length<scopes.length||entries.some(entry=>entry.meta.stale)}
    overviewSnapshotPending.value=!entries.length&&!overviewError.value
  }
  try{
    await mapNamespaceRequests(scopes.map(scope=>scope.cluster).filter(id=>!affected||affected.has(id)),async id=>{
      const selection=scopes.find(scope=>scope.cluster===id)!.namespaces
      try{
        const results=await mapNamespaceRequests(selection,async ns=>{
          const {data,headers}=await client.get<OverviewData>(`/kubernetes/clusters/${encodeURIComponent(id)}/overview`,{params:{namespace:ns},signal:request.signal,timeout:30_000})
          return {data,meta:readKubeSnapshotMeta(headers)}
        },request.signal)
        if(!isCurrent())return
        overviewBuckets.value[id]={data:mergeNamespaceOverviews(results.map(item=>item.data))!,meta:{collectedAt:results.flatMap(item=>item.meta.collectedAt?[item.meta.collectedAt]:[]).sort()[0],stale:results.some(item=>item.meta.stale)}}
        delete overviewFailures.value[id]
      }catch(err){
        if(!isCurrent())return
        if(axios.isAxiosError(err)&&[401,403].includes(err.response?.status??0))delete overviewBuckets.value[id]
        if(overviewBuckets.value[id])overviewBuckets.value[id]!.meta.stale=true
        overviewFailures.value[id]=kubeSnapshotPending(err)?'':kubeErrorMessage(err)
      }finally{if(isCurrent()){publish();overviewLoading.value=false}}
    },request.signal)
  }catch(reason){if(isCurrent())throw reason}finally{if(isCurrent()){overviewLoading.value=false;overviewPending=false;scheduleWatchFlush()}}
}
function refreshAll(){void refresh();void refreshOverview(false,true);void loadNamespaces(true)}
watch(()=>JSON.stringify([queryScopes.value,namespaceBrowseIdentity()]),()=>{overviewRevision++;overviewController?.abort();overviewLoading.value=false;overviewPending=false;overview.value=null;overviewBuckets.value={};overviewFailures.value={};overviewError.value='';overviewSnapshotPending.value=false;overviewSnapshot.value={};void refreshOverview();void loadNamespaces()})
watch(autoRefresh,value=>rememberWorkspace({autoRefresh:value}),{flush:'sync'})
watch(pageSize,value=>rememberWorkspace({pageSize:value}),{flush:'sync'})
watch(namespaceScoped,enabled=>{resetNamespaceRead();if(enabled)void loadNamespaces()})
function currentList():KubeListState{return {query:query.value,label:labelFilter.value,status:statusFilter.value,sort:sortKey.value,order:sortOrder.value,page:currentPage.value,limit:pageSize.value}}
function rememberList(){if(cluster.value&&group.value!=='overview')listContexts.set(contextKey.value,currentList())}
function rememberPendingList(){if(typeof route.fullPath==='string'&&JSON.stringify(kubeListQuery(currentList()))!==JSON.stringify(kubeListQuery(readKubeListState(route.query))))listSnapshots.set(contextKey.value,{path:route.fullPath,position:router.options?.history?.state?.position})}
function cancelListPersist(){if(listPersistTimer)clearTimeout(listPersistTimer);listPersistTimer=undefined}
function restoreList(state:KubeListState){restoringList=true;query.value=state.query;labelFilter.value=state.label;statusFilter.value=state.status;sortKey.value=state.sort;sortOrder.value=state.order;currentPage.value=state.page;pageSize.value=state.limit;restoringList=false}
function persistList(){
  cancelListPersist();if(!mounted||restoringList||group.value==='overview'||!cluster.value)return
  rememberList()
  const desired=kubeListQuery(currentList()),actual=kubeListQuery(readKubeListState(route.query))
  if(JSON.stringify(desired)!==JSON.stringify(actual))void router.replace({query:{...withoutKubeListQuery(route.query),...scopeQuery.value,...desired}})
}
function scheduleListPersist(){if(restoringList)return;cancelListPersist();rememberList();listPersistTimer=setTimeout(persistList,180)}
function sortList(key:string){if(!kubeSortableColumns.includes(key))return;sortOrder.value=sortKey.value===key&&sortOrder.value==='asc'?'desc':'asc';sortKey.value=key}
watch([query,labelFilter,statusFilter,sortKey,sortOrder],()=>{if(!restoringList){currentPage.value=1;scheduleListPersist()}},{flush:'sync'})
watch([currentPage,pageSize],scheduleListPersist,{flush:'sync'})
watch(contextKey,(next,previous)=>{
  cancelPendingEdit()
  if(previous&&JSON.parse(previous)[0].length){listContexts.set(previous,currentList());listWindows.set(previous,loadedPages.value)}
  cancelListPersist();revision++;controller?.abort();listRefreshing=false;rows.value=[];listBuckets.value={};listLoadingClusters.value=[];loading.value=false;continuation.value={};loadedPages.value=listWindows.get(next)??1;error.value='';lastRefreshed.value='';listSnapshotState.value='';lastViewedRow.value=''
  const explicit=kubeListQueryKeys.some(key=>route.query[key]!==undefined)
  // 连续输入后立即切换时，URL 防抖可能尚未完成；同一历史记录优先恢复最后的内存状态。
  const snapshot=listSnapshots.get(next),sameEntry=snapshot?.path===route.fullPath&&typeof snapshot?.path==='string'&&(typeof snapshot.position!=='number'||snapshot.position===router.options?.history?.state?.position)
  listSnapshots.delete(next)
  restoreList(explicit&&!sameEntry?rememberedListState(route.query):listContexts.get(next)??rememberedListState({}))
  closeDetails();editorOpen.value=false;yamlOpen.value=false;scaleOpen.value=false;stream.value.open=false;nodeRemoval.value=undefined
  void refresh();persistList()
})
watch(()=>JSON.stringify(kubeListQuery(readKubeListState(route.query))),()=>{if(selectionReady.value){cancelListPersist();restoreList(rememberedListState(route.query))}})
async function leaveWorkspace(){
  if(imageEdit.value){if(!await imageEditor.value?.confirmLeave())return false;imageEdit.value=undefined}
  if(yamlOpen.value){const allowed=await yamlRef.value?.confirmLeave();if(!allowed)return false;yamlOpen.value=false}
  if(!editorOpen.value)return true
  const allowed=await editorRef.value?.confirmLeave();if(allowed)editorOpen.value=false;return Boolean(allowed)
}
onBeforeRouteLeave?.(leaveWorkspace);onBeforeRouteUpdate?.(leaveWorkspace)

watch(()=>[route.query.cluster,route.query.namespace,route.query.scope],()=>{if(selectionReady.value){applyScopeQuery();storeScope(false)}},{deep:true})

function hideSecret(){secretController?.abort();secretController=undefined;secretValues.value=undefined}
watch(()=>can('kubernetes.config.read')&&can('kubernetes.secret.read'),allowed=>{if(!allowed)hideSecret()},{flush:'sync'})
let retryPendingDetail: (() => Promise<void>) | undefined
function closeDetails() { retryPendingDetail=undefined;detailSnapshotPending.value=false;detailSnapshot.value={};cancelPendingEdit();const origin=lastViewedRow.value;void nextTick(()=>{const row=[...resourcePanel.value?.querySelectorAll<HTMLElement>('[data-resource-key]')??[]].find(item=>item.dataset.resourceKey===origin);row?.querySelector<HTMLButtonElement>('.resource-name')?.focus({preventScroll:true})}); detailRevision++;detailController?.abort(); detailOpen.value=false; detail.value=undefined;detailCluster.value='';detailType.value=undefined;detailOrigin.value='';detailHistory.value=[]; workloadSelections.value={};templateContainerSelections.value={}; hideSecret(); relatedPods.value=[]; events.value=[]; detailError.value='';detailSyncError.value='';relatedLoading.value=false }
function nsOf(object:KubeObject) { return object.metadata.namespace ?? '' }
async function openDetails(object:KubeObject, tab='basic',type=activeType.value,follow=false, preferDeployment=!follow) {
  if (!type||!can(`${type.permission}.read`)||!selectedClusters.value.includes(clusterOf(object))) return
  detailSnapshotPending.value=Boolean(retryPendingDetail&&detail.value?.metadata.uid===object.metadata.uid)
  retryPendingDetail=undefined
  cancelPendingEdit()
  eventsLoading.value=false
  if(!follow){detailHistory.value=[];namespaceRelatedResource.value='';detailOrigin.value=kubeKey(object);lastViewedRow.value=kubeKey(object)}
  const preserve=follow&&detail.value?.metadata.uid===object.metadata.uid&&detailType.value?.resource===type.resource
  const previous=preserve&&detail.value?.apiVersion ? detail.value : undefined
  if(!previous)detailSnapshot.value={}
  const current=++detailRevision, id=clusterOf(object), actor=workloadActor()
  detailCluster.value=id
  const overviewTab=type.group==='workloads'&&['pods','diagnostics'].includes(tab)?'basic':tab
  const resolveDeployment=preferDeployment&&type.resource==='pods'&&overviewTab==='basic'
  detailController?.abort();const request=new AbortController();detailController=request
  const isCurrent=()=>mounted&&current===detailRevision&&!request.signal.aborted&&actor===workloadActor()&&can(`${type.permission}.read`)
  detailOpen.value=true; detailLoading.value=true; detailError.value='';detailSyncError.value=''; hideSecret(); detailTab.value=object.kind==='Node'&&tab==='basic'?'monitor':overviewTab; if(!preserve){relatedPods.value=[];events.value=[];templateSection.value='containers'} eventsError.value=false;relatedLoaded.value=false;relatedError.value='';relatedPartial.value=false;relatedLoading.value=false;lastRelatedSync=0
  // 归属核验完成前只显示加载态，避免先渲染 Pod 详情再切换到 Deployment。
  detail.value=withKubeCluster(resolveDeployment?{kind:object.kind,metadata:object.metadata}:object,id);detailType.value=type
  try {
    const {data,headers}=await client.get<KubeResourceDetail>(resourceURL(id,type,object.metadata.name),{
      params:{namespace:nsOf(object),...(resolveDeployment?{include_deployment:true}:{})},signal:request.signal,
    })
    if (!isCurrent()) return
    detailSnapshotPending.value=false
    if(object.metadata.uid&&object.metadata.uid!==data.object.metadata.uid){detailError.value=t('k8s.resourceChanged');return}
    let target=data.object, targetType=type
    if(resolveDeployment&&(target.kind!=='Pod'||target.metadata.name!==object.metadata.name||nsOf(target)!==nsOf(object))){
      throw new KubeResourceChanged(t('k8s.resourceChanged'))
    }
    if(resolveDeployment&&data.deployment){
      const deployment=data.deployment.object, revisionUID=data.deployment.replica_set_uid
      if(deployment?.kind!=='Deployment'||!deployment.metadata?.uid||!deployment.metadata.name||!revisionUID||nsOf(deployment)!==nsOf(object)||!data.object.metadata.uid){
        throw new KubeResourceChanged(t('k8s.resourceChanged'))
      }
      target=deployment
      targetType=kubeTypes.find(item=>item.resource==='deployments')!
      workloadSelections.value[id+deployment.metadata.uid]={revisionUID,podUID:data.object.metadata.uid,containerName:'',podTab:'summary'}
    }else if(resolveDeployment&&data.deployment===undefined&&data.object.metadata.ownerReferences?.some((owner:KubeObject)=>owner.controller===true&&owner.kind==='ReplicaSet')){
      throw new KubeResourceChanged(t('k8s.podDeploymentUnavailable'))
    }
    detailType.value=targetType;detail.value=withKubeCluster(target,id);detailSnapshot.value=readKubeSnapshotMeta(headers)
    if (targetType.resource!=='secrets') void loadEvents(id,targetType,target,current,request.signal)
    if(needsRelatedPods.value)void loadRelatedPods(id,target,current,request.signal)
  } catch (err) {
    if(isCurrent()){
      const pending=kubeSnapshotPending(err)
      detailSnapshotPending.value=pending&&!previous
      if(pending){
        retryPendingDetail=()=>openDetails(object,tab,type,true,preferDeployment)
        if(previous){detail.value=previous;detailSnapshot.value={...detailSnapshot.value,stale:true}}
      }
      else detailError.value=kubeErrorMessage(err)
    }
  }
  finally {
    if(mounted&&current===detailRevision){
      detailLoading.value=false
      if(isCurrent())void loadWorkloadServices()
    }
  }
}
function canFollow(reference?:KubeReference){const type=kubeTypes.find(item=>item.resource===reference?.resource);return Boolean(type&&can(`${type.permission}.read`))}
function canFollowWorkloadRuntime(reference:KubeReference){
  const object=detail.value
  if(reference.resource==='pods'&&object){
    if(object.kind==='Deployment')return false
    if(object.kind==='Pod'&&reference.name===object.metadata.name&&(reference.namespace??'')===nsOf(object)&&(!reference.uid||reference.uid===object.metadata.uid))return false
  }
  return canFollow(reference)
}
async function followReference(reference:KubeReference){
  const type=kubeTypes.find(item=>item.resource===reference.resource)
  if(!type||!canFollow(reference)||detailLoading.value)return
  if(detail.value&&detailType.value)detailHistory.value.push({object:detail.value,type:detailType.value,tab:detailTab.value,templateSection:templateSection.value,templateIdentity:templateIdentity.value,templateContainerKey:templateContainerSelections.value[templateIdentity.value]})
  await openDetails(withKubeCluster({kind:type.kind,metadata:{name:reference.name,namespace:reference.namespace,uid:reference.uid}},detailCluster.value),'basic',type,true,true)
}
async function followFromRow(object:KubeObject,reference:KubeReference){
  if(!activeType.value||!canFollow(reference))return
  detailOrigin.value=kubeKey(object);lastViewedRow.value=kubeKey(object);detailHistory.value=[{object,type:activeType.value,tab:'basic'}]
  detailCluster.value=clusterOf(object)
  const type=kubeTypes.find(item=>item.resource===reference.resource)!
  await openDetails(withKubeCluster({kind:type.kind,metadata:{name:reference.name,namespace:reference.namespace,uid:reference.uid}},detailCluster.value),'basic',type,true,true)
}
async function backDetail(){const previous=detailHistory.value.pop();if(previous){await openDetails(previous.object,previous.tab,previous.type,true);if(!detailError.value&&detail.value?.metadata.uid===previous.object.metadata.uid){templateSection.value=previous.templateSection??'containers';if(previous.templateIdentity===templateIdentity.value&&previous.templateContainerKey)templateContainerSelections.value[templateIdentity.value]=previous.templateContainerKey}}}
async function loadEvents(id:string,type:KubeType,object:KubeObject,current:number,signal:AbortSignal) {
  if(current===detailRevision)eventsLoading.value=true
  try { const {data}=await client.get<{items:KubeObject[]|null}>(`${resourceURL(id,type,object.metadata.name)}/events`,{params:{namespace:nsOf(object),uid:object.metadata.uid},signal}); if(mounted&&current===detailRevision){events.value=(data.items??[]).sort((a,b)=>String(b.lastTimestamp ?? b.eventTime).localeCompare(String(a.lastTimestamp ?? a.eventTime)));eventsError.value=false} }
  catch { if(mounted&&current===detailRevision&&!signal.aborted) eventsError.value=true }
  finally {if(mounted&&current===detailRevision)eventsLoading.value=false}
}
const hasRelatedPods=computed(()=>can('kubernetes.workload.read')&&['Node','Deployment','StatefulSet','DaemonSet','Job','CronJob','ConfigMap','Secret','PersistentVolumeClaim','Service','NetworkPolicy'].includes(detail.value?.kind??''))
async function listRelatedResources(id:string,resource:string,ns:string,signal:AbortSignal){
  const type=kubeTypes.find(item=>item.resource===resource)!,items:KubeObject[]=[]
  let next=''
  for(let page=0;page<20;page++){
    signal.throwIfAborted()
    const result=await listKubeResources(id,type,ns,next,signal)
    items.push(...result.items.map(item=>withKubeCluster(item,id)))
    next=result.continue
    if(!next)break
  }
  return {items,partial:Boolean(next)}
}
const workloadServiceScope=computed(()=>{
  const metadata=detail.value?.metadata
  if(!detailOpen.value||!workloadDetail.value||!detailCluster.value||!metadata?.uid||!metadata.namespace||metadata.namespace==='*'
    ||!can('kubernetes.workload.read')||!can('kubernetes.network.read'))return ''
  return JSON.stringify([workloadScope.value,metadata.namespace])
})
const serviceCatalog=ref<{items:KubeObject[];partial:boolean}>(),servicesError=ref(false)
const workloadServices=computed(()=>workloadServiceScope.value&&detail.value&&serviceCatalog.value
  ?relatedWorkloadServices(detail.value,serviceCatalog.value.items):[])
let serviceRequest:AbortController|undefined,lastServiceAttempt=0
watch(workloadServiceScope,()=>{
  serviceRequest?.abort();serviceRequest=undefined
  serviceCatalog.value=undefined;servicesError.value=false;lastServiceAttempt=0
  watchDirty.delete('services')
},{flush:'sync'})
watch([workloadServiceScope,detailTab],()=>{
  if(!serviceCatalog.value||watchDirty.has('services'))void loadWorkloadServices()
})
onBeforeUnmount(()=>serviceRequest?.abort())
async function loadWorkloadServices(){
  const scope=workloadServiceScope.value,object=detail.value
  if(!mounted||!scope||!object||detailTab.value!=='basic'||detailLoading.value||detailError.value||serviceRequest)return
  const request=new AbortController()
  serviceRequest=request;lastServiceAttempt=Date.now();watchDirty.delete('services')
  const isCurrent=()=>mounted&&serviceRequest===request&&!request.signal.aborted&&scope===workloadServiceScope.value
  try{
    const result=await listRelatedResources(detailCluster.value,'services',nsOf(object),request.signal)
    if(isCurrent()){serviceCatalog.value=result;servicesError.value=false}
  }catch(error){
    if(!isCurrent())return
    if(axios.isAxiosError(error)&&(error.response?.status===401||error.response?.status===403))serviceCatalog.value=undefined
    servicesError.value=true
  }
  finally{if(serviceRequest===request){serviceRequest=undefined;scheduleWatchFlush()}}
}
async function loadRelatedPods(id:string,object:KubeObject,current:number,signal:AbortSignal) {
  if(relatedLoading.value)return
  relatedLoading.value=true;relatedError.value=''
  try {
    const [result,jobs]=await Promise.all([listRelatedResources(id,'pods',object.kind==='Node'?'*':nsOf(object),signal),object.kind==='CronJob'?listRelatedResources(id,'jobs',nsOf(object),signal):Promise.resolve({items:[],partial:false})])
    const jobUIDs=jobs.items.filter(job=>(job.metadata.ownerReferences??[]).some((owner:KubeObject)=>owner.uid===object.metadata.uid)).map(job=>String(job.metadata.uid))
    if(mounted&&current===detailRevision){relatedPods.value=result.items.filter(pod=>relatedPodMatch(object,pod,jobUIDs));relatedPartial.value=result.partial||jobs.partial;relatedLoaded.value=true;lastRelatedSync=Date.now()}
  } catch { if(mounted&&current===detailRevision&&!signal.aborted) relatedError.value=t('k8s.relatedFailed') }
  finally{if(mounted&&current===detailRevision)relatedLoading.value=false}
}
watch(detailTab,(tab,previous)=>{if(previous==='data'&&tab!=='data')hideSecret();if(needsRelatedPods.value&&detail.value&&!detailLoading.value&&!relatedLoaded.value&&detailController)void loadRelatedPods(detailCluster.value,detail.value,detailRevision,detailController.signal)},{flush:'sync'})
function retryRelatedPods(){if(detail.value&&detailController&&!detailLoading.value)void loadRelatedPods(detailCluster.value,detail.value,detailRevision,detailController.signal)}
function refreshWorkloadPods(){
  if(detailLoading.value)return
  if(detail.value?.kind==='Pod')refreshDetail()
  else retryRelatedPods()
}
function cancelPendingEdit(){
  editRevision++;editController?.abort();editController=undefined;editorLoading.value=false
  if(editBusyKey&&busy.value===editBusyKey)busy.value=''
  editBusyKey=''
}
async function edit(object?:KubeObject,type=activeType.value) {
  if(!mounted||busy.value||editorLoading.value||editorOpen.value||yamlOpen.value||!type)return
  if(object?!type.update||!can(`${type.permission}.read`)||!can(`${type.permission}.update`):!type.create||!can(`${type.permission}.create`))return
  if(!object&&!singleCluster.value)return
  const target={cluster:object?clusterOf(object):singleCluster.value!.id,namespace:object?nsOf(object):namespace.value,type:{...type},name:object?.metadata.name,uid:object?.metadata.uid},context=contextKey.value
  if(!object){
    editorContext.value={cluster:target.cluster,namespace:namespace.value,type:target.type,object:object?JSON.parse(JSON.stringify(object)):undefined};editorOpen.value=true;return
  }
  if(!target.cluster||!selectedClusters.value.includes(target.cluster))return
  if(!target.uid||!target.name){message.error(t('k8s.resourceChanged'));return}
  cancelPendingEdit();const request=new AbortController(),current=++editRevision;editController=request;editorLoading.value=true;editBusyKey=target.uid;busy.value=target.uid
  const isCurrent=()=>mounted&&current===editRevision&&!request.signal.aborted&&context===contextKey.value&&selectedClusters.value.includes(target.cluster)&&busy.value===target.uid&&!editorOpen.value&&!yamlOpen.value&&can(`${target.type.permission}.read`)&&can(`${target.type.permission}.update`)
  try{
    const {data}=await client.get<{object:KubeObject}>(resourceURL(target.cluster,target.type,target.name),{params:{namespace:target.namespace},signal:request.signal,timeout:30_000})
    if(!isCurrent())return
    if(data.object.metadata.uid!==target.uid||data.object.metadata.name!==target.name||nsOf(data.object)!==target.namespace){message.error(t('k8s.resourceChanged'));return}
    editorContext.value={cluster:target.cluster,namespace:target.namespace,type:target.type,object:JSON.parse(JSON.stringify(data.object))};editorOpen.value=true
  }catch(err){if(isCurrent())message.error(kubeErrorMessage(err))}
  finally{if(current===editRevision){editorLoading.value=false;editController=undefined;if(busy.value===target.uid)busy.value='';editBusyKey=''}}
}
function refreshDetail(){detailRefresh.value++;if(retryPendingDetail){void retryPendingDetail();return}if(detail.value)void openDetails(detail.value,detailTab.value,detailType.value,true)}
function syncNamespaceResources(){
  if(detailPresented.value&&detail.value?.kind==='Namespace'&&detailTab.value==='basic')detailRefresh.value++
}
async function saved() { await refresh();void refreshOverview(false,true); if(detailOpen.value&&detail.value) await openDetails(detail.value,detailTab.value,detailType.value,true); if(activeType.value?.resource==='namespaces') void loadNamespaces() }
function openWorkloadImages(){
  const object=detail.value,type=detailType.value
  if(!detailPresented.value||!object?.metadata.uid||!type||!supportsWorkloadImageEdit(type)||busy.value||detailLoading.value||detailError.value||detailSyncError.value)return
  if(!can('kubernetes.workload.read')||!can('kubernetes.workload.update'))return
  imageEdit.value={cluster:detailCluster.value,type,object:JSON.parse(JSON.stringify(object))}
}
function openWorkloadManifest(pod?:KubeObject){
  if(!detailPresented.value||detailLoading.value||detailError.value||detailSyncError.value||!can('kubernetes.workload.read'))return
  const object=pod?currentVisiblePod(pod):detail.value
  if(object?.metadata.uid)manifestObject.value=object
}
function openRevisionManifest(revision:KubeObject) {
  const object=detail.value
  if(!detailPresented.value||detailLoading.value||detailError.value||detailSyncError.value||!can('kubernetes.workload.read')||
    object?.kind!=='Deployment'||revision.kind!=='ReplicaSet'||!revision.metadata?.uid||nsOf(revision)!==nsOf(object))return
  if(revision.metadata.ownerReferences?.some((owner:KubeObject)=>owner.controller===true&&owner.kind==='Deployment'&&owner.uid===object.metadata.uid))manifestObject.value=revision
}
function editWorkloadManifest(){
  if(manifestObject.value?.metadata.uid!==detail.value?.metadata.uid)return
  manifestObject.value=undefined
  editYaml()
}
function removeRelatedPod(pod:KubeObject){
  const current=currentVisiblePod(pod)
  if(current&&can('kubernetes.workload.delete'))remove(current,podResourceType)
}
function deleteRevisionPods(revision:WorkloadRevision,pods:KubeObject[]){
  const object=detail.value
  if(!object||object.kind!=='Deployment'||!pods.length||!can('kubernetes.workload.delete'))return
  const id=detailCluster.value, scope=workloadScope.value, namespace=nsOf(object)
  const signal=detailController?.signal
  const valid=()=>mounted&&detailPresented.value&&workloadScope.value===scope&&!signal?.aborted&&can('kubernetes.workload.delete')
    &&workloadSelections.value[id+object.metadata.uid]?.revisionUID===revision.uid
  const podIDs=new Set(pods.map(pod=>pod.metadata.uid))
  const currentPods=()=>revisionOwnedPods(relatedPods.value,revision.uid,namespace)
  const verify=()=>{
    const targets=currentPods()
    return valid()&&!busy.value&&!detailLoading.value&&!detailError.value&&!detailSyncError.value
      &&relatedLoaded.value&&!relatedLoading.value&&!relatedError.value&&!relatedPartial.value
      &&targets.length===podIDs.size&&targets.every(pod=>podIDs.has(pod.metadata.uid)&&!pod.metadata.deletionTimestamp)
  }
  if(!verify())return
  const action=t('k8s.workloadDeleteReplicaPods')
  Modal.confirm({
    title:action,
    content:h('div',[h('p',`${detailClusterInfo.value?.name} / ${namespace} / ${revision.name}`),h('p',t('k8s.workloadDeleteReplicaPodsHint',{count:podIDs.size}))]),
    okText:action,okButtonProps:{danger:true},cancelText:t('k8s.cancel'),
    async onOk(){
      if(!verify()){message.error(t('k8s.resourceChanged'));return}
      busy.value=kubeKey(object)
      let succeeded=0
      const failures:string[]=[]
      try {
        for(let offset=0;offset<pods.length&&valid();offset+=4){
          const results=await Promise.allSettled(pods.slice(offset,offset+4).map(pod=>
            withFreshKubeResource(id,podResourceType,pod,t('k8s.resourceChanged'),current=>{
              if(!valid()||current.metadata.deletionTimestamp||!revisionOwnedPods([current],revision.uid,namespace).length)throw new KubeResourceChanged(t('k8s.resourceChanged'))
              return client.delete(resourceURL(id,podResourceType,pod.metadata.name),{params:{namespace},data:identityOf(current),signal})
            },signal)))
          for(const result of results) {
            if(result.status==='fulfilled')succeeded++
            else failures.push(kubeErrorMessage(result.reason))
          }
        }
        if(valid()){
          if(failures.length)message.warning(`${t('k8s.workloadDeleteReplicaPodsResult',{succeeded,failed:failures.length})} ${failures[0]}`)
          else message.success(t('k8s.submitted'))
          retryRelatedPods()
        }
      } finally {busy.value=''}
    },
  })
}
function showRemoveNode(object:KubeObject){if(busy.value||!can('kubernetes.node.delete'))return;nodeRemoval.value={cluster:clusterOf(object),object};nodeName.value='';agentStopped.value=false;nodeRemovalResult.value=undefined}
watch(()=>can('kubernetes.node.delete'),allowed=>{if(!allowed){nodeRemoval.value=undefined;nodeRemovalResult.value=undefined}})
async function removeNode(){
  const target=nodeRemoval.value,type=kubeTypes[0]!
  if(nodeRemovalResult.value?.status==='succeeded'){nodeRemoval.value=undefined;return}
  if(!target||!can('kubernetes.node.delete')||!agentStopped.value||nodeName.value!==target.object.metadata.name||busy.value)return
  busy.value=kubeKey(target.object)
  nodeRemovalResult.value={status:'submitting',message:'正在移除节点记录…'}
  try{
    await withFreshKubeResource(target.cluster,type,target.object,t('k8s.resourceChanged'),current=>client.delete(`/kubernetes/clusters/${encodeURIComponent(target.cluster)}/nodes/${encodeURIComponent(target.object.metadata.name)}`,{data:{...identityOf(current),name:nodeName.value,agent_stopped:true}}))
    if(!mounted||nodeRemoval.value!==target||!selectedClusters.value.includes(target.cluster))return
    nodeRemovalResult.value={status:'succeeded',message:'节点记录已移除，未卸载主机上的 K3s。'}
    message.success(t('k8s.submitted'));await saved()
  }catch(err){if(mounted&&nodeRemoval.value===target){const detail=kubeErrorMessage(err);nodeRemovalResult.value={status:'failed',message:detail};message.error(detail)}}finally{busy.value=''}
}
function confirmAction(object:KubeObject,action:string,type=activeType.value) {
  if(busy.value)return
  const id=clusterOf(object)
  if (!type||!id) return
  const actionName=t(`k8s.${action}`)
  Modal.confirm({title:t('k8s.confirmTitle',{action:actionName,name:object.metadata.name}),content:h('div',[h('p',`${clusterName(id)} / ${nsOf(object)||'—'} / ${type.kind}`),h('p',action==='cordon'?t('k8s.nodeUnschedulable'):t('k8s.confirmHint'))]),okText:actionName,cancelText:t('k8s.cancel'),async onOk(){ await runAction(id,type,object,action) }})
}
async function runAction(id:string,type:KubeType,object:KubeObject,action:string,replicas?:number) {
  busy.value=kubeKey(object)
  try { await withFreshKubeResource(id,type,object,t('k8s.resourceChanged'), current=>client.post(`${resourceURL(id,type,object.metadata.name)}/actions`,{...identityOf(current),action,replicas},{params:{namespace:nsOf(object)}})); message.success(t('k8s.submitted')); if(mounted&&selectedClusters.value.includes(id)) await saved() }
  catch(err){message.error(kubeErrorMessage(err));throw err} finally {busy.value=''}
}
function remove(object:KubeObject,type=activeType.value) {
  if(busy.value)return
  const id=clusterOf(object),actor=workloadActor()
  if(!id||!selectedClusters.value.includes(id)||!type||!type.delete||!can(`${type.permission}.delete`)) return
  const hint = t(type.resource === 'serviceaccounts' ? 'k8s.deleteServiceAccount'
    : type.resource === 'namespaces' ? 'k8s.deleteNamespace'
      : type.group === 'namespaces' ? 'k8s.deleteNamespacePolicy'
        : type.permission === 'kubernetes.storage' ? 'k8s.deleteStorage' : 'k8s.deleteHint')
  Modal.confirm({title:t('k8s.confirmTitle',{action:t('k8s.remove'),name:object.metadata.name}),content:h('div',[h('p',`${clusterName(id)} / ${nsOf(object)||'—'} / ${type.kind}`),h('p',hint)]),okText:t('k8s.remove'),okButtonProps:{danger:true},cancelText:t('k8s.cancel'),async onOk(){
    const valid=()=>mounted&&selectedClusters.value.includes(id)&&actor===workloadActor()&&can(`${type.permission}.delete`)
    if(busy.value||!valid())return
    busy.value=kubeKey(object)
    try {
      await withFreshKubeResource(id,type,object,t('k8s.resourceChanged'),current=>{
        if(!valid())throw new KubeResourceChanged(t('k8s.resourceChanged'))
        return client.delete(resourceURL(id,type,object.metadata.name),{params:{namespace:nsOf(object)},data:identityOf(current)})
      })
      if(valid()){
        if(detailCluster.value===id&&detail.value?.metadata.uid===object.metadata.uid)closeDetails()
        else if(type.resource==='pods'&&workloadDetail.value)retryRelatedPods()
        void refresh();void refreshOverview(false,true)
        if(type.resource==='namespaces')void loadNamespaces()
      }
    }
    catch(err){message.error(kubeErrorMessage(err));throw err}finally{busy.value=''}
  }})
}
function showScale(object:KubeObject,type=activeType.value) {
  if(!type||busy.value||!selectedClusters.value.includes(clusterOf(object))||!can(`${type.permission}.execute`))return
  scaleTarget.value={object,type,cluster:clusterOf(object),actor:workloadActor()}
  scaleValue.value=scaleDesired.value??null
  scaleOpen.value=true
}
async function scale() {
  const target=scaleTarget.value,value=scaleValue.value
  if(!scaleOpen.value||!target||busy.value||!selectedClusters.value.includes(target.cluster)||target.actor!==workloadActor()||
    !can(`${target.type.permission}.execute`)||scaleDesired.value===undefined||value===null||value===scaleDesired.value)return
  if(!Number.isInteger(value)||value<0||value>1000){message.error(t('k8s.invalidReplicas'));return}
  try{await runAction(target.cluster,target.type,target.object,'scale',value);scaleOpen.value=false}catch{}
}
function podStreamPath(pod:KubeObject, terminal=false, files=false) {
  const choice=selectedPodContainer(pod),container=choice?.name
  const allowed=files?can('terminal.file.read')&&can('kubernetes.workload.execute'):can('terminal.open')
  if(!clusterOf(pod)||!selectedClusters.value.includes(clusterOf(pod))||!container||!pod.metadata.uid||!can('kubernetes.workload.read')||terminal&&(!allowed||!choice.running||pod.metadata.deletionTimestamp))return ''
  const parts=[clusterOf(pod),nsOf(pod),pod.metadata.name,container].map(value=>encodeURIComponent(value))
  const project=encodeURIComponent(localStorage.getItem('edo.project')??'')
  const path=terminal ? `/api/v1/terminals/kubernetes/${parts[0]}/namespaces/${parts[1]}/pods/${parts[2]}/containers/${parts[3]}/ws` : `/api/v1/kubernetes/clusters/${parts[0]}/namespaces/${parts[1]}/pods/${parts[2]}/containers/${parts[3]}/logs/ws`
  return `${path}?project_id=${project}&pod_uid=${encodeURIComponent(pod.metadata.uid)}`
}
function openStream(pod:KubeObject, terminal=false, files=false) {
  if(!can('kubernetes.workload.read'))return
  const choice=selectedPodContainer(pod),container=choice?.name
  if(!container)return
  if(terminal&&(!choice.running||pod.metadata.deletionTimestamp)){message.warning(t('k8s.state_notReady'));return}
  const path=podStreamPath(pod,terminal,files)
  if(path)stream.value={open:true,terminal,files,path,title:`${pod.metadata.name} / ${container}`}
}
function openWorkloadStream(pod:KubeObject,container:string,terminal=false,files=false){
  if(!workloadDetail.value)return
  const current=currentVisiblePod(pod)
  if(!current||!podContainerChoices(current).some(item=>item.name===container))return
  selectedContainer.value[kubeKey(current)]=container;openStream(current,terminal,files)
}
function selectedPodContainer(pod:KubeObject){const choices=podContainerChoices(pod),name=selectedContainer.value[kubeKey(pod)];return name===undefined?choices[0]:choices.find(item=>item.name===name)}
function selectedPodContainerName(pod:KubeObject){return selectedContainer.value[kubeKey(pod)]??selectedPodContainer(pod)?.name??''}
function missingPodContainer(pod:KubeObject){return Boolean(selectedPodContainerName(pod))&&!selectedPodContainer(pod)}
function rememberTemplatePodContainer(containerName:string){
  const pod=detail.value
  if(pod?.kind!=='Pod'||!currentVisiblePod(pod)||!podContainerChoices(pod).some(item=>item.name===containerName))return
  workloadSelections.value[workloadSelectionKey.value]={revisionUID:'',podUID:pod.metadata.uid,containerName,podTab:workloadSelection.value?.podTab??'summary'}
}
function currentVisiblePod(pod:KubeObject){
  if(!detailOpen.value||busy.value||detailLoading.value||detailError.value||detailSyncError.value||!can('kubernetes.workload.read')||!pod.metadata.uid)return
  const matches=(item:KubeObject)=>item.metadata.uid===pod.metadata.uid&&item.metadata.name===pod.metadata.name&&nsOf(item)===nsOf(pod)
  if(detail.value?.kind==='Pod')return matches(detail.value)?detail.value:undefined
  if(!relatedLoading.value&&!relatedError.value)return relatedPods.value.find(matches)
}
function chooseRelatedPodContainer(pod:KubeObject,name:string){
  const current=currentVisiblePod(pod)
  if(current&&podContainerChoices(current).some(item=>item.name===name))selectedContainer.value[kubeKey(current)]=name
}
function allowedRelatedPodStream(pod:KubeObject,terminal=false){
  const current=currentVisiblePod(pod),choice=current?selectedPodContainer(current):undefined
  return Boolean(current&&choice&&(!terminal||can('terminal.open')&&choice.running&&!current.metadata.deletionTimestamp))
}
function openRelatedPodStream(pod:KubeObject,terminal=false){const current=currentVisiblePod(pod);if(current&&allowedRelatedPodStream(current,terminal))openStream(current,terminal)}
async function reveal() {
  const object=detail.value,type=detailType.value,id=detailCluster.value,current=detailRevision
  const inContext=()=>mounted&&current===detailRevision&&detailOpen.value&&detailTab.value==='data'&&can('kubernetes.config.read')&&can('kubernetes.secret.read')
  if(!object||object.kind!=='Secret'||type?.resource!=='secrets'||!inContext())return
  let request:AbortController|undefined
  Modal.confirm({title:t('k8s.secretConfirm'),content:t('k8s.secretAudit'),cancelText:t('k8s.cancel'),okText:t('k8s.reveal'),onCancel(){if(request&&secretController===request)hideSecret()},async onOk(){
    if(!inContext())return
    hideSecret();request=new AbortController();const active=request;secretController=active
    // 请求身份与当前详情同时有效，取消或切回原标签也不复用旧响应。
    const isCurrent=()=>inContext()&&secretController===active&&!active.signal.aborted
    try {
      const {data}=await client.get<{object:KubeObject}>(`${resourceURL(id,type,object.metadata.name)}/secret`,{params:{namespace:nsOf(object)},signal:active.signal})
      if(!isCurrent())return
      if(data.object.metadata.uid!==object.metadata.uid||data.object.metadata.resourceVersion!==object.metadata.resourceVersion)throw new KubeResourceChanged(t('k8s.resourceChanged'))
      secretValues.value=Object.fromEntries(Object.entries(data.object.data??{}).map(([key,value])=>{try{return[key,new TextDecoder().decode(Uint8Array.from(atob(String(value)),char=>char.charCodeAt(0)))]}catch{return[key,'[binary]']}}))
    }catch(err){if(isCurrent()){message.error(kubeErrorMessage(err));throw err}}
    finally{if(secretController===active)secretController=undefined}
  }})
}
const detailPods=computed<KubeObject[]>(()=>(detail.value?.kind==='Pod'?[detail.value]:relatedPods.value).map(object=>({...object,id:kubeKey(object),cells:resourceCells(object,t),state:resourceStatus(object,t)})))
const podColumns=computed(()=>resourceColumns(kubeTypes.find(type=>type.resource==='pods')!,t).filter(column=>!['namespace','images'].includes(column.key)))
const detailStatus=computed(()=>detail.value?resourceStatus(detail.value,t):undefined)
const facts=computed(()=>{const object=detail.value;if(!object)return[];return[{label:t('k8s.cluster'),value:detailClusterInfo.value?.name},{label:t('k8s.namespace'),value:nsOf(object)||t('k8s.clusterScope')},{label:'Kind / API',value:`${object.kind} / ${object.apiVersion??detailType.value?.apiVersion??'—'}`},{label:'UID',value:object.metadata.uid},{label:t('k8s.resourceVersion'),value:object.metadata.resourceVersion},{label:t('k8s.age'),value:formatDateTime(object.metadata.creationTimestamp)}]})
const annotations=computed(()=>Object.entries(detail.value?.metadata.annotations??{}).filter(([key])=>key!=='kubectl.kubernetes.io/last-applied-configuration'))
async function syncDetails(){
  const object=detail.value,type=detailType.value,signal=detailController?.signal,current=detailRevision
  if(detailOpen.value&&retryPendingDetail&&!detailLoading.value){await retryPendingDetail();return}
  if(!detailOpen.value||!object||!type||!signal||detailLoading.value||detailSyncing||detailError.value||object.kind==='Secret')return
  detailSyncing=true
  try{
    const {data,headers}=await client.get<{object:KubeObject}>(resourceURL(detailCluster.value,type,object.metadata.name),{params:{namespace:nsOf(object)},signal})
    if(!mounted||current!==detailRevision)return
    if(data.object.metadata.uid!==object.metadata.uid){detailSyncError.value=t('k8s.resourceChanged');return}
    detail.value=withKubeCluster(data.object,detailCluster.value);detailSyncError.value='';detailSnapshot.value=readKubeSnapshotMeta(headers)
    if(detailTab.value==='events'||workloadDetail.value&&detailTab.value==='basic')void loadEvents(detailCluster.value,type,data.object,current,signal)
    if(needsRelatedPods.value&&Date.now()-lastRelatedSync>10_000)void loadRelatedPods(detailCluster.value,data.object,current,signal)
  }catch(err){if(mounted&&current===detailRevision&&!signal.aborted){if(kubeSnapshotPending(err))detailSnapshot.value={...detailSnapshot.value,stale:true};else detailSyncError.value=kubeErrorMessage(err)}}finally{detailSyncing=false;scheduleWatchFlush()}
}
// 列表按渲染后的分页取对象，目录只接收增删。详情可保留不在当前页的对象。
const visibleObjects=computed(()=>displayRows.value.slice((currentPage.value-1)*pageSize.value,currentPage.value*pageSize.value))
// 抽屉的关联资源按当前子页和对象所在命名空间单独登记，不能把列表扩成整个集群。
const visibleRelatedPods=ref<string[]>([]),visibleNamespaceRows=ref<string[]>([])
function inventoryName(object:KubeObject){return `${nsOf(object)}/${object.metadata.name}`}
function observeRelatedPods(rows:KubeObject[]){visibleRelatedPods.value=rows.map(inventoryName)}
function observeNamespaceRows(rows:KubeObject[]){visibleNamespaceRows.value=rows.map(inventoryName)}
watch([workloadSelectionKey,namespaceRelatedResource],()=>{
  visibleNamespaceRows.value=[]
  visibleRelatedPods.value=[]
},{flush:'sync'})
const relatedResources=computed<KubeWatchResources>(()=>{
  const target=detail.value,result:KubeWatchResources={}
  if(!detailOpen.value||!target||!detailCluster.value)return result
  if(needsRelatedPods.value){
    const revision=workloadSelection.value?.revisionUID
    const pods=target.kind==='Deployment'&&revision?revisionOwnedPods(relatedPods.value,revision,nsOf(target)):relatedPods.value
    result.pods=workloadDetail.value?pods.map(inventoryName):visibleRelatedPods.value
    if(target.kind==='CronJob')result.jobs=[]
    if(target.kind==='Deployment')result.replicasets=[]
  }
  if(detailTab.value==='basic'){
    if(target.kind==='Namespace'){
      const types=namespaceResourceTypes.value
      const kind=types.find(item=>item.resource===namespaceRelatedResource.value)??types[0]
      if(kind)result[kind.resource]=visibleNamespaceRows.value
    }
    if(workloadServiceScope.value)result.services=workloadServices.value.map(inventoryName)
  }
  return result
})
const watchScopes=computed(()=>{
  const visible=new Set<string>()
  if(group.value==='overview')for(const scope of queryScopes.value)visible.add(scope.cluster)
  else if(showNodeTopology.value)for(const item of topologyClusters.value)visible.add(item.id)
  else {
    for(const row of visibleObjects.value)visible.add(clusterOf(row))
    if(!visible.size)for(const scope of queryScopes.value.slice(0,pageSize.value))visible.add(scope.cluster)
  }
  if(detailOpen.value&&detailCluster.value)visible.add(detailCluster.value)
  const scopes:Array<{cluster:string;namespaces:string[];related?:boolean}>=queryScopes.value.filter(scope=>visible.has(scope.cluster))
  const catalog=visibleCatalog.value
  if(catalog&&clusters.value.some(item=>item.id===catalog&&item.is_active)&&!scopes.some(scope=>scope.cluster===catalog)){
    scopes.push({cluster:catalog,namespaces:['*']})
  }
  if(detail.value&&Object.keys(relatedResources.value).length){
    const ns=detail.value.kind==='Namespace'?detail.value.metadata.name:nsOf(detail.value)
    scopes.push({cluster:detailCluster.value,namespaces:[ns||'*'],related:true})
  }
  return scopes
})
function inventoryResources(id:string):KubeWatchResources{
  const resources:KubeWatchResources={}
  const object=(kind:string,row:KubeObject)=>{
    const key=inventoryName(row)
    if(!resources[kind]?.includes(key))resources[kind]=[...resources[kind]??[],key]
  }
  if(id===visibleCatalog.value)resources.namespaces=[]
  const visible=visibleObjects.value.filter(row=>clusterOf(row)===id)
  if(group.value==='overview'&&queryScopes.value.some(scope=>scope.cluster===id)){
    // 概览仅展示各类总数、节点用量和 Pod 阶段，不订阅其他资源的普通修改。
    for(const type of kubeTypes)if(can(`${type.permission}.read`))resources[type.resource]=[]
  }else if(showNodeTopology.value){
    resources.nodes=[]
    if(can('kubernetes.workload.read'))resources.pods=[]
  }else if(activeType.value&&(visible.length||!visibleObjects.value.length&&queryScopes.value.some(scope=>scope.cluster===id))){
    for(const type of types.value)resources[type.resource]=[]
    for(const row of visible)object(activeType.value.resource,row)
  }
  if(detailOpen.value&&detailCluster.value===id&&detail.value&&detailType.value){
    object(detailType.value.resource,detail.value)
  }
  return resources
}

const affectedClusters={list:new Set<string>(),overview:new Set<string>(),namespaces:new Set<string>()}
type ClusterChange=keyof typeof affectedClusters
function dirtyCluster(key:ClusterChange,id:string){
  if(key==='namespaces'&&id!==visibleCatalog.value)return
  if(key!=='namespaces'&&!queryScopes.value.some(scope=>scope.cluster===id))return
  affectedClusters[key].add(id)
  watchDirty.add(key)
}
function takeClusters(key:ClusterChange){
  const affected=affectedClusters[key]
  affectedClusters[key]=new Set<string>()
  watchDirty.delete(key)
  const visible=new Set(watchScopes.value.map(scope=>scope.cluster))
  for(const id of affected)if(!visible.has(id))affected.delete(id)
  return affected
}
function clearWatchChanges(){
  watchDirty.clear()
  for(const affected of Object.values(affectedClusters))affected.clear()
}
function stopKubeWatch(){
  watchRevision++;watchController?.abort();watchController=undefined;watchHealthy.value=false
  if(watchReconnect)clearTimeout(watchReconnect);watchReconnect=undefined
  if(watchFlush)clearTimeout(watchFlush);watchFlush=undefined
  if(watchThrottle)clearTimeout(watchThrottle);watchThrottle=undefined
}
function markWatchDirty(event:KubeWatchEvent,id=cluster.value){
  watchRetry=0
  // ready/ping 只表示 EDO 的快照通知连接可用。
  if(event.type==='ready'||event.type==='ping')return
  if(event.type==='degraded'){watchDegraded.value=true;watchHealthy.value=false}
  if(event.type==='synced'){watchDegraded.value=false;watchHealthy.value=true}
  if(event.type==='reset'&&event.resource){
    const resource=event.resource
    if(resource==='namespaces')dirtyCluster('namespaces',id)
    const type=kubeTypes.find(item=>item.resource===resource)
    if(type&&can(`${type.permission}.read`)){
      dirtyCluster('overview',id)
      if(activeType.value?.resource===resource||showNodeTopology.value&&resource==='pods')dirtyCluster('list',id)
      if(id===detailCluster.value&&detailOpen.value){
        if(detailType.value?.resource===resource)watchDirty.add('detail')
        if(['pods','jobs'].includes(resource))watchDirty.add('related')
        if(resource==='services'&&workloadServiceScope.value)watchDirty.add('services')
        if(type.group==='namespaces'&&type.namespaced&&detail.value?.kind==='Namespace')watchDirty.add('namespaceResources')
      }
    }
  }else if(event.type==='reset'||event.type==='degraded'||event.type==='synced'){
    for(const key of ['list','overview','namespaces'] as const)dirtyCluster(key,id)
    if(detailOpen.value&&detailCluster.value===id)for(const key of ['detail','related','services','namespaceResources'] as const)watchDirty.add(key)
  }
  else{
    if(!('resource' in event))return
    // One working kind cannot prove that another failed kind has recovered.
    if(!watchDegraded.value)watchHealthy.value=true
    const type=kubeTypes.find(item=>item.resource===event.resource)
    if(!type||!can(`${type.permission}.read`))return
    const selection=namespaceScoped.value?scopeSelections.value[id]??[]:['*']
    if(type.namespaced&&!selection.includes('*')&&!selection.includes(event.namespace))return
    dirtyCluster('overview',id)
    if(activeType.value?.resource===event.resource)dirtyCluster('list',id)
    if(event.resource==='namespaces')dirtyCluster('namespaces',id)
    if(id===detailCluster.value&&detailOpen.value&&detail.value&&detailType.value?.resource===event.resource&&detail.value.metadata.name===event.name&&nsOf(detail.value)===event.namespace)watchDirty.add('detail')
    if(id===detailCluster.value&&detailOpen.value&&['pods','jobs'].includes(event.resource))watchDirty.add('related')
    if(id===detailCluster.value&&workloadServiceScope.value&&event.resource==='services'&&event.namespace===detail.value?.metadata.namespace)watchDirty.add('services')
    if(id===detailCluster.value&&type.group==='namespaces'&&type.namespaced&&detail.value?.kind==='Namespace'&&event.namespace===detail.value.metadata.name)watchDirty.add('namespaceResources')
  }
  scheduleWatchFlush()
}
function scheduleWatchFlush(){
  if(mounted&&watchDirty.size&&!watchFlush)watchFlush=setTimeout(()=>{watchFlush=undefined;flushWatchChanges()},500)
}
function flushWatchChanges(){
  if(!mounted||document.hidden||!autoRefresh.value||contextDisabled.value||stream.value.open)return
  if(watchDirty.has('list')&&!detailOpen.value&&!listRefreshing&&!loading.value&&!topologyLoading.value){
    const ids=takeClusters('list')
    if(ids.size){
      if(showNodeTopology.value)void loadTopology(true,ids)
      else void refresh(true,false,ids)
    }
  }
  // 仅为尚未处理的变化安排一次延后读取。频繁事件不延后已经安排的刷新。
  let delay=Infinity
  if(watchDirty.has('overview')&&!overviewPending){
    const remaining=lastOverviewAttempt+5000-Date.now()
    if(remaining>0)delay=remaining
    else{const ids=takeClusters('overview');if(ids.size)void refreshOverview(true,false,ids)}
  }
  if(watchDirty.has('namespaces')&&!namespaceRequests.size){for(const id of takeClusters('namespaces'))void loadNamespaces(false,id)}
  if(watchDirty.has('services')&&workloadServiceScope.value&&detailTab.value==='basic'){
    const remaining=lastServiceAttempt+5000-Date.now()
    if(remaining>0)delay=Math.min(delay,remaining)
    else void loadWorkloadServices()
  }
  if(Number.isFinite(delay)&&!watchThrottle)watchThrottle=setTimeout(()=>{watchThrottle=undefined;flushWatchChanges()},delay)
  if(watchDirty.delete('namespaceResources'))syncNamespaceResources()
  if((watchDirty.has('detail')||watchDirty.has('related'))&&!detailSyncing&&!detailLoading.value&&!relatedLoading.value){
    if(watchDirty.has('related'))lastRelatedSync=0
    watchDirty.delete('detail');watchDirty.delete('related')
    if(detailOpen.value&&detail.value&&detail.value.kind!=='Namespace')detailRefresh.value++
    void syncDetails()
  }
}
function startKubeWatch(resetRetry=true,resync=!resetRetry){
  stopKubeWatch();if(resetRetry){watchRetry=0;watchDegraded.value=false}
  if(!watchMounted||!mounted||document.hidden||!autoRefresh.value||!watchScopes.value.length||auth.user===null||!kubeTypes.some(type=>can(`${type.permission}.read`)))return
  const project=typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')??'',current=watchRevision,request=new AbortController()
  watchController=request
  // 各个可见范围复用当前项目的状态连接。
  const healthy=new Set<string>(),scopes=[...watchScopes.value]
  const reconnect=()=>{
    if(watchReconnect||current!==watchRevision||request.signal.aborted)return
    const delay=Math.min(30_000,1000*2**Math.min(watchRetry++,5))
    watchReconnect=setTimeout(()=>{watchReconnect=undefined;if(current===watchRevision)startKubeWatch(false)},delay)
  }
  for(const scope of scopes){
    const selection=scope.namespaces
    let resumed=false
    void streamKubeEvents(scope.cluster,selection,project,request.signal,event=>{
      if(!mounted||current!==watchRevision||request.signal.aborted)return
      if(event.type==='ready'&&!resumed&&resync)markWatchDirty({type:'reset'},scope.cluster)
      if(event.type==='ready')resumed=true
      if(scope.related&&event.type==='reset'){
        if(!event.resource||event.resource==='services')watchDirty.add('services')
        if(!event.resource||['pods','replicasets','jobs'].includes(event.resource))watchDirty.add('related')
        if(detail.value?.kind==='Namespace')watchDirty.add('namespaceResources')
        scheduleWatchFlush()
      }else markWatchDirty(event,scope.cluster)
      const key=scope.cluster+(scope.related?'/related':'')
      if(event.type==='synced')healthy.add(key)
      if(event.type==='degraded')healthy.delete(key)
      watchHealthy.value=healthy.size===scopes.length
    },undefined,()=>scope.related?relatedResources.value:inventoryResources(scope.cluster),scope.related?'related':group.value==='overview'?'overview':showNodeTopology.value?'topology':undefined).then(reconnect).catch(err=>{
      if(current!==watchRevision||request.signal.aborted)return
      healthy.delete(scope.cluster);watchHealthy.value=false
      if(!(err instanceof KubeWatchError&&[401,403].includes(err.status)))reconnect()
    })
  }
}
watch([()=>JSON.stringify([watchScopes.value,group.value,showNodeTopology.value,namespaceBrowseIdentity(),kubeTypes.filter(type=>can(`${type.permission}.read`)).map(type=>type.resource)]),autoRefresh],([,enabled],[,wasEnabled])=>{
  if(!enabled)clearWatchChanges()
  startKubeWatch(true,enabled&&!wasEnabled)
  scheduleWatchFlush()
})
// 新翻到的一页可能在后台变化过。仅对进入页面的范围做一次校准，普通数据变化不反向触发读取。
watch([currentPage,pageSize,sortKey,sortOrder,query,statusFilter,labelFilter],()=>{
  if(!watchMounted||!mounted||document.hidden||!autoRefresh.value||showNodeTopology.value||group.value==='overview'||!rows.value.length)return
  for(const id of new Set(visibleObjects.value.map(clusterOf))){
    dirtyCluster('list',id)
    dirtyCluster('overview',id)
  }
  scheduleWatchFlush()
},{flush:'post'})
watch([contextDisabled,detailOpen,detailLoading,relatedLoading,loading,topologyLoading,()=>stream.value.open],scheduleWatchFlush)
function syncVisible(){
  if(document.hidden||!autoRefresh.value)return
  flushWatchChanges()
}
function workspaceVisibility(){if(document.hidden)stopKubeWatch();else startKubeWatch(true,true)}
async function resetWorkspacePreferences(){
  preferenceOwner=''
  stopKubeWatch();clearWatchChanges();cancelListPersist()
  clusterRevision++;clusterController?.abort();resetNamespaceRead()
  revision++;controller?.abort();overviewRevision++;overviewController?.abort();overviewPending=false;overviewLoading.value=false
  rows.value=[];listBuckets.value={};overviewBuckets.value={};overviewFailures.value={};overview.value=null;namespaceCatalogs.value={};clusters.value=[];selectedClusters.value=[];selectionReady.value=false
  scopeSelections.value={};listContexts.clear();listWindows.clear();listSnapshots.clear()
  closeDetails();stream.value.open=false
  workspacePreferences.value=readKubeWorkspacePreferences(auth.user?.id,workspaceScopeKey(auth.user))
  scopeSelections.value={...workspacePreferences.value.scopes}
  autoRefresh.value=workspacePreferences.value.autoRefresh??true
  restoreList(rememberedListState({}))
  preferenceOwner=JSON.stringify([auth.user?.id??'',workspaceScopeKey(auth.user)])
  const owner=preferenceOwner
  // 切换身份后清除旧 URL 的范围，再用新身份的目录核对本地选择。
  await router.replace({query:{...withoutKubeListQuery(route.query),cluster:undefined,namespace:undefined,scope:undefined}})
  if(mounted&&owner===preferenceOwner&&auth.user?.id)void loadClusters()
}
// 后台权限校准会替换用户资料对象，只有用户或项目切换才重置工作区。
watch([()=>auth.user?.id,()=>auth.user?.project_id],()=>{void resetWorkspacePreferences()},{flush:'sync'})
function watchProjectChanged(event:StorageEvent){if(event.key==='edo.project')void resetWorkspacePreferences()}
onMounted(()=>{watchMounted=true;void loadClusters();startKubeWatch();document.addEventListener('visibilitychange',workspaceVisibility);window.addEventListener('focus',syncVisible);window.addEventListener('storage',watchProjectChanged)})
onBeforeUnmount(()=>{mounted=false;watchMounted=false;stopKubeWatch();clearWatchChanges();cancelPendingEdit();cancelListPersist();clusterRevision++;clusterController?.abort();resetNamespaceRead();revision++;detailRevision++;overviewRevision++;controller?.abort();detailController?.abort();overviewController?.abort();document.removeEventListener('visibilitychange',workspaceVisibility);window.removeEventListener('focus',syncVisible);window.removeEventListener('storage',watchProjectChanged);hideSecret();stream.value.open=false})
</script>

<template>
  <div class="kube-workspace">
    <div class="kube-workspace-grid">
    <KubeNamespaceTree data-kit-id="kube-scope" :clusters="clusters" :cluster="cluster" :namespaces="knownNamespaces" :selected="selectedNamespaces" :selected-clusters="selectedClusters" :selections="scopeSelections" :namespace-catalogs="namespaceCatalogs" :namespaced="namespaceScoped" :ready="namespaceDirectoryReady" :loading="namespaceLoading" :error="namespaceError" :disabled="contextDisabled" @cluster="selectCluster" @selection="selectNamespaces" @expand="browseNamespaces" @retry="id=>loadNamespaces(true,id)"/>
    <section ref="resourcePanel" class="resource-panel" :aria-label="t(group==='overview'?'k8s.overview':activeType?`k8s.type_${activeType.resource}`:'k8s.resources')">
      <div v-if="fromOverview" class="overview-return"><a-button type="link" :disabled="contextDisabled" @click="backToOverview"><ArrowLeft :size="14" />{{ t('k8s.backOverview') }}</a-button></div>
      <div class="resource-panel-heading">
        <div v-if="types.length>1&&group!=='overview'" ref="resourceTabBar" class="resource-type-tabs edo-segmented-tabs edo-page-tabs" role="tablist" data-kit-id="kube-types" :aria-label="t('k8s.resources')">
          <button v-for="type in types" :key="type.resource" type="button" class="edo-tab-item" role="tab"
            :aria-selected="activeType?.resource===type.resource" :aria-controls="`kube-list-${type.resource}`"
            :tabindex="activeType?.resource===type.resource?0:-1" :disabled="contextDisabled"
            @keydown="resourceTabKey($event,type.resource)" @click="selectResource(type.resource)">
            {{ t(`k8s.type_${type.resource}`) }}
            <span v-if="overview?.counts[type.resource]?.state==='ok'" class="edo-tab-count">{{ overview.counts[type.resource]?.count }}</span>
          </button>
        </div>
        <h3 v-else-if="activeType && group!=='nodes' && group!=='overview' && (group!=='namespaces'||activeType.resource!=='namespaces')">{{ t(`k8s.type_${activeType.resource}`) }}</h3>
      <a-radio-group v-if="group==='nodes'&&activeType?.resource==='nodes'" class="node-view-toggle" :value="nodeView" :disabled="contextDisabled" :aria-label="t('k8sTopology.nodeView')" size="small" button-style="solid" @change="setNodeView($event.target.value)"><a-radio-button value="list">{{ t('k8sTopology.list') }}</a-radio-button><a-radio-button value="topology">{{ t('k8sTopology.mapView') }}</a-radio-button></a-radio-group>
      <div class="resource-heading-refresh" data-kit-id="kube-refresh"><KubeSyncStatus v-if="!showNodeTopology" :message="panelSyncMessage" :failed="Boolean(panelSyncError)" /><a-checkbox v-model:checked="autoRefresh">{{ t('k8s.autoRefresh') }}</a-checkbox><a-button :loading="loading||overviewLoading||topologyRefreshing" :title="compactResourceList&&lastRefreshed?`${t('k8s.lastRefreshed')} ${formatDateTime(lastRefreshed)}`:undefined" @click="refreshAll"><RefreshCw :size="14" />{{ t('k8s.refresh') }}</a-button></div>
        <a-button data-kit-id="kube-delivery" v-if="canInspectDelivery" :disabled="!queryScopes.length" @click="deliveryDrawerOpen=true">集群发布</a-button>
        <KubeDeliveryDrawer v-if="deliveryDrawerOpen&&canInspectDelivery" :clusters="activeClusters" :scopes="queryScopes" :catalogs="namespaceCatalogs" @catalog="id=>loadNamespaces(false,id)" @close="deliveryDrawerOpen=false"/>
        <template v-if="group==='nodes'&&can('kubernetes.node.create')"><a-button :disabled="!singleCluster" :title="!singleCluster?t('k8s.selectSingleCluster'):undefined" @click="joinOpen=true">生成加入命令</a-button><a-button data-kit-id="kube-add-node" v-if="can('cluster.execute')&&can('cluster.update')&&auth.canAny(['cluster.read','deployment.read'])" type="primary" :disabled="!singleCluster" :title="!singleCluster?t('k8s.selectSingleCluster'):undefined" @click="openProvision('join')"><Plus :size="14" />{{ t('k8s.addNode') }}</a-button></template>
        <a-button data-kit-id="kube-create" v-else-if="group!=='overview'&&activeType?.create&&can(`${activeType.permission}.create`)" type="primary" :disabled="!singleCluster" :title="!singleCluster?t('k8s.selectSingleCluster'):undefined" @click="edit()"><Plus :size="14" />{{ t('k8s.create') }}{{ t(`k8s.type_${activeType.resource}`) }}</a-button>
      </div>
      <template v-if="group==='overview'">
        <a-empty v-if="selectedClusters.length&&!queryScopes.length" :description="t('k8s.selectNamespaces')" class="workspace-empty" />
        <a-empty v-else-if="!selectedClusters.length" :description="t('k8s.selectCluster')" class="workspace-empty" />
        <a-empty v-else-if="overviewSnapshotPending&&!overview" :description="t('k8s.snapshotPending')" class="workspace-empty" />
        <KubeOverview v-else :data="overview" :loading="overviewLoading" :error="overviewError" @select="selectResource" />
      </template>
      <template v-else-if="showNodeTopology"><div class="multi-cluster-topologies"><KubeNodeTopology v-for="item in topologyClusters" :key="item.id" :data="topologies[item.id]?.data??null" :loading="topologies[item.id]?.loading??false" :refreshing="topologyRefreshing&&Boolean(topologies[item.id]?.loading)" :error="topologies[item.id]?.error??''" :cluster-name="item.name" :endpoint="item.api_server" :disabled="contextDisabled" @select="node=>openDetails(withKubeCluster(node,item.id))" @refresh="loadTopology()" /><a-empty v-if="!activeClusters.length" :description="t('k8s.selectCluster')" class="workspace-empty" /></div>
        <EdoPagination v-if="activeClusters.length > 10" :current="topologyPage" :page-size="pageSize" :total="activeClusters.length" @change="changeTopologyPage" />
      </template>
      <template v-else>
      <div class="resource-list-controls" :class="{'compact-list-controls':compactResourceList}">
        <div v-if="activeType||!compactResourceList" class="list-filters" :class="{'workload-list-filters':group==='workloads'}">
          <label class="list-filter-field resource-search"><span>{{ t(compactResourceList?'common.search':'k8s.nameOrImage') }}</span><a-input ref="resourceSearchInput" v-model:value="query" allow-clear :placeholder="resourceSearchHint" :aria-label="resourceSearchHint"><template #prefix><Search :size="14" /></template></a-input></label>
          <label v-if="columns.some(column=>column.key==='status')" class="list-filter-field status-select" for="kube-workspace-status"><span>{{ t('k8s.status') }}</span><KubeSelect id="kube-workspace-status" v-model:value="statusFilter" :options="[{value:'',label:t('k8s.filterStatus')},...statusOptions]" /></label>
          <a-segmented v-if="activeType?.resource==='ingresses'" :value="labelFilter" aria-label="入口范围"
            :options="[{label:'全部',value:''},{label:'域名代理',value:'edo.io/domain-proxy=true'},{label:'PR 预览',value:'edo.io/pr-preview=true'}]"
            @change="labelFilter=String($event)" />
          <label class="list-filter-field label-search"><span>{{ t('k8s.labels') }}</span><a-input v-model:value="labelFilter" allow-clear :placeholder="compactResourceList?'app=web, tier':t('k8s.labelFilter')" :aria-label="t('k8s.labels')"><template #prefix><Filter :size="13" /></template></a-input></label>
          <a-button v-if="!compactResourceList||filtersActive" :type="compactResourceList?'text':'default'" :disabled="!filtersActive" @click="clearFilters">{{ t('k8s.clearFilters') }}</a-button>
        </div>
        <div v-if="!compactResourceList||hasContinuation||filtersActive&&activeType" class="list-meta">
          <span>
            <strong v-if="!compactResourceList">{{ activeType?.kind }}</strong>
            {{ t('k8s.filteredCount',{visible:displayRows.length,total:rows.length}) }}
            <a-tooltip v-if="hasContinuation" :trigger="['hover','focus','click']" :mouse-enter-delay="0.1" :title="t('k8s.searchLoaded')"><button type="button" class="partial-badge" :aria-label="t('k8s.searchLoaded')">{{ t('k8s.partial') }}</button></a-tooltip>
          </span>
          <span v-if="!compactResourceList">{{ t('k8s.lastRefreshed') }} {{ lastRefreshed?formatDateTime(lastRefreshed):'—' }}</span>
        </div>
      </div>
      <a-alert v-if="error&&!cluster" type="error" show-icon :message="error" class="list-alert"><template #action><a-button size="small" @click="refresh()">{{ t('k8s.refresh') }}</a-button></template></a-alert>
      <a-empty v-if="!activeType" :description="t('k8s.noPermission')" class="workspace-empty" />
      <a-empty v-else-if="!clusters.length&&!loading&&!error" :description="t('k8s.noCluster')" class="workspace-empty" />
      <ResourceTable v-else :key="contextKey" :id="`kube-list-${activeType.resource}`" keep-header v-model:current-page="currentPage" v-model:rows-per-page="pageSize" :sort-key="sortKey" :sort-order="sortOrder" @sort="sortList"
        class="kube-resource-table" :class="{ 'kube-workload-table': group === 'workloads', 'kube-compact-table':compactResourceList }"
        :rows="displayRows" :columns="columns" :loading="loading" :details="false" :empty-text="t(!selectedClusters.length?'k8s.selectCluster':activeType?.namespaced&&!queryScopes.length?'k8s.selectNamespaces':filtersActive?'k8s.noFilterResults':'k8s.empty')" :active-row-key="detailOpen?detailOrigin:lastViewedRow">
        <template #empty><div v-if="loading" class="list-loading" role="status">{{ t('k8s.loading') }}</div><a-empty v-else :description="(cluster&&error)||t(listSnapshotState==='pending'?'k8s.snapshotPending':!selectedClusters.length?'k8s.selectCluster':activeType?.namespaced&&!queryScopes.length?'k8s.selectNamespaces':filtersActive?'k8s.noFilterResults':'k8s.empty')"><template v-if="!compactResourceList"><a-button v-if="filtersActive" @click="clearFilters">{{ t('k8s.clearFilters') }}</a-button><a-button v-else-if="error" @click="refresh()">{{ t('k8s.refresh') }}</a-button></template></a-empty></template>
        <template v-for="column in columns" :key="column.key" #[`cell-${column.key}`]="{row}">
          <div v-if="column.key==='name'" class="resource-identity">
            <button class="resource-name" :title="row.metadata.name" :class="{deleting:row.metadata.deletionTimestamp}" @click="openDetails(row)">{{ row.metadata.name }}</button>
            <KubeResourceCell v-if="compactResourceList&&!hasLabelsColumn&&row.cells.labels?.text!=='—'" class="resource-label-summary" :cell="row.cells.labels" />
            <template v-if="!compactResourceList">
              <KubeResourceCell v-if="row.cells.labels?.tags?.length" class="resource-label-summary" :cell="row.cells.labels" />
              <span v-else class="edo-tag">{{ row.kind }}</span>
            </template>
          </div>
          <span v-else-if="column.key==='cluster'" v-copy-full-text class="cluster-value" :title="clusterName(clusterOf(row))">{{ clusterName(clusterOf(row)) }}</span>
          <div v-else-if="column.key==='status'" class="status-cell"><a-tag :color="row.state.tone">{{ row.state.text }}</a-tag><span v-if="row.state.reason" class="secondary status-reason">{{ row.state.reason }}</span><span v-if="row.spec?.unschedulable" class="secondary">{{ t('k8s.schedulingDisabled') }}</span></div>
          <span v-else-if="column.key==='namespace'" v-copy-full-text class="namespace-value kube-namespace-badge" :title="row.metadata.namespace">{{ row.metadata.namespace }}</span>
          <span v-else-if="column.key==='created'" class="created-at" :title="formatDateTime(row.metadata.creationTimestamp)">{{ formatDateTime(row.metadata.creationTimestamp) }}</span>
          <template v-else-if="column.key==='usage'"><KubeNodeUsage v-if="row.kind==='Node'" :node="row" :overview="rowOverview(row)" :failed="Boolean(overviewFailures[clusterOf(row)])" /><div v-else class="usage-cell"><span>{{ formatKubeCPU(overviewFailures[clusterOf(row)]?undefined:usageFor(rowOverview(row),row)?.cpu) }}</span><span class="secondary">{{ formatKubeMemory(overviewFailures[clusterOf(row)]?undefined:usageFor(rowOverview(row),row)?.memory) }}</span></div></template>
          <KubeResourceCell v-else :class="{ 'kube-secret-reference-cell': column.key === 'pullSecrets' }" :cell="row.cells[column.key]" :date="['jobTiming','lastSchedule'].includes(column.key)" :can-follow="canFollow(row.cells[column.key]?.reference)" :service-port-source="column.key==='servicePorts'?servicePortSource(row):undefined" @follow="followFromRow(row,$event)" />
        </template>
        <template v-if="hasRowActions" #actions="{row}"><KubeResourceActions v-if="activeType" :object="row" :type="activeType" :can="can" :terminal-ready="selectedPodContainer(row)?.running === true" :logs-path="podStreamPath(row)" :terminal-path="podStreamPath(row,true)" :loading="busy===row.metadata.uid||busy===kubeKey(row)" :disabled="Boolean(busy)" @details="openDetails(row)" @link="linkApplication(row)" @yaml="openDetails(row,'manifest')" @edit="edit(row)" @pods="openDetails(row,'pods')" @logs="openStream(row)" @terminal="openStream(row,true)" @action="confirmAction(row,$event)" @scale="showScale(row)" @remove="remove(row)" @remove-node="showRemoveNode(row)" /></template>
      </ResourceTable>
      <div v-if="hasContinuation" class="load-more"><span>{{ t('k8s.loaded',{count:rows.length}) }}</span><a-button :loading="loading" @click="refresh(false,true)">{{ t('k8s.loadMore') }}</a-button></div>
      </template>
    </section>
    </div>

    <ResourceDetailDrawer class="kube-detail-drawer" :class="{'kube-workload-drawer':workloadDetail}" :compact-header="workloadDetail" :width="workloadDetail?'min(1640px, 96vw)':undefined" :open="detailPresented" :title="detail?.metadata.name??''" @update:open="value=>{if(!value)closeDetails()}" @close="closeDetails">
      <template #actions>
        <a-button v-if="detailHistory.length" size="small" :disabled="detailLoading" @click="backDetail"><ArrowLeft :size="13" />{{ t('k8s.backResource') }}</a-button>
        <span class="detail-context"><a-tag>{{ detail?.kind }}</a-tag>{{ detailClusterInfo?.name }} <span>/</span> {{ detail?.metadata.namespace||t('k8s.clusterScope') }}</span>
        <a-tag v-if="detailStatus&&detail?.apiVersion" :color="detailStatus.tone">{{ detailStatus.text }}</a-tag>
        <KubeSyncStatus v-if="detail" :message="detailSyncMessage" :failed="Boolean(detailSyncError)" />
        <a-button v-if="detail&&workloadDetail" class="workload-detail-refresh" :class="{'is-busy':detailLoading}" size="small" type="text" :aria-label="t('k8s.refresh')" :title="t('k8s.refresh')" :aria-busy="detailLoading" :disabled="detailLoading" @click="refreshDetail"><RefreshCw :size="15" aria-hidden="true" /></a-button>
        <a-button v-else-if="detail" size="small" :loading="detailLoading" @click="refreshDetail"><RefreshCw :size="13" />{{ t('k8s.refresh') }}</a-button>
        <KubeResourceActions v-if="detail&&detailType"
          :object="detail" :type="detailType" :can="can" hide-container-actions in-drawer
          :loading="Boolean(busy)" :disabled="Boolean(busy)||detailLoading||detailSnapshotPending||Boolean(detailError)||Boolean(detailSyncError)"
          @link="linkApplication(detail)" @edit="edit(detail,detailType)" @images="openWorkloadImages" @yaml="openWorkloadManifest()"
          @action="confirmAction(detail,$event,detailType)" @scale="showScale(detail,detailType)" @remove="remove(detail,detailType)" @remove-node="showRemoveNode(detail)" />
      </template>
      <a-alert v-if="detailError" type="error" :message="detailError" />
      <a-empty v-if="detailSnapshotPending" :description="t('k8s.snapshotPending')" />
      <a-skeleton v-if="detailLoading&&!detailSnapshotPending&&!detail?.apiVersion" active :paragraph="{rows:6}" class="detail-skeleton" /><a-spin :spinning="detailLoading&&!detailSnapshotPending"><KubeDetailTabs v-if="detail&&detail.apiVersion&&detailType&&!detailError&&!detailSnapshotPending" v-model:active-key="detailTab" class="detail-tabs">
        <a-tab-pane v-if="detail.kind==='Node'" key="monitor" :tab="t('k8s.nodeMonitoring')"><KubeNodeMonitor v-if="detailTab==='monitor'" :key="detailCluster+detail.metadata.uid" :cluster="detailCluster" :node="detail" :auto-refresh="autoRefresh&&detailPresented" embedded :refresh-token="detailRefresh" :workloads="can('kubernetes.workload.read')" /></a-tab-pane>

        <a-tab-pane key="basic" :class="{'workload-overview-pane':workloadDetail}" :tab="t(workloadDetail?'k8s.workloadOverview':'k8s.resourceSettings')">
          <KubeWorkloadSummary v-if="workloadDetail" :object="detail" :type="detailType" :events="events" :events-error="eventsError" :events-loading="detailLoading||eventsLoading"
            :services="workloadServices" :services-error="servicesError" :services-partial="serviceCatalog?.partial" :service-port-source="servicePortSource"
            @events="detailTab='events'" @follow="followReference" @retry-services="loadWorkloadServices()" />
          <KubeWorkloadExplorer v-if="workloadDetail" v-show="detailTab==='basic'"
            :visible="detailPresented&&detailTab==='basic'" :key="detailCluster+detail.metadata.uid" :scope-key="workloadScope" :cluster="detailCluster" :object="detail" :type="detailType"
            :selection="workloadSelection" @selection="value=>workloadSelections[workloadSelectionKey]=value"
            :pods="relatedPods" :pods-loading="relatedLoading" :pods-error="relatedError" :pods-partial="relatedPartial"
            :events="events" :events-error="eventsError" :auto-refresh="autoRefresh&&detailPresented&&detailTab==='basic'"
            :refresh-token="detailRefresh" :can="can" :can-follow="canFollowWorkloadRuntime" :disabled="Boolean(busy)||detailLoading||Boolean(detailSyncError)||relatedLoading"
            @follow="followReference" @logs="(pod,container)=>openWorkloadStream(pod,container)" @terminal="(pod,container)=>openWorkloadStream(pod,container,true)"
            @files="(pod,container)=>openWorkloadStream(pod,container,true,true)" @pod-yaml="openWorkloadManifest" @revision-yaml="openRevisionManifest" @pod-remove="removeRelatedPod"
            @delete-revision-pods="deleteRevisionPods" @retry-pods="refreshWorkloadPods" />
          <KubeResourceDetails v-else :object="detail" :type="detailType" :can-follow="canFollow" :service-port-source="servicePortSource(detail)" @follow="followReference" />
          <KubeNamespaceRelated v-if="detail.kind==='Namespace'&&namespaceResourceTypes.length" :key="`${detailCluster}/${detail.metadata.uid}`" v-model="namespaceRelatedResource" :cluster="detailCluster" :namespace="detail.metadata.name"
            :types="namespaceResourceTypes" :on-visible-rows="observeNamespaceRows" :refresh-token="detailRefresh" :active="detailPresented&&detailTab==='basic'&&!detailSyncError" @follow="followReference" />
          <KubeIngressProxy v-if="['Service','Ingress'].includes(detail.kind)" :key="`${detailCluster}/${detail.metadata.uid}`"
            :cluster="detailCluster" :object="detail" :active="detailPresented && detailTab==='basic' && !detailSyncError && !busy"
            @saved="saved" @remove="remove(detail, detailType)" />
          <KubeNodeInfo v-if="detail.kind==='Node'" :node="detail" />
        </a-tab-pane>
        <a-tab-pane v-if="detail.kind==='Service'" key="diagnostics" :tab="t(detail.kind==='Service'?'k8s.serviceEndpoints':detail.kind==='Deployment'?'k8s.deploymentHistory':'k8s.podDiagnostics')"><KubeResourceDiagnostics v-if="detailTab==='diagnostics'" :key="detailCluster+detail.metadata.uid" :cluster="detailCluster" :object="detail" :type="detailType" :auto-refresh="autoRefresh&&detailPresented" embedded :refresh-token="detailRefresh" :can-follow="canFollow" @follow="followReference" /></a-tab-pane>
        <a-tab-pane v-if="workloadDetail" key="template" :tab="t('k8s.workloadPodTemplate')">
          <a-radio-group v-model:value="templateSection" class="workload-template-nav" :aria-label="t('k8s.workloadSelectSection')" button-style="solid"><a-radio-button value="containers">{{ t('k8s.containers') }}</a-radio-button><a-radio-button value="storage">{{ t('k8s.volumes') }}</a-radio-button><a-radio-button value="scheduling">{{ t('k8s.scheduling') }}</a-radio-button></a-radio-group>
          <KubeResourceDetails :key="templateIdentity" :object="detail" :type="detailType" :section="templateSection" :selection-identity="templateIdentity" :container-key="templateContainerSelections[templateIdentity]" :container="detail.kind==='Pod'?workloadSelection?.containerName:undefined" :can-follow="canFollow" @container="rememberTemplatePodContainer" @container-key="rememberTemplateContainer" @follow="followReference" />
        </a-tab-pane>
        <a-tab-pane v-if="['ConfigMap','Secret'].includes(detail.kind)" key="data" :tab="t('k8s.dataTab')">
          <section v-if="detail.kind==='ConfigMap'" class="resource-detail-section"><KubeConfigEntries v-if="Object.keys(detail.data??{}).length || !Object.keys(detail.binaryData??{}).length" :model-value="Object.entries(detail.data??{}).map(([key,value])=>({key,value:String(value)}))" readonly /><div v-for="(_,key) in detail.binaryData??{}" :key="key" class="config-entry"><strong>{{ key }} <a-tag>{{ t('k8s.binaryData') }}</a-tag></strong><p class="secondary">{{ t('k8s.binaryHidden') }}</p></div></section>
          <section v-else class="resource-detail-section"><div class="section-heading"><h4>{{ t('k8s.data') }}</h4><a-button v-if="can('kubernetes.secret.read')&&!secretValues" size="small" @click="reveal">{{ t('k8s.reveal') }}</a-button><a-button v-if="secretValues" size="small" @click="hideSecret">{{ t('k8s.close') }}</a-button></div><a-alert :type="secretValues?'warning':'info'" :message="t(secretValues?'k8s.secretPlaintext':'k8s.secretHidden')" /><div v-for="key in detail.keys??[]" :key="key" class="config-entry"><strong>{{ key }}</strong><pre>{{ secretValues?.[key]??'••••••••' }}</pre></div><a-empty v-if="!detail.keys?.length" :description="t('k8s.noKeys')" /></section>
        </a-tab-pane>
        <a-tab-pane v-if="hasRelatedPods&&!workloadDetail" key="pods" :tab="t('k8s.relatedPods')"><section class="resource-detail-section"><p class="secondary">{{ t(detail.kind==='Node'?'k8s.nodeRelatedHint':'k8s.relatedSelectorHint') }}</p><a-alert v-if="relatedError" type="error" :message="relatedError"><template #action><a-button size="small" @click="openDetails(detail,'pods',detailType,true)">{{ t('k8s.refresh') }}</a-button></template></a-alert><a-alert v-if="relatedPartial" type="warning" :message="t('k8s.relatedPartial')" />
          <ResourceTable class="kube-resource-table related-pod-table" :rows="detailPods" :on-visible-rows="observeRelatedPods" @update:current-page="retryRelatedPods" @update:rows-per-page="retryRelatedPods" :columns="podColumns" :details="false" :loading="relatedLoading" :empty-text="relatedError?t('k8s.unavailable'):t('k8s.noPods')">
            <template #cell-name="{row}"><div class="resource-identity"><button v-if="detail.kind!=='Pod'" class="resource-name" @click="followReference({resource:'pods',name:row.metadata.name,namespace:row.metadata.namespace,uid:row.metadata.uid})">{{ row.metadata.name }}</button><strong v-else>{{ row.metadata.name }}</strong><span class="secondary">{{ row.metadata.namespace }}</span></div></template>
            <template #cell-status="{row}"><div class="status-cell"><a-tag :color="row.state.tone">{{ row.state.text }}</a-tag><span class="secondary">{{ row.state.reason }}</span></div></template>
            <template #cell-placement="{row}"><KubeResourceCell :cell="row.cells.placement" :can-follow="canFollow(row.cells.placement.reference)" @follow="followReference" /></template>
            <template #cell-created="{row}">{{ formatDateTime(row.metadata.creationTimestamp) }}</template>
            <template #cell-usage="{row}"><div class="usage-cell"><span>{{ formatKubeCPU(overviewFailures[clusterOf(row)]?undefined:usageFor(rowOverview(row),row)?.cpu) }}</span><span class="secondary">{{ formatKubeMemory(overviewFailures[clusterOf(row)]?undefined:usageFor(rowOverview(row),row)?.memory) }}</span></div></template>
            <template #cell-replicas="{row}"><KubeResourceCell :cell="row.cells.replicas" /></template><template #cell-restarts="{row}">{{ row.cells.restarts.text }}</template>
            <template #actions="{row}">
              <div class="related-pod-container-actions">
                <div class="related-pod-container-choices" role="group" :aria-label="`${row.metadata.name} ${t('k8s.containers')}`">
                  <button v-for="item in podContainerChoices(row)" :key="`${item.kind}/${item.name}`" type="button" :class="{'is-selected':selectedPodContainer(row)?.name===item.name}" :aria-pressed="selectedPodContainer(row)?.name===item.name" :disabled="!currentVisiblePod(row)" @click="chooseRelatedPodContainer(row,item.name)"><span>{{ item.name }}</span><small v-if="item.kind!=='app'">{{ t(`k8s.containerKind_${item.kind}`) }}</small></button>
                  <span v-if="!podContainerChoices(row).length" class="secondary">暂无容器</span>
                </div>
                <p v-if="missingPodContainer(row)" class="related-container-missing" role="status">所选容器已不存在，请重新选择。</p>
                <div class="related-pod-stream-actions">
                  <SessionAction kind="container-log" :path="podStreamPath(row)" :title="`${row.metadata.name} / ${selectedPodContainerName(row)}`" :disabled="!allowedRelatedPodStream(row)"><a-button class="kube-action kube-action-info" size="small" :disabled="!allowedRelatedPodStream(row)" @click="openRelatedPodStream(row)">{{ t('k8s.logs') }}</a-button></SessionAction>
                  <SessionAction v-if="can('terminal.open')" kind="terminal" :path="podStreamPath(row,true)" :title="`${row.metadata.name} / ${selectedPodContainerName(row)}`" :disabled="!allowedRelatedPodStream(row,true)"><a-button class="kube-action edo-button-soft" data-tone="success" size="small" :disabled="!allowedRelatedPodStream(row,true)" @click="openRelatedPodStream(row,true)">{{ t('k8s.terminal') }}</a-button></SessionAction>
                </div>
              </div>
            </template>
          </ResourceTable>
        </section></a-tab-pane>
        <a-tab-pane v-if="detail.kind==='Node'" key="images" :tab="t('k8s.nodeImages')"><section class="resource-detail-section"><p class="secondary">{{ t('k8s.nodeImagesHint') }}</p><ResourceTable class="kube-resource-table" :rows="(detail.status?.images??[]).map((image:KubeObject,index:number)=>({...image,id:index}))" :columns="[{key:'names',label:t('k8s.image')},{key:'sizeBytes',label:t('k8s.nodeImageSize')}]" :details="false" :empty-text="t('k8s.emptyData')"><template #cell-names="{row}"><div v-for="name in row.names" :key="name" class="annotation-row"><code>{{ name }}</code></div></template><template #cell-sizeBytes="{row}"><span :title="typeof row.sizeBytes==='number'?`${row.sizeBytes} B`:undefined">{{ formatKubeMemory(row.sizeBytes) }}</span></template></ResourceTable></section></a-tab-pane>
        <a-tab-pane key="metadata" :tab="t('k8s.metadata')"><section class="resource-detail-section"><dl class="resource-facts"><div v-for="fact in facts" :key="fact.label"><dt>{{ fact.label }}</dt><dd>{{ fact.value||'—' }}</dd></div></dl></section><section class="resource-detail-section"><h4>{{ t('k8s.labels') }}</h4><div class="detail-labels"><a-tag v-for="(value,key) in detail.metadata.labels??{}" :key="key">{{ key }}={{ value }}</a-tag><span v-if="!Object.keys(detail.metadata.labels??{}).length" class="secondary">—</span></div></section><section v-if="annotations.length" class="resource-detail-section"><h4>{{ t('k8s.annotations') }}</h4><div v-for="[key,value] in annotations" :key="key" class="annotation-row"><code>{{ key }}</code><span>{{ value }}</span></div></section></a-tab-pane>
        <a-tab-pane v-if="detail.kind!=='Secret'" key="events" :tab="t('k8s.events')"><section class="resource-detail-section"><a-alert v-if="eventsError" type="warning" :message="t('k8s.eventsUnavailable')" /><a-empty v-else-if="!events.length" :description="t('k8s.noEvents')" /><div v-for="event in events" :key="event.metadata.uid" class="event-row"><a-tag :color="event.type==='Warning'?'warning':'default'">{{ event.reason }}</a-tag><span>{{ event.message }}</span><span class="secondary"><span class="edo-meta"><span class="edo-tag">×{{ event.count??1 }}</span>{{ formatDateTime(event.lastTimestamp??event.eventTime??event.metadata.creationTimestamp) }}</span></span></div></section></a-tab-pane>
        <a-tab-pane v-if="!workloadDetail" key="manifest" :tab="t('yamlEditor.title')"><section class="resource-detail-section"><KubeYamlManifest v-if="detailTab==='manifest'" :object="detail" :editable="Boolean(detailType?.update&&detail.kind!=='Secret'&&can(`${detailType.permission}.update`))" @edit="editYaml" /></section></a-tab-pane>
      </KubeDetailTabs></a-spin>
    </ResourceDetailDrawer>
    <KubeResourceEditor v-if="editorContext" ref="editorRef" :return-to-details="detailOpen" v-model:open="editorOpen" :cluster="editorContext.cluster" :namespace="editorContext.namespace" :type="editorContext.type" :object="editorContext.object"
      :cluster-name="editorContext.type.group==='namespaces'?clusterName(editorContext.cluster):undefined" :namespace-options="namespaceCatalogs[editorContext.cluster]?.names" @saved="saved" />
    <KubeWorkloadImages v-if="imageEdit" ref="imageEditor" v-bind="imageEdit" :cluster-name="detailClusterInfo?.name" :allowed="canEditWorkloadImage" @saved="saved" @close="imageEdit=undefined" />
    <a-modal v-if="manifestObject" open width="min(1000px, 94vw)" :footer="null" @cancel="manifestObject=undefined">
      <template #title><span class="edo-meta">YAML<span class="edo-tag">{{ manifestObject.metadata.name }}</span></span></template>
      <KubeYamlManifest :object="manifestObject" compact :editable="Boolean(manifestObject.metadata.uid===detail?.metadata.uid&&detailType?.update&&can('kubernetes.workload.update'))" @edit="editWorkloadManifest" />
    </a-modal>
    <KubeYamlDrawer v-if="yamlContext" ref="yamlRef" v-model:open="yamlOpen" :cluster="yamlContext.cluster" :type="yamlContext.type" :object="yamlContext.object" :allowed="can(`${yamlContext.type.permission}.update`)" @saved="saved" />
    <KubeNodeJoinDrawer v-model:open="joinOpen" :cluster="cluster" :endpoint="clusterInfo?.api_server??''" />
    <K3sProvisionDrawer v-model:open="provisionOpen" :action="provisionAction" :cluster="provisionAction==='join'?cluster:''" :endpoint="provisionAction==='join'?clusterInfo?.api_server??'':''" @completed="provisionCompleted" />
    <a-modal :open="Boolean(nodeRemoval)" :title="t('k8s.removeNode')" :confirm-loading="Boolean(busy)" :ok-text="nodeRemovalResult?.status==='succeeded'?'关闭':t('k8s.removeNode')" :cancel-text="t('k8s.cancel')" :cancel-button-props="{style:nodeRemovalResult?.status==='succeeded'?{display:'none'}:undefined}" :ok-button-props="{danger:nodeRemovalResult?.status!=='succeeded',disabled:nodeRemovalResult?.status!=='succeeded'&&(!can('kubernetes.node.delete')||!agentStopped||nodeName!==nodeRemoval?.object.metadata.name)}" :closable="!busy" :mask-closable="!busy" :keyboard="!busy" @cancel="!busy&&(nodeRemoval=undefined)" @ok="removeNode"><a-alert type="warning" show-icon :message="t('k8s.removeNodeHint')" /><p class="node-removal-context">{{ clusterName(nodeRemoval?.cluster??'') }} / {{ nodeRemoval?.object.metadata.name }}</p><a-alert v-if="nodeRemovalResult" class="node-removal-result" :type="nodeRemovalResult.status==='succeeded'?'success':nodeRemovalResult.status==='failed'?'error':'info'" show-icon :message="nodeRemovalResult.message" role="status" /><template v-if="nodeRemovalResult?.status!=='succeeded'"><p>{{ t('k8s.removeBlocked') }}</p><a-checkbox v-model:checked="agentStopped" :disabled="Boolean(busy)">{{ t('k8s.agentStopped') }}</a-checkbox><a-form-item :label="t('k8s.typeNodeName')" class="node-removal-name"><a-input v-model:value="nodeName" :placeholder="nodeRemoval?.object.metadata.name" :disabled="Boolean(busy)" /></a-form-item></template></a-modal>
    <a-modal v-model:open="scaleOpen" :title="t('k8s.scaleTitle',{name:scaleTarget?.object.metadata.name??''})" centered :width="440" :closable="!busy" :mask-closable="!busy" :keyboard="!busy" :footer="null">
      <WorkloadScalePanel v-model="scaleValue" :desired="scaleDesired" :ready="scaleReady" :unavailable="scaleUnavailable"
        :submitting="Boolean(busy)" :disabled="!scaleTarget || !can(`${scaleTarget.type.permission}.execute`)" @submit="scale" />
    </a-modal>
    <ContainerLogDrawer v-if="!stream.terminal" :key="stream.path" v-model:open="stream.open" :title="stream.title" :path="stream.path" />
    <TerminalDrawer v-else :key="stream.path+(stream.files?'/files':'')" v-model:open="stream.open" :title="stream.title" :path="stream.path" :files-only="stream.files" />
  </div>
</template>

<style scoped>
.related-pod-container-actions{display:grid;gap:6px;min-width:0;max-width:340px}
.related-pod-container-choices{display:flex;flex-wrap:wrap;gap:4px;min-width:0}
.related-pod-container-choices>button{display:inline-flex;align-items:center;gap:5px;max-width:100%;padding:4px 8px;border:1px solid var(--kube-border);border-radius:3px;background:var(--kube-surface);color:var(--kube-text);font:inherit;font-size:12px;text-align:left;cursor:pointer}
.related-pod-container-choices>button>span{overflow-wrap:anywhere;min-width:0}
.related-pod-container-choices>button>small{color:var(--kube-muted);white-space:nowrap}
.related-pod-container-choices>button:not(:disabled):hover{background:var(--kube-hover)}
.related-pod-container-choices>button.is-selected{background:var(--kube-selected);color:var(--kube-link)}
.related-pod-container-choices>button:focus-visible{outline:2px solid var(--kube-focus);outline-offset:2px}
.related-pod-container-choices>button:disabled{opacity:.55;cursor:not-allowed}
.related-container-missing{margin:0;color:var(--workload-warning-text);font-size:12px;white-space:normal}
.related-pod-stream-actions{display:flex;align-items:center;flex-wrap:wrap;gap:4px}

.multi-cluster-topologies{display:grid;gap:12px}.cluster-value{display:block;max-width:160px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:var(--kube-resource-primary-size,12px);font-weight:600}
.kube-workspace{min-width:0}

.kube-workspace-grid{display:grid;grid-template-columns:210px minmax(0,1fr);gap:14px;align-items:start}
@media(max-width:1000px){.kube-workspace-grid{grid-template-columns:1fr}}
.kube-sr-only{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
.resource-panel{border:1px solid var(--edo-border);border-radius:var(--kube-radius-card,12px);background:var(--edo-surface);overflow:hidden}
.kube-filters{display:flex;align-items:center;flex-wrap:wrap;border-bottom:1px solid var(--edo-border)}
.kube-context-field{display:flex;align-items:center;gap:8px;min-width:0}.kube-context-field label{font-size:13px;color:var(--edo-muted);white-space:nowrap}.kube-filter-spacer{flex:1}
.cluster-select{width:230px}.namespace-select{width:190px}
.resource-type-tabs{margin-inline-end:auto}
.statistics-scope{font-size:12px;color:var(--edo-muted);margin:14px 16px 0}
.list-alert{margin:12px 16px}.workspace-empty{padding:48px 0}
.resource-identity,.status-cell{display:flex;flex-direction:column;align-items:flex-start;gap:6px;min-width:0}
.resource-identity .secondary{max-width:260px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.resource-name{padding:0;border:0;color:var(--edo-primary);font-weight:600;font-size:13px;background:none;cursor:pointer;text-align:left}
.secondary{font-size:12px;color:var(--edo-muted)}
.created-at{font-size:12px;white-space:nowrap;color:var(--edo-muted)}
.usage-cell{display:grid;gap:6px;font-size:13px;font-variant-numeric:tabular-nums}
.load-more{display:flex;gap:14px;align-items:center;justify-content:center;border-top:1px solid var(--edo-border);padding:12px;font-size:12px;color:var(--edo-muted)}
.detail-context{margin-right:auto;color:var(--edo-muted);font-size:12px}
.detail-context span{margin:0 8px}
.detail-tabs :deep(.ant-tabs-nav){padding:0 16px;background:var(--edo-surface)}
.detail-tabs :deep(.resource-detail-section){margin-bottom:12px}.detail-skeleton{padding:24px;background:var(--edo-surface);border:1px solid var(--edo-border);border-radius:6px}
.detail-labels{display:flex;gap:6px;flex-wrap:wrap}
.node-detail-usage{margin:12px 0 18px}
.node-removal-name{margin-top:18px}.node-removal-context{font-weight:600;margin-top:16px}
.event-row{display:grid;grid-template-columns:150px 1fr;gap:8px;padding:12px 0;border-bottom:1px solid var(--edo-border);font-size:13px}
.event-row .secondary{grid-column:2}
.config-entry{padding:14px 0;border-bottom:1px solid var(--edo-border)}
.config-entry pre{margin:8px 0 0;padding:10px;background:var(--edo-bg);white-space:pre-wrap;overflow-wrap:anywhere;max-height:300px;overflow:auto}
.section-heading{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:12px}.section-heading h4{margin:0}
.manifest{white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.7;font-size:12px;margin:0;max-height:68vh;overflow:auto}
@media(max-width:768px){.kube-context-field{flex:1;min-width:240px}.cluster-select,.namespace-select{flex:1;min-width:0}.resource-search{max-width:none}.event-row{grid-template-columns:1fr}.event-row .secondary{grid-column:1}}
</style>
<style scoped>
.kube-filters{padding:10px 14px;gap:10px;background:var(--edo-surface)}.context-scope{margin-right:auto;font-size:12px;color:var(--edo-muted)}.resource-kind{font-size:11px;color:var(--edo-muted);margin-left:6px;font-weight:400}.list-filters{display:flex;align-items:center;gap:8px;padding:10px 14px;flex-wrap:wrap;border-bottom:1px solid var(--edo-border)}.resource-search{margin:0;flex:1;min-width:220px;max-width:400px}.status-select{width:160px}.label-search{width:250px}.list-meta{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:8px 14px;font-size:12px;color:var(--edo-muted);border-bottom:1px solid var(--edo-border);background:var(--edo-surface)}.list-meta>span:first-child{display:flex;align-items:center;gap:12px}.list-meta strong{font-weight:600;color:var(--edo-text);font-size:13px}.partial-badge{background:var(--edo-bg);padding:2px 6px;border:1px solid var(--edo-border);border-radius:3px}.kube-resource-table :deep(.resource-table){min-width:1050px}.kube-resource-table :deep(th){height:40px;padding:9px 14px;background:var(--kube-heading);color:var(--kube-muted);font-size:12px;font-weight:600;border-bottom:1px solid var(--kube-border)}
.kube-resource-table :deep(td){height:56px;padding:9px 14px;border-bottom:1px solid #eef1f6}
.kube-resource-table :deep(tbody tr:nth-child(even) td){background:var(--edo-surface)}
.kube-resource-table :deep(tbody tr:hover td){background:color-mix(in srgb,var(--edo-primary) 5%,var(--edo-surface))}
.kube-resource-table :deep(.resource-row-actions .ant-btn){height:28px;border-radius:var(--kube-radius-control,8px)}.kube-resource-table :deep(.table-actions),.kube-resource-table :deep(.table-action-heading){min-width:115px}.resource-identity{min-width:200px;max-width:260px}.resource-name{max-width:100%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.resource-name.deleting{text-decoration:line-through}.namespace-value{font-size:12px;color:var(--edo-muted);white-space:nowrap}.status-reason{max-width:160px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.detail-context{display:flex;align-items:center;flex-wrap:wrap;gap:4px;max-width:100%;overflow-wrap:anywhere}.detail-tabs :deep(.ant-tabs-nav){position:sticky;top:-16px;z-index:2;padding-top:4px;margin-bottom:14px}.detail-tabs :deep(.ant-tabs-tab){font-size:13px}.annotation-row{display:grid;grid-template-columns:minmax(180px,32%) minmax(0,1fr);gap:14px;padding:12px 0;border-bottom:1px solid var(--edo-border);font-size:13px;overflow-wrap:anywhere}.annotation-row code{font-size:12px;color:var(--edo-muted)}.related-pod-table :deep(.table-actions){min-width:285px}.related-pod-table :deep(.resource-table){min-width:1050px}.detail-labels{margin-top:0}.detail-labels :deep(.ant-tag){max-width:100%;white-space:normal;overflow-wrap:anywhere}.resource-detail-section h4{font-size:13px}
@media(max-width:900px){.resource-kind{display:none}.label-search{flex:1;min-width:210px}.list-meta{align-items:flex-start;flex-wrap:wrap}.context-scope{display:none}.kube-filters>:last-child{margin-left:auto}}
@media(max-width:540px){.status-select{width:130px}.list-filters{gap:8px}.list-filters>svg{display:none}.annotation-row{grid-template-columns:1fr}.detail-context{flex-basis:100%}}
</style>

<style scoped>
.resource-panel-heading{display:flex;align-items:center;gap:12px;min-height:52px;padding:6px 14px;border-bottom:1px solid var(--edo-border);flex-wrap:wrap}.resource-panel-heading>h3{font-size:14px;margin:0 auto 0 0;line-height:30px}.resource-heading-refresh{display:flex;align-items:center;gap:10px;margin-left:auto;font-size:12px}.resource-heading-refresh :deep(.ant-checkbox-wrapper){font-size:12px;color:var(--edo-muted)}.overview-return{padding:4px 8px;border-bottom:1px solid var(--edo-border);background:var(--edo-surface-soft)}.overview-return :deep(.ant-btn){font-size:12px}.list-filters{padding:10px 14px;gap:8px}.resource-search{min-width:180px;max-width:none}.label-search{width:210px}.list-meta{font-size:12px;padding:8px 14px}.kube-resource-table :deep(td){height:56px;padding:9px 14px}.kube-resource-table :deep(th){height:40px;padding:9px 14px}.kube-resource-table :deep(.table-empty-cell){height:220px}.resource-identity,.status-cell{gap:4px}.list-loading{padding:50px;color:var(--edo-muted);font-size:13px}.resource-name:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px}.resource-name:hover{text-decoration:underline}.resource-panel :deep(.ant-tag){margin-inline-end:0}.detail-tabs :deep(.ant-tabs-nav){margin-bottom:12px}
@media(max-width:768px){.resource-panel-heading{gap:8px;padding:8px 12px}.resource-heading-refresh{margin-left:auto}.list-filters{padding:10px 12px}.label-search{flex:1;min-width:140px}.status-select{width:135px}.list-meta{padding-inline:12px}.resource-search{min-width:100%;flex-basis:100%}}

.compact-list-controls {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 12px;
  padding: 10px 14px;
  border-bottom: 1px solid var(--kube-border);
}
.compact-list-controls:empty { display: none; }
.compact-list-controls .list-filters { display: contents; }
.compact-list-controls .resource-search { flex: 0 1 280px; min-width: min(100%, 225px); }
.compact-list-controls .label-search { flex: 0 1 230px; min-width: min(100%, 180px); }
.compact-list-controls .status-select { flex: 0 1 170px; width: auto; }
.compact-list-controls :deep(input::placeholder) { color: var(--kube-muted); opacity: 1; }
.compact-list-controls .list-meta {
  margin-inline-start: auto;
  min-height: 32px;
  padding: 0;
  align-items: center;
  border: 0;
  background: transparent;
  font-variant-numeric: tabular-nums;
}
.compact-list-controls .list-meta > span { flex-wrap: wrap; gap: 6px; }
.compact-list-controls .list-filters :deep(.ant-btn-text:not(:disabled)) { color: var(--kube-muted); }
.compact-list-controls .list-filters :deep(.ant-btn-text:not(:disabled):hover) { color: var(--kube-text); }

@media(max-width:640px) {
  .compact-list-controls { padding-inline: 12px; }
  .compact-list-controls .resource-search,
  .compact-list-controls .label-search,
  .compact-list-controls .status-select { flex-basis: 100%; }
}
</style>
