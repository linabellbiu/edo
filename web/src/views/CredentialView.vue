<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import { Eye, EyeOff, Plus, RefreshCw } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'

import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import GitCredentialDrawer from '@/components/GitCredentialDrawer.vue'
import PageToolbar from '@/components/PageToolbar.vue'
import ResourceTable from '@/components/ResourceTable.vue'
import { vCopyFullText } from '@/directives/copyFullText'
import { useAuthStore } from '@/stores/auth'
import type { GitCredential, GitCredentialScope } from '@/types/credential'

const { t } = useI18n()
const auth = useAuthStore()
const items = ref<GitCredential[]>([])
const loading = ref(false)
const formOpen = ref(false)
const editingCredential = ref<GitCredential>()
const revealed = reactive<Record<string, string>>({})
const scope = ref<GitCredentialScope | 'all'>('all')
const scopeOptions = computed(() => ['all', 'personal', 'project'].map(value => ({ value, label: t(`gitCredential.${value}`) })))
const filtered = computed(() => scope.value === 'all' ? items.value : items.value.filter(item => item.scope === scope.value))
const columns = computed(() => [
  { key: 'name', label: t('gitCredential.name') },
  { key: 'scope', label: t('gitCredential.scope') },
  { key: 'provider', label: t('gitCredential.provider') },
  { key: 'auth_type', label: t('gitCredential.type') },
  { key: 'username', label: t('gitCredential.username') },
  { key: 'secret_hint', label: t('gitCredential.secret'), width: '1%' },
  { key: 'updated_at', label: t('gitCredential.updated') },
])
const providerNames: Record<string,string> = { github:'GitHub', gitlab:'GitLab', gitea:'Gitea', gitee:'Gitee', generic:'Git' }
const canRead = computed(() => auth.canAny(['credential.read']))
const canReveal = computed(() => auth.canAny(['credential.secret.read']))
const identity = computed(() => JSON.stringify([auth.user?.id, auth.user?.project_id, auth.user?.department_id, auth.user?.is_superuser]))
let listing: AbortController | undefined
let confirmation: ReturnType<typeof Modal.confirm> | undefined
const revealing = new Map<string, AbortController>()

function hideSecrets() {
  for (const request of revealing.values()) request.abort()
  revealing.clear()
  for (const id of Object.keys(revealed)) delete revealed[id]
}

function clearContext() {
  listing?.abort()
  listing = undefined
  confirmation?.destroy()
  confirmation = undefined
  hideSecrets()
  formOpen.value = false
  editingCredential.value = undefined
  scope.value = 'all'
  items.value = []
  loading.value = false
}

async function refresh() {
  if (!canRead.value) return
  listing?.abort()
  const controller = new AbortController()
  listing = controller
  loading.value = true
  try {
    const response = await client.get<{ credentials: GitCredential[] }>('/git-credentials', { signal: controller.signal })
    if (controller.signal.aborted || !canRead.value) return
    hideSecrets()
    items.value = response.data.credentials
  } catch (error) {
    if (!controller.signal.aborted) message.error(apiErrorMessage(error))
  } finally {
    if (listing === controller) {
      listing = undefined
      loading.value = false
    }
  }
}

function create() { editingCredential.value = undefined; formOpen.value = true }
function edit(item: GitCredential) { editingCredential.value = item; formOpen.value = true }
async function saved(item: GitCredential) {
  hideSecrets()
  if (scope.value !== 'all' && item.scope) scope.value = item.scope
  await refresh()
}

async function reveal(item: GitCredential) {
  if (revealed[item.id]) { delete revealed[item.id]; return }
  if (!auth.canAny(['credential.secret.read']) || revealing.has(item.id)) return
  const controller = new AbortController()
  revealing.set(item.id, controller)
  try {
    const response = await client.get<{ secret: string }>(`/git-credentials/${item.id}/secret`, { signal: controller.signal })
    if (!controller.signal.aborted && auth.canAny(['credential.secret.read'])) revealed[item.id] = response.data.secret
  } catch (error) {
    if (!controller.signal.aborted) message.error(apiErrorMessage(error))
  } finally {
    if (revealing.get(item.id) === controller) revealing.delete(item.id)
  }
}

