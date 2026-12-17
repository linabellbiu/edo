<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { message } from "ant-design-vue";
import { Plus, RefreshCw } from "lucide-vue-next";

import client from "@/api/client";
import { apiErrorMessage } from "@/api/resources";
import BuildAgentConnect, { type AccessToken } from "@/components/BuildAgentConnect.vue";
import PageToolbar from "@/components/PageToolbar.vue";

interface Machine {
  id: string;
  name: string;
  enabled: boolean;
  capacity: number;
  effective_capacity: number;
  load_limit: number;
  active: number;
  online: boolean;
  ready: boolean;
  platform: string;
  cpu: number;
  memory: number;
  last_seen?: string;
}
interface Endpoints { private: string; public: string }
interface Settings {
  endpoints?: Endpoints;
  version: number;
  required: boolean;
  workspace_image: string;
  enabled: boolean;
  wait_seconds: number;
  heartbeat_seconds: number;
  offline_seconds: number;
  nodes: Machine[];
  queued: number;
}

const props = defineProps<{ editable: boolean }>();
const endpoint = "/settings/build-agents";
const state = ref<Settings>();
const form = reactive({ enabled: false, workspace_image: "", wait_seconds: 5, heartbeat_seconds: 5, offline_seconds: 10 });
const node = reactive({ id: "", name: "", capacity: 1, load_limit: 90, enabled: true });
const endpoints = reactive<Endpoints>({ private: "", public: "" });
const addressMissing = computed(() => !node.id && !endpoints.private.trim() && !endpoints.public.trim());
const addressHint = "请填写构建机可访问的控制面 IP 或域名，不能使用 Docker 宿主机别名";
function isDockerHost(address: string) {
  try {
    return new URL(address).hostname.toLowerCase().replace(/\.+$/, "") === "host.docker.internal";
  } catch {
    return false;
  }
}
const privateBlocked = computed(() => !node.id && isDockerHost(endpoints.private));
const publicBlocked = computed(() => !node.id && isDockerHost(endpoints.public));
const invalidNode = computed(() => !node.name.trim() || !Number.isInteger(node.capacity) || node.capacity < 1 || node.capacity > 32
  || !Number.isInteger(node.load_limit) || node.load_limit < 1 || node.load_limit > 100);
const editing = ref(false), saving = ref(false), loading = ref(false);
const tokens = ref<AccessToken[]>([]);
watch(() => props.editable, editable => { if (!editable) tokens.value = []; });
const error = ref(""), conflict = ref(false);
const invalid = computed(() => ![form.wait_seconds, form.heartbeat_seconds, form.offline_seconds].every(n => Number.isInteger(n) && n > 0)
  || form.wait_seconds > 60 || form.heartbeat_seconds > 60 || form.offline_seconds > 600 || form.offline_seconds <= form.heartbeat_seconds);
const dirty = computed(() => !!state.value && (Object.keys(form) as (keyof typeof form)[]).some(key => form[key] !== state.value![key]));
let disposed = false, reading = false, read = 0, timer: ReturnType<typeof setInterval> | undefined;
const request = new AbortController();

function apply(data: Settings) {
  state.value = data;
  const { enabled, workspace_image, wait_seconds, heartbeat_seconds, offline_seconds } = data;
  Object.assign(form, { enabled, workspace_image, wait_seconds, heartbeat_seconds, offline_seconds });
  conflict.value = false;
  error.value = "";
}
async function load(manual = true) {
  if (saving.value || reading) return;
  reading = true;
  const revision = ++read;
  loading.value = manual;
  try {
    const { data } = await client.get<Settings>(endpoint, { signal: request.signal });
    if (disposed || revision !== read) return;
    if (manual || !state.value || (!dirty.value && !editing.value)) apply(data);
    else if (data.version !== state.value.version) conflict.value = true;
    else {
      state.value.nodes = data.nodes;
      state.value.queued = data.queued;
      error.value = "";
    }
  } catch (err) {
    if (!disposed && revision === read) error.value = apiErrorMessage(err);
  } finally {
    if (revision === read) { loading.value = false; reading = false; }
  }
}
function initialAddresses(): Endpoints {
  const saved = state.value?.endpoints;
  if (saved?.private || saved?.public) {
    return { private: isDockerHost(saved.private) ? "" : saved.private, public: isDockerHost(saved.public) ? "" : saved.public };
  }
  const { hostname, origin } = window.location;
  // 仅建议当前访问入口，不把浏览器回环、未指定地址或容器自身地址当作远程入口。
  if (isDockerHost(origin) || /^(localhost|127\..*|0\.0\.0\.0|\[::1?\])$/i.test(hostname)) return { private: "", public: "" };
  const local = /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|169\.254\.|\[(f[cd]|fe[89ab]))|(\.local|\.lan|\.internal)$/i.test(hostname)
    || (!hostname.includes(".") && !hostname.includes(":"));
  return local ? { private: origin, public: "" } : { private: "", public: origin };
}
function edit(item?: Machine) {
  if (!item) Object.assign(endpoints, initialAddresses());
  Object.assign(node, item ? { id: item.id, name: item.name, enabled: item.enabled, capacity: item.capacity, load_limit: item.load_limit }
    : { id: "", name: "", capacity: 1, load_limit: 90, enabled: true });
  editing.value = true;
}
async function save(method: "post" | "put" | "delete", id: string, values: object) {
  if (disposed || !props.editable || !state.value || saving.value || conflict.value) return;
  saving.value = true;
  loading.value = false;
  reading = false;
  ++read;
  try {
    const { data } = await client.request<{ settings: Settings; tokens?: AccessToken[] }>({
      url: endpoint + (id ? "/" + id : ""), method,
      data: { ...values, ...(method === "post" ? { endpoints: { ...endpoints } } : {}), expected_version: state.value.version },
    });
    if (disposed || !props.editable) return;
    apply(data.settings);
    editing.value = false;
    if (data.tokens?.length) tokens.value = data.tokens;
    else if (method === "post") message.error("控制面未返回接入令牌，请检查版本是否一致");
    else message.success(method === "delete" ? "已移除构建机" : "已保存");
  } catch (err) {
    if (!disposed) message.error(apiErrorMessage(err));
  } finally { saving.value = false; }
}
function status(item: Machine) {
  if (!item.enabled) return "已暂停";
  if (!item.last_seen) return "等待连接";
  if (!item.online) return "离线";
  if (!item.ready) return "构建引擎或负载采集未就绪";
  if (!item.effective_capacity) return "负载达到上限，暂停接收新任务";
  return item.effective_capacity < item.capacity ? "在线，已按负载降低并发" : "在线";
}
onMounted(() => {
  void load();
  timer = setInterval(() => { if (!document.hidden) void load(false); }, 5000);
});
onBeforeUnmount(() => {
  disposed = true;
  request.abort();
  clearInterval(timer);
  tokens.value = [];
});
</script>

