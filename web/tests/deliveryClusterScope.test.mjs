import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import * as yaml from 'yaml'
import {loadFrontend} from './acceptanceHarness.mjs'
import { deliveryZh, deliveryEn } from '../src/locales/delivery.ts'

function harness(messages=deliveryZh) {
  const source = readFileSync(new URL('../src/components/DeliveryWorkflowDrawer.vue', import.meta.url), 'utf8')
  const { outputText } = ts.transpileModule(compileScript(parse(source).descriptor, { id: 'delivery-cluster-test' }).content, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
  })
  const modules = {
    vue:{...vue,onMounted(){},onBeforeUnmount(){}},
    'vue-i18n': { useI18n: () => ({ t: (key,params) => messages[key.split('.')[1]]?.replace('{capability}',params?.capability) || key }) },
    '@/api/delivery': { deliveryKinds: ['docker', 'kubernetes', 'script'] },
    '@/api/infrastructure': loadFrontend('../src/api/infrastructure.ts'),
    '@/utils/composeDelivery': loadFrontend('../src/utils/composeDelivery.ts', {'@/utils/kubernetesYaml':loadFrontend('../src/utils/kubernetesYaml.ts',{yaml}),'@/utils/variableReference':loadFrontend('../src/utils/variableReference.ts')}),
    '@/stores/auth': {useAuthStore:()=>({canAny:()=>false})},
  }
  const module = { exports: {} }
  new Function('require', 'module', 'exports', 'localStorage',outputText)(name => modules[name] || {}, module, module.exports,{getItem:()=>''})
  const scope = vue.effectScope()
  const state = scope.run(() => module.exports.default.setup({ open: false }, { expose() {}, emit() {} }))
  return { state, stop: () => scope.stop() }
}

test('项目接口返回的独立活动集群可用于发布，不要求环境拥有 SSH 主机', () => {
  const h = harness()
  try {
    const s = h.state
    s.form.kind = 'kubernetes'
    s.form.environment = 'test-env'
    s.clusters.value = [{ id: 'independent', name: '独立测试集群', is_active: true }, { id: 'disabled', name: '停用集群', is_active: false }]
    s.hosts.value = []
    assert.deepEqual(s.clusterOptions.value, [{ value: 'independent', label: '独立测试集群' }])
    s.hosts.value = [{ id: 'docker-only', name: '本地', is_active: true, environment_ids: ['test-env'], capabilities: [{ kind: 'docker', status: 'ready' }] }]
    assert.deepEqual(s.clusterOptions.value, [{ value: 'independent', label: '独立测试集群' }])
    assert.deepEqual(s.hostOptions.value, [])
  } finally { h.stop() }
})

test('Docker 与脚本发布仍按环境及主机能力筛选，不混入其他环境或未知状态', () => {
  const h = harness()
  try {
    const s = h.state
    s.form.kind = 'docker'
    s.form.environment = 'test-env'
    s.hosts.value = [
      { id: 'docker', name: 'Docker 主机', is_active: true, environment_ids: ['test-env'], capabilities: [{ kind: 'docker', status: 'ready' }] },
      { id: 'other', name: '其他环境', is_active: true, environment_ids: ['other-env'], capabilities: [{ kind: 'docker', status: 'ready' }] },
      { id: 'offline', name: '未就绪', is_active: true, environment_ids: ['test-env'], capabilities: [{ kind: 'docker', status: 'offline' }] },
      { id: 'script', name: '脚本主机', is_active: true, environment_ids: ['test-env'], capabilities: [{ kind: 'local_exec', status: 'ready' }] },
    ]
    assert.deepEqual(s.hostOptions.value, [{ value: 'docker', label: 'Docker 主机' }])
    s.form.kind = 'script'
    assert.deepEqual(s.hostOptions.value, [{ value: 'script', label: '脚本主机' }])
  } finally { h.stop() }
})

test('快速发布保留已授权、已配置却暂时不可用的主机，按发布方式标注原因且不代选', t => {
  for (const messages of [deliveryZh, deliveryEn]) {
    const h = harness(messages)
    t.after(h.stop)
    const s = h.state, zh = messages === deliveryZh
    const host = (id,capabilities,overrides={}) => ({id,name:id,mode:'ssh',is_active:true,environment_ids:['group'],capabilities,...overrides})
    const docker = {kind:'docker',runtime_id:'runtime',status:'unreachable'}, ssh = {kind:'ssh',status:'ready'}
    const reason = zh ? 'Docker 无法连接' : 'Docker unreachable'
    s.hosts.value = [
      host('a',[docker,ssh]),
      host('b',[{...docker,status:'ready'},{...ssh,status:'unchecked'}]),
      host('c',[docker]),
      host('d',[ssh]),
      host('e',[docker,ssh],{is_active:false}),
      host('f',[docker,ssh],{environment_ids:['other']}),
      host('g',[],{capability_options:[{kind:'docker',available:true}]}),
    ]
    s.form.environment='group'
    for (const kind of ['docker','compose']) {
      s.form.kind=kind
      assert.deepEqual(s.hostOptions.value,[
        {value:'a',label:'a · '+reason,disabled:true},
        {value:'b',label:'b'},
        {value:'c',label:'c · '+reason,disabled:true},
      ])
      assert.equal(s.form.host,'')
    }
    s.form.kind='compose_existing'
    const awaiting={value:'b',label:'b · '+(zh?'SSH 待检测':'SSH awaiting check'),disabled:true}
    assert.deepEqual(s.hostOptions.value,[{value:'a',label:'a · '+reason,disabled:true},awaiting])
    s.form.kind='script'
    assert.deepEqual(s.hostOptions.value,[{value:'a',label:'a'},awaiting,{value:'d',label:'d'}])
    s.form.kind='docker'
    s.hosts.value[0].capabilities[0].status='ready'
    assert.deepEqual(s.hostOptions.value[0],{value:'a',label:'a'})
    assert.equal(s.form.host,'')
  }
})
