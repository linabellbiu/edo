<script setup lang="ts">
import { computed, ref } from "vue";
import { message } from "ant-design-vue";
import { Copy } from "lucide-vue-next";
import { selectAndCopyFullText } from "@/directives/copyFullText";

export interface AccessToken { network: "private" | "public"; token: string }
const props = defineProps<{ access: AccessToken }>();
const emit = defineEmits<{ close: [] }>();
const scope = computed(() => props.access.network === "private" ? "内网" : "公网");
const mode = ref("shell");
const modes = [{ label: "Shell 脚本", value: "shell" }, { label: "Docker Compose", value: "compose" }];
const compose = "docker compose -f docker-compose.agent.yml";
const command = computed(() => mode.value === "shell" ? "./edo.sh agent start"
  : compose + " run --rm register &&\n" + compose + " up -d");
const commandText = ref<HTMLElement>();

async function copy(kind: "命令" | "令牌") {
  const temporary = kind === "令牌" ? document.createElement("span") : undefined;
  const target = temporary || commandText.value;
  if (!target) return;
  if (temporary) {
    // 内网 HTTP 可能没有 Clipboard API，仅在主动复制时临时创建可选文本。
    temporary.style.cssText = "position:fixed;left:-9999px;user-select:text";
    temporary.textContent = props.access.token;
    document.body.append(temporary);
  }
  try {
    if (await selectAndCopyFullText(target)) message.success(kind + "已复制");
    else message.warning("复制失败，请手动选择并复制");
  } finally {
    temporary?.remove();
  }
}
</script>

<template>
  <a-modal open title="接入构建机" :width="560" :mask-closable="false" :keyboard="true" :footer="null" @cancel="emit('close')">
    <div class="join-steps">
      <div class="step-row">
        <strong>1. 在构建机的 EDO 目录执行</strong>
        <a-segmented v-model:value="mode" :options="modes" aria-label="接入方式" />
      </div>
      <div class="command">
        <code ref="commandText">{{ command }}</code>
        <a-button size="small" aria-label="复制命令" title="复制命令" @click="copy('命令')"><Copy :size="14" /></a-button>
      </div>
      <strong>2. 在终端输入控制面地址，再粘贴{{ scope }}令牌</strong>
      <div class="credential">
        <a-input-password :value="access.token" readonly autocomplete="off" :aria-label="scope + '令牌'" />
        <a-button type="primary" @click="copy('令牌')"><Copy :size="14" />复制令牌</a-button>
      </div>
      <div class="actions"><span class="muted">关闭后无法再次查看令牌</span><a-button @click="emit('close')">关闭</a-button></div>
    </div>
  </a-modal>
</template>

<style scoped>
.join-steps { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; color: var(--edo-text); }
.step-row, .command, .credential, .actions { display: flex; align-items: center; gap: 8px; }
.step-row { flex-wrap: wrap; justify-content: space-between; }
.join-steps strong { font-weight: 600; }
.command { padding: 10px 12px; margin-bottom: 6px; border: 1px solid var(--edo-border); border-radius: 6px; background: var(--edo-surface-soft); }
.command code { flex: 1; min-width: 0; white-space: pre-wrap; user-select: text; line-height: 1.65; }
code { font-size: 13px; overflow-wrap: anywhere; }
.muted { color: var(--edo-muted); font-size: 12px; }
.credential :deep(.ant-input-affix-wrapper) { min-width: 0; flex: 1; }
.actions { justify-content: space-between; }
</style>
