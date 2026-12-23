<script setup lang="ts" generic="Row extends { item: MemberPermission; allowed: boolean }">
import { computed, ref, watch } from 'vue'
import { ChevronRight, Search } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import type { MemberPermission } from '@/utils/memberPermissions'

const props = defineProps<{
  rows: Row[]
  canDelegate: (code: string) => boolean
  disabled: boolean
  searchLabel?: string
  emptyLabel?: string
  matches?: (row: Row, keyword: string) => boolean
  extraFilter?: boolean
}>()
const emit = defineEmits<{
  toggle: [codes: string[], checked: boolean]
  clear: []
}>()
const { t } = useI18n()
const query = ref('')
const filter = ref<'all' | 'checked' | 'unchecked'>('all')
const groupName = ref('')
const resourceKey = ref('')
const details = ref(false)
const list = ref<HTMLElement>()
const filters = ['all', 'checked', 'unchecked'] as const

function permissionTitle(item: MemberPermission) {
  return item.name || [item.action_name || item.action, item.resource_name || item.resource].join('') || item.code
}
function editable(row: Row) {
  return !row.item.unknown && props.canDelegate(row.item.code)
}

type Resource = { key: string; name: string; items: Row[] }
const groups = computed(() => {
  const grouped = new Map<string, Map<string, Resource>>()
  for (const row of props.rows) {
    const item = row.item
    const name = item.unknown ? t('memberAccess.unknown') : item.group || t('roleEditor.other')
    const key = item.unknown ? '' : item.resource || item.code.split('.')[0]
    const resources = grouped.get(name) ?? new Map<string, Resource>()
    const resource = resources.get(key) ?? { key, name: item.resource_name || key || name, items: [] as Row[] }
    resource.items.push(row)
    resources.set(key, resource)
    grouped.set(name, resources)
  }
  return Array.from(grouped, ([name, resources]) => ({ name, resources: [...resources.values()] }))
})

// 先筛选再计算各级计数，空目录仍可切换。批量操作只接收本次匹配的行。
const matchedGroups = computed(() => {
  const keyword = query.value.trim().toLocaleLowerCase()
  return groups.value.map(group => {
    const resources = group.resources.map(resource => {
      const items = resource.items.filter(row => {
        if (filter.value !== 'all' && row.allowed !== (filter.value === 'checked')) return false
        if (props.matches) return props.matches(row, keyword)
        const { item } = row
        return !keyword || [group.name, resource.name, permissionTitle(item), item.description, item.code, item.action_name]
          .some(value => value?.toLocaleLowerCase().includes(keyword))
      })
      const selectable = items.filter(editable)
      const checked = selectable.filter(row => row.allowed).length
      return {
        ...resource, items, selected: items.filter(row => row.allowed).length,
        disabled: !selectable.length, checked: checked > 0 && checked === selectable.length,
        partial: checked > 0 && checked < selectable.length,
      }
    })
    return { name: group.name, resources, count: resources.reduce((sum, resource) => sum + resource.items.length, 0) }
  })
})

const directory = computed(() => {
  const groups = matchedGroups.value
  const entries = [{ group: '', resource: '', label: t('roleEditor.allGroups'), count: groups.reduce((sum, group) => sum + group.count, 0), expandable: false }]
  for (const group of groups) {
    const expandable = group.resources.length > 1
    entries.push({ group: group.name, resource: '', label: group.name, count: group.count, expandable })
    if (group.name === groupName.value && expandable) {
      for (const resource of group.resources) {
        entries.push({ group: group.name, resource: resource.key, label: resource.name, count: resource.items.length, expandable: false })
      }
    }
  }
  return entries.map((entry, value) => ({ ...entry, value }))
})
const activeDirectory = computed(() => directory.value.find(entry =>
  entry.group === groupName.value && entry.resource === resourceKey.value))

function selectDirectory(index: number) {
  const entry = directory.value[index]
  if (!entry) return
  groupName.value = entry.group
  resourceKey.value = entry.resource
}

const visibleGroups = computed(() => matchedGroups.value
  .filter(group => !groupName.value || group.name === groupName.value)
  .map(group => ({
    name: group.name,
    resources: group.resources.filter(resource => resource.items.length &&
      (!resourceKey.value || resource.key === resourceKey.value)),
  }))
  .filter(group => group.resources.length))

watch([query, filter, groupName, resourceKey], () => {
  if (list.value) list.value.scrollTop = 0
})

function resetFilters(expanded = false) {
  details.value = expanded
  query.value = ''
  filter.value = 'all'
  groupName.value = ''
  resourceKey.value = ''
  if (list.value) list.value.scrollTop = 0
}

