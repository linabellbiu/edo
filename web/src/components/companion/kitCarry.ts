import { spring } from 'popmotion'

// 抓取点和重心由同一指针牵引。用已有的 Popmotion 按事件时间采样，
// 换向时继承上一次的速度，避免依赖事件频率或额外的动画时钟。
function follower(initial: number, stiffness: number, damping: number) {
  let target = initial, start = 0
  let curve: ReturnType<typeof spring> | undefined
  function sample(now: number) {
    if (!curve) return target
    const state = curve.next(Math.max(0, now - start))
    if (state.done) curve = undefined
    return state.value
  }
  function move(to: number, now: number) {
    if (target === to) return
    const from = sample(now)
    // next 会复用结果对象，在下一次采样前取出数值。
    const velocity = curve ? (curve.next(now - start + .5).value - from) * 2000 : 0
    curve = spring({ from, to, stiffness, damping, velocity, restDelta: .08, restSpeed: .7 })
    start = now
    target = to
  }
  return { sample, move, get moving() { return !!curve } }
}

export function carryKit(x: number, y: number, size: number) {
  const gripX = follower(x, 1320, 63), gripY = follower(y, 1150, 60)
  const weight = follower(x, 155, 7.8)
  function move(left: number, top: number, now: number) {
    x = left
    y = top
    gripX.move(x, now)
    gripY.move(y, now)
    weight.move(x, now)
  }
  function sample(now: number) {
    const left = gripX.sample(now), top = gripY.sample(now)
    // 头顶保持在手边。快速甩动时限制最大摆角，避免翻转。
    const swing = .86 * Math.tanh((left - weight.sample(now)) / (size * .55))
    return {
      x: x + Math.max(-size * .52, Math.min(size * .52, left - x)),
      y: y + Math.max(-size * .42, Math.min(size * .42, top - y)),
      swing,
      moving: gripX.moving || gripY.moving || weight.moving,
    }
  }
  return { move, sample }
}
