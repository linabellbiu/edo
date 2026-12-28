<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Camera, ImagePlus, LoaderCircle, Monitor, X } from 'lucide-vue-next'

const props = defineProps<{ disabled: boolean }>()
const emit = defineEmits<{ error: [message: string]; attached: [] }>()
const image = defineModel<string>({ required: true })
const { t } = useI18n()
const root = ref<HTMLElement>(), trigger = ref<HTMLButtonElement>(), input = ref<HTMLInputElement>()
const choosing = ref(false), busy = ref(false)
let revision = 0, stopCapture: (() => void) | undefined

function cancel() {
  revision++
  choosing.value = busy.value = false
  stopCapture?.()
}
watch(() => props.disabled, disabled => { if (disabled) cancel() }, { flush: 'sync' })
onBeforeUnmount(cancel)

function open() {
  if (props.disabled || busy.value) return
  choosing.value = true
  void nextTick(() => root.value?.querySelector<HTMLButtonElement>('.kit-sources button')?.focus({ preventScroll: true }))
}
function dismiss() {
  choosing.value = false
  trigger.value?.focus({ preventScroll: true })
}
watch(choosing, (visible, _, cleanup) => {
  if (!visible) return
  const outside = (event: Event) => { if (!root.value?.contains(event.target as Node)) choosing.value = false }
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside, true)
  cleanup(() => {
    document.removeEventListener('pointerdown', outside, true)
    document.removeEventListener('focusin', outside, true)
  })
})

// 重新绘制以去掉原始元数据，透明部分铺白。长度与服务端 MaxScreenshotLength 使用同一单位。
function jpeg(source: CanvasImageSource, width: number, height: number) {
  if (!width || !height) throw new Error()
  const canvas = document.createElement('canvas')
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error()
  const prefix = 'data:image/jpeg;base64,'
  for (const [edge, quality] of [[1920, .87], [1920, .68], [1440, .7], [1024, .62], [768, .55]]) {
    const ratio = Math.min(1, edge / Math.max(width, height))
    canvas.width = Math.max(1, Math.round(width * ratio))
    canvas.height = Math.max(1, Math.round(height * ratio))
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.drawImage(source, 0, 0, canvas.width, canvas.height)
    const url = canvas.toDataURL('image/jpeg', quality)
    if (url.startsWith(prefix) && url.length - prefix.length <= 1024 * 1024) return url.slice(prefix.length)
  }
  throw new Error()
}

