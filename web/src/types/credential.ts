import type { ResourceRecord } from '@/api/resources'

export type GitCredentialScope = 'personal' | 'project'

export interface GitCredential extends ResourceRecord {
  id: string
  name: string
  scope: GitCredentialScope
  project_id?: string
  provider: string
  auth_type: 'token' | 'ssh_key'
  username?: string
  secret_hint: string
  updated_at?: string
}
