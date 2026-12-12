import { createApp } from 'vue'
import { createPinia, defineStore } from 'pinia'
import { createI18n } from 'vue-i18n'
import { messages } from '/src/locales'
import Antd from 'ant-design-vue'
import DeploymentInstanceInlinePreview from './DeploymentInstanceInlinePreview.vue'
import '/src/styles/vben.css'
import '/src/styles/application-workspace.css'
import 'ant-design-vue/dist/reset.css'

const pinia = createPinia()
defineStore('preferences', { state: () => ({ theme: new URLSearchParams(location.search).get('theme') || 'light' }) })(pinia)
createApp(DeploymentInstanceInlinePreview).use(Antd).use(pinia)
  .use(createI18n({ legacy: false, locale: 'zh-CN', messages })).mount('#app')
