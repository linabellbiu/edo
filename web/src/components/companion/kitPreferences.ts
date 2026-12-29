import { reactive, watch } from 'vue'

const defaults = {
  show: true, size: 'normal' as 'normal' | 'small' | 'large', side: 'right' as 'right' | 'left',
  proactive: true, frequency: 'balanced' as 'low' | 'balanced' | 'high', tips: false,
  playful: true, follow: true, roam: true, dodge: true, flying: true, sleep: true, celebrate: true,
  reduced: false, seasonal: false, remember: true,
}
export type Preferences = typeof defaults
export type SwitchKey = { [K in keyof Preferences]: Preferences[K] extends boolean ? K : never }[keyof Preferences]
const empty = () => ({ pages: [] as string[], tours: 0, milestones: [] as string[], pending: '', step: 0 })

function load(key: string) {
  try { return JSON.parse(localStorage.getItem(key) || '{}') || {} } catch { return {} }
}
function save(key: string, value?: object) {
  try {
    if (value) localStorage.setItem(key, JSON.stringify(value))
    else localStorage.removeItem(key)
  } catch { /* Preferences still work for this session. */ }
}

export function useKitPreferences(user: string, project: string) {
  const key = 'edo.kit.options.' + user, memoryKey = 'edo.kit.progress.' + user + '.' + project
  const raw = load(key)
  const prefs = reactive({ ...defaults })
  for (const name of Object.keys(defaults) as (keyof Preferences)[]) {
    if (typeof defaults[name] === 'boolean' && typeof raw[name] === 'boolean') prefs[name as SwitchKey] = raw[name]
  }
  if (['left', 'right'].includes(raw.side)) prefs.side = raw.side
  if (['small', 'normal', 'large'].includes(raw.size)) prefs.size = raw.size
  if (['low', 'balanced', 'high'].includes(raw.frequency)) prefs.frequency = raw.frequency

  const memory = reactive(empty())
  if (prefs.remember) {
    const stored = load(memoryKey)
    for (const field of ['pages', 'milestones'] as const) {
      if (Array.isArray(stored[field])) memory[field] = stored[field].filter((s: unknown) => typeof s === 'string' && /^[a-zA-Z.]+$/.test(s)).slice(0, 80)
    }
    if (Number.isSafeInteger(stored.tours) && stored.tours > 0) memory.tours = stored.tours
    if (memory.pages.includes(stored.pending) && Number.isInteger(stored.step) && stored.step >= 0 && stored.step < 10) {
      memory.pending = stored.pending
      memory.step = stored.step
    }
  }
  function clear() { Object.assign(memory, empty()); save(memoryKey) }
  function reset() { Object.assign(prefs, defaults) }
  watch(prefs, () => save(key, prefs))
  watch(memory, () => save(memoryKey, prefs.remember ? memory : undefined))
  watch(() => prefs.remember, on => { if (!on) clear() })
  return { prefs, memory, clear, reset }
}
