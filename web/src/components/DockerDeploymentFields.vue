<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Copy, Plus, Trash2 } from 'lucide-vue-next'
import { selectAndCopyFullText } from '@/directives/copyFullText'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import { emptyDockerPort, type DockerDeploymentDraft } from '@/utils/dockerDeployment'

const props = defineProps<{ form: DockerDeploymentDraft; disabled?: boolean }>()
const { t } = useI18n()
const updateVariables = [
  ['${EDO_CONTAINER_ID}', 'target'], ['${EDO_CONTAINER_NAME}', 'name'],
  ['${EDO_IMAGE}', 'image'], ['${EDO_PREVIOUS_IMAGE}', 'previous'],
  ['${EDO_APPLICATION_ID}', 'app'], ['${EDO_DEPLOYMENT_ID}', 'release'], ['${EDO_DEPLOYMENT_TARGET_ID}', 'destination'],
]
const example = 'docker stop --timeout 20 "${EDO_CONTAINER_ID}"'
const exampleElement = ref<HTMLElement>()
async function copyExample() {
  if (exampleElement.value && await selectAndCopyFullText(exampleElement.value)) message.success(t('dockerUpdate.copied'))
  else message.warning(t('dockerUpdate.failed'))
}

function addDockerPort() {
  props.form.docker_port_mappings.push(emptyDockerPort())
}

function removeDockerPort(index: number) {
  if (index === 0) {
    props.form.docker_port_mappings.splice(0, 1, emptyDockerPort())
    return
  }
  props.form.docker_port_mappings.splice(index, 1)
}

function addDockerVariable() {
  props.form.docker_environment_variables.push({ name: '', value: '' })
}

function addDockerVolume() {
  props.form.docker_volume_mounts.push({ type: 'volume', source: '', target: '', read_only: true })
}
</script>

