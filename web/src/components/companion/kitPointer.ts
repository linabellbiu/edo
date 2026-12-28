// 允许轻触时有少量抖动。拖动期间保持抓取偏移，取消或卸载时释放指针。
export function captureKitPointer(
  target: HTMLElement,
  start: PointerEvent,
  move: (event: PointerEvent, dx: number, dy: number) => void,
  finish: (event?: PointerEvent) => void,
) {
  const id = start.pointerId
  target.setPointerCapture(id)
  let dragged = false, last = start
  function update(event: PointerEvent) {
    if (event.pointerId !== id) return
    const dx = event.clientX - start.clientX, dy = event.clientY - start.clientY
    if (!dragged && Math.hypot(dx, dy) < 5) return
    dragged = true
    last = event
    move(event, dx, dy)
  }
  function end(event?: PointerEvent) {
    if (event && event.pointerId !== id) return
    window.removeEventListener('pointermove', update)
    window.removeEventListener('pointerup', end)
    window.removeEventListener('pointercancel', end)
    window.removeEventListener('blur', cancel)
    target.removeEventListener('lostpointercapture', end)
    if (target.hasPointerCapture(id)) target.releasePointerCapture(id)
    if (event?.type !== 'pointerup') return finish()
    if (event.clientX !== last.clientX || event.clientY !== last.clientY) update(event)
    finish(event)
  }
  function cancel() { end() }
  window.addEventListener('pointermove', update)
  window.addEventListener('pointerup', end)
  window.addEventListener('pointercancel', end)
  window.addEventListener('blur', cancel)
  target.addEventListener('lostpointercapture', end)
  return cancel
}
