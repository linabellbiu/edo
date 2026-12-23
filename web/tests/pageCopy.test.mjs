import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'

const views = new URL('../src/views/', import.meta.url)
const files = readdirSync(views).filter(name => name.endsWith('.vue'))
const source = name => readFileSync(join(views.pathname, name), 'utf8')

test('界面和翻译不再用中点拼接对象、属性或统计', () => {
  const root = new URL('../src/', import.meta.url)
  const offenders = []
  for (const file of readdirSync(root, { recursive: true })) {
    if (!/\.(vue|ts|css)$/.test(file)) continue
    const content = readFileSync(new URL(file, root), 'utf8')
    if (/[·∙‧]|&(?:middot|#0*183|#x0*b7);|\\(?:u00b7|xb7)/i.test(content)) offenders.push(file)
  }
  assert.deepEqual(offenders, [], '用独立元素展示属性，保留用户输入的原文')
})

test('分配项目区分操作与部门，个人授权的两组数字有独立图标与可访问说明', () => {
  const modal = readFileSync(new URL('../src/components/projects/DepartmentProjectsModal.vue', import.meta.url), 'utf8')
  const title = modal.match(/<template #title>([\s\S]*?)<\/template>/)?.[1]
  assert.match(title, /workspace\.assignProjects[\s\S]*edo-tag[\s\S]*Building2[\s\S]*department\.name/)
  const cell = source('OrganizationView.vue').match(/column.key==='personal'([\s\S]*?)<\/template>/)?.[1]
  assert.match(cell, /CircleCheck[\s\S]*Ban/)
  assert.match(cell, /:trigger="\['hover','focus'\]"/)
  assert.match(cell, /tabindex="0"[\s\S]*:aria-label=/)
  assert.match(cell, /record\.permission_overrides\[effect\]\?\.length \|\| 0/)
})

test('页面操作栏只保留操作与真实摘要，不再重复页面标题和用途说明', () => {
  for (const name of files) {
    const content = source(name)
    assert.ok(!/<PageToolbar[^>]*\stitle=/.test(content), name + ' 仍在操作栏重复页面标题')
    assert.ok(!/<PageToolbar[^>]*\sdescription=/.test(content), name + ' 仍在操作栏重复页面用途')
  }
})

test('组织页不再重复导航标题，范围保留在组织架构树中', () => {
  const organization = source('OrganizationView.vue')
  assert.ok(organization.includes('workspace.organizationStructure'))
  const occurrences = (organization.match(/workspace\.organization'/g) || []).length
  assert.equal(occurrences, 1, '导航标题只保留为可访问名称')
  assert.ok(!/<h[12][^>]*>[^<]*workspace\.organization'/.test(organization), '组织页内容区不得重复导航标题')
})

test('组织成员区直接显示紧凑筛选和操作，不保留部门摘要、重复成员标题或空标题栏', () => {
  const organization = source('OrganizationView.vue')
  const main = organization.match(/<section class="directory-main"[\s\S]*?<\/section>/)?.[0] || ''
  assert.ok(main.includes(':aria-label="currentTitle"'), '保留当前范围的可访问名称')
  assert.doesNotMatch(main, /<(?:header|h[1-3])\b/, '右侧不再插入大标题或成员计数标题')
  for (const name of ['directory-main-header','directory-heading','directory-summary','directory-eyebrow','directory-path']) {
    assert.ok(!organization.includes(name), `删除摘要及无用样式：${name}`)
  }
  assert.ok(main.includes('directory-member-filters') && main.includes('directory-member-actions'))
  assert.ok(main.includes('directory-member-table'), '保留真实成员列表')
  assert.match(main, /v-if="memberDirectoryAllowed\|\|!canReadDepartments\|\|canAddUserToDepartment\(selected\)\|\|canCreateUserInDepartment\(selected\)" class="directory-member-toolbar"/, '没有筛选或操作时不留空栏')
  assert.match(main, /class="edo-segmented-tabs directory-status-tabs" role="group"/, '复用全站分段控件，不使用未定义样式')
  assert.match(main, /:aria-pressed="userStatus===item.key"/, '选中状态与共用样式及辅助技术一致')
  assert.ok(!main.includes('class="edo-tabs '))
})

test('空状态使用紧凑尺寸，不再用大面积留白填充', () => {
  const pipeline = source('PipelineEditorView.vue')
  const match = pipeline.match(/\.pipeline-empty\s*\{([^}]*)\}/)
  assert.ok(match, '流水线空状态样式应存在')
  const body = match[1]
  assert.match(body, /min-height:\s*(1[0-9][0-9]|2[0-9][0-9])px/)
  assert.ok(!/padding-top:\s*(1[0-9][0-9]|[2-9][0-9][0-9])px/.test(body), '流水线空状态不得保留超大上边距')
})
test('集群工作台不再保留重复的集群上下文条，项目页搜索并入操作栏', () => {
  const kubernetes = source('KubernetesView.vue')
  assert.ok(!kubernetes.includes('cluster-context-bar'), '集群上下文条已移除')
  const css = readFileSync(new URL('../src/styles/kubernetes.css', import.meta.url), 'utf8')
  assert.ok(!css.includes('.cluster-context-bar'), '集群上下文条样式一并删除')
  const projects = source('ProjectsView.vue')
  const toolbar = projects.match(/<PageToolbar>[\s\S]*?<\/PageToolbar>/)?.[0] || ''
  assert.ok(toolbar.includes('workspace-search'), '项目搜索放在操作栏内')
  assert.match(toolbar, /<template #filters>[\s\S]*?class="workspace-search"[\s\S]*?<\/template>/, '搜索进入共用左侧筛选区，不和右侧操作挤在一起')
  assert.ok(!/<div class="workspace-search">/.test(projects), '项目页不再单独占用一行搜索')
})
test('列表页操作栏并入内容卡片，页面上方不再留出空白带', () => {
  const projects = source('ProjectsView.vue')
  assert.ok(/<div class="vben-card projects-card"><PageToolbar>/.test(projects), '项目页操作栏应在卡片内')
  const variables = source('DeliveryVariablesView.vue')
  assert.ok(variables.includes('vben-card variables-card'), '变量页操作栏应在卡片内')
  assert.ok(variables.includes('card-filters'), '变量页筛选行使用卡片内样式')
  const css = readFileSync(new URL('../src/styles/vben.css', import.meta.url), 'utf8')
  assert.ok(css.includes('.vben-card > .page-toolbar'), '共用卡片内操作栏样式')
  assert.ok(css.includes('.vben-card > .card-filters'), '共用卡片内筛选行样式')
})
test('同类列表页统一把操作栏与筛选放进内容卡片', () => {
  const expectations = [
    ['DeliveryControlsView.vue', /<div class="vben-card controls-card">\s*<PageToolbar>/],
    ['PipelinePlanListView.vue', /<div v-if="canRead" class="vben-card pipeline-plan-card">\s*<PageToolbar/],
  ]
  for (const [name, pattern] of expectations) {
    assert.ok(pattern.test(source(name)), name + ' 的操作栏应在内容卡片内')
  }
})
test('应用列表使用共用工具栏：下拉筛选居左，刷新菜单与新建操作居右', () => {
  const devops = source('DevOpsView.vue'),toolbars=[]
  function visit(node){
    if(node.type===1&&node.tag==='PageToolbar'&&node.props.some(prop=>prop.type===6&&prop.name==='class'&&prop.value?.content.split(' ').includes('apps-filter-bar')))toolbars.push(node)
    for(const child of node.children||[])visit(child)
  }
  visit(parse(devops).descriptor.template.ast)
  assert.equal(toolbars.length,1,'应用页复用共用工具栏')
  const toolbar=toolbars[0],filters=toolbar.children.find(node=>node.type===1&&node.props.some(prop=>prop.type===7&&prop.name==='slot'&&prop.arg?.content==='filters'))
  assert.ok(filters,'状态及搜索进入左侧筛选插槽')
  assert.ok(filters.loc.source.includes('<a-select')&&filters.loc.source.includes('applicationFilter'),'状态通过下拉选择')
  assert.ok(filters.loc.source.includes('applicationSearch'),'搜索保留在左侧筛选区')
  const refresh=toolbar.children.find(node=>node.type===1&&node.tag==='RefreshControl')
  assert.ok(refresh,'右侧使用带更新间隔菜单的刷新控件')
  assert.ok(toolbar.children.indexOf(refresh)>toolbar.children.indexOf(filters),'视觉及键盘顺序沿用模板声明')
  assert.ok(toolbar.loc.source.includes("applicationWorkspace.create"),'创建应用操作仍保留')
  assert.doesNotMatch(devops, /快速发布|应用模板市场|showMarket\(/,'应用工具栏和行菜单不显示快捷发布和模板市场入口')
  assert.doesNotMatch(source('OverviewView.vue'), /快速发布|quickRelease/,'概览不再跳转快速发布')
  assert.doesNotMatch(toolbar.loc.source, /ResourceLoadStatus|applicationCard\.autoRefresh|edo-segmented-tabs/,'删除独立同步状态、自动更新标记及旧分段筛选')
})
test('凭据、环境、登录方式、部署方案列表同样把操作栏放进卡片顶部', () => {
  const expectations = [
    ['CredentialView.vue', /<div class="vben-card credentials-card">\s*<PageToolbar>/],
    ['IdentityProvidersView.vue', /<div class="vben-card identity-providers-card">\s*<PageToolbar>/],
    ['DeploymentPlanView.vue', /class="expandable-plan-list deployment-plan-list vben-card">\s*<PageToolbar>/],
  ]
  for (const [name, pattern] of expectations) assert.ok(pattern.test(source(name)), name + ' 的操作栏应在卡片顶部')
})
test('代码仓库、镜像仓库、运行记录列表的操作栏也在卡片顶部', () => {
  const devops = source('DevOpsView.vue')
  assert.ok(!/<template><section[^>]*><PageToolbar/.test(devops), '通用列表不再使用卡片外操作栏')
  assert.ok(/<div class="vben-card resources-list-card">\s*<PageToolbar>/.test(devops), '代码仓库与镜像仓库操作栏应在卡片顶部')
  assert.ok(/class="run-workspace vben-card">\s*<PageToolbar>/.test(devops), '运行记录操作栏应在卡片顶部')
})
test('所有页面操作栏都落在白色卡面：独立工具栏自带卡片外观，列表页收进内容卡片', () => {
  const css = readFileSync(new URL('../src/styles/vben.css', import.meta.url), 'utf8')
  assert.match(css, /\.page-toolbar \{[^}]*border-radius: 12px[^}]*background: var\(--edo-surface\)/, '独立工具条必须是白色卡面，不能直接铺在灰底上')
  assert.match(css, /\.vben-card > \.page-toolbar \{[^}]*border: 0[^}]*border-bottom: 1px solid var\(--edo-border\)/, '放进内容卡片的工具条去掉外框只保留底部分隔')

  const access = source('AccessView.vue')
  assert.match(access, /<div class="vben-card access-list-card">\s*<PageToolbar>/, '访问控制操作栏应在列表卡片顶部')
  assert.equal((access.match(/<PageToolbar/g) || []).length, 1, '访问控制页只保留一个操作栏')
  assert.ok(!/access-filter-bar[^"]*vben-card/.test(access), '访问控制筛选行不再单独成卡片')

  const infra = source('InfrastructureView.vue')
  assert.ok(!/<PageToolbar/.test(infra), '基础设施工作区不再有页面级工具条')
  assert.match(infra, /class="tree-refresh"[^>]*aria-label="刷新主机与运行时"/, '刷新入口移到资源导航标题旁')

  const domain = source('DomainView.vue')
  assert.match(domain, /<div class="vben-card">\s*<PageToolbar>/, '域名页操作栏应在列表卡片顶部')
  assert.equal((domain.match(/<PageToolbar/g) || []).length, 1, '域名页只保留一个操作栏')
})
test('构建方案与发布计划的操作栏在各自列表卡片顶部', () => {
  const devops = source('DevOpsView.vue')
  assert.ok(!/<template><section[^>]*><PageToolbar/.test(devops), 'DevOps 工作区不再有卡片外操作栏')
  const buildPlan = readFileSync(new URL('../src/components/BuildPlanWorkspace.vue', import.meta.url), 'utf8')
  assert.match(buildPlan, /<div class="expandable-plan-list build-plan-list vben-card">\s*<PageToolbar>/, '构建方案操作栏应在卡片顶部')
  const release = readFileSync(new URL('../src/components/ReleasePlanWorkspace.vue', import.meta.url), 'utf8')
  assert.match(release, /<div class="vben-card release-plan-list-card">\s*<PageToolbar>/, '发布计划操作栏应在卡片顶部')
  assert.ok(!/plan-empty vben-card/.test(release), '发布计划空状态不再单独成卡')
})
