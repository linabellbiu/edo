import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import ts from 'typescript'

// 覆盖路由、抽屉、子表和通用工具。只检查语法节点，避免把文档示例或模板中的文字识别为请求。
test('页面周期计时器只更新时钟，状态订阅复用共享连接并指定 Kubernetes 资源范围', () => {
  const root = new URL('../src/', import.meta.url)
  const exceptions = {
    WebSocket: new Set(['utils/liveSocket.ts', 'components/ContainerLogDrawer.vue', 'components/TerminalSessionPane.vue', 'utils/podLogDownload.ts']),
    openLiveSocket: new Set(['utils/deliveryEvents.ts', 'stores/auth.ts', 'components/PipelineLogDrawer.vue']),
    EventSource: new Set(),
  }
  const failures = []
  let scanned = 0
  for (const path of readdirSync(root, { recursive: true })) {
    if (!/\.(vue|ts)$/.test(path)) continue
    const input = readFileSync(new URL(path, root), 'utf8')
    if (!/setInterval|WebSocket|EventSource|openLiveSocket|streamKubeEvents/.test(input)) continue
    const descriptor = path.endsWith('.vue') && parse(input, { filename: path }).descriptor
    const source = descriptor ? [descriptor.script?.content, descriptor.scriptSetup?.content].join('\n') : input
    const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS)
    const functions = new Map(file.statements.filter(ts.isFunctionDeclaration).map(fn => [fn.name?.text, fn]))
    function inspect(node) {
      if (ts.isCallExpression(node) || ts.isNewExpression(node)) {
        const name = ts.isPropertyAccessExpression(node.expression) ? node.expression.name.text : node.expression.getText(file)
        const args = node.arguments ?? []
        if (Object.hasOwn(exceptions, name) && !exceptions[name].has(path)) failures.push(path + ' 单独创建连接 ' + name)
        if (name === 'streamKubeEvents' && (args.length < 7 || args[6].getText(file) === 'undefined')) failures.push(path + ' 缺少资源范围')
        if (name === 'setInterval') {
          scanned++
          const callback = functions.get(args[0].getText(file)) ?? args[0]
          const calls = []
          function collect(part) {
            if (ts.isCallExpression(part)) calls.push(part.expression.getText(file))
            ts.forEachChild(part, collect)
          }
          collect(callback)
          if (!calls.length || calls.some(call => !['Date.now', 'performance.now'].includes(call))) failures.push(path + ' 非时钟周期任务 ' + callback.getText(file))
        }
      }
      ts.forEachChild(node, inspect)
    }
    inspect(file)
  }
  assert.ok(scanned > 0)
  assert.deepEqual(failures, [])
})