function clearFilters() {
  resetFilters()
  emit('clear')
}

function toggle(rows: Row[], checked: boolean) {
  if (props.disabled) return
  const codes = rows.filter(row => editable(row) && row.allowed !== checked).map(row => row.item.code)
  if (codes.length) emit('toggle', codes, checked)
}

defineExpose({ resetFilters })
</script>

<template>
  <section class="permission-editor">
    <div class="permission-editor-toolbar">
      <a-input v-model:value="query" allow-clear :placeholder="searchLabel || t('roleEditor.search')" :aria-label="searchLabel || t('roleEditor.search')">
        <template #prefix><Search :size="15" aria-hidden="true" /></template>
      </a-input>
      <div class="edo-segmented-tabs" role="group" :aria-label="t('roleEditor.filter')">
        <button
          v-for="option in filters" :key="option" type="button" class="edo-tab-item"
          :aria-pressed="filter === option" @click="filter = option"
        >{{ t('roleEditor.' + option) }}</button>
      </div>
      <a-button type="link" :aria-expanded="details" @click="details = !details">
        {{ t(details ? 'roleEditor.collapse' : 'roleEditor.expand') }}
      </a-button>
    </div>
    <div class="permission-browser">
      <nav class="permission-directory" :aria-label="t('roleEditor.directory')">
        <button
          v-for="entry in directory" :key="JSON.stringify([entry.group, entry.resource])"
          type="button" :aria-pressed="activeDirectory === entry"
          :aria-expanded="entry.expandable ? entry.group === groupName : undefined"
          :class="{ 'directory-child': entry.resource }"
          @click="selectDirectory(entry.expandable && activeDirectory === entry ? 0 : entry.value)"
        >
          <span>{{ entry.label }}</span>
          <ChevronRight v-if="entry.expandable" :size="13" aria-hidden="true" />
          <small>{{ entry.count }}</small>
        </button>
      </nav>
      <a-select
        class="permission-directory-select" :aria-label="t('roleEditor.directory')"
        :value="activeDirectory?.value" :options="directory"
        @change="selectDirectory"
      >
        <template #option="{ label, count, resource }">{{ resource ? '↳ ' : '' }}{{ label }} ({{ count }})</template>
      </a-select>
      <div ref="list" class="permission-list">
        <a-empty v-if="!visibleGroups.length" :description="emptyLabel || t('memberAccess.noResults')">
          <a-button v-if="extraFilter || query || groupName || filter !== 'all'" type="link" @click="clearFilters">
            {{ t('memberAccess.clear') }}
          </a-button>
        </a-empty>
        <template v-for="group in visibleGroups" :key="group.name">
          <section v-for="resource in group.resources" :key="resource.key" class="permission-resource">
            <header>
              <a-checkbox
                :checked="resource.checked"
                :indeterminate="resource.partial"
                :aria-checked="resource.partial ? 'mixed' : resource.checked"
                :disabled="disabled || resource.disabled"
                @change="toggle(resource.items, Boolean($event.target.checked))"
              >{{ resource.name }}</a-checkbox>
              <a-tag v-if="resource.items[0].item.scope">{{ t(resource.items[0].item.scope === 'project' ? 'workspace.projectScope' : 'workspace.platformScope') }}</a-tag>
              <small>{{ resource.selected }} / {{ resource.items.length }}</small>
            </header>
            <div class="permission-options">
              <div v-for="row in resource.items" :key="row.item.code" class="permission-option" :class="{ 'is-checked': row.allowed }">
                <a-checkbox
                  :checked="row.allowed" :disabled="disabled || !editable(row)"
                  :title="row.item.unknown ? t('memberAccess.unknown') : editable(row) ? row.item.description : t('memberAccess.limited')"
                  @change="toggle([row], Boolean($event.target.checked))"
                >
                  <span>{{ permissionTitle(row.item) }}</span>
                  <a-tag v-if="row.item.dangerous" color="error">{{ t('memberAccess.risk') }}</a-tag>
                  <slot name="badge" :row="row" />
                </a-checkbox>
                <div v-if="details" class="permission-detail">
                  <small v-if="row.item.description && row.item.description !== permissionTitle(row.item)">{{ row.item.description }}</small>
                  <code>{{ row.item.code }}</code>
                  <slot name="details" :row="row" />
                </div>
              </div>
            </div>
          </section>
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.permission-editor {
  flex: 1;
  min-height: 220px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.permission-editor-toolbar {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 10px;
}

.permission-editor-toolbar :deep(.ant-btn) {
  padding-inline: 2px;
  font-size: 13px;
}

.permission-editor-toolbar :deep(.ant-input::placeholder) {
  color: var(--edo-muted);
}

.permission-browser {
  display: grid;
  grid-template-columns: 158px minmax(0, 1fr);
  grid-template-rows: minmax(0, 1fr);
  flex: 1;
  min-height: 0;
  border: 1px solid var(--edo-border);
  border-radius: 8px;
  overflow: hidden;
}

.permission-directory,
.permission-list {
  min-width: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
}

.permission-directory {
  padding: 6px;
  border-right: 1px solid var(--edo-border);
  background: var(--edo-surface-soft);
}

.permission-directory button {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  min-height: 34px;
  margin-bottom: 2px;
  padding: 5px 9px;
  border: 0;
  border-radius: 6px;
  color: var(--edo-text);
  background: transparent;
  text-align: left;
  font: inherit;
  font-size: 13px;
  overflow-wrap: anywhere;
  cursor: pointer;
}

.permission-directory small, .permission-resource header small {
  margin-left: auto;
  flex-shrink: 0;
  font-size: 12px;
  color: var(--edo-muted);
  font-variant-numeric: tabular-nums;
  font-weight: 400;
}

.permission-directory .directory-child {
  padding-left: 21px;
  min-height: 29px;
  font-size: 12px;
  color: var(--edo-muted);
}

.permission-directory button[aria-expanded="true"] {
  font-weight: 600;
}

.permission-directory button[aria-expanded="true"] svg {
  transform: rotate(90deg);
}

.permission-directory button:hover {
  background: var(--edo-nav-hover-bg);
}

.permission-directory button[aria-pressed="true"] {
  color: var(--edo-nav-selected-color);
  background: var(--edo-nav-selected-bg);
  font-weight: 600;
}

.permission-directory button[aria-pressed="true"] small {
  color: inherit;
}

.permission-directory button:focus-visible {
  outline: 2px solid var(--edo-tabs-focus-ring);
  outline-offset: -2px;
}

.permission-directory-select.ant-select {
  display: none;
}

.permission-list {
  padding: 8px;
}

.permission-resource + .permission-resource {
  margin-top: 5px;
}

.permission-resource > header {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 34px;
  padding: 4px 10px;
  background: var(--edo-surface-soft);
  border-radius: 5px;
  font-weight: 600;
}

.permission-resource :deep(.ant-checkbox-wrapper) {
  font-size: 13px;
  overflow-wrap: anywhere;
}

.permission-resource :deep(.ant-tag) {
  margin: 0;
  font-weight: 400;
  font-size: 11px;
  line-height: 17px;
  padding-inline: 5px;
}

.permission-options {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 2px 6px;
  padding: 4px 0;
}

.permission-option {
  min-width: 0;
  border-radius: 5px;
  overflow-wrap: anywhere;
}

.permission-detail {
  padding: 0 8px 7px 34px;
}

.permission-options :deep(.ant-checkbox-wrapper) {
  display: flex;
  width: 100%;
  min-width: 0;
  margin-inline-start: 0;
  min-height: 32px;
  padding: 5px 8px 5px 10px;
  border-radius: 5px;
}

.permission-options :deep(.ant-checkbox-wrapper:not(.ant-checkbox-wrapper-disabled):hover) {
  background: var(--edo-tabs-hover-bg);
}

.permission-option.is-checked {
  background: var(--edo-primary-soft);
}

.permission-options :deep(.ant-tag) {
  margin-inline-start: 5px;
}

.permission-options :deep(.ant-tag-error) {
  color: color-mix(in srgb, var(--edo-button-danger-text) 80%, var(--edo-text));
}

.permission-detail small,
.permission-detail code {
  display: block;
  margin-top: 2px;
  color: var(--edo-muted);
  font-size: 12px;
  line-height: 1.5;
}

.permission-detail code {
  user-select: all;
  font-size: 11px;
}

@media (max-width: 680px) {
  .permission-editor-toolbar {
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 6px;
  }

  .permission-editor-toolbar > :first-child {
    grid-column: 1 / -1;
  }

  .permission-directory {
    display: none;
  }

  .permission-browser {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto minmax(0, 1fr);
  }

  .permission-directory-select.ant-select {
    display: block;
    margin: 8px 8px 0;
  }

  .permission-editor {
    min-height: 290px;
    gap: 6px;
  }

  .permission-options :deep(.ant-checkbox-wrapper) {
    min-height: 36px;
  }
}

@media (max-width: 520px) {
  .permission-options { grid-template-columns: minmax(0, 1fr); }
  .permission-editor-toolbar .edo-segmented-tabs > .edo-tab-item { padding-inline: 8px; }
}
</style>
