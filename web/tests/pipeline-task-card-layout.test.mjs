import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileStyle, parse } from '@vue/compiler-sfc'

const filename = 'PipelineEditorView.vue'
const { descriptor } = parse(readFileSync(new URL('../src/views/PipelineEditorView.vue', import.meta.url), 'utf8'))
const { code: css, errors } = compileStyle({ source: descriptor.styles[0].content, filename, id: 'data-v-card', scoped: true })
assert.deepEqual(errors, [])

test('任务卡只在显示拖动手柄时增加一列，文字始终占用剩余宽度', () => {
  assert.match(descriptor.template.content, /<button v-if="canUpdate" class="task-drag-handle"/)
  assert.match(css, /\.pipeline-task-card\[data-v-card\]\s*\{[^}]*grid-template-columns:\s*max-content minmax\(0,\s*1fr\)/)
  assert.match(css, /\.pipeline-task-card\[data-v-card\]:has\(> \.task-drag-handle\)\s*\{[^}]*grid-template-columns:\s*max-content max-content minmax\(0,\s*1fr\)/)
  assert.match(css, /\.task-card-issue\[data-v-card\]\s*\{[^}]*grid-column:\s*1\s*\/\s*-1/)
})

test('过长的任务名称和说明单行省略，悬停名称可查看完整原文', () => {
  assert.match(descriptor.template.content, /<strong :title="task.name">{{ task.name }}<\/strong>/)
  assert.match(css, /\.task-copy small\[data-v-card\],\s*\.task-copy strong\[data-v-card\]\s*\{[^}]*text-overflow:\s*ellipsis[^}]*white-space:\s*nowrap/)
})