<template>
  <div class="runtime-inputs">
    <div class="runtime-input-block">
      <header>
        <span><strong>端口映射<DeploymentFieldHelp text="端口留空时不对外发布。默认监听 127.0.0.1，内置部署使用 bridge 网络和 unless-stopped 重启策略。多服务互联请使用 Docker Compose。" label="端口映射说明" /></strong></span>
        <a-button :disabled="disabled" class="edo-button-soft" size="small" @click="addDockerPort"><Plus :size="14" />添加端口</a-button>
      </header>
      <div v-for="(port, index) in form.docker_port_mappings" :key="`port-${index}`" class="docker-row docker-port-input-row">
        <a-input :disabled="disabled" v-model:value="port.host_ip" placeholder="监听地址" />
        <a-input-number :disabled="disabled" v-model:value="port.host_port" :min="1" :max="65535" placeholder="宿主机端口" />
        <a-input-number :disabled="disabled" v-model:value="port.container_port" :min="1" :max="65535" placeholder="容器端口" />
        <a-select :disabled="disabled" v-model:value="port.protocol" aria-label="协议" :options="[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]" />
        <a-button :disabled="disabled" type="text" danger aria-label="删除端口" @click="removeDockerPort(index)"><Trash2 :size="15" /></a-button>
      </div>
    </div>

    <div class="runtime-input-block update-settings">
      <header>
        <div class="update-title">
          <strong>{{ t('dockerUpdate.force') }}</strong>
          <DeploymentFieldHelp :text="t('dockerUpdate.forceHelp')" :label="t('dockerUpdate.force')" />
          <a-switch :disabled="disabled" v-model:checked="form.docker_force_update" :aria-label="t('dockerUpdate.force')" />
        </div>
      </header>
      <a-form-item>
        <template #label>
          <span>{{ t('dockerUpdate.command') }}
            <a-popover :trigger="['hover','focus','click']" placement="top">
              <template #content>
                <div class="update-help">
                  <p>{{ t('dockerUpdate.scope') }}</p>
                  <dl><template v-for="[key, label] in updateVariables" :key="key">
                    <dt><code>{{ key }}</code></dt><dd>{{ t('dockerUpdate.' + label) }}</dd>
                  </template></dl>
                  <header><strong>{{ t('dockerUpdate.sample') }}</strong>
                    <a-button size="small" type="text" @click="copyExample"><Copy :size="13" />{{ t('dockerUpdate.copy') }}</a-button>
                  </header>
                  <pre ref="exampleElement">{{ example }}</pre>
                  <p>{{ t('dockerUpdate.risk') }}</p>
                </div>
              </template>
              <button type="button" class="update-help-trigger" :aria-label="t('dockerUpdate.help')" @click.stop>?</button>
            </a-popover>
          </span>
        </template>
        <a-textarea :disabled="disabled" v-model:value="form.docker_update_script" :aria-label="t('dockerUpdate.command')" :auto-size="{minRows: 2, maxRows: 8}" :placeholder="t('dockerUpdate.placeholder')" spellcheck="false" />
      </a-form-item>
    </div>

    <a-collapse class="docker-advanced" :bordered="false">
      <a-collapse-panel key="advanced" header="容器高级配置">
        <div class="runtime-input-block">
          <header>
            <span><strong>环境变量<DeploymentFieldHelp text="填写变量名和值。配置会随方案保存，请勿填写密码、令牌等敏感信息。" label="环境变量说明" /></strong></span>
            <a-button :disabled="disabled" class="edo-button-soft" size="small" @click="addDockerVariable"><Plus :size="14" />添加变量</a-button>
          </header>
          <div v-for="(item, index) in form.docker_environment_variables" :key="`env-${index}`" class="docker-row docker-key-value-row">
            <a-input :disabled="disabled" v-model:value="item.name" placeholder="变量名，例如 APP_ENV" />
            <a-input v-if="disabled" value="••••••" disabled aria-label="变量值" />
            <a-input v-else v-model:value="item.value" placeholder="变量值" />
            <a-button :disabled="disabled" type="text" danger aria-label="删除环境变量" @click="form.docker_environment_variables.splice(index, 1)"><Trash2 :size="15" /></a-button>
          </div>
          <p v-if="!form.docker_environment_variables.length" class="input-empty">未设置环境变量</p>
        </div>

        <div class="runtime-input-block">
          <header>
            <span><strong>命名卷<DeploymentFieldHelp text="此处由 EDO 创建隔离的命名卷。挂载已有卷或宿主机目录请使用自定义 Docker 命令。" label="命名卷说明" /></strong></span>
            <a-button :disabled="disabled" class="edo-button-soft" size="small" @click="addDockerVolume"><Plus :size="14" />添加挂载</a-button>
          </header>
          <div v-for="(item, index) in form.docker_volume_mounts" :key="`volume-${index}`" class="docker-volume-row">
            <a-input :disabled="disabled" v-model:value="item.source" placeholder="卷标识，例如 data" />
            <a-input :disabled="disabled" v-model:value="item.target" placeholder="容器路径，例如 /data" />
            <a-checkbox :disabled="disabled" v-model:checked="item.read_only">只读</a-checkbox>
            <a-button :disabled="disabled" type="text" danger aria-label="删除卷挂载" @click="form.docker_volume_mounts.splice(index, 1)"><Trash2 :size="15" /></a-button>
          </div>
          <p v-if="!form.docker_volume_mounts.length" class="input-empty">未挂载命名卷</p>
        </div>

        <div class="runtime-input-block">
          <header><span><strong>自定义 Docker 命令<DeploymentFieldHelp text="用一条 docker run 替代内置参数。镜像须用 ${EDO_IMAGE}，容器名可用 ${EDO_CONTAINER_NAME}。串联的 Shell 命令远程以 SSH 账号执行，本地在临时容器中执行。特权模式、host 网络和挂载可能影响宿主机。DinD 挂载路径以目标 Docker 环境为准。" label="自定义 Docker 命令说明" /></strong></span></header>
          <a-form-item label="Docker run 命令（可选）">
            <a-textarea :disabled="disabled" v-model:value="form.docker_deployment_script" :rows="5" placeholder="docker run -d --name ${EDO_CONTAINER_NAME} ${EDO_IMAGE}" />
          </a-form-item>
        </div>

        <div class="runtime-input-block">
          <div class="health-toggle"><span><strong>自定义健康检查<DeploymentFieldHelp text="关闭时优先使用镜像内置 HEALTHCHECK；否则只确认容器持续运行。" label="自定义健康检查说明" /></strong></span><a-switch :disabled="disabled" v-model:checked="form.docker_health_enabled" aria-label="自定义健康检查" /></div>
          <template v-if="form.docker_health_enabled">
            <a-form-item label="检查命令参数（每行一个）" required>
              <a-textarea :disabled="disabled" v-model:value="form.docker_health_command" :rows="3" placeholder="例如：&#10;wget&#10;--spider&#10;http://127.0.0.1:8080/health" />
            </a-form-item>
            <div class="health-grid">
              <a-form-item label="间隔（秒）"><a-input-number :disabled="disabled" v-model:value="form.docker_health_interval" :min="2" :max="3600" /></a-form-item>
              <a-form-item label="超时（秒）"><a-input-number :disabled="disabled" v-model:value="form.docker_health_timeout" :min="1" :max="300" /></a-form-item>
              <a-form-item label="失败次数"><a-input-number :disabled="disabled" v-model:value="form.docker_health_retries" :min="1" :max="20" /></a-form-item>
              <a-form-item label="启动宽限（秒）"><a-input-number :disabled="disabled" v-model:value="form.docker_health_start_period" :min="0" :max="3600" /></a-form-item>
            </div>
          </template>
        </div>
      </a-collapse-panel>
    </a-collapse>
  </div>
