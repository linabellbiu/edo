import assert from 'node:assert/strict'
import {test} from 'node:test'
import {readFileSync} from 'node:fs'
import {loadFrontend} from './acceptanceHarness.mjs'

const {projectSelectOptions} = loadFrontend('../src/utils/projectOptions.ts')

test('同名项目用部门名称区分，名称唯一时保持简洁', () => {
  const options = projectSelectOptions([
    {id: 'a', name: '默认项目', department_name: '研发部'},
    {id: 'b', name: '默认项目', department_name: '运维部'},
    {id: 'c', name: '发布平台', department_name: '研发部'},
    {id: 'd', name: '默认项目'},
  ])
  assert.deepEqual(options, [
    {value: 'a', label: '默认项目（研发部）'},
    {value: 'b', label: '默认项目（运维部）'},
    {value: 'c', label: '发布平台'},
    {value: 'd', label: '默认项目'},
  ])
})

test('用户访问配置复用同一套项目选项，不各自拼接名称', () => {
  for (const file of ['../src/views/AccessView.vue', '../src/views/OrganizationView.vue']) {
    const source = readFileSync(new URL(file, import.meta.url), 'utf8')
    assert.match(source, /projectSelectOptions\(/, `${file} 未复用项目选项`)
    assert.doesNotMatch(source, /\{value:\s*item\.id,\s*label:\s*item\.name\}/, `${file} 仍在直接拼接项目名称`)
  }
})
