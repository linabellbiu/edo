import type { Plugin } from 'vue'
import KitPet from './src/KitPet.vue'

export { KitPet }
export type KitPetInstance = InstanceType<typeof KitPet>
export type { Reaction } from './src/types'
export { captureKitPointer } from './src/kitPointer'

// 宿主可自行导入组件。只有显式调用 app.use 时才注册全局组件。
const KitPetPlugin: Plugin = {
  install(app) { app.component('KitPet', KitPet) },
}
export default KitPetPlugin