</template>

<style scoped>
.runtime-inputs{container-type:inline-size;min-width:0;display:grid;gap:10px;margin-bottom:12px}
.runtime-input-block{min-width:0;padding:13px 14px 2px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface)}
.runtime-input-block>header{display:flex;align-items:flex-start;justify-content:space-between;gap:12px;margin-bottom:10px}
.runtime-input-block>header>.ant-btn{flex-shrink:0}
.runtime-input-block>.ant-form-item{margin-bottom:12px}
.update-title{display:flex;align-items:center;flex-wrap:wrap;row-gap:6px}
.update-title .ant-switch{margin-left:10px}
.update-settings textarea{font-family:var(--edo-font-mono,monospace);font-size:12px}
.update-help-trigger{width:22px;height:22px;margin-left:4px;padding:0;border:1px solid var(--edo-border);border-radius:50%;background:transparent;color:var(--edo-muted);cursor:help}
.update-help-trigger:is(:hover,:focus-visible){color:var(--edo-primary);border-color:currentColor}
.update-help{display:grid;gap:8px;width:min(386px,calc(100vw - 54px));max-height:65vh;overflow:auto;font-size:12px;line-height:1.55;color:var(--edo-text)}
.update-help p,.update-help dd,.update-help dl,.update-help pre{margin:0}
.update-help dl{display:grid;grid-template-columns:minmax(0,max-content) minmax(66px,1fr);gap:4px 12px;align-items:center}
.update-help dt,.update-help dd{min-width:0;overflow-wrap:anywhere}
.update-help dd,.update-help p:last-child{color:var(--edo-muted)}
.update-help header{display:flex;justify-content:space-between;align-items:center}
.update-help code,.update-help pre{white-space:pre-wrap;overflow-wrap:anywhere;font-family:var(--edo-font-mono,monospace);user-select:text}
.update-help pre{background:var(--edo-surface-soft);border-radius:6px;padding:8px}
.docker-row{display:grid;align-items:center;gap:8px;margin-bottom:8px}
.docker-port-input-row{grid-template-columns:minmax(0,1fr) 112px 112px 86px 32px}
.docker-port-input-row :deep(.ant-input-number){width:100%}
.docker-key-value-row{grid-template-columns:minmax(0,1fr) minmax(0,1.4fr) 32px}
.docker-volume-row{display:grid;align-items:center;grid-template-columns:minmax(0,1fr) minmax(0,1.35fr) auto 32px;gap:8px;margin-bottom:8px}
.input-empty{margin:4px 0 10px;padding:12px;border:1px dashed var(--edo-border);border-radius:8px;color:var(--edo-muted);background:var(--edo-surface-soft);font-size:12px;text-align:center}
.docker-advanced{border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface-soft)}
.docker-advanced :deep(.ant-collapse-header){align-items:center!important;padding:13px 14px!important;font-weight:650}
.docker-advanced :deep(.ant-collapse-content-box){display:grid;gap:10px;padding:0 10px 10px!important}
.health-toggle{display:flex;align-items:flex-start;justify-content:space-between;gap:16px;margin:2px 0 12px}
.health-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:8px}
.health-grid :deep(.ant-input-number){width:100%}
@container (max-width: 540px){
  .docker-port-input-row{grid-template-columns:repeat(2,minmax(0,1fr)) 32px}
  .docker-port-input-row>:first-child{grid-column:span 2}
  .docker-port-input-row>:nth-child(4){grid-column:1/3;grid-row:3}
  .docker-port-input-row>:last-child{grid-row:1;grid-column:3}
  .docker-volume-row,.health-grid{grid-template-columns:repeat(2,minmax(0,1fr))}
  .docker-volume-row>:last-child{justify-self:end}
}
@container (max-width: 340px){
  .docker-key-value-row{grid-template-columns:minmax(0,1fr) 32px}
  .docker-key-value-row>:nth-child(2){grid-column:1/-1;grid-row:2}
}
</style>
