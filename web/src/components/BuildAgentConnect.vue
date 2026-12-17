<script setup lang="ts">
import { computed, nextTick, ref } from "vue";
import { message } from "ant-design-vue";
import { Copy } from "lucide-vue-next";
import { selectAndCopyFullText } from "@/directives/copyFullText";

export interface AccessToken { network: "private" | "public"; token: string }
const props = defineProps<{
  network: AccessToken["network"];
  access?: AccessToken;
  saving: boolean;
  disabled: boolean;
  create: () => Promise<void>;
}>();
const emit = defineEmits<{ close: []; "update:network": [network: AccessToken["network"]] }>();
const networks = [{ label: "内网令牌", value: "private" }, { label: "公网令牌", value: "public" }];
const scope = computed(() => (props.access?.network ?? props.network) === "private" ? "内网" : "公网");
const mode = ref("shell");
const modes = [{ label: "Shell 脚本", value: "shell" }, { label: "Docker Compose", value: "compose" }];
const compose = "docker compose -f docker-compose.agent.yml";
const command = computed(() => mode.value === "shell" ? "./edo.sh agent start"
  : compose + " pull --policy missing agent docker-builder &&\n" +
    compose + " run --rm register --if-missing &&\n" + compose + " up -d");
const commandText = ref<HTMLElement>();

function chooseNetwork(value: unknown) {
  if (!props.saving && !props.access && (value === "private" || value === "public")) emit("update:network", value);
}

async function createAndCopy() {
  if (props.saving) return;
  if (!props.access) {
    if (props.disabled) return;
    await props.create();
    await nextTick();
  }
  if (props.access) await copy("令牌");
}

async function copy(kind: "命令" | "令牌") {
  const token = props.access?.token;
  if (kind === "令牌" && !token) return;
  const temporary = kind === "令牌" ? document.createElement("span") : undefined;
  const target = temporary || commandText.value;
  if (!target) return;
  if (temporary) {
    // 内网 HTTP 可能没有 Clipboard API，仅在主动复制时临时创建可选文本。
    temporary.style.cssText = "position:fixed;left:-9999px;user-select:text";
    temporary.textContent = token ?? "";
    document.body.append(temporary);
  }
  try {
    if (await selectAndCopyFullText(target)) message.success(kind + "已复制");
    else message.warning(kind === "令牌" ? "复制失败，请点击复制令牌重试或显示后手动复制" : "复制失败，请手动选择并复制");
  } finally {
    temporary?.remove();
  }
}
</script>

<template>
  <section class="join-section" aria-label="启动命令">
    <div class="option-row">
      <span>启动命令</span>
      <a-segmented v-model:value="mode" :options="modes" aria-label="接入方式" />
    </div>
    <div class="command">
      <code ref="commandText">{{ command }}</code>
      <a-button size="small" aria-label="复制命令" title="复制命令" @click="copy('命令')"><Copy :size="14" /></a-button>
    </div>
    <div class="muted">在构建机的 EDO 目录执行。镜像就绪后，在终端输入控制面地址，再粘贴令牌。</div>
  </section>
  <section class="join-section" aria-label="构建机令牌">
    <div class="option-row">
      <span>令牌类型</span>
      <a-segmented :value="access?.network ?? network" :options="networks" :disabled="saving || !!access"
        aria-label="令牌类型" @change="chooseNetwork" />
      <span class="muted">{{ scope === '内网' ? '仅限内网控制面' : '仅限公网控制面，建议使用 HTTPS' }}</span>
    </div>
    <a-input-password :value="access?.token ?? ''" readonly autocomplete="off" :aria-label="scope + '令牌'"
      placeholder="创建后显示令牌，关闭后无法再次查看" :visibility-toggle="!!access" />
    <div v-if="access" class="muted" role="status">已创建构建机。关闭后无法再次查看令牌。</div>
    <div v-else class="muted">仅接入可信主机。构建机可读取分配给它的源码、构建变量和推送凭据。</div>
    <div class="actions">
      <a-button :disabled="saving" @click="emit('close')">{{ access ? "关闭" : "取消" }}</a-button>
      <a-button type="primary" :loading="saving" :disabled="!access && disabled" @click="createAndCopy">
        <Copy :size="14" />{{ access ? "复制令牌" : "创建并复制令牌" }}
      </a-button>
    </div>
  </section>
</template>

<style scoped>
.join-section { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; padding-top: 12px; border-top: 1px solid var(--edo-border); color: var(--edo-text); }
.option-row, .command, .actions { display: flex; align-items: center; gap: 8px; }
.option-row { flex-wrap: wrap; gap: 6px 12px; }
.command { padding: 8px 10px; border: 1px solid var(--edo-border); border-radius: 6px; background: var(--edo-surface-soft); }
.command code { flex: 1; min-width: 0; white-space: pre-wrap; user-select: text; line-height: 1.5; }
code { font-size: 13px; overflow-wrap: anywhere; }
.muted { color: var(--edo-muted); font-size: 12px; line-height: 1.6; }
.actions { justify-content: flex-end; margin-top: 6px; }
</style>
