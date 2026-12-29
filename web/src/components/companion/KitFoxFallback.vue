<script setup lang="ts">
import { computed, useId, useTemplateRef, watchEffect } from 'vue'
import { createFoxPointer } from './kitFoxIdle'
import type { Pose } from './useKitMotion'

const props = defineProps<{
  pose: Pose
  facing: 'left' | 'right'
  perched?: boolean
  seasonal: boolean
  reduced: boolean
  follow?: boolean
  playful?: boolean
}>()

const id = useId()
const paint = (name: string) => `url(#${id}-${name})`
const moving = computed(() => ['walk', 'run', 'jump'].includes(props.pose))
const lying = computed(() => props.pose === 'rest' || props.pose === 'sleep')
const seated = computed(() => ['idle', 'wave', 'think', 'land'].includes(props.pose))
const fox = useTemplateRef<SVGSVGElement>('fox')

// 仅在可跟随时按帧更新视线，避免每次移动都触发整张 SVG 的响应式渲染。
watchEffect((cleanup) => {
  const el = fox.value
  if (!el || (!props.follow && !props.playful) || props.reduced || !['idle', 'rest', 'wave', 'think'].includes(props.pose)) return
  const direction = props.facing === 'left' ? -1 : 1
  const motion = window.matchMedia('(prefers-reduced-motion: reduce)')
  const pointer = createFoxPointer()
  const follow = !!props.follow, playful = !!props.playful && (props.pose === 'idle' || props.pose === 'rest')
  let frame = 0, relax = 0, finish = 0, x = 0, y = 0, held = false
  const reset = () => {
    cancelAnimationFrame(frame)
    clearTimeout(relax)
    clearTimeout(finish)
    pointer.reset()
    el.classList.remove('petting')
    frame = 0
    el.style.removeProperty('--look-x')
    el.style.removeProperty('--look-y')
  }
  const look = (event: PointerEvent) => {
    if (event.pointerType === 'touch' || motion.matches) return
    x = event.clientX
    y = event.clientY
    held = !!event.buttons
    if (frame) return
    frame = requestAnimationFrame(() => {
      frame = 0
      const rect = el.getBoundingClientRect()
      const dx = x - rect.x - rect.width / 2
      const dy = y - rect.y - rect.height * (lying.value ? .7 : .4)
      if (!rect.width) return
      const now = performance.now()
      if (pointer.move(dx / rect.width, dy / rect.width, now, playful && !held)) {
        el.classList.add('petting')
        finish = window.setTimeout(() => el.classList.remove('petting'), 1400)
      }
      const look = pointer.sample(now, follow, playful)
      el.style.setProperty('--look-x', String(direction * look.x))
      el.style.setProperty('--look-y', String(look.y))
      clearTimeout(relax)
      relax = window.setTimeout(reset, 2400)
    })
  }
  document.addEventListener('pointermove', look, { passive: true })
  document.addEventListener('pointerleave', reset)
  window.addEventListener('blur', reset)
  motion.addEventListener('change', reset)
  cleanup(() => {
    reset()
    document.removeEventListener('pointermove', look)
    document.removeEventListener('pointerleave', reset)
    window.removeEventListener('blur', reset)
    motion.removeEventListener('change', reset)
  })
})

// 坐姿、行走、伏卧和被提起时，头部使用不同的颈部支点。
const head = computed(() => {
  if (moving.value) return 'translate(66 45) scale(.76)'
  if (lying.value) return 'translate(60 65) scale(.78)'
  if (props.pose === 'hide') return 'translate(50 73) scale(.82)'
  if (props.pose === 'drag') return 'translate(50 35) scale(.8)'
  return 'translate(50 34) scale(.78)'
})
</script>

