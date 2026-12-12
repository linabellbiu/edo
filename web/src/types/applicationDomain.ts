export type Gateway = 'nginx' | 'apisix'
export type ApplicationTerm = 'permanent' | '1d' | '3d' | '7d' | '1m'
export type ChannelType = 'feishu' | 'dingtalk' | 'wecom' | 'email' | 'webhook'
export interface DomainOption { id: string; name: string }
export interface RegistrationPolicy {
  enabled: boolean
  version: number
  subdomain: string
  gateway: Gateway
  host_id: string
  local_upstream_host: string
  config_dir: string
  admin_url: string
  has_admin_key: boolean
  record_type: 'A' | 'AAAA' | 'CNAME'
  record_value: string
  certificate_id?: string
  tls?: boolean
}
export type SyncKind = 'host' | 'nginx' | 'apisix' | 'kubernetes'
export interface CertificateTarget {
  id?: string
  kind: SyncKind
  host_id?: string
  cert_path?: string
  key_path?: string
  admin_url?: string
  admin_key?: string
  has_admin_key?: boolean
  cluster_id?: string
  namespace?: string
  secret_name?: string
  status?: string
  message?: string
  synced_at?: string
}
export interface DomainCertificate extends DomainOption {
  version: number
  prefix: string
  email: string
  directory_url: string
  status: 'pending' | 'ready' | 'failed' | 'issuing'
  message?: string
  expires_at?: string
  renew_at?: string
  targets: CertificateTarget[]
  in_use: boolean
}
export interface CertificateWorkspace {
  certificates: DomainCertificate[]
  hosts: DomainOption[]
  clusters: DomainOption[]
}
export interface ApplicationBinding {
  id: string
  name: string
  url?: string
  status: 'pending' | 'active' | 'failed' | 'releasing'
  message?: string
  certificate_expires_at?: string
  workflow_id?: string
  node_id?: string
  deploy_node_id?: string
  target_id?: string
  deployment_id?: string
  pipeline_run_id?: string
}
export interface ApplicationLifetime {
  application_id: string
  term: ApplicationTerm
  expired: boolean
  expires_at?: string
  reminded_at?: string
  channel_ids: string[]
  version: number
}
export interface DomainSummary {
  bindings?: ApplicationBinding[]
  lifetime?: Pick<ApplicationLifetime, 'term' | 'expires_at' | 'expired'>
}
export interface NotificationOption extends DomainOption { type: ChannelType }
export interface WorkflowDomains {
  bindings?: ApplicationBinding[]
  domains: (DomainOption & { gateway: Gateway; tls: boolean })[]
}
export interface ApplicationDomain extends WorkflowDomains {
  targets?: DomainOption[]
  lifetime: ApplicationLifetime
  channels: NotificationOption[]
}
