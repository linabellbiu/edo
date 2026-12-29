<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, reactive, ref, watch, type Ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { useI18n } from "vue-i18n";
import { Modal, message } from "ant-design-vue";
import { Braces, FolderCog, KeyRound, RefreshCw, ScrollText, Search, ShieldCheck, Trash2 } from "lucide-vue-next";

import client from "@/api/client";
import { apiErrorMessage } from "@/api/resources";
import PageToolbar from "@/components/PageToolbar.vue";
import IdentityProvidersView from "@/views/IdentityProvidersView.vue";
import AssistantSettings from "@/components/AssistantSettings.vue";
import type FloatingAssistant from "@/components/FloatingAssistant.vue";
import BuildAgentSettings from "@/components/BuildAgentSettings.vue";
import InterfaceSettings from "@/components/InterfaceSettings.vue";
import { useAuthStore } from "@/stores/auth";
import type { BuiltinVariableCatalog, BuiltinVariableDefinition } from "@/types/builtinVariables";

interface ToggleSetting {
  enabled: boolean;
  version: number;
}
interface LockoutSetting extends ToggleSetting {
  max_failures: number;
  window_seconds: number;
}
interface RetentionSetting extends ToggleSetting {
  pipeline_log_days: number;
  audit_log_days: number;
}
interface RuntimeLoggingSetting {
  level: "debug" | "info" | "warn" | "error";
  http_access_enabled: boolean;
  file_enabled: boolean;
  file_directory: string;
  max_file_size_mb: number;
  compress_after_days: number;
  version: number;
}
interface DirectoryUsage {
  path: string;
  files: number;
  bytes: number;
}
interface RuntimeDirectorySetting {
  workspace_directory: string;
  build_directory: string;
  cache_directory: string;
  local_artifact_directory: string;
  artifact_max_bytes: number;
  version: number;
  workspace_usage: DirectoryUsage;
  build_usage: DirectoryUsage;
  cache_usage: DirectoryUsage;
  artifact_usage: DirectoryUsage;
}
interface DirectoryCleanupReport {
  files_deleted: number;
  bytes_released: number;
  artifacts_expired?: number;
}
const { t } = useI18n();
const route = useRoute(),
  router = useRouter(),
  auth = useAuthStore(),
  loading = ref(false),
  saving = ref(""),
  passwordSaving = ref(false);
const lockout = ref<LockoutSetting | null>(null),
  runtimeLogging = ref<RuntimeLoggingSetting | null>(null),
  runtimeDirectories = ref<RuntimeDirectorySetting | null>(null),
  retention = ref<RetentionSetting | null>(null),
  builtinVariableCatalog = ref<BuiltinVariableCatalog | null>(null),
  variableLoading = ref(false),
  variableSearch = ref(""),
  variableKind = ref("all");
const password = reactive({ next: "", confirm: "" });
const bytesPerMiB = 1024 ** 2, maxArtifactMiB = 1024 ** 2;
const artifactLimitMiB = computed<number | null>({
  get: () => runtimeDirectories.value?.artifact_max_bytes ? runtimeDirectories.value.artifact_max_bytes / bytesPerMiB : null,
  set: (value) => {
    if (runtimeDirectories.value) runtimeDirectories.value.artifact_max_bytes = Math.round((value ?? 0) * bytesPerMiB);
  },
});
const artifactLimitInvalid = computed(() => {
  const bytes = runtimeDirectories.value?.artifact_max_bytes;
  return bytes !== undefined && (!Number.isSafeInteger(bytes) || bytes < 1 || bytes > maxArtifactMiB * bytesPerMiB);
});
const lockoutDuration = computed(() => {
  const seconds = lockout.value?.window_seconds;
  if (typeof seconds !== "number" || !Number.isSafeInteger(seconds) || seconds <= 0) return "—";
  const minutes = Math.floor(seconds / 60), remainder = seconds % 60;
  return minutes === 0 ? `${seconds} 秒` : remainder === 0 ? `${minutes} 分钟` : `${minutes} 分钟 ${remainder} 秒`;
});
const askKit = inject<Ref<InstanceType<typeof FloatingAssistant> | undefined> | undefined>("edo.askKit", undefined);
const canConfig = computed(() => auth.canAny(["config.read"])),
  canUseKit = computed(() => auth.canAny(["assistant.read"])),
  canViewVariables = computed(() => auth.canAny(["config.read", "application.read","workflow.read","build_plan.read","deployment_plan.read"])),
  canUpdate = computed(() => auth.canAny(["config.update"])),
  canExecute = computed(() => auth.canAny(["config.execute"])),
  canIdentity = computed(() => auth.canAny(["identity.read"]));
