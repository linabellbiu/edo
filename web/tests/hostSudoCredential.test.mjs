import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import { parse, compileTemplate } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import { Button, Form, FormItem, Input } from 'ant-design-vue'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const pending = () => {
  let resolve, reject
  const promise = new Promise((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}
const savedHost = {
  id: 'key-host', name: '测试主机', mode: 'ssh', address: 'host.example.test',
  ssh_port: 22, ssh_username: 'operator', ssh_auth_type: 'private_key',
  credential_configured: true, use_sudo: true, capabilities: [{ kind: 'ssh' }],
}
const ticket = name => ({ data: { test_token: name, architecture: 'amd64' } })
const flush = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)) }

async function hostFixture(t, options = {}) {
  const props = vue.reactive({ open: true, canTest: true, canManageBandwidth: true, ...options.props })
  const cleanup = []
  const h = componentHarness('../src/components/HostDrawer.vue', {
    props,
    api: { post: async path => path.endsWith('/test') ? ticket('host-ticket') : { data: {} }, ...options.api },
    modules: { vue: { ...vue, onBeforeUnmount: fn => cleanup.push(fn) } },
  })
  t.after(() => { cleanup.forEach(fn => fn()); h.stop() })
  await flush()
  return { ...h, props, cleanup }
}

async function fillKey(h) {
  Object.assign(h.state.form, {
    name: '测试主机', address: 'host.example.test', ssh_username: 'operator',
    ssh_auth_type: 'private_key', private_key: 'synthetic-private-key',
    passphrase: 'synthetic-key-passphrase', use_sudo: true,
    sudo_password: ' synthetic-sudo-password ', capability_kinds: ['ssh'],
  })
  await flush()
}

const secretsCleared = h => {
  for (const key of ['password', 'private_key', 'passphrase', 'sudo_password']) assert.equal(h.state.form[key], '', key)
  assert.equal(h.state.tested.value, undefined)
}

test('新增私钥主机将独立 sudo 密码固定到测试与保存的同一 SSH 凭据', async t => {
  const h = await hostFixture(t)
  await fillKey(h)
  const expected = {
    private_key: 'synthetic-private-key', passphrase: 'synthetic-key-passphrase',
    use_sudo: true, sudo_password: ' synthetic-sudo-password ',
  }
  assert.deepEqual(h.state.payload().ssh, expected)
  await h.state.testConnection()
  await h.state.submit()
  assert.equal(h.requests.length, 2)
  assert.equal(h.requests[0].path, '/hosts/test')
  assert.equal(h.requests[1].path, '/hosts')
  for (const request of h.requests) assert.deepEqual(request.body.ssh, expected)
  assert.equal(h.requests[1].body.test_token, 'host-ticket')
  secretsCleared(h)
})

test('空 sudo 密码保留免密方式，SSH 密码认证不发送独立 sudo 密码', async t => {
  const h = await hostFixture(t)
  await fillKey(h)
  h.state.form.sudo_password = ''
  assert.equal('sudo_password' in h.state.payload().ssh, false)
  h.state.form.ssh_auth_type = 'password'
  secretsCleared(h)
  h.state.form.password = 'synthetic-login-password'
  h.state.form.sudo_password = 'hidden-value-must-not-be-sent'
  assert.deepEqual(h.state.payload().ssh, { password: 'synthetic-login-password', use_sudo: true })
})

test('编辑不回填已有秘密，保留凭据模式不发送 sudo 密码或替换已有凭据', async t => {
  const h = await hostFixture(t, { props: { host: { ...savedHost, sudo_password: 'not-a-public-field', ssh: { sudo_password: 'not-a-public-bundle' } } } })
  secretsCleared(h)
  assert.equal(h.state.needsCredential.value, false)
  h.state.form.sudo_password = 'must-not-send-in-reuse-mode'
  const payload = h.state.payload()
  assert.equal(payload.reuse_credential, true)
  assert.equal(payload.ssh, undefined)
  h.state.replaceCredential.value = true
  await fillKey(h)
  await h.state.testConnection()
  assert.equal(h.requests[0].path, '/hosts/key-host/test')
  assert.equal(h.requests[0].body.reuse_credential, false)
  h.state.replaceCredential.value = false
  await flush()
  secretsCleared(h)
  assert.equal(h.state.payload().ssh, undefined)
})

