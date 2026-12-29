import { BufferGeometry, Color, Euler, Float32BufferAttribute, Quaternion, Vector3, type Object3D } from 'three'

// 肩部跟着身体呼吸，坐下时腕部以落脚面为准。两节前肢跟随肘和腕，掌趾本身不拉伸。
export function createForelegPose(body: Object3D, head: Object3D, arm: Object3D, upper: Object3D,
  lower: Object3D, hand: Object3D, s: number) {
  const down = new Vector3(0, -1, 0), origin = new Vector3(), dir = new Vector3()
  const elbow = new Vector3(), wrist = new Vector3(), rotation = new Euler()
  const inverse = new Quaternion(), desired = new Quaternion(), previous = new Quaternion()
  function span(bone: Object3D, start: Vector3, end: Vector3) {
    dir.subVectors(end, start)
    bone.position.lerpVectors(start, end, .5)
    bone.scale.y = dir.length() / 2 + .123
    bone.quaternion.setFromUnitVectors(down, dir.normalize())
  }
  function support(planted: number, overhang: number, sway: number, forward: number, lift: number) {
    if (planted > 0) {
      // 按钮上前爪探过边缘，地面上则翻腕，肉垫向下。
      wrist.set(s * (.33 - .049 * overhang), .166 + overhang * (-.029 + .012 * sway) + lift, .744 + .052 * sway * overhang + forward)
      inverse.copy(body.quaternion).multiply(arm.quaternion).invert()
      wrist.sub(body.position).sub(dir.copy(arm.position).applyQuaternion(body.quaternion)).applyQuaternion(inverse)
      hand.position.lerp(wrist, planted)
      rotation.set(-Math.PI / 2 * (1 - overhang) + (.12 + .16 * sway) * overhang, s * .13, -.055 * s * overhang, 'YXZ')
      desired.setFromEuler(rotation).premultiply(inverse)
      hand.quaternion.slerp(desired, planted)
    }
    elbow.copy(hand.position).multiplyScalar(.45)
    elbow.x += s * (.055 + .044 * planted)
    elbow.z -= .05 + .093 * planted
  }
  function touchFace(rub: number, wipe: number, ponder: number) {
    // 理毛沿脸颊来回擦拭，思考时托住下巴。前爪跟随头部转向，另一爪保持支撑。
    const lift = Math.max(rub, ponder)
    if (lift > 0) {
      const arc = Math.sin(lift * Math.PI)
      if (ponder > rub) {
        wrist.set(s * .285, -.845, .754)
        rotation.set(.48, .05 * s, s * 3.47)
      } else {
        wrist.set(s * (.57 + .082 * wipe), -.54 + .139 * wipe, .886)
        rotation.set(.08, .24 * s, s * (3.4 + .15 * wipe))
      }
      inverse.copy(arm.quaternion).invert()
      wrist.multiply(head.scale).applyQuaternion(head.quaternion).add(head.position).sub(arm.position)
      wrist.x += s * .235 * arc
      wrist.z += .26 * arc
      hand.position.lerp(wrist.applyQuaternion(inverse), lift)
      desired.setFromEuler(rotation).premultiply(head.quaternion).premultiply(inverse)
      hand.quaternion.slerp(desired, lift)
      elbow.lerp(wrist.multiplyScalar(.45), lift)
      elbow.x += s * .214 * lift
      elbow.y -= .277 * lift
      elbow.z -= .13 * lift
    }
  }
  function finish(dt: number) {
    // 从垂爪过渡到翻掌时接近半圈，限制每秒转角，避免插值的最短路径换向时突然翻腕。
    desired.copy(arm.quaternion).multiply(hand.quaternion)
    if (dt > 0) {
      previous.rotateTowards(desired, dt * 10)
      hand.quaternion.copy(arm.quaternion).invert().multiply(previous)
    } else previous.copy(desired)
    span(upper, origin, elbow)
    span(lower, elbow, hand.position)
  }
  return { support, touchFace, finish }
}

// 从腕部或脚跟向趾尖依次放样，每圈依次是纵深、半宽、下沿、上沿和毛色。
type Section = [number, number, number, number, string]

