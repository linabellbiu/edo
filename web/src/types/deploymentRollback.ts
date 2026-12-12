export interface RollbackPreview {
  platform?: 'docker' | 'kubernetes' | 'ssh'
  runtime_name?: string
  compose_service?: string
  stack_project?: string
  stack_previous_id?: string
  stack_fingerprint?: string
  stack_changes?: {service:string; current:string; target:string; replicas:number}[]
  current_image_id?: string
  target_image_id?: string
  can_rollback: boolean
  reason: string
  source_deployment_id: string
  source_updated_at: string
  current_image: string
  target_image: string
  kubernetes_uid: string
  cluster_name: string
  runtime_id: string
  namespace: string
  workload_name: string
  container_name: string
  history?: { id: string; image: string; created_at: string }[]
}

export interface RollbackRecord {
  id: string
  status: string
  pipeline_run_id?: string
  rollback_source_id?: string
  image: string
  error_message?: string
}

export function rollbackConfirmation(preview: RollbackPreview) {
  return {
    expected_current_image: preview.current_image,
    expected_target_image: preview.target_image,
    expected_kubernetes_uid: preview.kubernetes_uid,
    expected_source_updated_at: preview.source_updated_at,
    ...(preview.stack_fingerprint ? {expected_stack_fingerprint:preview.stack_fingerprint} : {}),
  }
}

export function rollbackInProgress(record?: RollbackRecord | null) {
  return Boolean(record && ['queued', 'running', 'awaiting_approval'].includes(record.status))
}

type RollbackImage = { image: string; id?: string; display?: string; createdAt?: string }

// 短名称只供预览。提交始终使用服务端核验过的完整引用。
function rollbackImageLabel({ image, id, display }: RollbackImage) {
  const [path = '', digest] = image.split('@')
  const name = (display || path).split('@')[0]?.split('/').pop() || ''
  const label = /^sha256:/i.test(name) ? '' : name
  const hash = digest || id || (label ? '' : path)
  const short = hash.replace(/^sha256:/i, '').slice(0, 12)
  return { label: label || short || '—', digest: label ? short : '' }
}

export function rollbackImagePair(current: RollbackImage, target: RollbackImage, blocked: boolean) {
  const identical = current.image === target.image && (current.id || '') === (target.id || '')
  const versions = [current, target].map((item, index) => ({
    ...item, side: index ? 'target' : 'current', ...rollbackImageLabel(item),
  }))
  // 同名不同仓库、同标签不同 ID 或短摘要相同的情况，必须在确认前显出差异。
  const [from, to] = versions
  if (!identical && from && to && from.label === to.label && from.digest === to.digest) {
    for (const version of versions) {
      version.label = version.image || '—'
      version.digest = version.id && version.id !== version.image ? version.id : ''
    }
  }
  return blocked && (identical || !target.image && !target.id) ? versions.slice(0, 1) : versions
}