test('sudo 密码变化撤销测试凭证，必须重新测试后才能保存', async t => {
  const h = await hostFixture(t)
  await fillKey(h)
  await h.state.testConnection()
  h.state.form.sudo_password = 'new-synthetic-sudo-password'
  assert.equal(h.state.tested.value, undefined)
  await h.state.submit()
  assert.equal(h.requests.length, 1)
  await h.state.testConnection()
  await h.state.submit()
  assert.equal(h.requests.length, 3)
  assert.equal(h.requests[2].body.ssh.sudo_password, 'new-synthetic-sudo-password')
})

test('编辑明确更换凭据时重新测试并保存整套私钥与 sudo 密码', async t => {
  const h = await hostFixture(t, { props: { host: savedHost } })
  h.state.replaceCredential.value = true
  await fillKey(h)
  await h.state.submit()
  assert.equal(h.requests.length, 0)
  await h.state.testConnection()
  await h.state.submit()
  assert.equal(h.requests.length, 2)
  assert.equal(h.requests[0].path, '/hosts/key-host/test')
  assert.equal(h.requests[1].method, 'put')
  assert.equal(h.requests[1].path, '/hosts/key-host')
  assert.equal(h.requests[1].body.reuse_credential, false)
  assert.equal(h.requests[1].body.test_token, 'host-ticket')
  assert.deepEqual(h.requests[1].body.ssh, h.requests[0].body.ssh)
  secretsCleared(h)
})

test('关闭 sudo 清除独立密码，切换认证方式清除全部秘密', async t => {
  const h = await hostFixture(t)
  await fillKey(h)
  await h.state.testConnection()
  h.state.form.use_sudo = false
  assert.equal(h.state.form.sudo_password, '')
  assert.equal(h.state.tested.value, undefined)
  assert.equal('sudo_password' in h.state.payload().ssh, false)
  assert.equal(h.state.form.private_key, 'synthetic-private-key')
  h.state.form.ssh_auth_type = 'password'
  secretsCleared(h)
})

test('取消关闭和项目失效关闭抽屉均清除秘密，重新打开不恢复旧测试凭证', async t => {
  for (const closeFrom of ['cancel', 'parent-context']) {
    const h = await hostFixture(t)
    await fillKey(h)
    await h.state.testConnection()
    if (closeFrom === 'cancel') h.state.close()
    else h.props.open = false
    await flush()
    secretsCleared(h)
    h.props.open = false
    await flush()
    h.props.open = true
    await flush()
    secretsCleared(h)
    if (closeFrom === 'cancel') assert.deepEqual(h.events, [{ name: 'update:open', args: [false] }])
  }
})

test('连接测试重复点击不重复请求，字段变化中断旧测试且拒收迟到令牌', async t => {
  const first = pending(), second = pending()
  let calls = 0
  const h = await hostFixture(t, { api: { post: () => (++calls === 1 ? first.promise : second.promise) } })
  await fillKey(h)
  const testing = h.state.testConnection()
  await flush()
  await h.state.testConnection()
  assert.equal(h.requests.length, 1)
  const oldSignal = h.requests[0].options.signal
  h.state.form.sudo_password = 'changed-during-test'
  assert.equal(oldSignal.aborted, true)
  const latest = h.state.testConnection()
  await flush()
  second.resolve(ticket('new-ticket'))
  await latest
  first.resolve(ticket('old-ticket'))
  await testing
  assert.equal(h.state.tested.value.test_token, 'new-ticket')
  assert.equal(h.state.testing.value, false)
  assert.equal(h.notifications.filter(item => item.kind === 'success').length, 1)
})

test('失去测试权限中断请求并清除秘密，权限恢复后不能复用旧测试', async t => {
  const request = pending()
  const h = await hostFixture(t, { api: { post: () => request.promise } })
  await fillKey(h)
  const testing = h.state.testConnection()
  await flush()
  const signal = h.requests[0].options.signal
  h.props.canTest = false
  await flush()
  assert.equal(signal.aborted, true)
  secretsCleared(h)
  request.resolve(ticket('late-ticket'))
  await testing
  assert.equal(h.notifications.filter(item => item.kind === 'success').length, 0)
  await h.state.submit()
  assert.equal(h.requests.length, 1)
  h.props.canTest = true
  await flush()
  assert.equal(h.state.tested.value, undefined)
})

