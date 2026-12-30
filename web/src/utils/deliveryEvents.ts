import { watch } from 'vue'
import { openLiveSocket, type LiveSocketState } from './liveSocket'

export interface DeliveryChange { resource: string; id?: string; application_id?: string; workflow_id?: string }
export interface DeliveryEvent { type: 'resync' | 'changed'; resources?: string[]; changes?: DeliveryChange[] }
// 数组列出可见对象，空数组只收目录变化。概览通过 summary 订阅计数失效，不订阅对象。
export type DeliveryScope = Record<string, readonly string[] | undefined>
interface Subscriber {
  scope: () => DeliveryScope
  event: (event: DeliveryEvent) => void
  state: (state: LiveSocketState) => void
  initial?: () => void
  denied?: () => void
  snapshot?: (resource: string, id: string, data: unknown) => void
}
interface Entry extends Subscriber {
  project: string
  ready: boolean
  timer?: ReturnType<typeof setTimeout>
}
const subscribers = new Set<Entry>()
let dispose: (() => void) | undefined
let state: LiveSocketState = 'stopped'
let project = ''
let send: ((data: unknown) => void) | undefined
let queued = false, revision = 0, confirmed = 0, requested = ''
const currentProject = () => localStorage.getItem('edo.project') || ''
const hidden = () => typeof document !== 'undefined' && document.hidden

function desiredScope() {
  const union = new Map<string, Set<string>>()
  if (!hidden()) for (const entry of subscribers) {
    if (entry.project !== project) continue
    for (const [name, ids] of Object.entries(entry.scope())) {
      if (!ids) continue
      const values = union.get(name) ?? new Set<string>()
      for (const id of ids) if (id && id !== '*') values.add(id)
      union.set(name, values)
    }
  }
  return Object.fromEntries([...union.keys()].sort().map(name => [name, [...union.get(name)!].sort()]))
}

function initialize(entry: Entry) {
  clearTimeout(entry.timer)
  const load = entry.initial
  entry.initial = undefined
  if (load) load()
  else entry.event({ type: 'resync' })
}

function activate() {
  if (!send || !confirmed || confirmed !== revision || hidden()) return
  for (const entry of subscribers) {
    if (entry.project !== project || entry.ready) continue
    entry.ready = true
    initialize(entry)
  }
}

// 合并同一轮渲染中列表、抽屉和行组件的变化。每次提交完整范围，重连无需重放中间操作。
function syncScope() {
  if (queued || !send) return
  queued = true
  queueMicrotask(() => {
    queued = false
    if (!send || project !== currentProject()) return
    const scope = desiredScope()
    const key = JSON.stringify(scope)
    if (key === requested) return activate()
    requested = key
    send({ type: 'subscribe', revision: ++revision, scope })
  })
}

function visibilityChanged() {
  if (hidden()) for (const entry of subscribers) entry.ready = false
  syncScope()
}

// 同一套连接上的消费者仍需分别过滤，详情不能让列表接收页外对象。
function dispatch(data: unknown) {
  if (project !== currentProject() || hidden()) return
  const message = data as { type?: string; revision?: number }
  if (message?.type === 'subscribed' && message.revision === revision) {
    confirmed = revision
    activate()
    return
  }
  if (message?.type === 'snapshot') {
    const frame = data as { resource: string; id: string; data: unknown }
    for (const entry of subscribers) {
      if (entry.project === project && entry.snapshot && entry.scope()[frame.resource]?.includes(frame.id)) {
        entry.snapshot(frame.resource, frame.id, frame.data)
      }
    }
    return
  }
  const event = data as DeliveryEvent & { summaries?: string[] }
  if (event?.type !== 'resync' && event?.type !== 'changed') return
  for (const entry of subscribers) {
    if (entry.project !== project || !entry.ready) continue
    if (event.type === 'resync') {
      entry.event(event)
      continue
    }
    const scope = entry.scope()
    if (event.summaries?.some(resource => scope.summary?.includes(resource))) {
      entry.event({ type: 'changed', resources: ['summary'] })
      continue
    }
    const changes: DeliveryChange[] = []
    const resources = event.resources?.filter(name => {
      const ids = scope[name]
      if (!ids) return false
      const items = event.changes?.filter(change => change.resource === name)
      if (!items?.length) return true
      const matched = items.filter(change => !change.id || ids.includes(change.id)
        || (change.application_id && ids.includes('app:' + change.application_id))
        || (change.workflow_id && ids.includes('workflow:' + change.workflow_id)))
      changes.push(...matched)
      return matched.length > 0
    })
    if (resources?.length) entry.event({ type: 'changed', resources, changes })
  }
}

// 页面会话共用一个状态连接，日志和终端单独按需连接。
export function subscribeDeliveryEvents(subscriber: Subscriber) {
  const current = currentProject()
  if (dispose && project !== current) {
    dispose()
    dispose = undefined
  }
  project = current
  const entry: Entry = { ...subscriber, project, ready: false }
  if (!subscribers.size && typeof document !== 'undefined') document.addEventListener('visibilitychange', visibilityChanged)
  subscribers.add(entry)
  subscriber.state(state)
  // 未连上时尽快显示快照。已发送订阅时留出首屏渲染时间，避免确认帧还在事件队列里就重复读取。
  const fallback = () => {
    if (entry.initial && !hidden() && entry.project === currentProject()) initialize(entry)
  }
  if (entry.initial) entry.timer = setTimeout(() => {
    if (send && !entry.ready) entry.timer = setTimeout(fallback, 1500)
    else fallback()
  }, 250)
  const stopWatch = watch(subscriber.scope, syncScope, { deep: true, flush: 'post' })
  if (!dispose) {
    dispose = openLiveSocket({
      path: '/api/v1/events/ws', protocol: 'edo-state-v1',
      onOpen: post => { send = post; syncScope() },
      onState: value => {
        state = value
        if (value !== 'connected') {
          send = undefined
          requested = ''
          confirmed = 0
        }
        for (const item of subscribers) {
          if (item.project !== project) continue
          if (!send) item.ready = false
          item.state(value)
        }
      },
      onDenied: () => {
        for (const item of [...subscribers]) if (item.project === project) item.denied?.()
      },
      onEvent: dispatch,
    })
  }
  syncScope()
  return () => {
    clearTimeout(entry.timer)
    stopWatch()
    subscribers.delete(entry)
    if (!subscribers.size) {
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', visibilityChanged)
      dispose?.()
      dispose = undefined
    } else syncScope()
  }
}

// 页面隐藏或正在读取时只留一个待更新标记，恢复可见后按最新范围读取。
export function observeChanges(resources: string[], read: () => Promise<void>, id?: string) {
  let dirty = false, reading = false, stopped = false
  function flush() {
    if (stopped || !dirty || reading || document.hidden) return
    dirty = false
    reading = true
    void read().finally(() => { reading = false; flush() })
  }
  function request() { dirty = true; flush() }
  const stop = subscribeDeliveryEvents({
    scope: () => id ? Object.fromEntries(resources.map(name => [name, [id]])) : { summary: resources },
    state() {},
    initial: request,
    event: request,
  })
  return () => {
    stopped = true
    stop()
  }
}
