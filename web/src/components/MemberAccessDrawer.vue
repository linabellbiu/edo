<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronRight, UserRound } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import PermissionCatalog from '@/components/PermissionCatalog.vue'
import { matchesPermission, type Effect, type PermissionRow } from '@/utils/memberPermissions'

type Option = { value: string; label: string; disabled?: boolean }
type View = 'all' | 'personal' | 'changed'
const props = defineProps<{
  member: { id: string; username: string; nickname?: string; is_active?: boolean; role_ids?: string[]; inherited_project_ids?: string[] }
  rows: PermissionRow[]
  roleIds: string[]
  projectIds: string[]
  originalProjects: string[]
  roleOptions: Option[]
  projectOptions: Option[]
  canDelegate: (code: string) => boolean
  disabled: boolean
  saving: boolean
  loading: boolean
  projectsLoading?: boolean
  catalogReady: boolean
}>()
const emit = defineEmits<{
  'update:roleIds': [ids: string[]]
  'update:projectIds': [ids: string[]]
  effect: [code: string, effect: Effect]
  projects: []
  retry: []
  close: []
  save: []
}>()
const { t } = useI18n()
const locked = computed(() => props.saving || props.disabled || props.loading || !props.catalogReady)
const catalog = ref<{resetFilters: (details?: boolean) => void}>()
const scope = ref('')
const view = ref<View>('all')
const confirming = ref(false)
const openMenu = ref('')
// 继承项目单独展示，永远不把继承关系回填成个人直授。
const inheritedIDs = computed(() => new Set(props.member.inherited_project_ids || []))
const projectLabels = computed(() => new Map(props.projectOptions.map(item => [item.value, item.label])))
function projectLabel(id: string) {
  return projectLabels.value.get(id) || t(props.projectsLoading ? 'workspace.loading' : 'memberAccess.unavailableProject')
}
const inheritedNames = computed(() => [...inheritedIDs.value].map(projectLabel))
const directOptions = computed(() => [
  ...props.projectOptions,
  ...props.originalProjects.filter(id => !projectLabels.value.has(id)).map(value => ({value, label:projectLabel(value)})),
])

// 先收起当前菜单，避免 Esc 同时关闭抽屉或丢失成员草稿。
function selectMenu(key: string) {
  return {
    open: openMenu.value === key,
    onDropdownVisibleChange(open: boolean) {
      if (open) {
        openMenu.value = key
        if (key === 'projects') emit('projects')
      } else if (openMenu.value === key) openMenu.value = ''
    },
  }
}
function closeMenu(event: KeyboardEvent) {
  if (!openMenu.value || event.key !== 'Escape') return
  event.preventDefault()
  event.stopPropagation()
  openMenu.value = ''
}

const scopes = computed(() => [
  {value: '', label: t('memberAccess.allScopes')},
  {value: 'platform', label: t('memberAccess.platform')},
  {value: 'project', label: t('memberAccess.project')},
])
const selectedCount = computed(() => props.rows.filter(row => row.allowed).length)
const personalCount = computed(() => props.rows.filter(row => row.effect !== 'inherit').length)
const changed = computed(() => props.rows.filter(row => row.changed))
const newDenials = computed(() => changed.value.filter(row =>
  row.item.scope === 'project' && row.beforeEffect !== 'deny' && row.effect === 'deny'))
const liftedDenials = computed(() => changed.value.filter(row =>
  row.item.scope === 'project' && row.beforeEffect === 'deny' && row.effect !== 'deny'))
const newRisks = computed(() => changed.value.filter(row => row.item.dangerous && row.allowed && !row.beforeAllowed))

function matches(row: PermissionRow, keyword: string) {
  if (scope.value && row.item.scope !== scope.value) return false
  if (view.value === 'personal' && row.effect === 'inherit') return false
  if (view.value === 'changed' && !row.changed) return false
  return matchesPermission(row, keyword)
}

function selectView(next: View) {
  view.value = view.value === next ? 'all' : next
  scope.value = ''
  openMenu.value = ''
  catalog.value?.resetFilters(view.value !== 'all')
}

watch(locked, value => {
  if (value) {
    confirming.value = false
    openMenu.value = ''
  }
})

