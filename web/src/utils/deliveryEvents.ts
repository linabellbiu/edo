import { openLiveSocket, type LiveSocketState } from './liveSocket'

export interface DeliveryChange { resource: string; id?: string; application_id?: string; workflow_id?: string }
export interface DeliveryEvent { type: 'resync' | 'changed'; resources?: string[]; changes?: DeliveryChange[] }
interface Subscriber {
  event: (event: DeliveryEvent) => void
  state: (state: LiveSocketState) => void
  initial?: () => void
}
const subscribers = new Set<Subscriber>()
let dispose: (() => void) | undefined
let state: LiveSocketState = 'stopped'
let ready = false
let project = ''

// 页面会话共用一个状态连接，日志和终端单独按需连接。
export function subscribeDeliveryEvents(subscriber: Subscriber) {
  const current = localStorage.getItem('edo.project') || ''
  if (dispose && project !== current) {
    dispose()
    dispose = undefined
    ready = false
  }
  project = current
  let first = subscriber.initial
  let timer: ReturnType<typeof setTimeout> | undefined
  const initialize = () => {
    clearTimeout(timer)
    const load = first
    first = undefined
    load?.()
  }
  const entry: Subscriber = {
    state: subscriber.state,
    event(event) {
      // 握手成功后再读取首屏，避免与首次校准重复。慢连接先显示快照，恢复后补齐。
      if (first && event.type === 'resync') initialize()
      else subscriber.event(event)
    },
  }
  subscribers.add(entry)
  subscriber.state(state)
  if (first) {
    if (ready) initialize()
    else timer = setTimeout(initialize, 250)
  }
  if (!dispose) {
    dispose = openLiveSocket({
      path: '/api/v1/events/ws', protocol: 'edo-state-v1',
      onState: value => {
        if (value !== 'connected') ready = false
        state = value
        subscribers.forEach(item => item.state(value))
      },
      onEvent: data => {
        if ((localStorage.getItem('edo.project') || '') !== project) return
        const event = data as DeliveryEvent
        if (event?.type === 'resync') ready = true
        if (event?.type === 'resync' || event?.type === 'changed') subscribers.forEach(item => item.event(event))
      },
    })
  }
  return () => {
    clearTimeout(timer)
    subscribers.delete(entry)
    if (!subscribers.size) { dispose?.(); dispose = undefined; ready = false }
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
  document.addEventListener('visibilitychange', flush)
  const stop = subscribeDeliveryEvents({
    state() {},
    initial: request,
    event(event) {
      if (event.type === 'resync' || event.resources?.some(name => {
        if (!resources.includes(name)) return false
        const changes = event.changes?.filter(change => change.resource === name)
        return !id || !changes?.length || changes.some(change => !change.id || change.id === id)
      })) request()
    },
  })
  return () => {
    stopped = true
    document.removeEventListener('visibilitychange', flush)
    stop()
  }
}
