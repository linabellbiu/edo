// 时间单位为秒。动作之间保留停顿，眼神、耳朵、转头和重心依次跟进。
function ease(t: number) {
  const x = Math.min(1, Math.max(0, t))
  return x * x * (3 - 2 * x)
}

function beat(t: number, start: number, end: number, rise: number, fall: number) {
  return ease((t - start) / rise) * ease((end - t) / fall)
}

function blink(t: number) {
  return beat(t, 0, .236, .066, .104)
}

function flick(t: number) {
  return beat(t, 0, .33, .09, .21) - .28 * beat(t, .26, .57, .12, .18)
}

const durations = { listen: 2.54, sniff: 1.24, groom: 2.42, peek: 2.73, stretch: 3.04, lounge: 5.6 }
const wagStart = 1.76, wagEnd = 3.93
type Gesture = keyof typeof durations

export function createFoxIdle(random = Math.random) {
  let gesture: Gesture = 'listen', start = 1.24, speed = 1, direction = 1
  let blinkAt = 1.02, double = false
  // 每轮都会理毛、打量四周和伸懒腰。只在动作完成时选下一个，避免帧率影响节奏。
  const pending: Gesture[] = ['groom', 'sniff', 'peek', 'stretch', 'lounge']
  return (time: number) => {
    const end = start + durations[gesture] / speed
    if (time >= end) {
      if (!pending.length) pending.push('listen', 'sniff', 'groom', 'peek', 'stretch', 'lounge')
      let index = Math.floor(random() * pending.length)
      if (pending[index] === gesture) index = (index + 1) % pending.length
      gesture = pending.splice(index, 1)[0]
      start = end + .9 + random() * 1.45
      speed = .88 + random() * .24
      direction = random() < .5 ? -1 : 1
    }
    if (time > blinkAt + .65) {
      blinkAt += 2.25 + random() * 2.4
      double = random() < .23
    }
    const t = (time - start) * speed
    const tailTime = time % 6.86
    const glance = (delay: number) => {
      if (gesture === 'listen') return direction * beat(t - delay, 0, 2.2, .24 + delay, .6)
      if (gesture === 'peek') return direction * (beat(t - delay, 0, 1.14, .27, .33)
        - .8 * beat(t - delay, .93, 2.4, .27 + delay, .56))
      return 0
    }
    return {
      gaze: glance(0), listen: glance(.13), lean: glance(.32),
      sniff: gesture === 'sniff' ? beat(t, 0, 1.24, .35, .38) * (.72 + .28 * Math.cos(t * 15)) : 0,
      groom: gesture === 'groom' ? beat(t, 0, 2.42, .52, .58) : 0,
      paw: direction,
      wipe: gesture === 'groom' ? Math.sin((t - .5) * 9) : 0,
      lounge: gesture === 'lounge' ? beat(t, 0, 5.6, 1.17, .84) : 0,
      stretch: gesture === 'stretch' ? beat(t, 0, 3.04, 1.04, .85) : 0,
      blink: Math.max(blink(time - blinkAt), double ? blink(time - blinkAt - .36) : 0),
      leftEar: flick(time % 7.9 - .74) + .63 * flick(time % 7.9 - 1.15),
      rightEar: flick(time % 5.71 - 2.58),
      // 提前一拍唤醒。摆过中线时位移为零，速度却最快，整段动作保持同一帧率。
      wagging: tailTime >= wagStart - .08 && tailTime < wagEnd,
      swish: beat(tailTime, wagStart, wagEnd, .37, .62),
    }
  }
}

// 趴稳后第一次呼气。胸腹和呼噜符号共用同一周期，吸气短、呼气长。
export const sleepCycle = 3.6, firstExhale = 2.12

export function foxDoze(age: number) {
  const inhale = 1.36
  const phase = Math.max(0, age - firstExhale + inhale) % sleepCycle
  return {
    breath: beat(phase, 0, inhale + 1.94, inhale, 1.94),
    yawn: beat(age, .08, 1.42, .46, .6),
    lids: .61 * beat(age, 0, .52, .31, .21) + ease((age - .58) / .46),
    settle: ease((age - .73) / 1.26),
  }
}

// 坐标以脸部为原点、狐狸点击区宽度为单位，三档尺寸的抚摸手势一致。
export function createFoxPointer() {
  let x = 0, y = 0, moved = -Infinity, petted = -Infinity
  let overHead = false, left = 0, right = 0
  function move(dx: number, dy: number, now: number, playful: boolean) {
    const inside = playful && Math.abs(dx) < .32 && dy > -.38 && dy < .08
    let stroke = false
    if (inside && overHead && now - moved < 350) {
      if (now - petted > 1_400) {
        left += Math.max(0, x - dx)
        right += Math.max(0, dx - x)
      }
      // 需要往返轻抚，单次经过头顶只跟随视线。
      if (Math.min(left, right) > .17) {
        stroke = true
        petted = now
        left = right = 0
      }
    } else left = right = 0
    overHead = inside
    x = dx
    y = dy
    moved = now
    return stroke
  }
  function sample(now: number, follow: boolean, playful: boolean) {
    const distance = Math.hypot(x, y)
    const focus = follow ? ease((moved + 2_400 - now) / 650) : 0
    const scale = focus / Math.max(.95, distance)
    return {
      x: x * scale, y: y * scale, near: focus * ease((1.9 - distance) / 1.6),
      pet: playful ? beat(now - petted, 0, 1_400, 170, 550) : 0,
    }
  }
  function reset() {
    overHead = false
    moved = petted = -Infinity
  }
  return { move, sample, reset }
}