function difference(ids: string[], exclude: string[], options: Option[]) {
  const ignored = new Set(exclude)
  const labels = new Map(options.map(option => [option.value, option.label]))
  return ids.filter(id => !ignored.has(id)).map(id => labels.get(id) || id).join('、')
}
const assignments = computed(() => ({
  addedRoles: difference(props.roleIds, props.member.role_ids || [], props.roleOptions),
  removedRoles: difference(props.member.role_ids || [], props.roleIds, props.roleOptions),
  addedProjects: difference(props.projectIds, props.originalProjects, directOptions.value),
  removedProjects: difference(props.originalProjects.filter(id => !inheritedIDs.value.has(id)), props.projectIds, directOptions.value),
  retainedProjects: difference(props.originalProjects.filter(id => inheritedIDs.value.has(id)), props.projectIds, directOptions.value),
}))
const assignmentChanged = computed(() => Object.values(assignments.value).some(Boolean))
const hasChanges = computed(() => changed.value.length > 0 || assignmentChanged.value)

function outcome(allowed: boolean, effect: Effect) {
  return t(allowed ? 'memberAccess.allowed' : effect === 'deny' ? 'memberAccess.denied' : 'memberAccess.missing')
}
function source(roles: string[], effect: Effect) {
  if (effect === 'inherit') return roles.join('、') || t('memberAccess.noRole')
  return t(effect === 'allow' ? 'memberAccess.allow' : 'memberAccess.deny')
}
function roleChange(row: PermissionRow) {
  const before = row.beforeRoles.join('、') || t('memberAccess.noRole')
  const after = row.roles.join('、') || t('memberAccess.noRole')
  return before === after ? t('memberAccess.rolesChanged') : t('memberAccess.roleChange', {before, after})
}
function options(row: PermissionRow) {
  return [
    { value: 'inherit', label: t('memberAccess.follow') },
    { value: 'allow', label: t('memberAccess.allow'), disabled: !props.canDelegate(row.item.code) },
    { value: 'deny', label: t('memberAccess.deny') },
  ]
}
function setEffect(row: PermissionRow, value: unknown) {
  if (locked.value || row.item.unknown || (value !== 'allow' && value !== 'deny' && value !== 'inherit')) return
  if (value === 'allow' && !props.canDelegate(row.item.code)) return
  emit('effect', row.item.code, value)
}

function togglePermissions(codes: string[], checked: boolean) {
  if (locked.value) return
  const requested = new Set(codes)
  for (const row of props.rows) {
    if (!requested.has(row.item.code) || row.allowed === checked || row.item.unknown || !props.canDelegate(row.item.code)) continue
    // 与角色结果相同时默认恢复继承。勾回原状时保留原有的显式规则。
    const inherited = row.roles.length > 0
    if (row.beforeEffect !== 'inherit' && row.beforeAllowed === checked) setEffect(row, row.beforeEffect)
    else if (checked === inherited) setEffect(row, 'inherit')
    else setEffect(row, checked ? 'allow' : 'deny')
  }
}

function requestSave() {
  if (locked.value || !hasChanges.value || confirming.value) return
  if (assignments.value.removedProjects) confirming.value = true
  else emit('save')
}
function confirmRemoval() {
  if (!confirming.value || locked.value || !assignments.value.removedProjects) return
  confirming.value = false
  emit('save')
}
</script>

