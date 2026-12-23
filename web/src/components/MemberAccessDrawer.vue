<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronRight, Search, UserRound } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import PageToolbar from '@/components/PageToolbar.vue'
import { matchesPermission, type Effect, type PermissionRow } from '@/utils/memberPermissions'

type Option = { value: string; label: string; disabled?: boolean }
type Filter = 'all' | 'allowed' | 'unavailable' | 'personal' | 'changed'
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
const query = ref('')
const scope = ref('')
const resource = ref('')
const filter = ref<Filter>('all')
const page = ref(1)
const pageSize = 12
const expanded = ref('')
const preview = ref<HTMLElement>()
const filters = ref<HTMLElement>()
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
const resources = computed(() => {
  const names = new Map<string, string>()
  for (const {item} of props.rows) {
    if (item.resource) names.set(item.resource, item.resource_name || item.resource)
  }
  return [{value: '', label: t('memberAccess.allResources')}, ...Array.from(names, ([value, label]) => ({value, label}))]
})
const changed = computed(() => props.rows.filter(row => row.changed))
const liftedDenials = computed(() => changed.value.filter(row =>
  row.item.scope === 'project' && row.beforeEffect === 'deny' && row.effect !== 'deny'))
const newRisks = computed(() => changed.value.filter(row => row.item.dangerous && row.allowed && !row.beforeAllowed))
const narrowed = computed(() => props.rows.filter(row =>
  (!scope.value || row.item.scope === scope.value) && (!resource.value || row.item.resource === resource.value)
  && matchesPermission(row, query.value)))