function remove(item: GitCredential) {
  const target = identity.value
  const current = () => target === identity.value && auth.canAny(['credential.delete'])
  confirmation = Modal.confirm({
    title: t('gitCredential.removeTitle', { name: item.name }), content: t('gitCredential.removeHint'),
    okType: 'danger', okText: t('gitCredential.remove'), cancelText: t('gitCredential.cancel'),
    async onOk() {
      if (!current()) return
      try {
        await client.delete(`/git-credentials/${item.id}`)
        if (!current()) return
        hideSecrets()
        message.success(t('gitCredential.removed'))
        await refresh()
      } catch (error) {
        if (current()) message.error(apiErrorMessage(error))
      }
    },
  })
}

watch([identity, canRead], () => { clearContext(); if (canRead.value) void refresh() }, { flush: 'sync' })
watch(canReveal, allowed => { if (!allowed) hideSecrets() }, { flush: 'sync' })
watch(scope, hideSecrets, { flush: 'sync' })
onMounted(refresh)
onBeforeUnmount(clearContext)
</script>

<template>
  <section>
    <div class="vben-card credentials-card">
      <PageToolbar>
        <template #filters>
          <a-segmented v-model:value="scope" :options="scopeOptions" :aria-label="t('gitCredential.scope')" />
        </template>
        <a-button :loading="loading" @click="refresh"><RefreshCw :size="15" />{{ t('common.refresh') }}</a-button>
        <a-button data-kit-id="credential-create" v-if="auth.canAny(['credential.create'])" type="primary" @click="create"><Plus :size="15" />{{ t('gitCredential.create') }}</a-button>
      </PageToolbar>
      <ResourceTable :rows="filtered" :columns="columns" :loading="loading">
        <template #cell-scope="{ value }"><a-tag>{{ t(value === 'project' ? 'gitCredential.project' : 'gitCredential.personal') }}</a-tag></template>
        <template #detail-scope="{ value }">{{ t(value === 'project' ? 'gitCredential.project' : 'gitCredential.personal') }}</template>
        <template #cell-provider="{ value }"><a-tag>{{ providerNames[String(value)] || value }}</a-tag></template>
        <template #cell-auth_type="{ value }">{{ t(value === 'ssh_key' ? 'gitCredential.sshKey' : 'gitCredential.token') }}</template>
        <template #cell-secret_hint="{ row }">
          <span class="secret-cell">
            <code v-if="revealed[row.id]" v-copy-full-text :class="{ 'secret-key': row.auth_type === 'ssh_key' }">{{ revealed[row.id] }}</code>
            <code v-else>{{ row.secret_hint }}</code>
            <a-button v-if="canReveal" type="text" size="small" :aria-label="t(revealed[row.id] ? 'gitCredential.hide' : 'gitCredential.reveal')" @click="reveal(row)">
              <EyeOff v-if="revealed[row.id]" :size="15" /><Eye v-else :size="15" />
            </a-button>
          </span>
        </template>
        <template #actions="{ row }">
          <a-button v-if="auth.canAny(['credential.update'])" type="link" @click="edit(row)">{{ t('gitCredential.editAction') }}</a-button>
          <a-button v-if="auth.canAny(['credential.delete'])" type="link" danger @click="remove(row)">{{ t('gitCredential.remove') }}</a-button>
        </template>
      </ResourceTable>
    </div>
    <GitCredentialDrawer v-model:open="formOpen" :credential="editingCredential" @saved="saved" />
  </section>
</template>

<style scoped>
.secret-cell { display: flex; width: max-content; max-width: clamp(220px, 26vw, 360px); align-items: center; gap: 6px; }
.secret-cell code { min-width: 0; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.5; user-select: text; }
.secret-cell .ant-btn { flex: none; }
.secret-key { max-height: 9em; overflow: auto; }
@media (max-width: 760px) {
  .credentials-card :deep(.table-actions),
  .credentials-card :deep(.table-action-heading) { position: static; box-shadow: none; }
}
</style>