<template>
  <section class="vben-card agent-panel">
    <template v-if="state">
      <div class="agent-controls">
        <label>当前项目使用独立构建机
          <a-switch v-model:checked="form.enabled" :disabled="!editable || state.required || saving" />
        </label>
        <label v-if="form.enabled">自定义构建工具链 <a-input v-model:value="form.workspace_image" :disabled="!editable || saving" :maxlength="512" style="width: min(270px, 100%)" /></label>
        <span v-if="state.required" class="agent-note">控制面已关闭内置构建器</span>
        <span v-else-if="form.enabled" class="agent-note">没有可用构建机时，任务排队等待</span>
      </div>
      <div class="agent-controls timing">
        <span>全局设置</span>
        <label>长轮询等待 <a-input-number v-model:value="form.wait_seconds" :min="1" :max="60" :precision="0" :disabled="!editable || saving" /> 秒</label>
        <label>心跳间隔 <a-input-number v-model:value="form.heartbeat_seconds" :min="1" :max="60" :precision="0" :disabled="!editable || saving" /> 秒</label>
        <label>离线判定 <a-input-number v-model:value="form.offline_seconds" :min="1" :max="600" :precision="0" :disabled="!editable || saving" /> 秒</label>
        <a-button v-if="editable" type="primary" :disabled="!dirty || invalid || conflict || !form.workspace_image.trim()" :loading="saving && !editing" @click="save('put', '', form)">保存</a-button>
        <span v-if="invalid" role="alert">请填写有效秒数，离线判定时间须大于心跳间隔</span>
      </div>
    </template>
    <PageToolbar>
      <template #filters>
        <span>项目构建机</span>
        <span v-if="state" class="agent-note">{{ state.nodes.length }} 台 · 排队 {{ state.queued }} 个任务</span>
        <span v-if="conflict || error" role="alert">{{ conflict ? "设置已变更，请刷新后重试" : error }}</span>
      </template>
      <a-button :loading="loading" :disabled="saving || editing" @click="load()"><RefreshCw :size="14" />{{ dirty ? "放弃更改并刷新" : "刷新" }}</a-button>
      <a-button v-if="editable" type="primary" :disabled="!state || saving || dirty || conflict" @click="edit()"><Plus :size="14" />添加构建机</a-button>
    </PageToolbar>
    <a-table v-if="state" size="small" :data-source="state.nodes" row-key="id" :pagination="false" :scroll="{ x: 730 }">
      <a-table-column title="构建机" key="name">
        <template #default="{ record }">
          <span class="machine-name">{{ record.name }}</span>
          <a-tooltip :title="status(record)" :trigger="['hover', 'focus', 'click']">
            <span class="agent-dot" tabindex="0" role="img" :aria-label="status(record)"
              :class="{ good: record.enabled && record.ready && record.online, bad: record.enabled && record.last_seen && (!record.online || !record.ready) }" />
          </a-tooltip>
          <span v-if="!record.enabled" class="agent-note">已暂停</span>
        </template>
      </a-table-column>
      <a-table-column title="平台" key="platform"><template #default="{ record }">{{ record.platform || "—" }}</template></a-table-column>
      <a-table-column title="占用 / 最大并发" key="active">
        <template #default="{ record }">
          <a-tooltip :title="`当前并发上限 ${record.effective_capacity}，CPU 或内存达到 ${record.load_limit}% 时暂停接单`" :trigger="['hover','focus','click']">
            <span tabindex="0">{{ record.active }} / {{ record.capacity }}
              <span v-if="record.online && record.enabled && record.ready && record.effective_capacity < record.capacity" class="agent-note">
                {{ record.effective_capacity ? `当前限 ${record.effective_capacity}` : "负载过高" }}
              </span>
            </span>
          </a-tooltip>
        </template>
      </a-table-column>
      <a-table-column title="CPU" key="cpu"><template #default="{ record }">{{ record.online ? record.cpu.toFixed(1) + "%" : "—" }}</template></a-table-column>
      <a-table-column title="内存" key="memory"><template #default="{ record }">{{ record.online ? record.memory.toFixed(1) + "%" : "—" }}</template></a-table-column>
      <a-table-column title="最后心跳" key="last"><template #default="{ record }">{{ record.last_seen ? new Date(record.last_seen).toLocaleString() : "等待连接" }}</template></a-table-column>
      <a-table-column v-if="editable" title="操作" key="action" align="right" :width="164">
        <template #default="{ record }">
          <a-space :size="6">
            <a-button size="small" :disabled="dirty || conflict || saving" @click="edit(record)">编辑</a-button>
            <a-popconfirm v-if="!record.enabled" title="移除后，原令牌立即失效。确认移除？" ok-text="移除" cancel-text="取消" :ok-button-props="{ danger: true }" @confirm="save('delete', record.id, {})">
              <a-button size="small" danger :disabled="dirty || conflict || saving || !!record.active">移除</a-button>
            </a-popconfirm>
          </a-space>
        </template>
      </a-table-column>
    </a-table>
    <a-modal v-model:open="editing" :title="node.id ? '编辑构建机' : '添加构建机'" :width="400" :confirm-loading="saving"
      :mask-closable="false" :closable="!saving" :keyboard="!saving" :cancel-button-props="{ disabled: saving }"
      :ok-button-props="{ disabled: invalidNode || addressMissing || privateBlocked || publicBlocked || conflict }" ok-text="保存" cancel-text="取消"
      @ok="save(node.id ? 'put' : 'post', node.id, node)">
      <a-form layout="vertical">
        <a-form-item label="名称"><a-input v-model:value="node.name" :maxlength="64" /></a-form-item>
        <template v-if="!node.id">
          <a-form-item label="控制面内网地址" :validate-status="privateBlocked ? 'error' : undefined" :help="privateBlocked ? addressHint : undefined">
            <a-input v-model:value="endpoints.private" placeholder="例如 http://192.168.1.10:8080" :maxlength="1024" allow-clear />
          </a-form-item>
          <a-form-item label="控制面公网地址" :validate-status="publicBlocked ? 'error' : undefined" :help="publicBlocked ? addressHint : undefined"
            extra="至少填一个构建机可访问的地址。下次添加时自动填入。">
            <a-input v-model:value="endpoints.public" placeholder="https://edo.example.com" :maxlength="1024" allow-clear />
          </a-form-item>
        </template>
        <div class="agent-controls">
          <a-form-item label="最大并发"><a-input-number v-model:value="node.capacity" :min="1" :max="32" :precision="0" /></a-form-item>
          <a-form-item label="负载上限"><a-input-number v-model:value="node.load_limit" :min="1" :max="100" :precision="0" /> %</a-form-item>
          <a-form-item label="接收新任务"><a-switch v-model:checked="node.enabled" /></a-form-item>
        </div>
        <p class="agent-note">CPU 或内存使用率接近上限时逐步减少并发，达到上限后暂停接收新任务。</p>
        <p v-if="conflict" role="alert">设置已变更，请关闭并刷新后重试</p>
        <p v-else class="agent-note">仅接入可信主机。构建机可读取当前项目分配给它的源码、构建变量和推送凭据。</p>
      </a-form>
    </a-modal>
    <BuildAgentConnect v-if="editable && tokens.length" :tokens="tokens" @close="tokens = []" />
  </section>
</template>

<style scoped>
.agent-panel { padding: 16px; }
.agent-controls, .agent-controls label { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.agent-controls { gap: 12px 20px; }
.timing { margin: 16px 0; padding-bottom: 16px; border-bottom: 1px solid var(--edo-border); }
.timing :deep(.ant-input-number) { width: 74px; }
.agent-note { color: var(--edo-muted); }
.machine-name { overflow-wrap: anywhere; }
.agent-dot { display: inline-block; margin: 0 8px; width: 8px; height: 8px; border-radius: 50%; background: var(--edo-muted); vertical-align: middle; }
.good { background: var(--edo-success, #168456); }
.bad, [role="alert"] { color: var(--edo-danger, #c73349); }
.bad { background: currentColor; }
</style>
