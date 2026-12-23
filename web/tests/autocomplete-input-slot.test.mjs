import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import { baseParse } from '@vue/compiler-dom'

// ant-design-vue 的 AutoComplete 会把默认插槽的第一个子节点当成“自定义输入元素”
// （getInputElement -> slots.default.call(slots)，不传插槽 props）。
// 因此给 a-auto-complete 传 <template #default="{ value }"> 会解构 undefined 抛错，
// 该控件整块渲染失败，页面上只剩 label —— 2026-11-17 部署配置“镜像”字段就是这样变空的。
const root = new URL('../src/', import.meta.url)

function vueFiles(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap(entry => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return vueFiles(path)
    return entry.name.endsWith('.vue') ? [path] : []
  })
}
function walk(node, visit) {
  visit(node)
  for (const child of node.children ?? []) walk(child, visit)
  for (const branch of node.branches ?? []) walk(branch, visit)
}
function defaultSlotChildren(node) {
  return (node.children ?? []).filter(child => {
    if (child.type === 2) return child.content.trim() !== ''
    if (child.type === 3) return false
    if (child.type === 1 && child.tag === 'template') {
      const slot = child.props.find(prop => prop.type === 7 && prop.name === 'slot')
      return !slot?.arg?.isStatic || slot.arg.content === 'default'
    }
    return true
  })
}

test('区分默认输入、无名内容与仅定制下拉候选的具名插槽', () => {
  for (const [content, expected] of [
    ['<template #default="{ value }">{{ value }}</template>', 1],
    ['<template v-slot>{{ value }}</template>', 1],
    ['<span>自定义输入</span>', 1],
    ['<template #option="{ label }">{{ label }}</template>', 0],
  ]) {
    const [field] = baseParse(`<a-auto-complete>${content}</a-auto-complete>`).children
    assert.equal(defaultSlotChildren(field).length, expected, content)
  }
})

test('a-auto-complete 不使用默认插槽作为输入元素', () => {
  const violations = []
  for (const path of vueFiles(root.pathname)) {
    const source = readFileSync(path, 'utf8')
    if (!source.includes('<a-auto-complete')) continue
    const name = path.split('/').pop()
    const template = parse(source, { filename: name }).descriptor.template
    if (!template) continue
    const { children } = baseParse(template.content)
    for (const root of children) walk(root, node => {
      if (node.type !== 1 || node.tag !== 'a-auto-complete') return
      if (defaultSlotChildren(node).length) violations.push(`${name}:${node.loc.start.line} 给 a-auto-complete 传了默认插槽，会替换输入框`)
    })
  }
  assert.deepEqual(violations, [])
})

test('部署镜像字段保留上游构建产物选项且不包默认插槽', () => {
  const source = readFileSync(new URL('../src/components/DeploymentConfigurationFields.vue', import.meta.url), 'utf8')
  const fields = []
  walk(baseParse(parse(source).descriptor.template.content), node => {
    if (node.tag === 'a-auto-complete' && node.props.some(prop => prop.name === 'aria-label' && prop.value?.content === '部署镜像')) fields.push(node)
  })
  assert.equal(fields.length, 1)
  const [field] = fields
  assert.deepEqual(defaultSlotChildren(field), [], '部署镜像不能替换原生输入框')
  assert.match(field.loc.source, /:options="kubeImageOptions"/)
  assert.match(field.loc.source, /placeholder="选择上游构建产物"/)
  assert.match(field.loc.source, /<template #option=[\s\S]*class="edo-tag"[^>]*>\{\{ source \}\}/)
  assert.doesNotMatch(source, /<a-auto-complete aria-label="部署镜像"[\s\S]{0,400}?<template #default/)
  assert.doesNotMatch(source, /<template #default="\{value\}">\{\{ value \}\}<\/template>/)
})
