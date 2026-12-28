<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { RotateCcw, Settings } from 'lucide-vue-next'
import type { Preferences, SwitchKey } from './kitPreferences'

defineProps<{ enabled: boolean; pages: number; tours: number }>()
const prefs = defineModel<Preferences>({ required: true })
const emit = defineEmits<{ toggle: [value: boolean]; clear: []; reset: []; close: [] }>()
const { t } = useI18n(), auth = useAuthStore()
const groups: { name: string; switches: SwitchKey[] }[] = [
  { name: 'appearance', switches: ['show', 'seasonal'] },
  { name: 'help', switches: ['proactive', 'tips'] },
  { name: 'personality', switches: ['playful', 'follow', 'roam', 'dodge', 'flying', 'sleep', 'celebrate', 'reduced'] },
  { name: 'memory', switches: ['remember'] },
]
const sizes = ['small', 'normal', 'large'] as const
const sides = ['left', 'right'] as const
const frequencies = ['low', 'balanced', 'high'] as const
</script>

<template>
  <div class="kit-options">
    <div class="option-row">
      <div>{{ t('kit.master') }}<small>{{ t('kit.masterHint') }}</small></div>
      <a-switch :checked="enabled" :aria-label="t('kit.master')" @change="emit('toggle', !enabled)" />
    </div>
    <template v-if="enabled">
      <section v-for="group in groups" :key="group.name">
        <h3>{{ t('kit.' + group.name) }}</h3>
        <template v-for="key in group.switches" :key="key">
          <div class="option-row">
            <div>{{ t('kit.' + key) }}<small v-if="['show','proactive','reduced','remember'].includes(key)">{{ t('kit.' + key + 'Hint') }}</small></div>
            <a-switch v-model:checked="prefs[key]" :aria-label="t('kit.' + key)" />
          </div>
          <template v-if="key === 'show'">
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
          <div v-if="key === 'proactive' && prefs.proactive" class="option-row"><span>{{ t('kit.frequency') }}</span>
            <a-radio-group v-model:value="prefs.frequency" size="small" :aria-label="t('kit.frequency')">
              <a-radio-button v-for="value in frequencies" :key="value" :value="value">{{ t('kit.' + value) }}</a-radio-button>
            </a-radio-group>
          </div>
        </template>
        <div v-if="group.name === 'memory' && prefs.remember" class="option-row">
          <small>{{ t('kit.count', { pages, tours }) }}</small>
          <button type="button" @click="emit('clear')">{{ t('kit.forget') }}</button>
        </div>
      </section>
    </template>
    <footer>
      <RouterLink v-if="auth.canAny(['config.read'])" to="/settings?section=assistant" @click="emit('close')"><Settings :size="14" />{{ t('assistant.settings') }}</RouterLink>
      <button v-if="enabled" type="button" @click="emit('reset')"><RotateCcw :size="14" />{{ t('kit.reset') }}</button>
    </footer>
  </div>
</template>

<style scoped>
.kit-options{overflow:auto;overscroll-behavior:contain;padding:0 16px 12px;font-size:13px}
section{border-top:1px solid var(--edo-border);margin-top:6px;padding-bottom:4px}
h3{font-size:12px;color:var(--edo-muted);margin:13px 0 3px}
.option-row,footer{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:8px 0;line-height:1.45}
.option-row:has(.ant-radio-group),footer{flex-wrap:wrap}
small{display:block;font-size:12px;color:var(--edo-muted);margin-top:3px}
.ant-switch{flex:none}
:deep(.ant-switch.ant-switch-checked){background:var(--kit-accent)}
button:not(.ant-switch),a{display:inline-flex;align-items:center;gap:5px;flex:none;background:none;border:0;color:var(--edo-primary);cursor:pointer;padding:4px 0}
footer{border-top:1px solid var(--edo-border);margin-top:6px;padding:12px 0 0}
</style>