<template>
  <a-drawer :open="true"
    width="min(760px, 100vw)" :closable="!saving" :mask-closable="!saving && !hasChanges" :keyboard="!saving && !hasChanges" @close="emit('close')">
    <template #title>
      <span class="edo-meta">{{ t('roleEditor.configure') }}
        <span class="edo-tag"><UserRound :size="13" aria-hidden="true" />{{ member.nickname || member.username }}</span>
      </span>
    </template>
    <div class="member-editor" @keydown.capture="closeMenu">
      <div class="assignments">
        <div>
          <label for="member-roles">{{ t('memberAccess.roles') }}</label>
          <a-select id="member-roles" v-bind="selectMenu('roles')" :value="roleIds" mode="multiple" show-search option-filter-prop="label"
            :options="roleOptions" :loading="loading" :disabled="locked" :placeholder="t('workspace.selectRoles')"
            @update:value="emit('update:roleIds', $event)" />
        </div>
        <div>
          <label for="member-projects">{{ t('memberAccess.projects') }}</label>
          <a-select id="member-projects" v-bind="selectMenu('projects')" :value="projectIds" mode="multiple" show-search option-filter-prop="label"
            :options="directOptions" :loading="projectsLoading" :disabled="locked" :placeholder="t('workspace.selectProjects')"
            @update:value="emit('update:projectIds', $event)" />
          <small v-if="!projectIds.length && !inheritedNames.length">{{ t('memberAccess.noProjects') }}</small>
        </div>
        <div v-if="inheritedNames.length" class="inherited-projects">
          <strong>{{ t('memberAccess.inherited') }}</strong>
          <span v-for="(name,i) in inheritedNames" :key="i">{{ name }}</span>
        </div>
      </div>
      <p v-if="member.is_active === false" class="warning">{{ t('memberAccess.inactive') }}</p>
      <div v-if="!catalogReady && loading"><a-skeleton active :paragraph="{rows:4}" /></div>
      <div v-else-if="!catalogReady" role="alert">
        {{ t('memberAccess.catalogError') }}
        <a-button :disabled="disabled" @click="emit('retry')">{{ t('memberAccess.retry') }}</a-button>
      </div>
      <section v-else class="preview" :aria-label="t('memberAccess.preview')">
        <div class="preview-heading">
          <a-select v-bind="selectMenu('scope')" v-model:value="scope" :options="scopes" size="small" :aria-label="t('memberAccess.scope')" />
          <a-button type="text" size="small" :aria-pressed="view === 'personal'" @click="selectView('personal')">
            {{ t('memberAccess.personal') }} {{ personalCount }}
          </a-button>
          <a-button type="text" size="small" :aria-pressed="view === 'changed'" @click="selectView('changed')">
            {{ t('memberAccess.changed') }} {{ changed.length }}
          </a-button>
          <a-popover :trigger="['click']" placement="bottomRight">
            <template #content>
              <div class="access-help">
                <div>{{ t('memberAccess.roleHint') }}</div>
                <div>{{ t('memberAccess.scopeHint') }}</div>
                <div>{{ t('memberAccess.diagnose') }}</div>
              </div>
            </template>
            <a-button type="link" size="small">{{ t('memberAccess.diagnosis') }}</a-button>
          </a-popover>
        </div>
        <div v-if="assignmentChanged || newRisks.length || newDenials.length || liftedDenials.length" class="changes" aria-live="polite">
          <template v-for="(value, key) in assignments" :key="key">
            <span v-if="value"><b>{{ t('memberAccess.' + key) }}</b> {{ value }}</span>
          </template>
          <span v-if="newRisks.length" class="warning">{{ t('memberAccess.highRisk', {count:newRisks.length}) }}</span>
          <span v-if="newDenials.length" class="warning">{{ t('memberAccess.appliedDenials', {count:newDenials.length}) }}</span>
          <span v-if="liftedDenials.length" class="warning">{{ t('memberAccess.lifted', {count:liftedDenials.length}) }}</span>
          <span v-if="assignments.removedProjects" class="warning">{{ t('memberAccess.removal') }}</span>
        </div>
        <PermissionCatalog ref="catalog" :rows="rows" :can-delegate="canDelegate" :disabled="locked"
          :search-label="t('memberAccess.search')" :matches="matches" :extra-filter="!!scope || view !== 'all'"
          :empty-label="view === 'changed' && !changed.length ? t('memberAccess.noChanges') : undefined"
          @clear="view = 'all'; scope = ''" @toggle="togglePermissions">
          <template #badge="{ row }">
            <span v-if="row.effect !== 'inherit'" class="edo-tag personal-rule" :data-tone="row.effect === 'deny' ? 'danger' : 'success'">
              {{ t(row.effect === 'deny' ? 'memberAccess.deny' : 'memberAccess.allow') }}
              <span v-if="row.effect === 'deny' && row.item.scope === 'project'">{{ t('memberAccess.allProjects') }}</span>
            </span>
          </template>
          <template #details="{ row }">
            <div class="role-source">
              <span v-if="row.roles.length">{{ t('memberAccess.source') }}</span>
              {{ row.roles.join('、') || t('memberAccess.noRole') }}
            </div>
            <a-select v-bind="selectMenu('rule-' + row.item.code)" class="setting" size="small" :value="row.effect" :options="options(row)" :dropdown-match-select-width="false"
              :disabled="locked || row.item.unknown" :aria-label="t('memberAccess.rule', {name:row.item.name || row.item.code})"
              @update:value="setEffect(row, $event)">
              <template #option="{value, label}">
                {{ value === 'inherit' ? t('memberAccess.reset', {result:outcome(!!row.roles.length, 'inherit')}) : label }}
                <small v-if="value === 'allow' && !canDelegate(row.item.code)" class="edo-tag" data-tone="warning">{{ t('memberAccess.limited') }}</small>
              </template>
            </a-select>
            <div v-if="row.changed && row.beforeEffect === row.effect && row.beforeAllowed === row.allowed" class="comparison">
              {{ roleChange(row) }}
              <span v-if="row.effect !== 'inherit'" class="edo-tag">{{ t('memberAccess.personalFirst') }}</span>
            </div>
            <div v-else-if="row.changed" class="comparison">
              <b>{{ t('memberAccess.before') }}</b>
              <span class="edo-tag" :data-tone="row.beforeAllowed ? 'success' : row.beforeEffect === 'deny' ? 'danger' : undefined">{{ outcome(row.beforeAllowed, row.beforeEffect) }}</span>
              {{ source(row.beforeRoles, row.beforeEffect) }}
              <span v-if="row.beforeEffect !== 'inherit' && row.beforeRoles.length">（{{ row.beforeRoles.join('、') }}）</span>
              <ChevronRight :size="12" aria-hidden="true" />
              <b>{{ t('memberAccess.after') }}</b>
              <span class="edo-tag" :data-tone="row.allowed ? 'success' : row.effect === 'deny' ? 'danger' : undefined">{{ outcome(row.allowed, row.effect) }}</span>
              {{ source(row.roles, row.effect) }}
            </div>
          </template>
        </PermissionCatalog>
      </section>
    </div>
    <template #footer>
      <div class="edo-drawer-actions">
        <span v-if="catalogReady" class="selection" aria-live="polite">{{ t('roleEditor.selected', {count:selectedCount}) }}</span>
        <a-button :disabled="saving" @click="emit('close')">{{ t('workspace.cancel') }}</a-button>
        <a-button type="primary" :loading="saving" :disabled="locked || !hasChanges" @click="requestSave">{{ t('workspace.saveAccess') }}</a-button>
      </div>
    </template>
    <a-modal v-model:open="confirming" :title="t('memberAccess.confirmRemoval')" :ok-text="t('memberAccess.confirm')"
      :cancel-text="t('workspace.cancel')" :ok-button-props="{danger:true, disabled:locked}" @ok="confirmRemoval">
      <p>{{ assignments.removedProjects }}</p>
      {{ t('memberAccess.removal') }}
      <p v-if="assignments.retainedProjects" class="edo-meta">{{ t('memberAccess.retainedProjects') }}<span class="edo-tag">{{ assignments.retainedProjects }}</span></p>
    </a-modal>
  </a-drawer>