export function createPawGeometry(front: boolean) {
  const vertices: number[] = [], colors: number[] = [], indices: number[] = []
  const segments = 16, color = new Color()
  const wrist = '#9b4423', coat = '#643025', tip = '#834431', seam = '#381921', pad = '#ff9a84'
  function loft(x: number, rings: Section[], slope = 0) {
    const start = vertices.length / 3
    for (const [i, [z, radius, bottom, top, tone]] of rings.entries()) {
      color.set(tone)
      for (let j = 0; j < segments; j++) {
        const a = 2 * Math.PI * j / segments, v = Math.sin(a)
        // 脚底稍平，脚背拱起，趾缝背光处压暗。
        const h = v < 0 ? -Math.pow(-v, .56) : v
        vertices.push(x + slope * z + radius * Math.cos(a), (bottom + top + (top - bottom) * h) / 2, z)
        const light = .68 + .32 * Math.abs(v)
        colors.push(color.r * light, color.g * light, color.b * light)
        if (!i) continue
        const prev = start + (i - 1) * segments
        const p = prev + j, q = prev + (j + 1) % segments
        if (i > 1) indices.push(p, q, p + segments)
        if (i < rings.length - 1) indices.push(q, q + segments, p + segments)
      }
    }
  }

  loft(0, front ? [
    [-.14, 0, 0, 0, wrist], [-.086, .142, -.125, .132, wrist],
    [0, .158, -.13, .145, coat], [.118, .205, -.142, .15, coat],
    [.2, .203, -.122, .137, coat], [.26, .15, -.081, .082, seam], [.28, 0, 0, 0, seam],
  ] : [
    [-.21, 0, -.042, -.042, coat], [-.18, .135, -.15, .084, coat],
    [-.09, .192, -.19, .157, wrist], [.035, .2, -.19, .175, wrist],
    [.153, .237, -.19, .118, coat], [.24, .205, -.18, .065, seam], [.315, 0, -.078, -.078, seam],
  ])
  if (front) {
    // 内侧拇趾和掌心肉垫，翻腕时朝向观众。
    loft(-.125, [[0, 0, -.05, -.05, coat], [.076, .076, -.123, .046, coat],
      [.137, .077, -.128, .038, tip], [.194, 0, -.071, -.071, tip]], -.51)
    loft(0, [[.013, 0, -.122, -.122, pad], [.088, .11, -.164, -.107, pad],
      [.153, .102, -.166, -.112, pad], [.213, 0, -.113, -.113, pad]])
  }
  for (const s of [-1, 0, 1]) {
    const x = s * (front ? .108 : .134), end = (front ? .382 : .446) - (s ? .043 : 0)
    if (front) {
      loft(x, [[.129, 0, 0, 0, coat], [.215, .078, -.103, .125, coat],
        [end - .086, .081, -.109, .113, tip], [end - .034, .063, -.09, .072, tip],
        [end, 0, -.021, -.021, seam]], .094 * s)
      loft(x, [[end - .128, 0, -.09, -.09, pad], [end - .089, .047, -.127, -.085, pad],
        [end - .047, .038, -.115, -.072, pad], [end - .024, 0, -.065, -.065, pad]], .094 * s)
    } else {
      loft(x, [[.093, 0, -.03, -.03, coat], [.2, .086, -.17, .091, coat],
        [end - .122, .099, -.19, .081, tip], [end - .056, .091, -.182, .056, tip],
        [end - .018, .063, -.153, -.004, coat], [end, 0, -.081, -.081, seam]], .056 * s)
    }
  }
  // 每个爪子只有一份带顶点颜色的网格，左右共用。
  const geometry = new BufferGeometry()
  geometry.setAttribute('position', new Float32BufferAttribute(vertices, 3))
  geometry.setAttribute('color', new Float32BufferAttribute(colors, 3))
  geometry.setIndex(indices)
  geometry.computeVertexNormals()
  if (front) geometry.rotateX(Math.PI / 2)
  return geometry
}