<template>
  <svg ref="fox" class="kit-fox" :class="[pose, { reduced, moving, lying }]" viewBox="0 0 100 90" fill="none" aria-hidden="true" focusable="false">
    <defs>
      <radialGradient :id="id + '-fur'" cx=".57" cy=".24" r=".79">
        <stop stop-color="#ffb14e" /><stop offset=".55" stop-color="#ff8029" /><stop offset="1" stop-color="#d74415" />
      </radialGradient>
      <linearGradient :id="id + '-cream'" x2="0" y2="1">
        <stop stop-color="#fffdf5" /><stop offset=".65" stop-color="#fff3d9" /><stop offset="1" stop-color="#f5c397" />
      </linearGradient>
      <linearGradient :id="id + '-red'" x2=".24" y2="1">
        <stop stop-color="#ff5b41" /><stop offset=".5" stop-color="#ef3226" /><stop offset="1" stop-color="#b41425" />
      </linearGradient>
      <linearGradient :id="id + '-boots'" x2="0" y2="1">
        <stop stop-color="#a73e22" /><stop offset=".42" stop-color="#70301f" /><stop offset="1" stop-color="#432021" />
      </linearGradient>
    </defs>
    <ellipse v-if="!['jump', 'drag'].includes(pose)" cx="49" cy="87.8" rx="29" ry="2.2" fill="#461b14" opacity=".16" />
    <g v-memo="[pose, facing, seasonal, perched]" :transform="facing === 'left' ? 'translate(100 0) scale(-1 1)' : undefined">
      <g class="body">
        <g v-if="pose !== 'hide' && pose !== 'sleep'" class="tail-base">
          <g class="tail">
            <path d="M46 69C24 70 35 42 7 29C6 41-6 62 12 76Q28 89 46 77Z" :fill="paint('fur')" stroke="#c04b1f" stroke-width="1.1" />
            <path d="M7 29C6 41 1 44 3 57L9 52 10 58 16 50 22 53 23 46Q18 35 7 29Z" :fill="paint('cream')" stroke="#da9059" stroke-width=".8" />
            <path d="M10 60Q14 74 30 76Q13 77 10 60" fill="#ffbc5c" />
          </g>
        </g>

        <template v-if="moving">
          <g v-for="(x, i) in [36, 57, 29, 50]" :key="x" :transform="`translate(${x} 65)`">
            <g class="leg" :class="i === 1 || i === 2 ? 'reach' : 'push'">
              <path d="M-6-6Q-6 9-4 18H4L6-6Z" :fill="i < 2 ? '#b94618' : paint('fur')" />
              <path d="M-5 12Q0 14 5 12L4 17Q10 18 8 23H-3Q-6 22-5 12" :fill="paint('boots')" />
            </g>
          </g>
          <path d="M21 68C18 46 42 47 61 50L62 69C48 82 38 68 21 68Z" :fill="paint('fur')" stroke="#ca4815" />
          <path d="M36 69Q52 71 56 58L63 68Q57 80 36 69Z" :fill="paint('cream')" />
        </template>
        <template v-else-if="lying">
          <path d="M14 79C16 51 54 54 69 71L70 87H25Q13 87 14 79" :fill="paint('fur')" stroke="#c84716" />
        </template>
        <g v-else-if="seated" class="seated">
          <g v-for="s in [-1, 1]" :key="s" :transform="`translate(${50 + s * 13} 72) scale(${s} 1)`">
            <path d="M-8 11Q-11-12 1-10C11-10 11 7 7 12Z" :fill="paint('fur')" stroke="#cd501d" />
            <path d="M-6 13C-6 4 8 5 10 12C11 19-6 19-6 13Z" :fill="paint('boots')" />
            <path d="M5 13V16M1 13V16" stroke="#442322" stroke-linecap="round" />
          </g>
          <path d="M37 47Q29 60 34 78C37 93 64 93 66 78Q71 59 63 47Z" :fill="paint(seasonal ? 'red' : 'fur')" />
          <path v-if="!seasonal" d="M50 52C37 53 36 81 50 82C64 81 63 53 50 52" :fill="paint('cream')" />
          <g v-for="s in [-1, 1]" :key="s" :transform="`translate(${50 + s * 11} 59) scale(${s} 1)`">
            <g :class="s === 1 ? 'near' : 'far'">
              <path d="M-4 0C-7 5-5 7-7 22L1 24Q8 9 5 0Q2-7-4 0Z" :fill="paint(seasonal ? 'red' : 'fur')" stroke="#b9491a" />
              <g v-if="perched" class="hanging">
                <path d="M-7 20Q-3 23 1 21Q3 31 0 35Q-1 38-3 37Q-6 40-8 37Q-12 36-10 28Z" :fill="paint('boots')" />
                <path d="M-7 33L-8 36M-3 33V36" stroke="#382126" stroke-linecap="round" />
              </g>
              <g v-else>
                <path d="M-7 20Q3 18 3 27Q3 31-9 30Q-13 29-7 20" :fill="paint('boots')" />
                <path d="M-7 27V29M-3 27V29" stroke="#382126" stroke-linecap="round" />
              </g>
            </g>
          </g>
        </g>
        <g v-else-if="pose !== 'hide'" class="torso">
          <g v-for="x in [41, 58]" :key="x" :transform="`translate(${x} 72)`">
            <g class="foot">
              <path d="M-7-1L-6 11H6L7-1Z" :fill="paint('fur')" />
              <path d="M-6 5Q1 8 6 5L6 9Q12 10 9 15Q8 17 5 16Q2 18-1 16Q-7 17-7 13Z" :fill="paint('boots')" />
              <path d="M4 12Q6 13 5 16M-2 12Q0 13-1 16" stroke="#3e1c1d" stroke-width="1.2" stroke-linecap="round" />
            </g>
          </g>
          <path d="M38 51Q30 61 32 73C34 83 63 85 67 74Q69 61 62 51Z" :fill="paint('fur')" stroke="#b94118" />
          <path d="M48 58C41 67 40 76 51 79C64 80 66 69 59 58L55 64Z" :fill="paint('cream')" />
          <g v-for="sign in [-1, 1]" :key="sign" :transform="`translate(${50 + sign * 13} 61) scale(${sign} 1)`">
            <g class="arm" :class="sign === 1 ? 'near' : 'far'">
              <path d="M-4 1Q-6 8-1 13Q7 18 7 10Q7 2 3-1Z" :fill="paint('fur')" stroke="#be4319" />
              <path d="M-3 9Q3 11 7 7C10 11 9 16 6 15Q4 18 2 16Q-1 17-1 14Q-5 14-3 9Z" :fill="paint('boots')" />
              <path d="M5 12Q6 13 6 15M1 13Q2 14 2 16" stroke="#432021" stroke-linecap="round" />
            </g>
          </g>
        </g>
        <g v-if="pose !== 'hide' && !lying" :transform="moving ? 'translate(58 57) rotate(-43)' : 'translate(50 52)'" class="scarf">
          <path d="M-9 1Q-17 17-28 9L-23 8-25 3Q-18 7-13-2" :fill="paint('red')" />
          <path d="M-17-5Q1-1 16-6Q20-2 16 3Q3 10-17 4Q-21 1-17-5Z" :fill="paint('red')" stroke="#a6161a" />
          <path d="M-15 1Q-6 4 4 2" stroke="#ff8763" stroke-linecap="round" stroke-width="1.3" />
          <path d="M3 1L8 4 8 9 3 12-2 9-2 4Z" fill="#ffc830" stroke="#ae4713" />
          <path d="M0 5L3 7 6 5M0 7.5L3 9.5 6 7.5" stroke="#fff6ce" stroke-width="1.3" />
        </g>

        <g :transform="head">
          <g class="look"><g class="head">
            <g v-for="sign in [-1, 1]" :key="sign" :transform="`scale(${sign} 1)`">
              <g class="ear" :class="{ back: sign < 0 }">
                <path d="M8-14C12-21 23-31 28-29Q32-25 28-5L22 2Z" :fill="paint('fur')" stroke="#af401c" stroke-width="1.3" />
                <path d="M13-12Q20-22 26-24Q28-19 24-5Z" fill="#853030" />
                <path d="M15-11Q21-19 24-19L23-9 20-11 21-6Z" fill="#ffac84" />
              </g>
            </g>
            <path d="M-29 3Q-25-16-7-18L-10-22-2-20 3-24 4-20Q24-18 28-1L32 6 27 6 30 11C22 25-17 25-30 10L-27 9-32 6Z" :fill="paint('fur')" stroke="#c84819" stroke-width="1.2" stroke-linejoin="round" />
            <path d="M-28 0Q-9 1 3 10Q18 2 27 0L32 6 27 7 30 10C24 23-15 26-31 10L-26 9-32 6Z" :fill="paint('cream')" />
            <path d="M-27 11Q-7 22 12 17Q-10 23-27 11" fill="#fffcf6" />
            <path d="M-16-6Q-14-11-10-9M12-9Q16-11 18-7" stroke="#ffebbe" stroke-width="2.5" stroke-linecap="round" />
            <g v-for="x in [-10, 15]" :key="x" :transform="`translate(${x} 2)`">
              <path v-if="pose === 'sleep' || pose === 'celebrate'" :d="pose === 'sleep' ? 'M-5 1Q0 6 5 1' : 'M-5 2Q0-5 5 2'" stroke="#452024" stroke-width="2.6" stroke-linecap="round" />
              <g v-else class="eye">
                <ellipse rx="4.8" ry="6.1" fill="#fff4dc" />
                <g class="pupil">
                  <ellipse cx=".5" rx="4.4" ry="5.7" fill="#351e23" />
                  <path d="M-2.5 2Q0 5 4 1Q2 8-2.5 2" fill="#b76230" />
                  <circle cx="-.9" cy="-2.2" r="1.8" fill="white" /><circle cx="2.6" cy=".7" r=".85" fill="#fff0ca" />
                </g>
              </g>
            </g>
            <path d="M-21 8L-17 9M20 9L24 8" stroke="#ff937a" stroke-width="3.3" stroke-linecap="round" />
            <path d="M-1 8Q-1 5 7 7C10 9 4 13 3 12Q0 11-1 8Z" fill="#382028" />
            <path d="M1 8L3 7.7" stroke="#fff1dc" stroke-linecap="round" />
            <ellipse v-if="pose === 'drag'" cx="3" cy="15" rx="2" ry="2.2" fill="#582322" />
            <path v-else-if="pose === 'wave' || pose === 'celebrate'" d="M-1 13Q3 14 8 12Q5 21-1 13" fill="#eb6754" stroke="#783226" stroke-width="1.1" />
            <path v-else d="M-2 13Q1 15 3 12Q5 15 8 13" stroke="#733029" stroke-width="1.4" stroke-linecap="round" />
            <g v-if="seasonal">
              <path d="M-18-17C-27-35 8-41 17-17L6-13Q-8-28-18-17Z" :fill="paint('red')" stroke="#bc2022" />
              <path d="M-12-26Q-14-24-13-19L-6-19" fill="#ab1520" />
              <path d="M-18-18Q-2-26 18-19Q22-16 18-12Q0-17-16-11Q-21-12-18-18" :fill="paint('cream')" stroke="#e6a773" />
              <circle cx="-19" cy="-21" r="5.3" :fill="paint('cream')" stroke="#e6a773" />
            </g>
          </g></g>
        </g>

        <g v-if="pose === 'wave' || pose === 'celebrate'" transform="translate(71 59)">
          <g class="paw">
            <path d="M-7 6Q-2 2 0-6L7-5Q6 6-4 9" :fill="paint('fur')" stroke="#be4319" />
            <path d="M-1-4C-4-13 0-13 2-11Q5-16 7-11Q12-12 9-5Q5 0-1-4" :fill="paint('boots')" />
            <ellipse cx="4" cy="-6" rx="2.4" ry="1.8" fill="#ffaf8b" />
            <circle cx=".5" cy="-9.3" r="1" fill="#ffaf8b" />
            <circle cx="4.1" cy="-10.8" r="1.1" fill="#ffaf8b" />
            <circle cx="7.7" cy="-9" r="1" fill="#ffaf8b" />
          </g>
        </g>
        <path v-if="pose === 'think'" d="M61 65Q58 60 54 55C47 51 50 42 57 46Q65 49 66 61Z" :fill="paint('boots')" />
        <g v-if="lying || pose === 'hide'">
          <g v-for="x in [39, 64]" :key="x" :transform="`translate(${x + (lying ? 5 : 0)} 85)`">
            <path d="M-7 2C-9-7 7-9 7 2Q6 6-5 4Z" :fill="paint('boots')" />
            <path d="M-2 0V3M2 0V3" stroke="#b4704b" stroke-width="1.2" stroke-linecap="round" />
          </g>
        </g>
        <g v-if="pose === 'sleep'">
          <path d="M20 64C-2 74 15 102 68 82Q62 75 40 76Q23 78 20 64Z" :fill="paint('fur')" stroke="#c84c1b" />
          <path d="M42 76Q61 73 68 82Q59 87 43 88L46 84 41 82 46 80Z" :fill="paint('cream')" />
        </g>
      </g>
    </g>
    <g v-if="pose === 'think'" fill="#7187b1">
      <circle v-for="n in 3" :key="n" class="dot" :cx="facing === 'left' ? 7 : 93" :cy="37 - n * 7" :r="1.4 + n * .44" :style="{ animationDelay: (n * .16) + 's' }" />
    </g>
    <g v-if="pose === 'celebrate'" fill="#ffb817">
      <path class="spark" d="M11 17L13 25 19 27 13 29 11 36 9 29 3 27 9 25Z" />
      <path class="spark" d="M89 6L91 12 96 14 91 16 89 22 87 16 82 14 87 12Z" />
    </g>
    <path v-if="pose === 'sleep'" class="snore" d="M72 24H78L72 31H78M82 10H91L82 20H91" stroke="#8097ba" stroke-linejoin="round" stroke-linecap="round" stroke-width="2.6" />
  </svg>
