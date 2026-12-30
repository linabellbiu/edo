import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync, readdirSync } from 'node:fs'
import { parse, compileScript } from '@vue/compiler-sfc'
import { Pagination } from 'ant-design-vue'
import { renderToString } from 'vue/server-renderer'
import * as vue from 'vue'
import ts from 'typescript'
import { loadFrontend, componentHarness } from './acceptanceHarness.mjs'

const source = readFileSync(new URL('../src/components/EdoPagination.vue', import.meta.url), 'utf8')
const script = compileScript(parse(source).descriptor, { id: 'pagination', inlineTemplate: true }).content
const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
const modules = {
  vue, 'vue-i18n': { useI18n: () => ({ t: (key, args) => key + (args?.count ?? args?.page ?? args?.size ?? '') }) },
  'lucide-vue-next': { ChevronDown: () => null },
  '@/utils/pagination': loadFrontend('../src/utils/pagination.ts'),
}
const exported = {}
new Function('require', 'exports', js)(name => modules[name], exported)
async function render(current, total = 999) {
  const app = vue.createSSRApp(exported.default, { current, total, pageSize: 10, 'aria-label': '审计日志分页' })
  app.component('a-pagination', Pagination)
  const html = await renderToString(app)
  return { html, pages: [...html.matchAll(/<span [^>]*aria-label="pagination.page\d+"[^>]*>(\d+)<\/span>/g)].map(match => Number(match[1])) }
}

test('真实分页首屏显示前五页、省略号和按余数计算的尾页，当前页具有可访问名称', async () => {
  const { html, pages } = await render(1)
  assert.match(html, /<nav[^>]*aria-label="审计日志分页"/)
  assert.match(html, /aria-current="page" aria-label="pagination.page1"/)
  assert.match(html, /ant-pagination-jump-next/)
  assert.match(html, /pagination.size/)
  assert.deepEqual(pages, [1, 2, 3, 4, 5, 100])
})
test('中间页可向前后跳组，首尾始终可达，最后一页禁用后翻', async () => {
  const middle = await render(50)
  assert.deepEqual(middle.pages, [1, 48, 49, 50, 51, 52, 100])
  assert.match(middle.html, /ant-pagination-jump-prev/)
  assert.match(middle.html, /ant-pagination-jump-next/)
  const end = await render(100)
  assert.deepEqual(end.pages, [1, 96, 97, 98, 99, 100])
  assert.match(end.html, /ant-pagination-next ant-pagination-disabled/)
  assert.deepEqual((await render(1, 1)).pages, [1])
  assert.doesNotMatch((await render(1, 0)).html, /<nav/)
})
test('点击页码只发一次变更，调整条数回首页，禁用时不提交', t => {
  const props = vue.reactive({ current: 6, total: 999, pageSize: 10 })
  const h = componentHarness('../src/components/EdoPagination.vue', { props })
  t.after(h.stop)
  h.state.change(6)
  h.state.change(100)
  h.state.change(6, 50)
  props.disabled = true
  h.state.change(7)
  assert.deepEqual(h.events, [{name:'change',args:[100,10]}, {name:'change',args:[1,50]}])
})
test('每页条数仅在同一账号、项目和列表中恢复，存储异常或无效值不影响翻页', t => {
  const data = new Map()
  const localStorage = { getItem: key => data.get(key), setItem: (key, value) => data.set(key,value) }
  const auth = vue.reactive({ user: { id:'a', project_id:'p' } })
  const { usePageSizePreference } = loadFrontend('../src/composables/usePageSizePreference.ts', {
    vue, '@/stores/auth': { useAuthStore: () => auth },
  }, {localStorage})
  const size = vue.ref(10), name = vue.ref('hosts'), scope = vue.effectScope()
  t.after(() => scope.stop())
  scope.run(() => usePageSizePreference(name, size))
  size.value = 50
  auth.user.project_id = 'b'
  assert.equal(size.value, 10)
  auth.user.project_id = 'p'
  assert.equal(size.value, 50)
  auth.user.id = 'c'
  assert.equal(size.value, 10)
  auth.user.id = 'a'
  name.value = 'clusters'
  assert.equal(size.value, 10)
  name.value = 'hosts'
  assert.equal(size.value, 50)
  assert.equal(data.size, 1)
  data.set([...data.keys()][0], '999')
  const { readPageSize, savePageSize } = loadFrontend('../src/utils/pagination.ts', {}, {localStorage})
  assert.equal(readPageSize('a', 'p', 'hosts'), 10)
  localStorage.getItem = localStorage.setItem = () => { throw new Error('blocked') }
  assert.equal(readPageSize('a', 'p', 'audit', 100), 100)
  savePageSize('a','p','audit',20)
})
test('内嵌列表只显示目标页数据，数据减少时回到最后一页', async t => {
  const props = vue.reactive({ rows: Array.from({length:21}, (_, i) => i), preferenceKey: 'policies' })
  const h = componentHarness('../src/components/PaginatedRows.vue', { props })
  t.after(h.stop)
  assert.equal(h.state.visible.value.length, 10)
  h.state.change(3,10)
  assert.deepEqual(h.state.visible.value, [20])
  props.rows.pop()
  await vue.nextTick()
  assert.equal(h.state.current.value, 2)
  assert.equal(h.state.visible.value[0], 10)
})
test('所有页面通过相同分页控件显示页码，表格和列表关闭内建的二次分页', () => {
  const dir = new URL('../src/', import.meta.url)
  for (const file of readdirSync(dir, {recursive:true}).filter(file => file.endsWith('.vue') && file !== 'components/EdoPagination.vue')) {
    const code = readFileSync(new URL(file, dir), 'utf8')
    assert.doesNotMatch(code, /<a-pagination\b|#pagination=|\.ant-pagination\b/, file)
    if (!/<a-(?:table|list)[\s>]/.test(code)) continue
    function check(node) {
      if (node.tag === 'a-table' || node.tag === 'a-list') {
        assert.equal(node.props.find(prop => prop.arg?.content === 'pagination')?.exp?.content, 'false', file)
      }
      node.children?.forEach(check)
    }
    check(parse(code).descriptor.template.ast)
  }
})
