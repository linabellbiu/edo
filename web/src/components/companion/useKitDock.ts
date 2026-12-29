import { computed, ref, watch, type CSSProperties, type Ref } from 'vue'
import { captureKitPointer } from '../../../packages/kit-pet/index'

type Input<T> = Readonly<Ref<T>>
interface DockOptions {
  launcher: Input<HTMLButtonElement | null | undefined>
  dialog: Input<HTMLElement | null | undefined>
  side: Input<'left' | 'right'>
  open: Input<boolean>
  height: Input<number>
  syncPosition: () => void
  onClick: () => void
}

function viewport() {
  const v = window.visualViewport
  const width = v?.width || window.innerWidth, height = v?.height || window.innerHeight
  return { left: v?.offsetLeft || 0, top: v?.offsetTop || 0, width, height, layoutHeight: window.innerHeight }
}

const clamp = (value: number, min: number, max: number) => Math.max(min, Math.min(max, value))

export function useKitDock(options: DockOptions) {
  const view = ref(viewport())
  const button = ref({ width: 100, height: 36 }), panel = ref({ width: 388, height: 0 })
  const dragged = ref<{ x: number; y: number }>()
  const dragging = ref(false)
  let cancelPress: (() => void) | undefined, ignoreClick = false

  function measure() {
    view.value = viewport()
    const launcher = options.launcher.value, dialog = options.dialog.value
    // v-show 隐藏元素时尺寸为零，保留最后一次可见时的尺寸。
    if (launcher?.offsetWidth) button.value = { width: launcher.offsetWidth, height: launcher.offsetHeight }
    if (dialog?.offsetWidth) panel.value = { width: dialog.offsetWidth, height: dialog.offsetHeight }
  }

  const anchor = computed(() => {
    const v = view.value
    const right = v.left + v.width - button.value.width, bottom = v.top + v.height - button.value.height
    const x = dragged.value?.x ?? (options.side.value === 'left' ? v.left + 18 : right - 18)
    const y = dragged.value?.y ?? bottom - 18
    return { x: clamp(x, v.left + 8, right - 8), y: clamp(y, Math.min(bottom - 8, v.top + options.height.value + 8), bottom - 8) }
  })
  const launcherStyle = computed<CSSProperties>(() => ({
    position: 'fixed', left: anchor.value.x + 'px', top: anchor.value.y + 'px',
    touchAction: 'none', userSelect: 'none', cursor: dragging.value ? 'grabbing' : 'pointer',
    visibility: options.open.value ? 'hidden' : undefined,
  }))
  const dialogStyle = computed<CSSProperties>(() => {
    const v = view.value, a = anchor.value
    const width = Math.min(panel.value.width, v.width - 24)
    const left = a.x + button.value.width / 2 < v.left + v.width / 2 ? a.x : a.x + button.value.width - width
    const limit = v.top + v.height - 12
    const top = v.top + options.height.value + 12
    const bottom = clamp(a.y + button.value.height, Math.min(top + panel.value.height, limit), limit)
    return {
      position: 'fixed', left: clamp(left, v.left + 12, v.left + v.width - width - 12) + 'px',
      bottom: (v.layoutHeight - bottom) + 'px',
      // 部分手机弹出键盘后只有可视视口变矮，vh 不变。
      maxHeight: v.height < v.layoutHeight - 1 ? Math.max(0, limit - top) + 'px' : undefined,
    }
  })

  function onLauncherDown(event: PointerEvent) {
    const launcher = options.launcher.value
    if (!launcher || options.open.value || cancelPress || event.button !== 0 || !event.isPrimary) return
    const origin = anchor.value, previous = dragged.value
    ignoreClick = false
    cancelPress = captureKitPointer(launcher, event, (_, dx, dy) => {
      ignoreClick = dragging.value = true
      dragged.value = { x: origin.x + dx, y: origin.y + dy }
    }, up => {
      if (!up) dragged.value = previous
      else if (dragging.value) dragged.value = anchor.value
      cancelPress = undefined
      dragging.value = false
    })
  }

  function onLauncherClick(event: MouseEvent) {
    if (ignoreClick && event.detail !== 0) { event.preventDefault(); return }
    options.onClick()
  }

  function resetPosition() {
    cancelPress?.()
    dragged.value = undefined
  }

  watch(options.side, resetPosition)
  watch([anchor, dialogStyle, options.open], () => options.syncPosition(), { flush: 'post' })
  watch([options.launcher, options.dialog, options.open], ([launcher, dialog], _, cleanup) => {
    if (!launcher && !dialog) return
    measure()
    const observer = new ResizeObserver(measure)
    if (launcher) observer.observe(launcher)
    if (dialog) observer.observe(dialog)
    window.addEventListener('resize', measure)
    window.visualViewport?.addEventListener('resize', measure)
    window.visualViewport?.addEventListener('scroll', measure)
    cleanup(() => {
      cancelPress?.()
      observer.disconnect()
      window.removeEventListener('resize', measure)
      window.visualViewport?.removeEventListener('resize', measure)
      window.visualViewport?.removeEventListener('scroll', measure)
    })
  }, { immediate: true, flush: 'post' })

  return { launcherStyle, dialogStyle, onLauncherDown, onLauncherClick, resetPosition }
}