</template>

<style scoped>
.member-editor, .preview { display: flex; flex-direction: column; gap: 10px; }
.member-editor { height: 100%; }
.preview { flex: 1; min-height: 256px; border-top: 1px solid var(--edo-border); padding-top: 10px; }
.assignments { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 14px; }
.assignments label { font-size: 13px; font-weight: 500; color: var(--edo-text); }
.assignments .ant-select { width: 100%; margin-top: 4px; }
.assignments small { display: block; margin-top: 4px; }
.inherited-projects { grid-column: 1 / -1; display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: 13px; }
.inherited-projects strong { margin-right: 4px; font-weight: 500; }
.inherited-projects span { border-radius: 5px; padding: 2px 7px; background: var(--edo-surface-soft); overflow-wrap: anywhere; }
small, .role-source, .comparison, .changes { color: var(--edo-muted); font-size: 12px; line-height: 1.6; }
.preview-heading, .changes, .comparison { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 6px; }
.preview-heading .ant-select { width: 106px; }
.preview-heading .ant-btn { font-size: 13px; }
.preview-heading .ant-btn-link { margin-left: auto; }
.preview-heading .ant-btn[aria-pressed="true"] { background: var(--edo-tabs-selected-bg); color: var(--edo-tabs-selected-color); }
.access-help { max-width: min(300px, 75vw); display: grid; gap: 6px; }
.changes { padding: 6px 10px; background: var(--edo-surface-soft); border-radius: 6px; overflow-wrap: anywhere; }
.changes b, .comparison b { font-weight: 500; color: var(--edo-text); }
.warning { color: var(--edo-button-danger-text); }
.personal-rule { padding: 1px 5px; margin-inline-start: 5px; font-size: 11px; vertical-align: baseline; }
.setting { width: 100%; max-width: 148px; }
.role-source { margin: 3px 0; }
.comparison { margin-top: 5px; }
.selection { margin-right: auto; font-size: 12px; font-weight: 500; }
@media (max-width: 680px) {
  .assignments { grid-template-columns: minmax(0, 1fr); }
  .preview { min-height: 370px; }
}
</style>