test('项目关闭或卸载后迟到的测试响应不回填秘密、令牌或成功提示', async t => {
  for (const invalidation of ['closed', 'unmounted']) {
    const request = pending()
    const h = await hostFixture(t, { api: { post: () => request.promise } })
    await fillKey(h)
    const testing = h.state.testConnection()
    await flush()
    const signal = h.requests[0].options.signal
    if (invalidation === 'closed') { h.props.open = false; await flush() }
    else h.cleanup.forEach(fn => fn())
    assert.equal(signal.aborted, true)
    secretsCleared(h)
    request.resolve(ticket('closed-ticket'))
    await testing
    secretsCleared(h)
    assert.equal(h.notifications.filter(item => item.kind === 'success').length, 0)
  }
})

test('保存中阻止重复提交，失败保留新凭据但要求重新测试', async t => {
  const save = pending()
  const h = await hostFixture(t, { api: { post: path => path.endsWith('/test') ? Promise.resolve(ticket('save-ticket')) : save.promise } })
  await fillKey(h)
  await h.state.testConnection()
  const submitting = h.state.submit()
  await flush()
  await h.state.submit()
  assert.equal(h.requests.length, 2)
  assert.equal(h.state.submitting.value, true)
  save.reject(new Error('保存失败'))
  await submitting
  assert.equal(h.state.submitting.value, false)
  assert.equal(h.state.form.sudo_password, ' synthetic-sudo-password ')
  assert.equal(h.state.tested.value, undefined)
  assert.equal(h.events.length, 0)
})

test('项目关闭后的迟到保存响应不能清除新表单的凭证或触发成功事件', async t => {
  const save = pending()
  const h = await hostFixture(t, { api: { post: path => path.endsWith('/test') ? Promise.resolve(ticket('current-ticket')) : save.promise } })
  await fillKey(h)
  await h.state.testConnection()
  const submitting = h.state.submit()
  await flush()
  const signal = h.requests[1].options.signal
  h.props.open = false
  await flush()
  assert.equal(signal.aborted, true)
  secretsCleared(h)
  h.props.open = true
  await flush()
  await fillKey(h)
  await h.state.testConnection()
  save.resolve({ data: {} })
  await submitting
  assert.equal(h.state.tested.value.test_token, 'current-ticket')
  assert.equal(h.state.form.sudo_password, ' synthetic-sudo-password ')
  assert.equal(h.events.length, 0)
  assert.equal(h.notifications.some(item => item.value === '主机已添加'), false)
})

test('没有测试权限时即使有旧票据也不能从提交方法发出凭据', async t => {
  const h = await hostFixture(t, { props: { canTest: false } })
  await fillKey(h)
  h.state.tested.value = ticket('old-ticket').data
  await h.state.submit()
  assert.equal(h.requests.length, 0)
  assert.match(h.notifications.at(-1).value, /缺少.*权限/)
})

test('sudo 密码使用有标签的可隐藏密码控件，只在新增或替换的私钥 sudo 模式显示', () => {
  const { descriptor, errors } = parse(readFileSync(new URL('../src/components/HostDrawer.vue', import.meta.url), 'utf8'))
  assert.deepEqual(errors, [])
  assert.deepEqual(compileTemplate({ source: descriptor.template.content, filename: 'HostDrawer.vue', id: 'host-sudo-password' }).errors, [])
  const nodes = []
  function visit(node) { if (node.type === 1) nodes.push(node); for (const child of node.children ?? []) visit(child) }
  visit(descriptor.template.ast)
  const item = nodes.find(node => node.tag === 'a-form-item' && node.props.some(prop => prop.name === 'name' && prop.value?.content === 'sudo_password'))
  assert.ok(item)
  const condition = item.props.find(prop => prop.type === 7 && prop.name === 'if')?.exp?.content
  assert.match(condition, /needsCredential/)
  assert.match(condition, /ssh_auth_type\s*===\s*'private_key'/)
  assert.match(condition, /form\.use_sudo/)
  assert.ok(item.props.some(prop => prop.name === 'bind' && prop.arg?.content === 'label' && prop.exp?.content === "t('hostForm.sudoPassword')"))
  const input = item.children.find(node => node.type === 1 && node.tag === 'a-input-password')
  assert.ok(input)
  assert.ok(input.props.some(prop => prop.name === 'model' && prop.exp?.content === 'form.sudo_password'))
  assert.ok(input.props.some(prop => prop.name === 'autocomplete' && prop.value?.content === 'new-password'))
  const { messages } = loadFrontend('../src/locales/index.ts', { 'vue-i18n': { createI18n: options => options } })
  for (const locale of ['zh-CN', 'en-US']) {
    assert.equal(typeof messages[locale].hostForm.sudoPassword, 'string')
    assert.equal(typeof messages[locale].hostForm.sudoPasswordPlaceholder, 'string')
  }
  assert.match(messages['zh-CN'].hostForm.installSudoHint, /私钥.*sudo 密码.*免密 sudo/)
})

