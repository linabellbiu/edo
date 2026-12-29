<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, ChevronRight, Compass, Search, X } from 'lucide-vue-next'
import { getAssistantGuide, listAssistantGuides, type AssistantGuide, type GuideSummary } from '@/api/assistant'
import { useAuthStore } from '@/stores/auth'
import { useInterfaceSettingsStore } from '@/stores/interfaceSettings'
import { findNavigationItem } from '@/router/navigation'
import { filterGuides, guideText, manualDestination } from './kitManual'

const props = defineProps<{ initialId: string }>()
const emit = defineEmits<{ close: []; start: [guide: AssistantGuide] }>()
const { t } = useI18n(), router = useRouter(), route = useRoute(), auth = useAuthStore(), settings = useInterfaceSettingsStore()
const id = ref(props.initialId), query = ref(''), loading = ref(false), failed = ref(false)
const catalog = shallowRef<GuideSummary[]>(), article = shallowRef<AssistantGuide>()
const current = computed(() => findNavigationItem(route.fullPath)?.path ?? '')
const results = computed(() => filterGuides(catalog.value || [], query.value, current.value))
const destination = computed(() => article.value && manualDestination(article.value.path, settings.showDeliveryControls, codes => auth.canAny(codes)))
const search = ref<HTMLInputElement>(), reading = ref<HTMLElement>()
let controller: AbortController | undefined, disposed = false

async function load(key: string) {
  controller?.abort()
  const request = controller = new AbortController()
  failed.value = false; loading.value = true; article.value = undefined; id.value = key
  try {
    if (key) {
      const guide = await getAssistantGuide(key, request.signal)
      if (!request.signal.aborted) article.value = guide
    } else if (!catalog.value) {
      const items = await listAssistantGuides(request.signal)
      if (!request.signal.aborted) catalog.value = items
    }
  } catch {
    if (!request.signal.aborted) failed.value = true
  } finally {
    if (!request.signal.aborted) {
      loading.value = false
      await nextTick()
      if (key) reading.value?.focus({ preventScroll: true })
      else search.value?.focus({ preventScroll: true })
    }
  }
}

async function start() {
  const guide = article.value
  if (!guide || !destination.value) return
  if (current.value !== guide.path) {
    try { await router.push(guide.path) } catch { failed.value = true; return }
  }
  if (!disposed && article.value === guide && destination.value && current.value === guide.path) emit('start', guide)
}
onMounted(() => load(id.value))
onBeforeUnmount(() => { disposed = true; controller?.abort() })
</script>

<template>
  <section class="manual" :aria-label="t('kit.manual')" @keydown.esc.stop="emit('close')">
    <header>
      <button v-if="id" type="button" :aria-label="t('kit.backManual')" :title="t('kit.backManual')" @click="load('')"><ArrowLeft :size="16" /></button>
      <strong>{{ t('kit.manual') }}</strong>
      <button type="button" :aria-label="t('kit.dismiss')" @click="emit('close')"><X :size="16" /></button>
    </header>
    <div v-if="failed" class="notice" role="alert">{{ t('kit.manualFailed') }} <button type="button" @click="load(id)">{{ t('assistant.refresh') }}</button></div>
    <a-spin v-else-if="loading" class="notice" />
    <template v-else-if="article">
      <article ref="reading" tabindex="-1">
        <h3>{{ article.title }}</h3>
        <ol><li v-for="(step, i) in article.steps" :key="i">{{ guideText(step.text) }}</li></ol>
        <h4>{{ t('kit.manualCheck') }}</h4>
        <p>{{ guideText(article.verification) }}</p>
        <h4>{{ t('kit.manualQuestions') }}</h4>
        <details v-for="problem in article.problems" :key="problem">
          <summary>{{ guideText(problem.split('**')[1] || problem) }}</summary>
          <p>{{ guideText(problem.replace(/^\*\*[^*]+\*\*\s*/, '')) }}</p>
        </details>
      </article>
      <footer>
        <button v-if="destination" class="start" type="button" @click="start"><Compass :size="15" />{{ t('kit.startManual') }}</button>
        <span v-else>{{ t('kit.manualUnavailable') }}</span>
      </footer>
    </template>
    <template v-else>
      <label><Search :size="15" /><input ref="search" v-model="query" type="search" :aria-label="t('kit.searchManual')" :placeholder="t('kit.searchManual')" maxlength="160" /></label>
      <div class="entries">
        <button v-for="entry in results" :key="entry.id" type="button" @click="load(entry.id)">
          {{ entry.title }}<small v-if="entry.path === current">{{ t('kit.manualHere') }}</small><ChevronRight :size="14" />
        </button>
        <p v-if="!results.length" class="notice" role="status">{{ t('kit.manualEmpty') }}</p>
      </div>
    </template>
  </section>
</template>

<style scoped>
.manual{display:flex;flex-direction:column;min-height:0;height:min(510px,65dvh);line-height:1.65}
header,button,label,footer{display:flex;align-items:center;gap:7px}
header,footer{padding:9px 14px;flex:none}
header button:last-child,.entries svg{margin-left:auto}
button{padding:4px;border:0;background:none;color:inherit;font:inherit;text-align:left;cursor:pointer;border-radius:6px}
button:hover,summary:hover,li::marker{color:var(--kit-ink)}
label{margin:0 14px 8px;padding:6px 10px;color:var(--edo-muted);background:var(--edo-surface-soft);border-radius:8px}
label:focus-within{outline:1px solid var(--kit-ink)}
input{min-width:0;width:100%;border:none;outline:none;background:none;color:var(--edo-text);font:inherit}
article,.entries{padding:0 14px 12px;overflow:auto;overscroll-behavior:contain;overflow-wrap:anywhere}
.entries button{width:100%;padding:9px 5px}
.entries button:hover{background:var(--edo-surface-soft)}
small,.entries svg{flex:none;color:var(--edo-muted);font-size:11px}
h3,h4{font-size:14px;margin:10px 0 6px}
h3{margin-top:0;font-size:15px}
ol{padding-left:21px;margin:0}
li{padding:2px 0 3px 3px}
details+details{border-top:1px solid var(--edo-border)}
summary{cursor:pointer;padding:6px 0}
.notice,p,footer{color:var(--edo-muted);margin:0 0 6px;white-space:pre-line}
.notice{padding:16px}
footer{margin:auto 0 0;border-top:1px solid var(--edo-border)}
.start{margin-left:auto;background:var(--kit-accent);color:white;border-radius:18px;padding:5px 13px}
.start:hover{background:#aa3909;color:white}
</style>
