<script setup lang="ts">
import {computed,ref,watch} from 'vue'
import HostRuntimeDot from '@/components/HostRuntimeDot.vue'
import {hostGroupTree} from '@/utils/hostGroups'
import type {InfrastructureHostOption} from '@/api/infrastructure'

type Group={id:string;name:string;parent_id?:string}
type Choice={groupID:string;hostIDs:string[]}
type TreeNode={key:string;value:string;title:string;search:string;groupID:string;hostID?:string;host?:InfrastructureHostOption;address?:string;unavailableReason?:string;disabled?:boolean;missing?:boolean;checkable?:boolean;selectable?:boolean;children?:TreeNode[]}
const props=defineProps<{modelValue?:string[]|null;legacyHostID?:string;groupID?:string;groups?:Group[];hostOptions?:Record<string,InfrastructureHostOption[]>;allHosts?:InfrastructureHostOption[];hostIssues?:Record<string,string>;hosts:InfrastructureHostOption[];ready:boolean;disabled?:boolean;groupOnly?:boolean}>()
const emit=defineEmits<{'update:modelValue':[value:string[]];change:[value:Choice];'validation-change':[error:string]}>()
const selected=computed(()=>props.modelValue??(props.legacyHostID?[props.legacyHostID]:props.hosts.map(host=>host.id)))
const available=computed(()=>props.allHosts??[...new Map([...Object.values(props.hostOptions||{}).flat(),...props.hosts].map(host=>[host.id,host])).values()])
const missing=computed(()=>selected.value.filter(id=>!available.value.some(host=>host.id===id)))
const groupKey=(id:string)=>`group:${id}`
const hostKey=(groupID:string,id:string)=>`host:${groupID}:${id}`
const groupName=computed(()=>props.groups?.find(group=>group.id===props.groupID)?.name||'原主机组不可用')
const selectedHosts=computed(()=>{
 const byID=new Map(available.value.map(host=>[host.id,host]))
 return [...new Set(selected.value)].map(id=>({id,host:byID.get(id)}))
})
const summary=computed(()=>selectedHosts.value.map(item=>item.host?.name||'原执行主机不可用').join('、'))
const treeData=computed(()=>{
 const groups=(props.groups||[]).filter(group=>group.id!=='edo-local-environment')
 if(props.groupOnly&&props.groupID&&!groups.some(group=>group.id===props.groupID))groups.push({id:props.groupID,name:'原主机组不可用'})
 const listed=new Set<string>()
 function hostNode(host:InfrastructureHostOption,groupID:string,title:string):TreeNode {
  listed.add(host.id)
  const address=host.mode==='local'?'EDO 本地运行环境':[host.address,host.ssh_port].filter(Boolean).join(':')
  const unavailableReason=props.hostIssues?.[host.id]
  return {key:hostKey(groupID,host.id),value:hostKey(groupID,host.id),title:host.name,host,address,unavailableReason,disabled:Boolean(unavailableReason&&!selected.value.includes(host.id)),search:`${title} ${host.name} ${address}`,groupID,hostID:host.id}
 }
 function nodes(items:ReturnType<typeof hostGroupTree>):TreeNode[]{return items.map(group=>{
  const hosts=props.groupOnly?[]:props.hostOptions?.[group.key]||(group.key===props.groupID?props.hosts:[])
  const children=nodes(group.children)
  children.push(...hosts.map(host=>hostNode(host,group.key,group.title)))
  const checkable=!!props.groupOnly||hosts.some(host=>!props.hostIssues?.[host.id])
  return {key:groupKey(group.key),value:groupKey(group.key),title:group.title,search:group.title,groupID:group.key,checkable,selectable:checkable,children:children.length?children:undefined}
 })}
 const result=nodes(hostGroupTree(groups))
 if(!props.groupOnly){
  const ungrouped=available.value.filter(host=>!listed.has(host.id))
  result.push(...ungrouped.map(host=>hostNode(host,'','')))
  for(const id of missing.value)result.push({key:hostKey('',id),value:hostKey('',id),title:'原执行主机不可用，请取消勾选',search:'原执行主机不可用',groupID:'',hostID:id,missing:true})
 }
 return result
})
const nodesByKey=computed(()=>{const result=new Map<string,TreeNode>();function collect(items:TreeNode[]){for(const item of items){result.set(item.key,item);if(item.children)collect(item.children)}}collect(treeData.value);return result})
const treeValue=computed(()=>{
 if(props.groupOnly)return props.groupID?groupKey(props.groupID):undefined
 const values:Array<{value:string;label:string;halfChecked?:boolean}>=[]
 for(const node of nodesByKey.value.values()){
  if(node.hostID){if(selected.value.includes(node.hostID))values.push({value:node.key,label:node.title})}
  else if(node.checkable!==false){
   const hosts=(node.children||[]).filter(child=>child.hostID&&!child.unavailableReason)
   const count=hosts.filter(host=>selected.value.includes(host.hostID!)).length
   if(count)values.push({value:node.key,label:node.title,halfChecked:count<hosts.length})
  }
 }
 return values
})
const expandedKeys=ref<string[]>([])
watch(()=>JSON.stringify([props.groupID,props.groups?.map(group=>[group.id,group.parent_id])]),()=>{
 const keys=treeData.value.map(node=>node.key)
 let current=props.groups?.find(group=>group.id===props.groupID);const seen=new Set<string>()
 while(current&&!seen.has(current.id)){seen.add(current.id);keys.push(groupKey(current.id));current=props.groups?.find(group=>group.id===current?.parent_id)}
 expandedKeys.value=[...new Set(keys)]
},{immediate:true})
watch(()=>[props.ready,props.modelValue,props.legacyHostID,props.hosts,props.groupID,props.groupOnly] as const,()=>{
 if(props.ready&&props.groupID&&!props.groupOnly&&!props.disabled&&props.modelValue==null&&!props.legacyHostID)emit('update:modelValue',props.hosts.map(host=>host.id))
},{immediate:true})
function choose(value:unknown,_labels?:unknown,extra?:{triggerValue?:string;checked?:boolean}){
 if(props.disabled||!props.ready)return
 if(value==null||Array.isArray(value)&&!value.length){emit('change',{groupID:'',hostIDs:[]});return}
 const key=props.groupOnly?String(value):extra?.triggerValue
 const node=key?nodesByKey.value.get(key):undefined
 if(!node)return
 if(props.groupOnly){emit('change',{groupID:node.groupID,hostIDs:[]});return}
 const checked=extra?.checked!==false
 if((node.missing||node.unavailableReason)&&checked)return
 let ids=[...selected.value]
 if(!node.hostID){
  const groupIDs=(node.children||[]).filter(child=>child.hostID&&!child.missing&&(!checked||!child.unavailableReason)).map(child=>child.hostID!)
  ids=checked?[...new Set([...ids,...groupIDs])]:ids.filter(id=>!groupIDs.includes(id))
 }else ids=checked?[...new Set([...ids,node.hostID])]:ids.filter(id=>id!==node.hostID)
 emit('change',{groupID:props.groupID||node.groupID,hostIDs:ids})
}
const error=computed(()=>{
 if(!props.ready)return ''
 if(props.groupOnly)return props.groupID&&!props.groups?.some(group=>group.id===props.groupID)?'原主机组不可用，请重新选择':''
 if(missing.value.length)return '原执行主机不可用，请取消勾选'
 const unavailable=available.value.find(host=>selected.value.includes(host.id)&&props.hostIssues?.[host.id])
 if(unavailable)return `${unavailable.name}：${props.hostIssues?.[unavailable.id]}`
 return !selected.value.length?'请至少勾选一台执行主机':''
})
watch(error,value=>emit('validation-change',value),{immediate:true})
</script>
<template>
 <a-form-item label="执行主机组" required :validate-status="error?'error':undefined" :help="error||undefined">
  <div class="host-target-control">
   <a-tree-select :value="treeValue" :tree-data="treeData" :disabled="disabled||!ready" :tree-checkable="!groupOnly" :tree-check-strictly="!groupOnly" :multiple="!groupOnly" :max-tag-count="0" placeholder="选择主机组及执行主机" :tree-expanded-keys="expandedKeys" tree-node-filter-prop="search" show-search allow-clear :dropdown-style="{maxHeight:'300px',overflow:'auto'}" popup-class-name="deployment-host-tree-dropdown" aria-label="执行主机组" @treeExpand="expandedKeys=$event.map(String)" @change="choose">
    <template #maxTagPlaceholder>
     <span class="host-selection-summary" :title="summary"><template v-for="({id,host},index) in selectedHosts" :key="id">{{index?'、':''}}{{host?.name||'原执行主机不可用'}}<HostRuntimeDot v-if="host" :host="host" /></template></span>
    </template>
    <template #title="node">
     <span class="host-tree-title" :title="[node.title,node.address,node.unavailableReason].filter(Boolean).join('\n')">
      <span class="host-tree-name">{{node.title}}</span>
      <HostRuntimeDot v-if="node.host" :host="node.host" />
      <small v-if="node.address">{{node.address}}</small>
      <small v-if="node.unavailableReason">{{node.unavailableReason}}</small>
     </span>
    </template>
   </a-tree-select>
   <slot name="extra"/>
  </div>
 </a-form-item>
</template>
<style scoped>
.host-target-control{display:flex;align-items:center;gap:8px;min-width:0}.host-target-control>.ant-select{flex:1;min-width:0}.host-target-control :deep(.ant-select-selection-overflow-item-rest){min-width:0;max-width:calc(100% - 8px)}.host-target-control :deep(.ant-select-selection-item){max-width:100%}.host-target-control :deep(.ant-select-selection-item-content){overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.host-tree-title{display:inline-flex;align-items:center;gap:8px;max-width:100%;min-width:0;vertical-align:middle}.host-selection-summary .host-runtime-dot{margin-inline-start:6px}.host-tree-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.host-tree-title small{flex-shrink:0;color:var(--edo-muted);font-size:12px}
:global(.deployment-host-tree-dropdown .ant-select-tree-treenode){padding-block:2px}:global(.deployment-host-tree-dropdown .ant-select-tree-node-content-wrapper){min-width:0}:global(.deployment-host-tree-dropdown .ant-select-tree-title){display:block;min-width:0}@media(max-width:480px){.host-tree-title{display:flex;flex-wrap:wrap;gap:0 6px}.host-tree-title small{font-size:11px}}
</style>