test('主机抽屉宽度随视口收缩并保留桌面640px上限', () => {
  const { descriptor, errors } = parse(readFileSync(new URL('../src/components/HostDrawer.vue', import.meta.url), 'utf8'))
  assert.deepEqual(errors, [])
  const drawer = descriptor.template.ast.children.find(node => node.type === 1 && node.tag === 'a-drawer')
  assert.ok(drawer)
  const width = drawer.props.find(prop => prop.type === 6 && prop.name === 'width')?.value?.content
  assert.equal(width, 'min(640px, 100vw)')
  assert.deepEqual(compileTemplate({ source: descriptor.template.content, filename: 'HostDrawer.vue', id: 'host-responsive-width' }).errors, [])
})

// 仅验证浏览器读取与表单生命周期；合成内容不冒充可连接的真实私钥。
const keyFileContent = '-----BEGIN OPENSSH PRIVATE KEY-----\nU1lOVEhFVElDLUtFWS1GSUxFLUZJWFRVUkU=\n-----END OPENSSH PRIVATE KEY-----\n'
const keyFile = (text = keyFileContent) => ({ size: Buffer.byteLength(text), text: async () => text })

test('真实 Ant Form 标签展示上传私钥按钮，不被静态 label 覆盖', async () => {
  const { descriptor } = parse(readFileSync(new URL('../src/components/HostDrawer.vue', import.meta.url), 'utf8'))
  let item
  const visit = node => {
    if (node.tag === 'a-form-item' && node.props.some(prop => prop.name === 'name' && prop.value?.content === 'private_key')) item = node
    for (const child of node.children ?? []) visit(child)
  }
  visit(descriptor.template.ast)
  assert.ok(item)
  const compiled = compileTemplate({ source: item.loc.source, filename: 'HostDrawer.vue', id: 'private-key-upload' })
  assert.deepEqual(compiled.errors, [])
  const rendered = { exports: {} }
  new Function('require', 'exports', ts.transpileModule(compiled.code, { compilerOptions: { module: ts.ModuleKind.CommonJS } }).outputText)(name => { assert.equal(name, 'vue'); return vue }, rendered.exports)
  const form = vue.reactive({ private_key: '' })
  const { messages } = loadFrontend('../src/locales/index.ts', { 'vue-i18n': { createI18n: options => options } })
  const t = key => key.split('.').reduce((value, part) => value[part], messages['zh-CN'])
  const body = { setup: () => ({ form, t, readingPrivateKey: false, testing: false, submitting: false, canTest: true, privateKeyFileInput: undefined, importPrivateKey() {} }), render: rendered.exports.render }
  const app = vue.createSSRApp({ render: () => vue.h(Form, { model: form, name: 'host-upload' }, { default: () => vue.h(body) }) })
  for (const [name, component] of Object.entries({ 'a-form-item': FormItem, 'a-button': Button, 'a-textarea': Input.TextArea, Upload: { render: () => null } })) app.component(name, component)
  const html = await renderToString(app)
  assert.match(html, /<button[^>]*>[\s\S]*?上传私钥[\s\S]*?<\/button>/)
  assert.match(html, /type="file"[^>]*hidden[^>]*aria-label="选择 SSH 私钥文件"/)
  assert.match(html, /<textarea[^>]*id="host-upload_private_key"/)
})

test('上传私钥只载入当前表单并撤销旧测试票据，文件选择可重复使用', async t => {
  const h = await hostFixture(t)
  await fillKey(h)
  await h.state.testConnection()
  const input = { files: [keyFile()], value: 'synthetic-file-selection' }
  await h.state.importPrivateKey({ target: input })
  assert.equal(input.value, '')
  assert.equal(h.state.form.private_key, keyFileContent.trim())
  assert.equal(h.state.tested.value, undefined)
  assert.equal(h.state.readingPrivateKey.value, false)
  assert.equal(h.requests.length, 1, '选择文件不得额外上传或保存凭据')
  await h.state.testConnection()
  assert.equal(h.requests[1].body.ssh.private_key, keyFileContent.trim())
})

