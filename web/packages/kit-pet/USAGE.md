# Kit Pet

小狐狸的 Blender 模型、骨骼动作、接触阴影、拖动和停靠都在这个目录。宿主决定点击后做什么，提供可停靠的元素，管理用户偏好。库不读取账号、路由或本地存储，也不调用业务接口。

## 本地安装

在本仓库的 `web` 已安装前端依赖后，进入 `web/packages/kit-pet` 运行以下命令。

```sh
npm pack --pack-destination /tmp
```

在另一个支持 ESM 和 CSS 的前端项目中安装生成的文件。

```sh
npm install /tmp/edo-kit-pet-0.0.0.tgz
```

安装包已编译，包含类型、样式、模型和兼容图片。Vue 入口需要 Vue 3.5 或更高的 3.x 版本。EDO 直接导入本目录的 `index.ts`，日常开发无需打包。

## Vue 组件

在页面顶层放一个 `<KitPet />` 即可。默认停在右下角，传入 `anchor` 后停在目标元素上沿。

```vue
<script setup lang="ts">
import { shallowRef } from 'vue'
import { KitPet, type KitPetInstance } from '@edo/kit-pet'

const anchor = shallowRef<HTMLButtonElement>()
const pet = shallowRef<KitPetInstance>()
</script>

<template>
  <button ref="anchor" style="position:fixed;right:24px;bottom:24px" @click="pet?.react('sleep')">
    让小狐狸睡觉
  </button>
  <KitPet ref="pet" :anchor="anchor" aria-label="小狐狸" @click="pet?.react('wave')" />
</template>
```

要在同一个 Vue 应用的多个页面使用，可以通过插件注册组件。注册后在模板中使用 `<KitPet />`，插件本身不会插入元素。

```ts
import KitPetPlugin from '@edo/kit-pet'
app.use(KitPetPlugin)
```

| 设置 | 作用 |
| --- | --- |
| `anchor`、`endInset`、`pinned` | 指定停靠元素、中心距右边缘的像素数、松手后是否直接返回。默认在元素上沿居中 |
| `height`、`enabled`、`seasonal` | 高度默认 82 像素。关闭组件会释放资源。可启用冬装 |
| `sleep`、`reduced` | 默认空闲 75 秒入睡。减少动态默认跟随系统，关闭呼吸动画与呼噜符号 |
| `follow`、`playful`、`dodge`、`flying` | 分别控制视线跟随、抚摸、让开下方控件和归位跳跃 |
| `getPerches`、`resetKey` | 松手时查询临时落点，默认取带 `data-kit-perch` 的元素。变更 `resetKey` 会归位 |

点击事件携带原始鼠标事件。组件实例提供 `element`、`dragging`、`goHome()`、`jumpToElement(element)` 和 `syncPosition()`。
调用 `react(动作, 持续毫秒数)` 可切换 `wave`、`think`、`celebrate`、`hide`、`rest` 和 `sleep`。睡眠默认持续到唤醒，其余动作默认持续 1600 毫秒。

可在宿主上设置 `--kit-pet-z-index`、`--kit-pet-drag-z-index`、`--kit-pet-snore-color` 和 `--kit-pet-snore-outline`。组件使用固定定位，祖先有变换或裁剪时可用 Vue 的 `Teleport` 挂到 `body`。

## 只渲染三维模型

`@edo/kit-pet/renderer` 可在没有 Vue 的项目使用。画布宽高比为 10∶11，四周预留动作空间。宿主自行负责定位、拖动、呼噜文字和无 WebGL 2 时的替代显示。

```ts
import { mountKitFox, type FoxOptions } from '@edo/kit-pet/renderer'

const canvas = document.querySelector('canvas')!
const options: FoxOptions = {
  pose: 'idle', facing: 'left', seasonal: false, reduced: false,
}
const controller = new AbortController()
const view = await mountKitFox(canvas, options, controller.signal)
if (view) {
  options.pose = 'sleep'
  view.request()
}
```

修改同一个 `options` 对象后调用 `view.request()`。没有 WebGL 2 时返回 `undefined`。卸载时调用 `controller.abort()` 可以取消加载或释放已加载的模型，也可直接调用 `view?.dispose()`。