</template>

<style scoped>
.kit-fox { display: block; width: 100%; height: 100%; pointer-events: none; overflow: visible; --pace: .69s; }
.look { transform: translate(calc(var(--look-x, 0) * 2.5px), calc(var(--look-y, 0) * 1.8px)) rotate(calc(var(--look-x, 0) * 4deg)); transition: transform .16s ease-out; }
.pupil { transform: translate(calc(var(--look-x, 0) * 1.3px), calc(var(--look-y, 0) * 1.1px)); transition: transform .09s ease-out; }
.body { transform-origin: 50px 89px; }
.hanging { transform-origin: -3px 21px; animation: dangle 2.6s ease-in-out infinite; }
.far .hanging { animation-delay: -.8s; }
.head { animation: breathe 3.4s ease-in-out infinite; }
.ear { transform-origin: 20px -8px; animation: flick 6.1s ease-in-out infinite; }
.ear.back { animation-duration: 7.3s; animation-delay: -4s; }
.eye { animation: blink 9.6s linear infinite; }
.tail, .tail-base { transform-origin: 39px 73px; }
.tail { animation: swish 2.3s ease-in-out infinite; }
.moving .tail-base { transform: translate(-9px, -11px) rotate(-19deg) scale(.55, .72); }
.moving .tail { animation-duration: var(--pace); }
.moving .leg { animation: stride var(--pace) ease-in-out infinite; }
.moving .reach { animation-delay: calc(var(--pace) * -.5); }
.moving .body { animation: trot calc(var(--pace) / 2) ease-in-out infinite; }
.moving .head { animation: none; transform: rotate(5deg); }
.run { --pace: .39s; }
.run .tail-base, .jump .tail-base { transform: translate(-10px, -10px) rotate(-44deg) scale(.5); }
.jump .body { animation: none; transform: translateY(-5px) rotate(-6deg); }
.jump .leg { animation: none; transform: rotate(47deg); }
.jump .reach { transform: rotate(-47deg); }
.land .body { animation: squash .32s cubic-bezier(.22,.61,.36,1) both; }
.drag .body { transform-origin: 50px 18px; animation: swing 1.05s ease-in-out infinite; }
.drag .torso { transform-origin: 50px 52px; transform: scale(.88, 1.07); }
.drag .tail-base { transform: translate(6px, -2px) rotate(-77deg) scale(.6, .6); }
.drag .head { animation: none; }
.drag .arm { animation: dangle .62s ease-in-out infinite; }
.drag .near { animation-delay: -.2s; }
.lying .tail-base { transform: translate(-10px, 1px) rotate(-10deg) scale(.64); }
.lying .head { animation-duration: 4.6s; }
.sleep .head { transform-origin: 0 22px; animation: snooze 3.5s ease-in-out infinite; }
.snore { animation: float 3.5s ease-in-out infinite; }
.wave .near, .think .near { visibility: hidden; }
.wave .paw { animation: wave .56s ease-in-out infinite; }
.wave .head { animation: none; transform: rotate(-8deg); }
.think .head { animation: none; transform: rotate(-12deg) translateY(-1px); }
.dot { animation: pulse 1.3s ease-in-out infinite; }
.celebrate .body { animation: hop .56s ease-in-out infinite; }
.celebrate .arm { transform: rotate(-115deg); }
.spark { transform-box: fill-box; transform-origin: center; animation: sparkle .6s ease-in-out infinite alternate; }
.spark + .spark { animation-delay: -.24s; }
.hide { overflow: hidden; }
.hide .head { animation: peek 4s ease-in-out infinite; }
.petting .ear { animation: none; transform: rotate(28deg); }
.petting .eye { animation: none; transform: scaleY(.12); }
.petting .head { animation: nuzzle .7s ease-in-out infinite; }
.petting .tail { animation-duration: .6s; }
.reduced * { animation: none !important; transition: none; }
@media (prefers-reduced-motion: reduce) {
  .kit-fox * { animation: none !important; transition: none; }
}