test('私钥读取中不能测试或保存，关闭或修改表单后迟到读取不得恢复秘密', async t => {
  for (const change of ['close', 'auth', 'manual']) await t.test(change, async t => {
    const h = await hostFixture(t)
    const read = pending()
    const importing = h.state.readPrivateKeyFile({ size: 200, text: () => read.promise })
    assert.equal(h.state.readingPrivateKey.value, true)
    await h.state.testConnection(); await h.state.submit()
    assert.equal(h.requests.length, 0)
    if (change === 'close') h.props.open = false
    else if (change === 'auth') h.state.form.ssh_auth_type = 'password'
    else h.state.form.private_key = 'synthetic-manual-draft'
    await flush()
    read.resolve(keyFileContent)
    await importing
    assert.equal(h.state.form.private_key, change === 'manual' ? 'synthetic-manual-draft' : '')
    assert.equal(h.state.readingPrivateKey.value, false)
  })
})

test('公钥、空文件、超限和读取失败不覆盖旧草稿，错误不回显内容', async t => {
  const h = await hostFixture(t)
  await fillKey(h)
  const draft = h.state.form.private_key
  let reads = 0
  for (const size of [0, 65537]) await h.state.readPrivateKeyFile({ size, text: async () => { reads++; return keyFileContent } })
  assert.equal(reads, 0)
  await h.state.readPrivateKeyFile(keyFile('ssh-ed25519 synthetic-public-key'))
  await h.state.readPrivateKeyFile({ size: 100, text: async () => { throw new Error('SYNTHETIC_PRIVATE_CONTENT_MUST_NOT_LEAK') } })
  assert.equal(h.state.form.private_key, draft)
  assert.equal(h.state.readingPrivateKey.value, false)
  assert.ok(h.notifications.every(item => !item.value.includes('SYNTHETIC_PRIVATE_CONTENT_MUST_NOT_LEAK')))
  assert.equal(h.requests.length, 0)
})

const builtinHost = {
  ...savedHost, id: 'builtin', mode: 'local', is_builtin: true, address: '192.0.2.17',
  capabilities: [{ kind: 'local_exec' }, { kind: 'docker' }],
}
const builtinPayload = { name: builtinHost.name, mode: 'local', capability_kinds: ['local_exec', 'docker'] }

test('普通编辑内置主机不提交 SSH 字段，不要求重新测试已保存的连接', async t => {
  for (const canTest of [true, false]) {
    const h = await hostFixture(t, { props: { host: builtinHost, canTest } })
    assert.equal(h.state.canConfigureBandwidth.value, canTest)
    assert.equal(h.state.bandwidthAction.value, 'keep')
    if (!canTest) {
      h.state.changeBandwidthAction('edit')
      h.state.changeBandwidthAction('clear')
      assert.equal(h.state.bandwidthAction.value, 'keep')
    }
    h.state.form.capability_kinds.push('ssh')
    h.state.form.password = 'must-not-send'
    await h.state.testConnection()
    await h.state.submit()
    assert.equal(h.requests.length, 1)
    assert.equal(h.requests[0].path, '/hosts/builtin')
    assert.deepEqual(h.requests[0].body, builtinPayload)
  }
})

test('带宽管理直接进入 SSH 编辑，使用接口返回的地址和端口，私钥及 sudo 必须先通过原主机的测试', async t => {
  const host = { ...builtinHost, credential_configured: false, ssh_port: 2222 }
  const h = await hostFixture(t, {
    props: { host, configureBandwidth: true },
    api: { post: async () => ({ data: { test_token: 'synthetic-ticket', architecture: 'amd64', fingerprint: 'test-pin' } }) },
  })
  assert.equal(h.state.bandwidthAction.value, 'edit')
  assert.equal(h.state.needsCredential.value, true)
  assert.equal(h.state.form.address, host.address)
  assert.equal(h.state.form.ssh_port, 2222)
  h.state.form.capability_kinds.push('ssh', 'kubernetes')
  await h.state.readPrivateKeyFile(keyFile())
  h.state.form.sudo_password = 'synthetic-sudo'
  await h.state.submit()
  assert.equal(h.requests.length, 0)
  await h.state.testConnection()
  assert.equal(h.requests[0].path, '/hosts/builtin/test')
  assert.equal(h.state.tested.value.fingerprint, 'test-pin')
  assert.deepEqual(h.requests[0].body, {
    ...builtinPayload, bandwidth_ssh: true, address: host.address, ssh_port: 2222, ssh_username: 'operator',
    ssh_auth_type: 'private_key', use_sudo: true, reuse_credential: false,
    ssh: { private_key: keyFileContent.trim(), use_sudo: true, sudo_password: 'synthetic-sudo' },
  })
  h.state.form.ssh_port = 22
  assert.equal(h.state.tested.value, undefined)
  await h.state.submit()
  assert.equal(h.requests.length, 1)
  await h.state.testConnection()
  await h.state.submit()
  assert.equal(h.requests[2].path, '/hosts/builtin')
  assert.deepEqual(h.requests[2].body, { ...h.requests[1].body, test_token: 'synthetic-ticket' })
  secretsCleared(h)
})

