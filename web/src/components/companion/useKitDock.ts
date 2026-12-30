import { computed, nextTick, ref, watch, type CSSProperties, type Ref } from 'vue'
import { captureKitPointer } from '../../../packages/kit-pet/index'

type Input<T> = Readonly<Ref<T>>
type Position = { x: number; y: number }
interface DockOptions {
  userId: string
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
  const positionKey = 'edo.kit.position.' + options.userId
  const dragged = ref<Position | undefined>(readPosition())
  const dragging = ref(false)
  let cancelPress: (() => void) | undefined, ignoreClick = false

  // 助手状态刷新可能重新挂载入口。仅在当前标签页按账号记住落点。
  function readPosition(): Position | undefined {
    try {
      const saved = JSON.parse(window.sessionStorage.getItem(positionKey) || 'null')
      if (saved?.side === options.side.value && Number.isFinite(saved.x) && Number.isFinite(saved.y)) {
        return { x: saved.x, y: saved.y }
      }
    } catch { /* 存储不可用时使用默认停靠边。 */ }
  }

  function commitPosition(position?: Position) {
    dragged.value = position
    try {
      if (position) window.sessionStorage.setItem(positionKey, JSON.stringify({ ...position, side: options.side.value }))
      else window.sessionStorage.removeItem(positionKey)
    } catch { /* 禁用存储时仍保留本次拖动的位置。 */ }
  }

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
    const center = a.x + button.value.width / 2
    const left = clamp(center < v.left + v.width / 2 ? a.x : a.x + button.value.width - width,
      v.left + 12, v.left + v.width - width - 12)
    const limit = v.top + v.height - 12
    const top = v.top + options.height.value + 12
    const bottom = clamp(a.y + button.value.height, Math.min(top + panel.value.height, limit), limit)
    const originFromBottom = bottom - a.y - button.value.height / 2
    return {
      position: 'fixed', left: left + 'px',
      bottom: (v.layoutHeight - bottom) + 'px',
      // 拖到屏幕上方时面板会向下让位，展开中心仍跟随按钮。
      '--kit-origin': `${center - left}px calc(100% - ${originFromBottom}px)`,
      '--kit-exit-y': clamp((panel.value.height / 2 - originFromBottom) * .08, -12, 12) + 'px',
      // 部分手机弹出键盘后只有可视视口变矮，vh 不变。
      maxHeight: v.height < v.layoutHeight - 1 ? Math.max(0, limit - top) + 'px' : undefined,
    }
  })

  function onLauncherDown(event: PointerEvent) {
    const launcher = options.launcher.value
    if (!launcher || options.open.value || cancelPress || event.button !== 0 || !event.isPrimary) return
    const origin = anchor.value
    ignoreClick = false
    cancelPress = captureKitPointer(launcher, event, (_, dx, dy) => {
      ignoreClick = dragging.value = true
      dragged.value = { x: origin.x + dx, y: origin.y + dy }
    }, () => {
      // 失焦或丢失指针捕获时也保留最后可见的落点，忽略取消事件里的坐标。
      if (dragging.value) commitPosition(anchor.value)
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
    commitPosition()
  }

  watch(options.side, resetPosition)
  // 停靠点切换时，先让宠物接管起跳或归位，再同步本轮布局，保留起点。
  watch([anchor, dialogStyle], () => { void nextTick(options.syncPosition) }, { flush: 'post' })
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
