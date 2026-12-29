import {
  AnimationMixer, Bone, Euler, LoopOnce, Mesh, OrthographicCamera, Quaternion, SkinnedMesh,
  type BufferGeometry, type Group, type Material, type Skeleton, type Texture,
} from 'three'
import type { GLTF } from 'three/addons/loaders/GLTFLoader.js'

export type FoxAsset = Pick<GLTF, 'scene' | 'animations'>

export function createFoxCamera() {
  // 点击区在中心，宽 4、高 3.6。与 KitFox.vue 的画布同步，上下各留 1.5 给尾巴回摆。
  const camera = new OrthographicCamera(-3, 3, 5.1, -1.5, .1, 30)
  camera.position.set(0, .69, 9)
  camera.rotation.x = -.077
  return camera
}

export function releaseFox(scene: Group) {
  const geometries = new Set<BufferGeometry>(), materials = new Set<Material>(), skeletons = new Set<Skeleton>()
  const maps = new Set<Texture>()
  scene.traverse(object => {
    if (object instanceof SkinnedMesh) skeletons.add(object.skeleton)
    if (!(object instanceof Mesh)) return
    geometries.add(object.geometry)
    for (const mat of [object.material].flat()) {
      materials.add(mat)
      if (mat.map) maps.add(mat.map)
    }
  })
  // 身体、刘海和帽沿复用同一张绒毛贴图。释放显存后也关掉加载器解码的位图。
  for (const map of maps) {
    map.dispose()
    if (typeof ImageBitmap !== 'undefined' && map.image instanceof ImageBitmap) map.image.close()
  }
  for (const item of [...geometries, ...materials, ...skeletons]) item.dispose()
}

// Blender 时间轴上的标记对应连续的姿势帧。只在加载时采样一次，保留局部变换，
// 让父子关节沿弧线过渡，不在不同动作之间直接插值网格顶点。
export function readFoxRig({ scene, animations }: FoxAsset) {
  const meta = scene.getObjectByName('Kit')?.userData
  if (!meta?.poseNames || !meta.poseFPS || !animations[0]) throw new Error('Kit 模型缺少动作数据')
  const bones: Bone[] = []
  scene.traverse(node => {
    if (node instanceof Bone) bones.push(node)
    if (node instanceof SkinnedMesh) node.frustumCulled = false
  })
  function joint(name: string) {
    const bone = bones.find(node => node.name === name)
    if (!bone) throw new Error('Kit 模型缺少关节 ' + name)
    return bone
  }
  function snapshot() {
    return bones.map(b => ({ p: b.position.clone(), q: b.quaternion.clone(), s: b.scale.clone() }))
  }
  const frames = new Map<string, ReturnType<typeof snapshot>>()
  const mixer = new AnimationMixer(scene)
  const action = mixer.clipAction(animations[0]).setLoop(LoopOnce, 1)
  action.clampWhenFinished = true
  action.play()
  const names: string[] = meta.poseNames.split(',')
  for (const [i, name] of names.entries()) {
    mixer.setTime(i / meta.poseFPS)
    frames.set(name, snapshot())
  }
  mixer.stopAllAction()
  mixer.uncacheRoot(scene)
  const last = snapshot()
  function blend(name: string, weight = 1) {
    if (weight <= 0) return
    const frame = frames.get(name)
    if (!frame) throw new Error('Kit 模型缺少动作 ' + name)
    for (let i = 0; i < bones.length; i++) {
      const b = bones[i], { p, q, s } = frame[i]
      b.position.lerp(p, weight)
      b.quaternion.slerp(q, weight)
      b.scale.lerp(s, weight)
    }
  }
  function settle(weight: number) {
    for (let i = 0; i < bones.length; i++) {
      const b = bones[i], { p, q, s } = last[i]
      b.position.copy(p.lerp(b.position, weight))
      b.quaternion.copy(q.slerp(b.quaternion, weight))
      b.scale.copy(s.lerp(b.scale, weight))
    }
  }

  // 以绑定时的轴为准，同方向的摆动可沿弯曲尾骨逐段传递。
  const angles = new Euler(), delta = new Quaternion()
  function pivot(bone: Bone) {
    const bind = bone.getWorldQuaternion(new Quaternion()), inverse = bind.clone().invert()
    return (x: number, y: number, z: number) => {
      delta.setFromEuler(angles.set(x, y, z))
      bone.quaternion.multiply(inverse).multiply(delta).multiply(bind)
    }
  }
  return { joint, blend, settle, pivot }
}