@keyframes nuzzle { 0%, 100% { transform: rotate(-8deg); } 50% { transform: translateY(-2px) rotate(8deg); } }
@keyframes breathe { 50% { transform: translateY(2px) rotate(3.5deg); } }
@keyframes flick { 0%, 68%, 78%, 100% { transform: rotate(0); } 71% { transform: rotate(14deg); } 74% { transform: rotate(-5deg); } }
@keyframes blink { 0%, 12%, 14.5%, 46%, 48.5%, 50%, 52.5%, 81%, 83.5%, 100% { transform: scaleY(1); } 13%, 47%, 51%, 82% { transform: scaleY(.08); } }
@keyframes swish { 0%, 100% { transform: rotate(-6deg); } 50% { transform: rotate(13deg); } }
@keyframes stride { 0%, 100% { transform: rotate(-33deg); } 25% { transform: translateY(1px); } 50% { transform: rotate(34deg); } 75% { transform: translateY(-6px); } }
@keyframes trot { 50% { transform: translateY(-3px) rotate(-2deg); } }
@keyframes squash { 0% { transform: scale(1.16,.7); } 58% { transform: scale(.98,1.04); } 100% { transform: none; } }
@keyframes swing { 0%, 100% { transform: rotate(10deg); } 50% { transform: rotate(-10deg); } }
@keyframes dangle { 0%, 100% { transform: rotate(-25deg); } 50% { transform: rotate(8deg); } }
@keyframes snooze { 0%, 100% { transform: rotate(-6deg); } 50% { transform: rotate(-6deg) scaleY(.93); } }
@keyframes float { 0%, 100% { opacity: 0; transform: translate(-4px, 6px); } 55% { opacity: 1; } 90% { opacity: 0; transform: translate(1px, -4px); } }
@keyframes wave { 0%, 100% { transform: rotate(-16deg); } 50% { transform: rotate(31deg); } }
@keyframes pulse { 50% { opacity: .2; } }
@keyframes hop { 0%, 100% { transform: scale(1.08,.9); } 46% { transform: translateY(-7px) rotate(-5deg); } }
@keyframes sparkle { from { transform: scale(.4) rotate(-12deg); } to { transform: scale(1.1) rotate(12deg); } }
@keyframes peek { 0%, 100% { transform: translateY(4px); } 43%, 68% { transform: translateY(-6px) rotate(5deg); } }
</style>