const groups = computed(() => {
  const all = narrowed.value
  return {
    all, allowed: all.filter(row => row.allowed), unavailable: all.filter(row => !row.allowed),
    personal: all.filter(row => row.effect !== 'inherit'), changed: all.filter(row => row.changed),
  }
})
const filtered = computed(() => groups.value[filter.value])
const visible = computed(() => filtered.value.slice((page.value - 1) * pageSize, page.value * pageSize))
watch([scope, resource, query, filter], () => { page.value = 1; expanded.value = '' })
watch(filtered, rows => { page.value = Math.max(1, Math.min(page.value, Math.ceil(rows.length / pageSize))) })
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
function clearFilters(next: Filter = 'all') {
  query.value = scope.value = resource.value = ''
  filter.value = next
  page.value = 1
}
async function showPreview(number: number, review = false) {
  if (review) clearFilters('changed')
  page.value = number
  expanded.value = ''
  await nextTick()
  filters.value?.querySelector('[aria-pressed="true"]')?.scrollIntoView({block:'nearest', inline:'nearest'})
  preview.value?.focus({preventScroll: true})
  preview.value?.scrollIntoView({block: 'start'})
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
    width="min(960px, 100vw)" :closable="!saving" :mask-closable="!saving && !hasChanges" :keyboard="!saving && !hasChanges" @close="emit('close')">
    <template #title>
      <span class="edo-meta">{{ t('workspace.configureAccess') }}
        <span class="edo-tag"><UserRound :size="13" aria-hidden="true" />{{ member.nickname || member.username }}</span>
      </span>
    </template>
    <div class="assignments" @keydown.capture="closeMenu">
      <div>
        <label for="member-roles">{{ t('memberAccess.roles') }}</label>
        <a-select id="member-roles" v-bind="selectMenu('roles')" :value="roleIds" mode="multiple" show-search option-filter-prop="label"
          :options="roleOptions" :loading="loading" :disabled="locked" :placeholder="t('workspace.selectRoles')"
          @update:value="emit('update:roleIds', $event)" />
        <small>{{ t('memberAccess.roleHint') }}</small>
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
    <section v-else ref="preview" class="preview" @keydown.capture="closeMenu" tabindex="-1" :aria-label="t('memberAccess.preview')">
      <div class="preview-heading">
        <strong>{{ t('memberAccess.preview') }}</strong>
        <span>{{ t('memberAccess.scopeHint') }}</span>
        <a-popover :trigger="['click']" placement="bottomRight">
          <template #content><div style="max-width:min(290px,75vw)">{{ t('memberAccess.diagnose') }}</div></template>
          <a-button type="link" size="small">{{ t('memberAccess.diagnosis') }}</a-button>
        </a-popover>
      </div>
      <div v-if="assignmentChanged || newRisks.length || liftedDenials.length" class="changes" aria-live="polite">
        <template v-for="(value, key) in assignments" :key="key">
          <span v-if="value"><b>{{ t('memberAccess.' + key) }}</b> {{ value }}</span>
        </template>
        <span v-if="newRisks.length" class="warning">{{ t('memberAccess.highRisk', {count:newRisks.length}) }}</span>
        <span v-if="liftedDenials.length" class="warning">{{ t('memberAccess.lifted', {count:liftedDenials.length}) }}</span>
        <span v-if="assignments.removedProjects" class="warning">{{ t('memberAccess.removal') }}</span>
      </div>
      <PageToolbar>
        <template #filters>
          <a-input v-model:value="query" allow-clear :placeholder="t('memberAccess.search')" :aria-label="t('memberAccess.search')">
            <template #prefix><Search :size="15" aria-hidden="true" /></template>
          </a-input>
          <a-select v-bind="selectMenu('scope')" v-model:value="scope" :options="scopes" :aria-label="t('memberAccess.scope')" />
          <a-select v-bind="selectMenu('resource')" v-model:value="resource" :options="resources" show-search option-filter-prop="label" :aria-label="t('memberAccess.resource')" />
        </template>
        <a-button v-if="query || scope || resource" type="link" @click="clearFilters()">{{ t('memberAccess.clear') }}</a-button>
      </PageToolbar>
      <div ref="filters" class="edo-segmented-tabs" role="group" :aria-label="t('memberAccess.result')">
        <button v-for="(items, key) in groups" :key="key" type="button" class="edo-tab-item" :aria-pressed="filter === key"
          @click="filter = key">{{ t('memberAccess.' + key) }} {{ items.length }}</button>
      </div>
      <div v-if="visible.length" class="permissions">
        <div class="line headings">
          <span>{{ t('memberAccess.operation') }}</span><span>{{ t('memberAccess.result') }}</span>
          <span>{{ t('memberAccess.source') }}</span><span>{{ t('memberAccess.personal') }}</span>
        </div>
        <div v-for="row in visible" :key="row.item.code" class="permission" :class="{'is-changed':row.changed}">
          <div class="line">
            <button class="name" type="button" :aria-expanded="expanded === row.item.code"
              @click="expanded = expanded === row.item.code ? '' : row.item.code">
              <ChevronRight :size="14" aria-hidden="true" />
              <span>{{ row.item.name || row.item.code }}
                <small>{{ row.item.scope ? t('memberAccess.' + row.item.scope) : t('memberAccess.unknown') }}</small>
                <small v-if="row.item.dangerous" class="warning">{{ t('memberAccess.risk') }}</small>
              </span>
            </button>
            <span class="outcome" :class="{granted:row.allowed, warning:row.effect==='deny'}">
              {{ outcome(row.allowed, row.effect) }}
              <small v-if="row.effect === 'deny' && row.item.scope === 'project'" class="warning">{{ t('memberAccess.allProjects') }}</small>
            </span>
            <span class="source" :class="{empty:!row.roles.length}">
              {{ row.roles.join('、') || (row.effect === 'inherit' ? t('memberAccess.noRole') : '—') }}
            </span>
            <a-select v-bind="selectMenu('rule-' + row.item.code)" class="setting" size="small" :value="row.effect" :options="options(row)" :dropdown-match-select-width="false"
              :disabled="locked || row.item.unknown" :aria-label="t('memberAccess.rule', {name:row.item.name || row.item.code})"
              @update:value="setEffect(row, $event)">
              <template #option="{value, label}">
                {{ value === 'inherit' ? t('memberAccess.reset', {result:outcome(!!row.roles.length, 'inherit')}) : label }}
                <small v-if="value === 'allow' && !canDelegate(row.item.code)" class="edo-tag" data-tone="warning">{{ t('memberAccess.limited') }}</small>
              </template>
            </a-select>
          </div>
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
          <div v-if="expanded === row.item.code" class="detail">
            {{ row.item.description }} <code>{{ row.item.code }}</code>
          </div>
        </div>
      </div>
      <a-empty v-else :description="t(filter === 'changed' && !changed.length ? 'memberAccess.noChanges' : 'memberAccess.noResults')" />
      <a-pagination v-if="filtered.length > pageSize" size="small" :current="page" :total="filtered.length"
        :page-size="pageSize" :show-size-changer="false" @change="showPreview($event)" />
    </section>
    <template #footer>
      <div class="edo-drawer-actions">
        <a-button v-if="hasChanges && catalogReady" type="link" class="review" @click="showPreview(1, true)">
          {{ t('memberAccess.review') }}{{ changed.length ? ' (' + changed.length + ')' : '' }}
        </a-button>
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
.assignments { display: grid; grid-template-columns: repeat(2, minmax(0,1fr)); gap: 16px; margin-bottom: 16px; }
.assignments label, .preview-heading strong { font-size: 14px; font-weight: 600; color: var(--edo-text); }
.assignments .ant-select { width: 100%; margin: 6px 0 4px; }
.inherited-projects { grid-column: 1 / -1; display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: 13px; }
.inherited-projects strong { margin-right: 4px; font-weight: 500; }
.inherited-projects span { border-radius: 5px; padding: 2px 7px; background: var(--edo-surface-soft); overflow-wrap: anywhere; }
small, .preview-heading, .detail, .comparison, .changes { color: var(--edo-muted); font-size: 12px; line-height: 1.6; }
.assignments small, .outcome small { display: block; }
.preview { outline: none; border-top: 1px solid var(--edo-border); }
.preview-heading, .changes { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 14px; padding: 12px 0; }
.preview-heading .ant-btn { margin-left: auto; }
.changes { padding: 6px 10px; margin-bottom: 10px; background: var(--edo-surface-soft); border-radius: 6px; overflow-wrap: anywhere; }
.changes b, .comparison b { font-weight: 500; color: var(--edo-text); }
.preview :deep(.page-toolbar) { min-height: 0; margin: 0 0 10px; padding: 0; border: 0; background: none; }
.preview :deep(.page-toolbar-filters) { flex-basis: 440px; }
.preview :deep(.ant-input::placeholder) { color: var(--edo-muted); }
.preview :deep(.page-toolbar-filters > .ant-input-affix-wrapper) { flex: 1 1 220px; max-width: 320px; }
.preview :deep(.page-toolbar-filters > .ant-select) { width: 150px; }
.permissions { border: 1px solid var(--edo-border); border-radius: 8px; overflow: hidden; margin: 12px 0; font-size: 13px; }
.line { display: grid; gap: 6px 14px; align-items: center; grid-template-columns: minmax(0,1.28fr) 104px minmax(0,1fr) 136px; padding: 9px 12px; overflow-wrap: anywhere; }
.headings { background: var(--edo-surface-soft); color: var(--edo-muted); font-size: 12px; }
.headings > :first-child, .detail { padding-left: 20px; }
.permission { border-top: 1px solid var(--edo-border); }
.permission:hover, .permission:focus-within { background: var(--edo-surface-soft); }
.is-changed { background: color-mix(in srgb, var(--edo-primary) 5%, var(--edo-surface)); }
.name { display: flex; gap: 6px; align-items: center; text-align: left; padding: 0; border: 0; background: none; cursor: pointer; color: var(--edo-text); font: inherit; }
.name:hover, .name:focus-visible { color: var(--edo-primary); }
.name svg { flex: none; color: var(--edo-muted); }
.name[aria-expanded="true"] svg { transform: rotate(90deg); }
.name small { display: inline-block; margin-left: 5px; }
.outcome, .empty { color: var(--edo-muted); }
.granted { color: var(--edo-button-soft-green-text); font-weight: 500; }
.warning { color: var(--edo-button-danger-text); }
.comparison, .detail { padding: 0 12px 8px 32px; overflow-wrap: anywhere; }
.comparison { display: flex; align-items: center; gap: 4px 6px; flex-wrap: wrap; }
.detail code { margin-left: 4px; user-select: all; }
.review { margin-right: auto; padding-inline: 0; }
.ant-pagination { text-align: right; }
@media (max-width: 720px) {
  .assignments { grid-template-columns: minmax(0,1fr); gap: 10px; }
  .line { grid-template-columns: minmax(0,1fr) 128px; padding: 10px; gap: 6px; }
  .headings { display: none; }
  .permission:first-child { border-top: 0; }
  .outcome { text-align: right; }
  .source { font-size: 12px; padding-left: 20px; }
  .preview :deep(.page-toolbar-filters > .ant-input-affix-wrapper) { flex-basis: 100%; max-width: none; }
  .preview :deep(.page-toolbar-filters > .ant-select) { flex: 1 1 110px; min-width: 0; }
  .preview-heading { display: grid; grid-template-columns: 1fr auto; gap: 4px; }
  .preview-heading span { grid-column: 1 / -1; grid-row: 2; }
  .preview-heading .ant-btn { grid-column: 2; grid-row: 1; }
}
</style>
