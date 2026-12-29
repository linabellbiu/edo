<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RotateCcw, Settings } from 'lucide-vue-next'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import type { Preferences, SwitchKey } from './kitPreferences'

defineProps<{ enabled: boolean; pages: number; tours: number }>()
const prefs = defineModel<Preferences>({ required: true })
const emit = defineEmits<{ toggle: [value: boolean]; clear: []; reset: []; close: [] }>()
const { t } = useI18n()
const groups: { name: string; switches: SwitchKey[] }[] = [
  { name: 'appearance', switches: ['show', 'seasonal'] },
  { name: 'help', switches: ['proactive', 'tips'] },
  { name: 'personality', switches: ['playful', 'follow', 'flying', 'sleep', 'celebrate', 'reduced', 'dodge'] },
  { name: 'memory', switches: ['remember'] },
]
const sizes = ['small', 'normal', 'large'] as const
const sides = ['left', 'right'] as const
const frequencies = ['low', 'balanced', 'high'] as const
</script>

<template>
  <div class="kit-options">
    <div class="option-row">
      <span>{{ t('kit.master') }}<DeploymentFieldHelp :label="t('kit.masterHint')" :text="t('kit.masterHint')" /></span>
      <a-switch size="small" :checked="enabled" :aria-label="t('kit.master')" @change="emit('toggle', !enabled)" />
    </div>
    <template v-if="enabled">
      <section v-for="group in groups" :key="group.name">
        <h3>{{ t('kit.' + group.name) }}</h3>
        <div class="switches">
          <div v-for="key in group.switches" :key="key" class="option-row" :class="{ wide: key === 'dodge' || key === 'remember' }">
            <span>{{ t('kit.' + key) }}<DeploymentFieldHelp v-if="['show','proactive','reduced','remember'].includes(key)"
              :label="t('kit.' + key + 'Hint')" :text="t('kit.' + key + 'Hint')" /></span>
            <a-switch size="small" v-model:checked="prefs[key]" :aria-label="t('kit.' + key)" />
          </div>
        </div>
        <template v-if="group.name === 'appearance'">
          <div class="option-row"><span>{{ t('kit.size') }}</span>
            <a-radio-group v-model:value="prefs.size" size="small" :aria-label="t('kit.size')">
              <a-radio-button v-for="value in sizes" :key="value" :value="value">{{ t('kit.' + value) }}</a-radio-button>
            </a-radio-group>
          </div>
          <div class="option-row"><span>{{ t('kit.side') }}</span>
            <a-radio-group v-model:value="prefs.side" size="small" :aria-label="t('kit.side')">
              <a-radio-button v-for="value in sides" :key="value" :value="value">{{ t('kit.' + value) }}</a-radio-button>
            </a-radio-group>
          </div>
        </template>
        <div v-if="group.name === 'help' && prefs.proactive" class="option-row"><span>{{ t('kit.frequency') }}</span>
          <a-radio-group v-model:value="prefs.frequency" size="small" :aria-label="t('kit.frequency')">
            <a-radio-button v-for="value in frequencies" :key="value" :value="value">{{ t('kit.' + value) }}</a-radio-button>
          </a-radio-group>
        </div>
        <div v-if="group.name === 'memory' && prefs.remember" class="option-row">
          <small>{{ t('kit.count', { pages, tours }) }}</small>
          <button type="button" @click="emit('clear')">{{ t('kit.forget') }}</button>
        </div>
      </section>
    </template>
    <footer>
      <RouterLink to="/settings?section=assistant" @click="emit('close')"><Settings :size="14" />{{ t('assistant.settings') }}</RouterLink>
      <button v-if="enabled" type="button" @click="emit('reset')"><RotateCcw :size="14" />{{ t('kit.reset') }}</button>
    </footer>
  </div>
</template>

<style scoped>
.kit-options{overflow:auto;overscroll-behavior:contain;padding:5px 16px 7px;font-size:13px;--edo-tabs-item-height:22px;--column-gap:24px}
section,footer{border-top:1px solid var(--edo-border);margin-top:5px;padding-top:5px}
h3{font-size:12px;color:var(--edo-muted);margin:0 0 2px;line-height:20px}
.switches{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(146px,100%),1fr));column-gap:var(--column-gap)}
.wide{grid-column:1/-1}
.option-row,footer{display:flex;align-items:center;justify-content:space-between;gap:4px 8px;min-height:28px;line-height:1.35}
.option-row:has(.ant-radio-group){flex-wrap:wrap;padding:2px 0}
.ant-radio-group{min-width:calc((100% - var(--column-gap))/2);margin-left:auto}
.option-row :deep(.ant-radio-group > .ant-radio-button-wrapper){flex:1 0 auto;text-align:center;font-size:12px;padding-inline:8px}
.option-row :deep(.deployment-field-help){position:relative;width:16px;height:16px;font-size:11px;margin-left:4px}
small{font-size:12px;color:var(--edo-muted)}
.ant-switch{flex:none}
.ant-switch::before,.option-row :deep(.deployment-field-help)::before{content:"";position:absolute;inset:-5px 0}
:deep(.ant-switch.ant-switch-checked){background:var(--kit-accent)}
.option-row>button:not(.ant-switch),footer button,a{display:inline-flex;align-items:center;gap:5px;flex:none;background:none;border:0;color:var(--edo-primary);cursor:pointer;padding:4px 0}
footer{flex-wrap:wrap}
</style>
