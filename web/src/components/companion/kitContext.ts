import type { LocationQuery } from 'vue-router'

const pages: Record<string, string> = {
  '/': 'Overview', '/applications': 'Applications', '/repositories': 'Repositories', '/credentials': 'Credentials',
  '/build-plans': 'Build', '/image-registries': 'Registry', '/pipeline-plans': 'Pipelines', '/pipeline-plans/editor': 'Pipelines',
  '/deployment-plans': 'Deploy', '/release-plans': 'Release', '/hosts': 'Hosts', '/kubernetes': 'Kube',
  '/system-monitor': 'Monitor', '/settings': 'Settings', '/access': 'Access', '/projects': 'Project',
  '/organization': 'Project', '/domains': 'Domain', '/delivery-variables': 'Variables',
}

export function pageTip(path: string, query: LocationQuery) {
  if (path === '/release-plans' && query.view === 'runs') return 'Runs'
  if (path === '/hosts' && query.view === 'clusters') return 'Kube'
  return Object.hasOwn(pages, path) ? pages[path] : 'Default'
}

// No full URLs, route text, form fields, log contents or clipboard data in implicit context.
function resourceID(value: unknown) {
  return typeof value === 'string' && /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(value) ? value : ''
}
export function pageContext(path: string, query: LocationQuery, title: string) {
  const fields = path === '/release-plans' ? ['run'] : path === '/pipeline-plans/editor' ? ['application', 'workflow'] : []
  return [title, ...fields.filter(key => resourceID(query[key])).map(key => key + '=' + resourceID(query[key]))].join(' / ')
}

export type SignalKind = 'problemRun' | 'problemApp' | 'problemDeploy' | 'problemServer' | 'problemOffline' | 'problemHealth' | 'created' | 'success'
export interface KitSignal { kind: SignalKind; id?: string; urgent?: boolean }
type RecordSummary = { id?: unknown; status?: unknown; sync_status?: unknown }

// Inspect only already-authorized response shapes. A successful list read is not a milestone.
export function inspectResult(method: string, url: string, data: unknown): KitSignal | undefined {
  if (!data || typeof data !== 'object') return
  const path = url.split('?')[0]
  const result = data as Record<string, unknown>
  if (method === 'post' && path === '/applications' && result.application) return { kind: 'created' }
  if (method !== 'get') return
  if (path === '/health/ready' && ['failed', 'degraded'].includes(String(result.status))) return { kind: 'problemHealth', urgent: true }
  const sources: Record<string, [string, SignalKind]> = {
    '/pipeline-runs': ['pipeline_runs', 'problemRun'], '/pipeline-runs/latest-by-workflow': ['pipeline_runs', 'problemRun'],
    '/applications': ['applications', 'problemApp'], '/deployments/locations': ['deployments', 'problemDeploy'],
  }
  if (/^\/pipeline-runs\/[\w-]+$/.test(path) && result.pipeline_run) {
    const run = result.pipeline_run as RecordSummary
    if (run.status === 'failed') return { kind: 'problemRun', id: resourceID(run.id) }
  }
  if (!Object.hasOwn(sources, path)) return
  const [field, kind] = sources[path]
  const entries = result[field]
  if (!Array.isArray(entries)) return
  const row = entries.find((item: RecordSummary) => (kind === 'problemApp' ? item?.sync_status : item?.status) === 'failed')
  if (row) return { kind, id: resourceID(row.id) }
}

export function inspectError(method: string, url: string, code?: string, status?: number): KitSignal | undefined {
  if (!method || !url || /^\/?(?:assistant|auth|settings\/assistant)(?:\/|$)/.test(url) || code === 'ERR_CANCELED') return
  if (status && status >= 500) return { kind: 'problemServer', urgent: true }
  if (['ECONNABORTED', 'ETIMEDOUT', 'ERR_NETWORK'].includes(code || '')) return { kind: 'problemOffline', urgent: true }
}
