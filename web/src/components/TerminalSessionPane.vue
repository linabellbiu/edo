<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { FitAddon } from '@xterm/addon-fit'
import { Terminal } from '@xterm/xterm'
import { useAuthStore } from '@/stores/auth'
import { terminalActorContext, type HostTerminalState } from '@/stores/hostTerminals'
import { projectSocketUrl } from '@/utils/socketUrl'

const props = withDefaults(defineProps<{ path: string; visible?: boolean; permission?: string }>(), { visible: true, permission: 'terminal.open' })
const emit = defineEmits<{ state: [value: HostTerminalState] }>()
const auth = useAuthStore(), container = ref<HTMLDivElement>()
const state = ref<HostTerminalState>('connecting')
const diagnostic = ref('')
const stateText = computed(() => ({ connecting: '正在连接终端…', connected: '已连接', closed: '连接已结束', error: '连接失败' }[state.value]))
function setState(value: HostTerminalState) { state.value = value; emit('state', value) }
let terminal: Terminal | undefined, fit: FitAddon | undefined, dispose: (() => void) | undefined
let generation = 0, disposed = false, connectedContext = ''
const context = () => terminalActorContext(auth.user, typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') ?? '')
const allowed = () => Boolean(auth.user) && auth.canAny([props.permission])
function fitVisible() {
  if (!props.visible || !container.value || !container.value.getBoundingClientRect().width || !container.value.getBoundingClientRect().height) return
  try { fit?.fit() } catch { /* 隐藏与关闭期间不发送无效终端尺寸。 */ }
}
async function focus() { await nextTick(); if (props.visible && !disposed) { fitVisible(); terminal?.focus() } }
async function connect() {
  dispose?.(); dispose = undefined
  const revision = ++generation, identity = context(), target = props.path
  await nextTick()
  if (disposed || revision !== generation || !container.value || !target || target !== props.path || identity !== context()) return
  if (!allowed()) {
    diagnostic.value = '当前账号没有打开终端的权限'
    setState('error')
    return
  }
  connectedContext = identity
  diagnostic.value = ''
  setState('connecting')
  const view = new Terminal({ cursorBlink: true, scrollback: 1000, fontFamily: 'SFMono-Regular,Consolas,monospace', fontSize: 13, theme: { background: '#071018', foreground: '#dbe7f4', cursor: '#77d7c3', selectionBackground: '#254156', brightBlack: '#93a5b7' } })
  const addon = new FitAddon()
  terminal = view; fit = addon; view.loadAddon(addon); view.open(container.value); fitVisible()
  const socket = new WebSocket(projectSocketUrl(target, { columns: Math.min(500, Math.max(20, view.cols)), rows: Math.min(200, Math.max(5, view.rows)) }), 'edo-terminal-v1')
  const encoder = new TextEncoder(), decoder = new TextDecoder()
  let closed = false, ended = false, ready = false, opened = false
  const current = () => !closed && !disposed && revision === generation && identity === context() && allowed()
  const docker = target.startsWith('/api/v1/terminals/docker/')
  function fail(reason: string) {
    if (!current() || ended) return
    ended = true
    clearTimeout(deadline)
    diagnostic.value = reason
    setState('error')
    if (socket.readyState === WebSocket.CONNECTING || socket.readyState === WebSocket.OPEN) socket.close(1000, '终端连接失败')
  }
  // 预留工具准备、Docker 排队及超时清理的时间，避免代理静默断开后一直显示连接中。
  const deadline = setTimeout(() => {
    if (!ready) fail(opened ? '终端未在规定时间内就绪，请检查目标运行状态后重试' : '连接 EDO 超时，请检查网络和 WebSocket 转发')
  }, 120_000)
  socket.binaryType = 'arraybuffer'
  socket.onopen = () => {
    if (!current() || ended || ready) return
    opened = true
    if (docker) diagnostic.value = '已连接 EDO，正在等待容器终端就绪'
  }
  socket.onmessage = event => {
    if (!current() || ended) return
    if (event.data instanceof ArrayBuffer) { view.write(decoder.decode(event.data, { stream: true })); return }
    try {
      const value = JSON.parse(String(event.data)) as { type?: string; message?: string }
      if (value.type === 'ready' && !ready && !ended) {
        ready = true
        clearTimeout(deadline)
        diagnostic.value = ''
        setState('connected'); if (props.visible) void focus()
      }
      if (value.type === 'error') fail(value.message || '终端服务未能启动会话，请检查目标状态后重试')
      if (value.type === 'exit') {
        ended = true
        clearTimeout(deadline)
        diagnostic.value = value.message || ''
        setState('closed')
      }
    } catch { fail('无法读取终端服务返回的消息，请重新连接') }
  }
  const disconnected = () => fail(ready ? '终端连接意外中断，请检查网络后重新连接' : opened
    ? '终端就绪前连接已中断，请检查目标状态和网络'
    : '未能建立 WebSocket 连接，请检查登录状态、终端权限和代理转发')
  socket.onclose = event => {
    if (!current() || ended) return
    if (!ready || event.code !== 1000) { disconnected(); return }
    ended = true
    setState('closed')
  }
  socket.onerror = disconnected
  const input = view.onData(data => { if (current() && !ended && ready && socket.readyState === WebSocket.OPEN) socket.send(encoder.encode(data)) })
  const resize = view.onResize(({ cols, rows }) => { if (current() && !ended && ready && props.visible && socket.readyState === WebSocket.OPEN && cols >= 20 && cols <= 500 && rows >= 5 && rows <= 200) socket.send(JSON.stringify({ type: 'resize', columns: cols, rows })) })
  const observer = new ResizeObserver(fitVisible); observer.observe(container.value)
  dispose = () => {
    closed = true; observer.disconnect(); input.dispose(); resize.dispose()
    clearTimeout(deadline)
    socket.onopen = null; socket.onmessage = null; socket.onclose = null; socket.onerror = null
    if (socket.readyState === WebSocket.CONNECTING || socket.readyState === WebSocket.OPEN) socket.close(1000, '用户关闭终端')
    view.dispose(); if (terminal === view) { terminal = undefined; fit = undefined }
  }
  if (props.visible) void focus()
}
function checkContext() { if (connectedContext && (connectedContext !== context() || !allowed())) { generation++; dispose?.(); dispose = undefined; diagnostic.value = '当前项目、账号或权限已变化'; setState('closed') } }
function retry() {
  if (state.value === 'error' && connectedContext === context() && allowed() && props.visible) void connect()
}
watch(() => props.path, () => void connect(), { immediate: true })
watch(() => props.visible, visible => { if (visible) void focus() })
watch(() => context(), checkContext, { flush: 'sync' })
if (typeof window !== 'undefined') { window.addEventListener('storage', checkContext); window.addEventListener('edo:projects-changed', checkContext) }
onBeforeUnmount(() => { disposed = true; generation++; dispose?.(); if (typeof window !== 'undefined') { window.removeEventListener('storage', checkContext); window.removeEventListener('edo:projects-changed', checkContext) } })
defineExpose({ focus })
</script>

<template>
  <div class="terminal-session-pane">
    <div class="terminal-session-status" role="status">
      <span v-if="!diagnostic || state !== 'connecting'" :class="{ 'terminal-error': state === 'error' }">{{ stateText }}</span>
      <span v-if="diagnostic" class="terminal-diagnostic">{{ diagnostic }}</span>
      <button v-if="state === 'error' && allowed() && connectedContext === context()" type="button" @click="retry">重新连接</button>
    </div>
    <div ref="container" class="terminal-session-canvas" role="group" aria-label="交互式终端" />
  </div>
</template>
<style scoped>
.terminal-session-pane{display:flex;flex-direction:column;height:100%;min-height:180px;min-width:0;padding:10px;background:#071018;color:#dbe7f4;overflow:hidden}.terminal-session-status{flex:none;min-height:20px;color:#93a5b7;font:13px/20px SFMono-Regular,Consolas,monospace}.terminal-session-canvas{flex:1;min-height:0;min-width:0;overflow:hidden}.terminal-session-canvas :deep(.xterm){height:100%}.terminal-session-canvas :deep(.xterm-viewport){overscroll-behavior:contain}
.terminal-session-status { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px 10px; }
.terminal-error { color: #ff929a; }
.terminal-diagnostic { overflow-wrap: anywhere; color: #dbe7f4; }
.terminal-session-status button { border: 0; padding: 0; background: transparent; color: #8cbcff; cursor: pointer; font: inherit; }
.terminal-session-status button:hover { text-decoration: underline; }
.terminal-session-status button:focus-visible { outline: 2px solid currentColor; outline-offset: 2px; }
</style>
