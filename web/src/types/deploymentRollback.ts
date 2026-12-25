export interface RollbackVersion {
  image_display?: string
  created_at?: string
  commit_message?: string
}

export interface RollbackPreview {
  platform?: 'docker' | 'kubernetes' | 'ssh'
  runtime_name?: string
  compose_service?: string
  stack_project?: string
  stack_previous_id?: string
  current_version?: RollbackVersion
  stack_previous?: RollbackVersion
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
  history?: (RollbackVersion & { id: string; image: string; expected_image_id?: string })[]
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

type RollbackImage = { image: string; id?: string; display?: string; createdAt?: string; message?: string }

// 短名称只供预览。提交始终使用服务端核验过的完整引用。
export function rollbackImageLabel({ image, id, display }: RollbackImage) {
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
  if (!identical && from && to && from.label === to.label) {
    const paths = versions.map(v => v.image.split('@')[0] || '')
    if (paths[0] !== paths[1] && paths.every(path => path && !/^sha256:/i.test(path))) {
      versions.forEach((version, i) => { version.label = paths[i]! })
    } else if (from.digest === to.digest) {
      const hashes = versions.map(v => (from.id !== to.id ? v.id || '' : v.image.split('@').pop() || '').replace(/^sha256:/i, ''))
      const offset = [...hashes[0]!].findIndex((ch, i) => ch !== hashes[1]![i])
      const start = Math.max(0, (offset < 0 ? hashes[0]!.length : offset) - 5)
      versions.forEach((version, i) => { version.digest = hashes[i]!.slice(start, start + 12) })
    }
  }
  return blocked && (identical || !target.image && !target.id) ? versions.slice(0, 1) : versions
}
