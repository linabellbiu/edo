<script setup lang="ts" generic="T">
import { computed, ref, watch } from 'vue'
import EdoPagination from '@/components/EdoPagination.vue'
import { usePageSizePreference } from '@/composables/usePageSizePreference'
import { pageRows } from '@/utils/pagination'

const props = defineProps<{ rows: readonly T[] | null; preferenceKey: string }>()
const items = computed(() => props.rows ?? [])
const current = ref(1)
const size = ref(10)
usePageSizePreference(() => props.preferenceKey, size)
watch(() => props.preferenceKey, () => { current.value = 1 })
watch([() => items.value.length, size], ([count, limit]) => {
  current.value = Math.min(current.value, Math.max(1, Math.ceil(count / limit)))
})
const visible = computed(() => pageRows(items.value, { current: current.value, pageSize: size.value }))
function change(page: number, pageSize: number) {
  current.value = page
  size.value = pageSize
}
</script>

<template>
  <slot :rows="visible" />
  <EdoPagination :current="current" :page-size="size" :total="items.length" @change="change" />
</template>