let directoryRevision = 0, directoryReadRevision = 0, disposed = false;
const directoryContext = computed(() => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.authorizationState, canConfig.value, canUpdate.value]));
watch(directoryContext, () => {
  directoryRevision++;
  runtimeDirectories.value = null;
  if (!disposed && canConfig.value) void loadRuntimeDirectories();
}, { flush: "sync" });
onBeforeUnmount(() => { disposed = true; directoryRevision++; runtimeDirectories.value = null; });
const sections = computed(() => [
  { key: "account", label: "修改密码" },
  ...(canConfig.value
    ? [
        { key: "general", label: "安全与接入" },
        { key: "interface", label: "界面设置" },
      ]
    : []),
  ...(canConfig.value || canUseKit.value ? [{ key: "assistant", label: t("assistant.settings") }] : []),
  ...(canViewVariables.value ? [{ key: "variables", label: "环境变量" }] : []),
  ...(canConfig.value
    ? [
        { key: "logs", label: "日志设置" },
        { key: "storage", label: t("runtimeSettings.storage") },
        { key: "build-agents", label: "构建设置" },
      ]
    : []),
  ...(canIdentity.value ? [{ key: "identity", label: "登录方式" }] : []),
]);
const active = computed(() => (sections.value.some((item) => item.key === route.query.section) ? String(route.query.section) : "account"));
const variableKindOptions = computed(() => [
  { value: "all", label: "全部类型" },
  ...(builtinVariableCatalog.value?.kinds || []).map((item) => ({ value: item.key, label: item.label })),
]);
const variableKindDetails = computed(() => Object.fromEntries((builtinVariableCatalog.value?.kinds || []).map((item) => [item.key, item])));
const variableScopeDetails = computed(() => Object.fromEntries((builtinVariableCatalog.value?.scopes || []).map((item) => [item.key, item])));
const filteredBuiltinVariables = computed(() => {
  const keyword = variableSearch.value.trim().toLocaleLowerCase();
  return (builtinVariableCatalog.value?.variables || []).filter((item) => {
    if (variableKind.value !== "all" && item.kind !== variableKind.value) return false;
    if (!keyword) return true;
    const scopes = item.scopes.map((scope) => variableScopeDetails.value[scope]?.label || scope).join(" ");
    return `${item.name} ${item.syntax} ${item.label} ${item.description} ${item.category} ${item.availability} ${scopes}`.toLocaleLowerCase().includes(keyword);
  });
});
function select(value: string) {
  void router.replace({ query: value === "account" ? {} : { section: value } });
}
function isCurrentDirectoryRead(revision: number, read: number) {
  return !disposed && revision === directoryRevision && read === directoryReadRevision && canConfig.value;
}
async function loadRuntimeDirectories() {
  if (!canConfig.value || disposed) return;
  const read = ++directoryReadRevision, revision = directoryRevision;
  loading.value = true;
  try {
    const response = await client.get<RuntimeDirectorySetting>("/settings/runtime-directories");
    if (isCurrentDirectoryRead(revision, read)) runtimeDirectories.value = response.data;
  } catch (error) {
    if (isCurrentDirectoryRead(revision, read)) message.error(apiErrorMessage(error));
  } finally {
    if (read === directoryReadRevision) loading.value = false;
  }
}
async function load(directoryDraft?: RuntimeDirectorySetting, expectedVersion = directoryDraft?.version) {
  if (!canConfig.value || disposed) return;
  const read = ++directoryReadRevision, revision = directoryRevision;
  loading.value = true;
  try {
    const [lockoutResponse, loggingResponse, retentionResponse, directoriesResponse] = await Promise.all([client.get<LockoutSetting>("/settings/login-lockout"), client.get<RuntimeLoggingSetting>("/settings/runtime-logging"), client.get<RetentionSetting>("/settings/log-retention"), client.get<RuntimeDirectorySetting>("/settings/runtime-directories")]);
    lockout.value = lockoutResponse.data;
    runtimeLogging.value = loggingResponse.data;
    retention.value = retentionResponse.data;
    if (isCurrentDirectoryRead(revision, read) && (!directoryDraft || runtimeDirectories.value === directoryDraft)) {
      // 失败回读更新实际用量；草稿仍绑定原版本，只有显式刷新才接纳新配置。
      runtimeDirectories.value = directoryDraft ? {
        ...directoriesResponse.data,
        workspace_directory: directoryDraft.workspace_directory,
        build_directory: directoryDraft.build_directory,
        cache_directory: directoryDraft.cache_directory,
        local_artifact_directory: directoryDraft.local_artifact_directory,
        artifact_max_bytes: directoryDraft.artifact_max_bytes,
        version: expectedVersion ?? directoryDraft.version,
      } : directoriesResponse.data;
    }
  } catch (error) {
    if (isCurrentDirectoryRead(revision, read)) message.error(apiErrorMessage(error));
  } finally {
    if (read === directoryReadRevision) loading.value = false;
  }
}
async function loadBuiltinVariables(force = false) {
  if (!canViewVariables.value || (builtinVariableCatalog.value && !force)) return;
  variableLoading.value = true;
  try {
    builtinVariableCatalog.value = (await client.get<BuiltinVariableCatalog>("/settings/builtin-variables")).data;
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    variableLoading.value = false;
  }
}
function refreshActiveSection() {
  if (active.value === "variables") void loadBuiltinVariables(true);
  else if (active.value === "storage") void loadRuntimeDirectories();
  else void load();
}
async function toggleLockout() {
  const current = lockout.value;
  if (!current || !canUpdate.value) return;
  saving.value = "lockout";
  try {
    const response = await client.put<LockoutSetting>("/settings/login-lockout", {
      enabled: !current.enabled,
      expected_version: current.version,
    });
    lockout.value = response.data;
    message.success("设置已保存");
  } catch (error) {
    message.error(apiErrorMessage(error));
    await load();
  } finally {
    saving.value = "";
  }
}
async function changePassword() {
  if (!password.next) {
    message.error("请输入新密码。");
    return;
  }
  if (password.next !== password.confirm) {
    message.error("两次输入的新密码不一致。");
    return;
  }
  passwordSaving.value = true;
  try {
    await client.put("/auth/password", {
      new_password: password.next,
    });
    location.assign("/login?reason=password_changed");
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    passwordSaving.value = false;
  }
}
async function saveRetention() {
  if (!retention.value) return;
  saving.value = "retention";
  try {
    retention.value = (
      await client.put<RetentionSetting>("/settings/log-retention", {
        ...retention.value,
        expected_version: retention.value.version,
      })
    ).data;
    message.success("日志保留策略已保存");
  } catch (error) {
    message.error(apiErrorMessage(error));
    await load();
  } finally {
    saving.value = "";
  }
}
async function saveRuntimeLogging() {
  if (!runtimeLogging.value) return;
  saving.value = "runtime-logging";
  try {
    runtimeLogging.value = (
      await client.put<RuntimeLoggingSetting>("/settings/runtime-logging", {
        level: runtimeLogging.value.level,
        http_access_enabled: runtimeLogging.value.http_access_enabled,
        file_enabled: runtimeLogging.value.file_enabled,
        file_directory: runtimeLogging.value.file_directory,
        max_file_size_mb: runtimeLogging.value.max_file_size_mb,
        compress_after_days: runtimeLogging.value.compress_after_days,
        expected_version: runtimeLogging.value.version,
      })
    ).data;
    message.success("运行日志设置已立即生效");
  } catch (error) {
    message.error(apiErrorMessage(error));
    await load();
  } finally {
    saving.value = "";
  }
}
async function saveRuntimeDirectories() {
  const draft = runtimeDirectories.value;
  if (!draft || artifactLimitInvalid.value || !canConfig.value || !canUpdate.value || disposed || saving.value === "runtime-directories") return;
  const version = draft.version, revision = directoryRevision, read = directoryReadRevision;
  const current = () => !disposed && revision === directoryRevision && canConfig.value && canUpdate.value;
  saving.value = "runtime-directories";
  try {
    const response = await client.put<RuntimeDirectorySetting>("/settings/runtime-directories", {
      workspace_directory: draft.workspace_directory,
      build_directory: draft.build_directory,
      cache_directory: draft.cache_directory,
      local_artifact_directory: draft.local_artifact_directory,
      artifact_max_bytes: draft.artifact_max_bytes,
      expected_version: version,
    });
    if (!current()) return;
    if (read === directoryReadRevision) runtimeDirectories.value = response.data;
    message.success(t("runtimeSettings.storageSaved"));
  } catch (error) {
    if (!current()) return;
    message.error(apiErrorMessage(error));
    if (read === directoryReadRevision && runtimeDirectories.value === draft) await load(draft, version);
  } finally {
    if (saving.value === "runtime-directories") saving.value = "";
  }
}
function formatBytes(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MiB`;
  return `${(bytes / 1024 / 1024 / 1024).toFixed(1)} GiB`;
}
function cleanupDirectory(kind: "workspaces" | "builds" | "cache" | "artifacts") {
  if (!canExecute.value) return;
  const options = {
    workspaces: {
      title: "清除仓库工作区？",
      content: "已检出的隔离工作区会被永久删除，后续构建会重新检出代码。当前有构建使用时本次操作会被拒绝。",
      label: "仓库工作区",
    },
    builds: {
      title: "清除构建目录？",
      content: "构建中间输出和残留临时文件会被永久删除。当前有构建使用时本次操作会被拒绝。",
      label: "构建目录",
    },
    cache: {
      title: "清除仓库缓存？",
      content: "Git 对象缓存会被永久删除，后续构建需要重新从远端拉取代码。",
      label: "仓库缓存",
    },
    artifacts: {
      title: "清除本地产物？",
      content: "本地文件产物会被永久删除并标记为已过期，已有构建与发布记录仍会保留。镜像仓库和 Docker 本地镜像不受影响。",
      label: "本地产物",
    },
  }[kind];
  Modal.confirm({
    title: options.title,
    content: options.content,
    okType: "danger",
    okText: "确认清除",
    async onOk() {
      saving.value = `cleanup-${kind}`;
      try {
        const result = (await client.post<DirectoryCleanupReport>(`/settings/runtime-directories/cleanup-${kind}`)).data;
        const expired = result.artifacts_expired ? `，${result.artifacts_expired} 条产物记录已过期` : "";
        message.success(`${options.label}已清除：删除 ${result.files_deleted} 个文件，释放 ${formatBytes(result.bytes_released)}${expired}`);
        await load();
      } catch (error) {
        message.error(apiErrorMessage(error));
        throw error;
      } finally {
        saving.value = "";
      }
    },
  });
}
function viewArtifacts() {
  void router.push({ path: "/build-plans", query: { view: "artifacts" } });
}
function cleanup() {
  if (!canExecute.value) return;
  Modal.confirm({
    title: "立即清理过期日志？",
    content: "超过当前保留时间的流水线日志和审计日志会被永久删除。",
    okType: "danger",
    okText: "立即清理",
    async onOk() {
      saving.value = "cleanup";
      try {
        const result = (
          await client.post<{
            pipeline_logs_deleted: number;
            audit_logs_deleted: number;
          }>("/settings/log-retention/cleanup")
        ).data;
        message.success(`已删除 ${result.pipeline_logs_deleted} 条流水线日志和 ${result.audit_logs_deleted} 条审计日志`);
      } catch (error) {
        message.error(apiErrorMessage(error));
      } finally {
        saving.value = "";
      }
    },
  });
}
watch(active, (section) => {
  if (section === "variables") void loadBuiltinVariables();
});
onMounted(() => {
  void load();
  if (active.value === "variables") void loadBuiltinVariables();
});
</script>

<template>
  <section>
    <a-segmented :value="active" :options="sections.map((item) => ({ value: item.key, label: item.label }))" class="edo-page-tabs" aria-label="系统设置页面" @change="(value: string) => select(value)" />
    <PageToolbar v-if="active === 'general' || active === 'variables' || active === 'logs' || active === 'storage'">
      <a-button :loading="active === 'variables' ? variableLoading : loading" @click="refreshActiveSection"><RefreshCw :size="15" />刷新</a-button>
    </PageToolbar>
    <article v-if="active === 'account'" class="setting-card vben-card">
      <header>
        <span><KeyRound /></span>
        <div>
          <h3>修改当前账户密码</h3>
          <p>修改成功后，所有设备上的旧会话都会失效，并返回登录界面。</p>
        </div>
      </header>
      <a-form :model="password" layout="vertical" class="settings-form" @finish="changePassword"
        ><a-form-item name="next" label="新密码" required><a-input-password v-model:value="password.next" autocomplete="new-password" /></a-form-item><a-form-item name="confirm" label="再次输入新密码" required><a-input-password v-model:value="password.confirm" autocomplete="new-password" /></a-form-item><a-button type="primary" html-type="submit" :loading="passwordSaving">修改密码</a-button></a-form
      >
    </article>
    <template v-if="active === 'general'">
      <article class="setting-card vben-card">
        <header>
          <span><ShieldCheck /></span>
          <div>
            <h3>登录失败锁定</h3>
            <p>默认关闭；开启后，同一用户名和来源地址连续失败会被暂时锁定。</p>
          </div>
          <a-switch :checked="lockout?.enabled" :loading="saving === 'lockout'" :disabled="!canUpdate" @change="toggleLockout" />
        </header>
        <dl>
          <div>
            <dt>触发阈值</dt>
            <dd>{{ lockout?.max_failures || 5 }} 次失败</dd>
          </div>
          <div>
            <dt>锁定时间</dt>
            <dd>{{ lockoutDuration }}</dd>
          </div>
          <div>
            <dt>计数维度</dt>
            <dd>用户名与来源地址</dd>
          </div>
        </dl>
      </article>
    </template>
    <article v-if="active === 'variables' && canViewVariables" class="setting-card variable-catalog-card vben-card">
      <header>
        <span><Braces /></span>
        <div>
          <h3>EDO 内置变量目录</h3>
        </div>
        <a-tag>只读目录</a-tag>
      </header>
      <a-alert class="variable-catalog-alert" type="info" show-icon message="这里不显示变量值或密钥。通知中需要用到的变量，请在模板里填写。" />
      <div class="variable-catalog-toolbar">
        <a-input v-model:value="variableSearch" allow-clear placeholder="搜索变量名、用途或适用范围">
          <template #prefix><Search :size="15" /></template>
        </a-input>
        <a-select v-model:value="variableKind" :options="variableKindOptions" aria-label="变量类型" />
        <span>显示 {{ filteredBuiltinVariables.length }} / {{ builtinVariableCatalog?.variables.length || 0 }} 项</span>
      </div>
      <a-spin class="variable-catalog-spin" :spinning="variableLoading">
        <a-empty v-if="!variableLoading && filteredBuiltinVariables.length === 0" description="没有符合条件的内置变量" />
        <div v-else class="variable-catalog-list" :class="{ 'is-single': filteredBuiltinVariables.length === 1 }">
          <section v-for="item in filteredBuiltinVariables" :key="item.id" class="variable-entry">
            <div class="variable-entry-heading">
              <div>
                <code>{{ item.syntax }}</code>
                <span>{{ item.label }}</span>
              </div>
              <a-tag>{{ variableKindDetails[item.kind]?.label || item.kind }}</a-tag>
            </div>
            <p>{{ item.description }}</p>
            <div class="variable-entry-meta">
              <span><b>分类</b>{{ item.category }}</span>
              <span><b>可用条件</b>{{ item.availability }}</span>
            </div>
            <div class="variable-entry-scopes">
              <b>适用范围</b>
              <a-tag v-for="scope in item.scopes" :key="scope">{{ variableScopeDetails[scope]?.label || scope }}</a-tag>
            </div>
          </section>
        </div>
      </a-spin>
    </article>
    <BuildAgentSettings v-if="active === 'build-agents' && canConfig" :key="directoryContext" :editable="canUpdate" />
    <template v-if="active === 'storage'">
      <article v-if="runtimeDirectories" class="setting-card vben-card">
        <header>
          <span><FolderCog /></span>
          <div>
            <h3>{{ t("runtimeSettings.storageHeading") }}</h3>
            <p>保存后对新任务生效。</p>
          </div>
        </header>
        <div class="settings-form storage-form">
          <a-form-item label="仓库工作区目录"><a-input v-model:value="runtimeDirectories.workspace_directory" :disabled="!canUpdate" placeholder="/app/data/repositories" /></a-form-item><a-form-item label="构建目录"><a-input v-model:value="runtimeDirectories.build_directory" :disabled="!canUpdate" placeholder="/app/data/builds" /></a-form-item><a-form-item label="Git 缓存目录"><a-input v-model:value="runtimeDirectories.cache_directory" :disabled="!canUpdate" placeholder="/app/data/cache" /></a-form-item><a-form-item label="本地产物目录"><a-input v-model:value="runtimeDirectories.local_artifact_directory" :disabled="!canUpdate" placeholder="/app/data/artifacts" /></a-form-item>
          <a-form-item :label="t('runtimeSettings.artifactLimit')" for="artifact-max-size" :validate-status="artifactLimitInvalid ? 'error' : undefined" :help="artifactLimitInvalid ? t('runtimeSettings.artifactLimitInvalid') : undefined">
            <a-input-number id="artifact-max-size" v-model:value="artifactLimitMiB" :min="1 / bytesPerMiB" :max="maxArtifactMiB" :disabled="!canUpdate" />
          </a-form-item>
        </div>
        <a-alert type="info" show-icon message="四个目录必须彼此独立，不能互相包含。新目录必须为空或此前已由 EDO 用于相同用途；切换产物目录时会先同步现有本地产物。" />
        <footer>
          <a-button type="primary" :disabled="!canUpdate || artifactLimitInvalid" :loading="saving === 'runtime-directories'" @click="saveRuntimeDirectories">保存并立即生效</a-button>
        </footer>
      </article>
      <article v-if="runtimeDirectories" class="setting-card vben-card">
        <header>
          <span><Trash2 /></span>
          <div>
            <h3>目录占用与清理</h3>
          </div>
        </header>
        <div class="cleanup-actions">
          <div>
            <div class="directory-meta">
              <div class="edo-meta">
                <strong>仓库工作区</strong>
                <span class="edo-tag">{{ runtimeDirectories.workspace_usage.files }} 个文件</span>
                <span class="edo-tag">{{ formatBytes(runtimeDirectories.workspace_usage.bytes) }}</span>
              </div>
              <code>{{ runtimeDirectories.workspace_usage.path }}</code>
              <p>存放按仓库和 Commit 隔离的检出代码。</p>
            </div>
            <a-button danger :disabled="!canExecute" :loading="saving === 'cleanup-workspaces'" @click="cleanupDirectory('workspaces')">清除工作区</a-button>
          </div>
          <div>
            <div class="directory-meta">
              <div class="edo-meta">
                <strong>构建目录</strong>
                <span class="edo-tag">{{ runtimeDirectories.build_usage.files }} 个文件</span>
                <span class="edo-tag">{{ formatBytes(runtimeDirectories.build_usage.bytes) }}</span>
              </div>
              <code>{{ runtimeDirectories.build_usage.path }}</code>
              <p>存放脚本构建中间输出，任务结束后会自动回收。</p>
            </div>
            <a-button danger :disabled="!canExecute" :loading="saving === 'cleanup-builds'" @click="cleanupDirectory('builds')">清除构建</a-button>
          </div>
          <div>
            <div class="directory-meta">
              <div class="edo-meta">
                <strong>Git 缓存</strong>
                <span class="edo-tag">{{ runtimeDirectories.cache_usage.files }} 个文件</span>
                <span class="edo-tag">{{ formatBytes(runtimeDirectories.cache_usage.bytes) }}</span>
              </div>
              <code>{{ runtimeDirectories.cache_usage.path }}</code>
              <p>清理后，下一次构建将重新从远端拉取。</p>
            </div>
            <a-button danger :disabled="!canExecute" :loading="saving === 'cleanup-cache'" @click="cleanupDirectory('cache')">清除缓存</a-button>
          </div>
          <div>
            <div class="directory-meta">
              <div class="edo-meta">
                <strong>本地产物</strong>
                <span class="edo-tag">{{ runtimeDirectories.artifact_usage.files }} 个文件</span>
                <span class="edo-tag">{{ formatBytes(runtimeDirectories.artifact_usage.bytes) }}</span>
              </div>
              <code>{{ runtimeDirectories.artifact_usage.path }}</code>
              <p>构建和手工上传的本地文件产物。</p>
            </div>
            <div class="cleanup-buttons"><a-button @click="viewArtifacts">查看产物</a-button><a-button danger :disabled="!canExecute" :loading="saving === 'cleanup-artifacts'" @click="cleanupDirectory('artifacts')">清除产物</a-button></div>
          </div>
        </div>
      </article>
    </template>
    <template v-if="active === 'logs'">
      <article v-if="runtimeLogging" class="setting-card vben-card">
        <header>
          <span><ScrollText /></span>
          <div>
            <h3>运行日志输出</h3>
          </div>
        </header>
        <div class="settings-form two">
          <a-form-item label="最低输出级别"
            ><a-select
              v-model:value="runtimeLogging.level"
              :disabled="!canUpdate"
              :options="[
                { value: 'debug', label: '调试（Debug）' },
                { value: 'info', label: '信息（Info）' },
                { value: 'warn', label: '警告（Warn）' },
                { value: 'error', label: '错误（Error）' },
              ]" /></a-form-item
          ><a-form-item label="HTTP 访问日志"
            ><div class="switch-field">
              <a-switch v-model:checked="runtimeLogging.http_access_enabled" :disabled="!canUpdate" /><span>{{ runtimeLogging.http_access_enabled ? "记录每个请求的完成状态" : "不记录常规请求完成日志" }}</span>
            </div></a-form-item
          ><a-form-item label="写入滚动日志文件"
            ><div class="switch-field">
              <a-switch v-model:checked="runtimeLogging.file_enabled" :disabled="!canUpdate" /><span>{{ runtimeLogging.file_enabled ? "同时写入本地文件" : "仅输出到标准输出" }}</span>
            </div></a-form-item
          ><a-form-item label="日志目录"><a-input v-model:value="runtimeLogging.file_directory" :disabled="!canUpdate || !runtimeLogging.file_enabled" placeholder="logs" /></a-form-item><a-form-item label="单文件上限（MiB）"><a-input-number v-model:value="runtimeLogging.max_file_size_mb" :min="1" :max="10240" :disabled="!canUpdate || !runtimeLogging.file_enabled" /></a-form-item><a-form-item label="历史日志压缩（天后）"><a-input-number v-model:value="runtimeLogging.compress_after_days" :min="1" :max="3650" :disabled="!canUpdate || !runtimeLogging.file_enabled" /></a-form-item>
        </div>
        <a-alert type="info" show-icon message="活动文件为 edo.log；每天零点或达到大小上限时切分，历史文件带年月日，达到压缩天数后转为 .gz。关闭 HTTP 访问日志不会关闭其他组件的告警和错误日志。" />
        <footer>
          <a-button type="primary" :disabled="!canUpdate" :loading="saving === 'runtime-logging'" @click="saveRuntimeLogging">保存并立即生效</a-button>
        </footer>
      </article>
      <article v-if="retention" class="setting-card vben-card">
        <header>
          <span><Trash2 /></span>
          <div>
            <h3>日志保留与自动清理</h3>
          </div>
          <a-switch v-model:checked="retention.enabled" :disabled="!canUpdate" />
        </header>
        <div class="settings-form two">
          <a-form-item label="流水线日志保留天数"><a-input-number v-model:value="retention.pipeline_log_days" :min="1" :max="3650" :disabled="!canUpdate" /></a-form-item><a-form-item label="审计日志保留天数"><a-input-number v-model:value="retention.audit_log_days" :min="1" :max="3650" :disabled="!canUpdate" /></a-form-item>
        </div>
        <a-alert type="warning" show-icon message="立即清理无法撤销，但不会删除流水线运行、发布记录或用户数据。" />
        <footer><a-button danger :disabled="!canExecute || !retention.enabled" :loading="saving === 'cleanup'" @click="cleanup">立即清理</a-button><a-button type="primary" :disabled="!canUpdate" :loading="saving === 'retention'" @click="saveRetention">保存设置</a-button></footer>
      </article>
    </template>
    <InterfaceSettings v-if="active === 'interface' && canConfig" />
    <template v-if="active === 'assistant'">
      <article v-if="canUseKit && askKit" class="kit-preferences vben-card">
        <div>
          <strong>{{ t("kit.master") }}</strong>
          <a-switch :checked="askKit.enabled" :aria-label="t('kit.master')" @change="askKit.toggle(!askKit.enabled)" />
        </div>
        <span>{{ t("kit.personal") }}</span>
        <a-button v-if="askKit.enabled" @click="askKit.preferences()">{{ t("kit.customize") }}</a-button>
      </article>
      <AssistantSettings v-if="canConfig" />
    </template>
    <IdentityProvidersView v-if="active === 'identity'" />
  </section>
</template>

<style scoped>
.kit-preferences {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px 16px;
  max-width: 900px;
  margin-bottom: 14px;
  padding: 16px 20px;
}
.kit-preferences div { display: flex; align-items: center; gap: 12px; }
.kit-preferences span { flex: 1 1 210px; font-size: 12px; color: var(--edo-muted); }
.setting-card {
  margin-bottom: 14px;
  padding: 21px;
}
.setting-card header {
  display: flex;
  align-items: center;
  gap: 14px;
}
.setting-card header > span:first-child {
  display: grid;
  width: 40px;
  height: 40px;
  place-items: center;
  border-radius: 7px;
  color: var(--edo-primary);
  background: var(--edo-primary-soft);
}
.setting-card header svg {
  width: 20px;
}
.setting-card header > div {
  min-width: 0;
  flex: 1;
}
.setting-card h3,
.setting-card p {
  margin: 0;
}
.setting-card p {
  margin-top: 3px;
  color: var(--edo-muted);
}
.settings-form {
  max-width: 620px;
  margin-top: 20px;
}
.settings-form.two {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 14px;
}
.storage-form {
  display: grid;
  max-width: 920px;
  grid-template-columns: 1fr 1fr;
  gap: 0 16px;
}
.switch-field {
  display: flex;
  min-height: 32px;
  align-items: center;
  gap: 10px;
  color: var(--edo-muted);
}
dl {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 1px;
  margin: 20px 0 0;
  background: var(--edo-border);
}
dl > div {
  padding: 14px;
  background: var(--edo-surface);
}
dt {
  color: var(--edo-muted);
  font-size: 11px;
}
dd {
  margin: 5px 0 0;
}
.setting-card footer {
  display: flex;
  justify-content: flex-end;
  gap: 9px;
  margin-top: 18px;
}
.cleanup-actions {
  margin-top: 18px;
  border-top: 1px solid var(--edo-border);
}
.cleanup-actions > div {
  display: flex;
  align-items: center;
  gap: 18px;
  padding: 15px 0;
  border-bottom: 1px solid var(--edo-border);
}
.cleanup-actions > div > div {
  min-width: 0;
  flex: 1;
}
.cleanup-actions strong {
  font-size: 13px;
}
.cleanup-actions p {
  font-size: 12px;
}
.directory-meta {
  display: grid;
  gap: 4px;
}
.directory-meta code {
  overflow-wrap: anywhere;
  color: var(--edo-text);
  font-size: 12px;
}
.cleanup-buttons {
  display: flex !important;
  flex: 0 0 auto !important;
  gap: 8px;
}
.variable-catalog-card {
  padding: 22px;
}
.variable-catalog-alert {
  margin-top: 18px;
}
.variable-catalog-toolbar {
  display: grid;
  grid-template-columns: minmax(260px, 1fr) 190px auto;
  align-items: center;
  gap: 10px;
  margin: 16px 0;
}
.variable-catalog-toolbar > span {
  color: var(--edo-muted);
  font-size: 12px;
  text-align: right;
}
.variable-catalog-list {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  overflow: hidden;
  border: 1px solid var(--edo-border);
  border-radius: 10px;
  background: var(--edo-border);
  gap: 1px;
}
.variable-catalog-list.is-single {
  grid-template-columns: 1fr;
}
.variable-catalog-spin {
  display: block;
  min-height: 120px;
}
.variable-entry {
  min-width: 0;
  padding: 15px 16px;
  background: var(--edo-surface);
}
.variable-entry-heading,
.variable-entry-heading > div,
.variable-entry-scopes {
  display: flex;
  align-items: center;
}
.variable-entry-heading {
  justify-content: space-between;
  gap: 12px;
}
.variable-entry-heading > div {
  min-width: 0;
  gap: 9px;
}
.variable-entry-heading code {
  overflow-wrap: anywhere;
  color: var(--edo-primary);
  font-size: 13px;
  font-weight: 650;
}
.variable-entry-heading span {
  color: var(--edo-text);
  font-size: 13px;
  font-weight: 600;
}
.variable-entry > p {
  min-height: 38px;
  margin-top: 9px;
  font-size: 12px;
  line-height: 1.55;
}
.variable-entry-meta {
  display: grid;
  grid-template-columns: minmax(90px, 0.45fr) minmax(0, 1fr);
  gap: 8px 14px;
  margin-top: 12px;
  padding-top: 10px;
  border-top: 1px solid var(--edo-border);
  color: var(--edo-muted);
  font-size: 11px;
}
.variable-entry-meta span,
.variable-entry-scopes {
  min-width: 0;
}
.variable-entry-meta b,
.variable-entry-scopes > b {
  margin-right: 7px;
  color: var(--edo-text);
  font-weight: 600;
}
.variable-entry-scopes {
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 10px;
  font-size: 11px;
}
@media (max-width: 850px) {
  .storage-form,
  .settings-form.two,
  dl {
    grid-template-columns: 1fr;
  }
  .setting-card header {
    align-items: flex-start;
    flex-wrap: wrap;
  }
  .cleanup-actions > div {
    align-items: flex-start;
    flex-direction: column;
  }
  .cleanup-buttons {
    width: 100%;
  }
  .variable-catalog-toolbar,
  .variable-catalog-list {
    grid-template-columns: 1fr;
  }
  .variable-catalog-toolbar > span {
    text-align: left;
  }
  .variable-entry > p {
    min-height: 0;
  }
}
@media (max-width: 520px) {
  .variable-entry-heading,
  .variable-entry-heading > div {
    align-items: flex-start;
    flex-wrap: wrap;
  }
}
</style>
