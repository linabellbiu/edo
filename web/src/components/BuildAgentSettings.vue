<script setup lang="ts">
import { subscribeDeliveryEvents } from "@/utils/deliveryEvents";
import EdoPagination from '@/components/EdoPagination.vue'
import { usePageSizePreference } from '@/composables/usePageSizePreference'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { message } from "ant-design-vue";
import { Plus, RefreshCw } from "lucide-vue-next";

import client from "@/api/client";
import { apiErrorMessage } from "@/api/resources";
import BuildAgentConnect, { type AccessToken } from "@/components/BuildAgentConnect.vue";
import PageToolbar from "@/components/PageToolbar.vue";

interface Machine {
  network?: AccessToken["network"];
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
interface Settings {
  version: number;
  required: boolean;
  enabled: boolean;
  wait_seconds: number;
  heartbeat_seconds: number;
  offline_seconds: number;
  total: number;
  nodes: Machine[];
  queued: number;
}

const props = defineProps<{ editable: boolean }>();
const endpoint = "/settings/build-agents";
const state = ref<Settings>();
const current = ref(1), pageSize = ref(10);
usePageSizePreference("build-agents", pageSize);
const pageKey = computed(() => current.value + ":" + pageSize.value);
const pageParams = () => ({ page: current.value, page_size: pageSize.value });
const receivedPage = ref("");
const rows = computed(() => receivedPage.value === pageKey.value ? state.value?.nodes ?? [] : []);
const form = reactive({ enabled: false, wait_seconds: 5, heartbeat_seconds: 5, offline_seconds: 10 });
const node = reactive({ id: "", name: "", capacity: 1, load_limit: 90, enabled: true });
const network = ref<AccessToken["network"]>("private");
const invalidNode = computed(() => !node.name.trim() || !Number.isInteger(node.capacity) || node.capacity < 1 || node.capacity > 32
  || !Number.isInteger(node.load_limit) || node.load_limit < 1 || node.load_limit > 100);
const editing = ref(false), saving = ref(false), loading = ref(false);
const error = ref(""), conflict = ref(false);
const busyNotice = "仍有任务占用，请等待任务结束后再删除";
const removal = ref<{ id: string; name: string; version: number }>();
const removalBlocked = computed(() => {
  const target = removal.value;
  if (!target) return "";
  const current = state.value?.nodes.find(item => item.id === target.id);
  if (!current || state.value?.version !== target.version || conflict.value) return "设置已变更，请刷新后重试";
  return current.active ? busyNotice : "";
});
const issued = ref<AccessToken>();
const locked = computed(() => saving.value || !!issued.value);
function closeEditor() {
  issued.value = undefined;
  editing.value = false;
}
watch(() => props.editable, editable => {
  if (!editable) {
    closeEditor();
    removal.value = undefined;
  }
}, { flush: "sync" });
const invalid = computed(() => ![form.wait_seconds, form.heartbeat_seconds, form.offline_seconds].every(n => Number.isInteger(n) && n > 0)
  || form.wait_seconds > 60 || form.heartbeat_seconds > 60 || form.offline_seconds > 600 || form.offline_seconds <= form.heartbeat_seconds);
const dirty = computed(() => !!state.value && (Object.keys(form) as (keyof typeof form)[]).some(key => form[key] !== state.value![key]));
let disposed = false, reading = false, read = 0;
let unsubscribe: (() => void) | undefined, pending: Settings | undefined;
const request = new AbortController();

function apply(data: Settings) {
  state.value = data;
  receivedPage.value = pageKey.value;
  const { enabled, wait_seconds, heartbeat_seconds, offline_seconds } = data;
  Object.assign(form, { enabled, wait_seconds, heartbeat_seconds, offline_seconds });
  conflict.value = false;
  error.value = "";
}
function receive(data: Settings) {
  if (disposed) return;
  if (reading || saving.value) { pending = data; return; }
  if (state.value && data.version < state.value.version) return;
  if (!state.value || (!dirty.value && !editing.value)) apply(data);
  else if (data.version !== state.value.version) conflict.value = true;
  else {
    state.value.nodes = data.nodes;
    state.value.total = data.total;
    receivedPage.value = pageKey.value;
    state.value.queued = data.queued;
    error.value = "";
  }
}
function flush() {
  const data = pending;
  pending = undefined;
  if (data) receive(data);
}
async function load(manual = true) {
  if (saving.value || reading) return;
  reading = true;
  const revision = ++read;
  loading.value = manual;
  try {
    const { data } = await client.get<Settings>(endpoint, { signal: request.signal, params: pageParams() });
    if (disposed || revision !== read) return;
    if (manual) apply(data);
    else pending ??= data;
  } catch (err) {
    if (!disposed && revision === read) error.value = apiErrorMessage(err);
  } finally {
    if (revision === read) { loading.value = false; reading = false; flush(); }
  }
}
function edit(item?: Machine) {
  issued.value = undefined;
  if (!item) network.value = "private";
  Object.assign(node, item ? { id: item.id, name: item.name, enabled: item.enabled, capacity: item.capacity, load_limit: item.load_limit }
    : { id: "", name: "", capacity: 1, load_limit: 90, enabled: true });
  editing.value = true;
}
function requestRemoval(item: Machine) {
  if (!state.value || !props.editable || saving.value || dirty.value || conflict.value || item.active) return;
  removal.value = { id: item.id, name: item.name, version: state.value.version };
}
async function save(method: "post" | "put" | "delete", id: string, values: object) {
  if (disposed || !props.editable || !state.value || saving.value || conflict.value) return;
  if (method === "delete" && (!id || removal.value?.id !== id || dirty.value || removalBlocked.value)) return;
  if (method === "post" && (!editing.value || issued.value || invalidNode.value)) return;
  saving.value = true;
  loading.value = false;
  reading = false;
  ++read;
  try {
    const { data } = await client.request<{ settings: Settings; token?: string; network?: AccessToken["network"] }>({
      url: endpoint + (id ? "/" + id : ""), method, params: pageParams(),
      data: { ...values, ...(method === "post" ? { network: network.value } : {}), expected_version: state.value.version },
    });
    if (disposed || !props.editable || (method === "post" && !editing.value)) return;
    apply(data.settings);
    if (method === "post" && data.token && data.network === network.value) {
      issued.value = { token: data.token, network: data.network };
      return;
    }
    closeEditor();
    removal.value = undefined;
    if (method === "post") message.error("控制面未返回匹配的接入令牌，请检查版本是否一致");
    else message.success(method === "delete" ? "已删除构建机" : "已保存");
  } catch (err) {
    if (!disposed) message.error(apiErrorMessage(err));
  } finally { saving.value = false; flush(); }
}
function status(item: Machine) {
  if (!item.enabled) return "已暂停";
  if (!item.last_seen) return "等待连接";
  if (!item.online) return "离线";
  if (!item.ready) return "构建引擎或负载采集未就绪";
  if (!item.effective_capacity) return "负载达到上限，暂停接收新任务";
  return item.effective_capacity < item.capacity ? "在线，已按负载降低并发" : "在线";
}
function changePage(page: number, size: number) {
  if (saving.value || editing.value || removal.value) return;
  current.value = page;
  pageSize.value = size;
}
watch(() => state.value?.total, total => {
  if (total != null) current.value = Math.min(current.value, Math.max(1, Math.ceil(total / pageSize.value)));
});
onMounted(() => {
  // 页面变化通过共享连接直接接收这一页的快照。断网或握手过慢时只补读一次。
  watch(pageKey, (key, _, cleanup) => {
    ++read;
    reading = false;
    loading.value = false;
    pending = undefined;
    const fallback = setTimeout(() => {
      if (!disposed && !document.hidden && receivedPage.value !== key) void load(false);
    }, 1000);
    cleanup(() => clearTimeout(fallback));
  }, { immediate: true });
  unsubscribe = subscribeDeliveryEvents({
    scope: () => ({ build_agents: [pageKey.value] }),
    state() {},
    event() {},
    snapshot(_, key, data) {
      if (key === pageKey.value) receive(data as Settings);
    },
  });
});
onBeforeUnmount(() => {
  disposed = true;
  request.abort();
  unsubscribe?.();
  issued.value = undefined;
});
</script>

<template>
  <section class="vben-card agent-panel">
    <template v-if="state">
      <div class="agent-controls">
        <label>当前项目使用独立构建机
          <a-switch v-model:checked="form.enabled" :disabled="!editable || state.required || saving" />
        </label>
        <span v-if="state.required" class="agent-note">控制面已关闭内置构建器</span>
        <span v-else-if="form.enabled" class="agent-note">没有可用构建机时，任务排队等待</span>
      </div>
      <div class="agent-controls timing">
        <span>全局设置</span>
        <label>长轮询等待 <a-input-number v-model:value="form.wait_seconds" :min="1" :max="60" :precision="0" :disabled="!editable || saving" /> 秒</label>
        <label>心跳间隔 <a-input-number v-model:value="form.heartbeat_seconds" :min="1" :max="60" :precision="0" :disabled="!editable || saving" /> 秒</label>
        <label>离线判定 <a-input-number v-model:value="form.offline_seconds" :min="1" :max="600" :precision="0" :disabled="!editable || saving" /> 秒</label>
        <a-button v-if="editable" type="primary" :disabled="!dirty || invalid || conflict" :loading="saving && !editing && !removal" @click="save('put', '', form)">保存</a-button>
        <span v-if="invalid" role="alert">请填写有效秒数，离线判定时间须大于心跳间隔</span>
      </div>
    </template>
    <PageToolbar>
      <template #filters>
        <span>项目构建机</span>
        <span v-if="state" class="edo-meta">
          <span class="edo-tag">{{ state.total }} 台</span>
          <span class="edo-tag" :data-tone="state.queued ? 'warning' : undefined">排队 {{ state.queued }} 个任务</span>
        </span>
        <span v-if="conflict || error" role="alert">{{ conflict ? "设置已变更，请刷新后重试" : error }}</span>
      </template>
      <a-button :loading="loading" :disabled="saving || editing" @click="load()"><RefreshCw :size="14" />{{ dirty ? "放弃更改并刷新" : "刷新" }}</a-button>
      <a-button data-kit-id="agent-create" v-if="editable" type="primary" :disabled="!state || saving || dirty || conflict" @click="edit()"><Plus :size="14" />添加构建机</a-button>
    </PageToolbar>
    <template v-if="state">
    <a-table size="small" :data-source="rows" row-key="id" :pagination="false" :scroll="{ x: 730 }">
      <a-table-column title="构建机" key="name">
        <template #default="{ record }">
          <span class="machine-name">{{ record.name }}</span>
          <a-tooltip :title="status(record)" :trigger="['hover', 'focus', 'click']">
            <span class="agent-dot" tabindex="0" role="img" :aria-label="status(record)"
              :class="{ good: record.enabled && record.ready && record.online, bad: record.enabled && record.last_seen && (!record.online || !record.ready) }" />
          </a-tooltip>
          <span v-if="record.network" class="agent-note">{{ record.network === 'private' ? '内网' : '公网' }}</span>
          <span v-if="!record.enabled" class="agent-note paused">已暂停</span>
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
      <a-table-column v-if="editable" title="操作" key="action" align="right" :width="128" fixed="right">
        <template #default="{ record }">
          <a-space :size="6">
            <a-button size="small" :disabled="dirty || conflict || saving" @click="edit(record)">编辑</a-button>
            <a-tooltip :title="record.active ? busyNotice : undefined">
              <a-button size="small" danger :disabled="dirty || conflict || saving || !!record.active" @click="requestRemoval(record)">删除</a-button>
            </a-tooltip>
          </a-space>
        </template>
      </a-table-column>
    </a-table>
    <EdoPagination :current="current" :page-size="pageSize" :total="state.total" :disabled="saving || editing || !!removal" @change="changePage" />
    </template>
    <a-modal v-if="editable && removal" open centered title="删除构建机" :width="420"
      ok-text="确认删除" cancel-text="取消" :ok-button-props="{ danger: true, disabled: !!removalBlocked }"
      :confirm-loading="saving" :cancel-button-props="{ disabled: saving }" :mask-closable="false"
      :closable="!saving" :keyboard="!saving" @cancel="removal = undefined" @ok="save('delete', removal.id, {})">
      <div v-if="removalBlocked" role="alert">{{ removalBlocked }}</div>
      <div v-else class="machine-name">确认删除构建机「{{ removal.name }}」？原接入令牌将立即失效，主机上的容器和文件会保留。</div>
    </a-modal>
    <a-modal v-if="editable" :open="editing" :title="node.id ? '编辑构建机' : '添加构建机'" :width="576" centered
      :mask-closable="false" :closable="!saving" :keyboard="!saving" :footer="null" destroy-on-close @cancel="closeEditor">
      <div class="machine-editor">
        <a-form class="machine-fields" layout="vertical" name="build-agent" :model="node" :disabled="locked">
          <a-form-item label="名称" name="name"><a-input v-model:value="node.name" :maxlength="64" autocomplete="off" /></a-form-item>
          <a-form-item label="最大并发" name="capacity"><a-input-number v-model:value="node.capacity" :min="1" :max="32" :precision="0" /></a-form-item>
          <a-form-item label="负载上限 (%)" name="load_limit"><a-input-number v-model:value="node.load_limit" :min="1" :max="100" :precision="0" /></a-form-item>
          <a-form-item label="接收新任务" name="enabled"><a-switch v-model:checked="node.enabled" /></a-form-item>
        </a-form>
        <div class="machine-hint">CPU 或内存接近上限时降低并发，达上限后暂停接单。</div>
        <div v-if="conflict && !issued" role="alert">设置已变更，请关闭并刷新后重试</div>
        <BuildAgentConnect v-if="editing && !node.id" v-model:network="network" :access="issued"
          :saving="saving" :disabled="invalidNode || conflict" :create="() => save('post', '', node)" @close="closeEditor" />
        <div v-else-if="node.id" class="machine-actions">
          <a-button :disabled="saving" @click="closeEditor">取消</a-button>
          <a-button type="primary" :loading="saving" :disabled="invalidNode || conflict" @click="save('put', node.id, node)">保存</a-button>
        </div>
      </div>
    </a-modal>
  </section>
</template>

<style scoped>
.agent-panel { padding: 16px; }
.agent-controls, .agent-controls label { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.agent-controls { gap: 12px 20px; }
.timing { margin: 16px 0; padding-bottom: 16px; border-bottom: 1px solid var(--edo-border); }
.timing :deep(.ant-input-number) { width: 74px; }
.agent-note { color: var(--edo-muted); }
.agent-note.paused { display: inline-block; margin-inline-start: 6px; white-space: nowrap; }
.machine-editor { display: grid; gap: 10px; grid-template-columns: minmax(0, 1fr); }
.machine-fields { display: grid; grid-template-columns: minmax(0, 1fr) 84px 100px 78px; gap: 8px 14px; }
.machine-fields :deep(.ant-form-item) { min-width: 0; margin-bottom: 0; }
.machine-fields :deep(.ant-input-number) { width: 100%; }
.machine-hint { color: var(--edo-muted); font-size: 12px; line-height: 1.6; }
.machine-actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 8px; }
@media (max-width: 540px) {
  .machine-fields { grid-template-columns: 1fr 1.2fr 1fr; gap: 8px; }
  .machine-fields :deep(.ant-form-item:first-child) { grid-column: 1 / -1; }
}
.machine-name { overflow-wrap: anywhere; }
.agent-dot { display: inline-block; margin: 0 8px; width: 8px; height: 8px; border-radius: 50%; background: var(--edo-muted); vertical-align: middle; }
.good { background: var(--edo-success, #168456); }
.bad, [role="alert"] { color: var(--edo-danger, #c73349); }
.bad { background: currentColor; }
</style>
