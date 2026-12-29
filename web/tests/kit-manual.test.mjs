import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { parse } from 'yaml'
import { loadFrontend } from './acceptanceHarness.mjs'

const navigation = loadFrontend('../src/router/navigation.ts')
const { manualDestination, manualSelector, filterGuides } = loadFrontend('../src/components/companion/kitManual.ts', {
  '@/router/navigation': navigation,
})
const root = new URL('../../internal/assistant/knowledge/', import.meta.url)
const guides = readdirSync(root, { recursive: true }).filter(path => path.endsWith('.md')).map(path => {
  const [, header, body] = readFileSync(new URL(path, root), 'utf8').replaceAll('\r\n', '\n').split(/^---\n/m)
  return { ...parse(header), body }
})

test('每个菜单都有操作手册，跨页步骤只引用已有的叶子菜单', () => {
  const paths = new Set(navigation.flatNavigation().map(item => item.path))
  assert.deepEqual(new Set(guides.map(g => g.path)), paths)
  for (const guide of guides) {
    for (const [, path] of guide.body.matchAll(/^\d+\. \[[\w-]+\]\(([^)]+)\)/gm)) {
      assert.ok(paths.has(path), guide.id + ' ' + path)
    }
  }
})

test('每个自定义定位标记都对应唯一的业务控件，禁止自定义选择器', () => {
  const dir = new URL('../src/', import.meta.url)
  const anchors = []
  for (const file of readdirSync(dir, { recursive: true }).filter(name => name.endsWith('.vue'))) {
    for (const [, id] of readFileSync(new URL(file, dir), 'utf8').matchAll(/data-kit-id="([^"]+)"/g)) anchors.push(id)
  }
  const targets = new Set()
  for (const guide of guides) {
    for (const [, id] of guide.body.matchAll(/^\d+\. \[([^\]]+)\]/gm)) {
      const selector = manualSelector(id)
      if (id !== 'page') assert.ok(selector, guide.id + ' ' + id)
      if (selector.startsWith('[data-kit-id=')) targets.add(id)
    }
  }
  assert.deepEqual(anchors.sort(), [...targets].sort())
  assert.equal(manualSelector('body > input'), '')
  assert.equal(manualSelector('key"] [name="token'), '')
})

test('手册遵循菜单可见性与权限，不能拼接参数或外部地址', () => {
  const canRead = codes => codes.includes('application.read')
  assert.equal(manualDestination('/applications', false, canRead)?.path, '/applications')
  assert.equal(manualDestination('/applications', false, () => false), undefined)
  assert.equal(manualDestination('/application-databases', false, () => true), undefined)
  assert.equal(manualDestination('/applications?execute=1', true, () => true), undefined)
  assert.equal(manualDestination('//example.com', true, () => true), undefined)
})

test('手册按当前页面优先展示，支持中文问题和英文报错搜索', () => {
  assert.equal(filterGuides(guides, '', '/projects')[0].path, '/projects')
  assert.equal(filterGuides(guides, '怎么回退镜像', '/projects')[0].id, 'rollback')
  assert.equal(filterGuides(guides, '如何创建角色并选择权限', '/')[0].id, 'roles')
  assert.equal(filterGuides(guides, '怎么接入独立构建机？', '/')[0].id, 'agent_setup')
  assert.equal(filterGuides(guides, '拖动 Ask Kit 回弹', '/applications')[0].id, 'kit_preferences')
  assert.equal(filterGuides(guides, 'CrashLoopBackOff', '/projects')[0].id, 'kubernetes')
  assert.deepEqual(filterGuides(guides, 'digital', '/'), [])
})