async function fromFile(file: File, request: number) {
  if (file.size > 12 * 1024 * 1024 || !['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) throw new Error()
  // 文件扩展名和浏览器提供的 MIME 类型都可能与实际内容不一致。
  const header = String.fromCharCode(...new Uint8Array(await file.slice(0, 12).arrayBuffer()))
  if (request !== revision) return
  if (!header.startsWith('\xff\xd8\xff') && !header.startsWith('\x89PNG\r\n\x1a\n') &&
    !(header.startsWith('RIFF') && header.slice(8, 12) === 'WEBP')) throw new Error()
  const bitmap = await createImageBitmap(file)
  try {
    if (request === revision) return jpeg(bitmap, bitmap.width, bitmap.height)
  } finally { bitmap.close() }
}

async function fromTab(request: number) {
  const options = { video: { displaySurface: 'browser' }, audio: false, preferCurrentTab: true }
  const stream = await navigator.mediaDevices.getDisplayMedia(options)
  // 用户可以在系统选择器打开期间关闭面板。迟到的流也必须立即关闭。
  const video = document.createElement('video')
  let timeout = 0, released = false, interrupted: (() => void) | undefined
  const stop = () => {
    if (released) return
    released = true
    interrupted?.()
    window.clearTimeout(timeout)
    stream.getTracks().forEach(track => track.stop())
    video.srcObject = null
    if (stopCapture === stop) stopCapture = undefined
  }
  try {
    if (request !== revision) return
    stopCapture = stop
    const track = stream.getVideoTracks()[0]
    const surface = track?.getSettings().displaySurface
    if (!track || (surface && surface !== 'browser')) throw new Error()
    video.muted = true
    video.playsInline = true
    video.srcObject = stream
    await Promise.race([
      video.play(),
      new Promise<void>((resolve, reject) => {
        interrupted = resolve
        timeout = window.setTimeout(reject, 6000)
      }),
    ])
    if (request === revision) return jpeg(video, video.videoWidth, video.videoHeight)
  } finally { stop() }
}

async function attach(file?: File) {
  if (props.disabled) return
  cancel()
  busy.value = true
  const request = revision
  try {
    const result = file ? await fromFile(file, request) : await fromTab(request)
    if (request !== revision || !result) return
    image.value = result
    emit('attached')
  } catch {
    if (request === revision) emit('error', t(file ? 'kit.imageError' : 'kit.captureError'))
  } finally { if (request === revision) busy.value = false }
}

function selected(event: Event) {
  const element = event.target as HTMLInputElement
  const file = element.files?.[0]
  element.value = ''
  if (file) void attach(file)
}
function paste(event: ClipboardEvent) {
  if (props.disabled || !event.clipboardData) return
  const file = Array.from(event.clipboardData.files).find(item => item.type.startsWith('image/')) ??
    Array.from(event.clipboardData.items).find(item => item.kind === 'file' && item.type.startsWith('image/'))?.getAsFile()
  if (!file) return
  event.preventDefault()
  void attach(file)
}
defineExpose({ open, paste })
</script>

<template>
  <div ref="root" class="kit-attachment">
    <button ref="trigger" class="kit-camera" type="button" :disabled="disabled || busy" :aria-expanded="choosing"
      :aria-label="t('kit.attach')" :title="t('kit.attach')" @click="choosing ? dismiss() : open()">
      <LoaderCircle v-if="busy" class="kit-loader" :size="16" /><Camera v-else :size="16" />
    </button>
    <input ref="input" type="file" accept="image/png,image/jpeg,image/webp" hidden :disabled="disabled" @change="selected" />
    <div v-if="choosing" class="kit-sources" role="group" :aria-label="t('kit.attach')" @keydown.esc.stop.prevent="dismiss">
      <p>{{ t('kit.private') }}</p>
      <button type="button" @click="attach()"><Monitor :size="16" />{{ t('kit.capture') }}</button>
      <button type="button" @click="dismiss(); input?.click()"><ImagePlus :size="16" />{{ t('kit.file') }}</button>
    </div>
    <div v-else-if="image" class="kit-thumbnail">
      <a-image :src="'data:image/jpeg;base64,' + image" :alt="t('kit.preview')" :width="66" :height="44" :preview="{ mask: false }" />
      <button type="button" :disabled="disabled" :aria-label="t('kit.remove')" :title="t('kit.remove')" @click="cancel(); image = ''"><X :size="13" /></button>
    </div>
  </div>
</template>

<style scoped>
.kit-attachment { position: relative; display: flex; align-items: flex-end; align-self: stretch; width: 30px; min-height: 30px; flex: none; }
button { display: flex; align-items: center; justify-content: center; padding: 0; color: var(--edo-muted); cursor: pointer; border: 0; background: transparent; border-radius: 7px; }
button:hover:not(:disabled) { color: var(--kit-accent, var(--edo-primary)); background: var(--edo-surface-soft); }
button:focus-visible { outline: 2px solid var(--kit-accent, var(--edo-primary)); outline-offset: 1px; }
button:disabled { opacity: .55; cursor: default; }
.kit-camera { width: 30px; height: 30px; }
.kit-sources, .kit-thumbnail { position: absolute; bottom: calc(100% + 10px); left: 0; z-index: 3; background: var(--edo-surface); border: 1px solid var(--edo-border); border-radius: 10px; box-shadow: 0 4px 18px #10172d1c; }
.kit-sources { width: min(256px, calc(100vw - 68px)); padding: 6px; }
.kit-sources p { margin: 3px 7px 6px; color: var(--edo-muted); font-size: 12px; line-height: 1.5; text-align: left; }
.kit-sources button { justify-content: flex-start; gap: 8px; padding: 8px; width: 100%; font-size: 13px; line-height: 1.5; color: var(--edo-text); }
.kit-thumbnail { display: flex; padding: 2px; }
.kit-thumbnail :deep(img) { border-radius: 7px; object-fit: contain; }
.kit-thumbnail button { position: absolute; right: -6px; top: -6px; width: 21px; height: 21px; border-radius: 50%; color: #fff; background: #303540; border: 1px solid var(--edo-surface); }
@media (prefers-reduced-motion: no-preference) {
  .kit-loader { animation: spin 1.2s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
}
</style>
