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
  tls: boolean
  email: string
  directory_url: string
}
export interface ApplicationBinding {
  id: string
  name: string
  url?: string
  status: 'pending' | 'active' | 'failed' | 'releasing'
  message?: string
  certificate_expires_at?: string
  target_id?: string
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
  binding?: ApplicationBinding
  lifetime?: Pick<ApplicationLifetime, 'term' | 'expires_at' | 'expired'>
}
export interface NotificationOption extends DomainOption { type: ChannelType }
export interface ApplicationDomain {
  binding?: ApplicationBinding
  lifetime: ApplicationLifetime
  channels: NotificationOption[]
  domains: (DomainOption & { gateway: Gateway; tls: boolean })[]
  targets: DomainOption[]
}