test('内置主机带宽 SSH 默认复用凭据，替换与取消会清空秘密并撤销测试，原有能力保持不变', async t => {
  const h = await hostFixture(t, { props: { host: builtinHost } })
  h.state.changeBandwidthAction('edit')
  assert.equal(h.state.needsCredential.value, false)
  await h.state.testConnection()
  assert.equal(h.requests[0].body.bandwidth_ssh, true)
  assert.equal(h.requests[0].body.reuse_credential, true)
  assert.equal(h.requests[0].body.ssh, undefined)
  h.state.replaceCredential.value = true
  secretsCleared(h)
  h.state.form.ssh_auth_type = 'password'
  h.state.form.password = 'synthetic-login'
  await h.state.testConnection()
  assert.equal(h.requests[1].body.reuse_credential, false)
  assert.deepEqual(h.requests[1].body.ssh, { password: 'synthetic-login', use_sudo: true })
  h.state.changeBandwidthAction('keep')
  secretsCleared(h)
  assert.deepEqual(h.state.payload(), builtinPayload)
  h.state.changeBandwidthAction('edit')
  assert.equal(h.state.form.ssh_auth_type, 'private_key')
  assert.equal(h.state.needsCredential.value, false)
  await h.state.testConnection()
  await h.state.submit()
  assert.deepEqual(h.requests.at(-1).body, { ...h.requests[0].body, test_token: 'host-ticket' })
})

test('带宽 SSH 清除必须明确选择并保存，清除不提交连接参数和旧测试票据', async t => {
  const h = await hostFixture(t, { props: { host: builtinHost } })
  h.state.changeBandwidthAction('clear')
  assert.equal(h.requests.length, 0)
  h.state.changeBandwidthAction('keep')
  assert.deepEqual(h.state.payload(), builtinPayload)
  h.state.changeBandwidthAction('clear')
  await h.state.testConnection()
  await h.state.submit()
  assert.equal(h.requests.length, 1)
  assert.deepEqual(h.requests[0].body, { ...builtinPayload, bandwidth_ssh: false })
})

test('带宽 SSH 编辑时权限失效中断请求并拒收迟到票据', async t => {
  const request = pending()
  const h = await hostFixture(t, { props: { host: builtinHost, configureBandwidth: true }, api: { post: () => request.promise } })
  h.state.replaceCredential.value = true
  h.state.form.private_key = keyFileContent
  const testing = h.state.testConnection()
  await flush()
  h.props.canTest = false
  assert.equal(h.requests[0].options.signal.aborted, true)
  request.resolve(ticket('late-ticket'))
  await testing
  secretsCleared(h)
  assert.deepEqual(h.state.payload(), builtinPayload)
  assert.equal(h.notifications.some(item => item.kind === 'success'), false)
})

test('变更带宽 SSH 登录目标后必须更换凭据，服务端核验原主机指纹', async t => {
  for (const field of ['address', 'ssh_port', 'ssh_username']) {
    const h = await hostFixture(t, { props: { host: builtinHost, configureBandwidth: true } })
    h.state.form[field] = field === 'ssh_port' ? 2200 : 'different'
    assert.equal(h.state.targetNeedsCredential.value, true)
    await h.state.testConnection()
    assert.equal(h.requests.length, 0)
    h.state.replaceCredential.value = true
    h.state.form.private_key = keyFileContent
    assert.equal(h.state.targetNeedsCredential.value, false)
    await h.state.testConnection()
    assert.equal(h.requests[0].body.reuse_credential, false)
    assert.equal(h.requests[0].body[field], h.state.form[field])
    assert.equal(h.requests[0].body.ssh_host_key_fingerprint, undefined)
  }
})

test('有测试权限但无完整带宽权限时不能配置或清除带宽 SSH', async t => {
  const h = await hostFixture(t, { props: { host: builtinHost, canManageBandwidth: false, configureBandwidth: true } })
  h.state.changeBandwidthAction('edit')
  h.state.changeBandwidthAction('clear')
  await h.state.testConnection()
  assert.equal(h.requests.length, 0)
  assert.equal(h.state.needsTest.value, false)
  assert.deepEqual(h.state.payload(), builtinPayload)
})
