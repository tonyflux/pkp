<script setup lang="ts">
import { onMounted, reactive, ref } from "vue";
import { DriveService } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { t } from "../i18n";

type Server = { name: string; transport: string; command: string; args: string[] | null; url: string; enabled: boolean; hasSecret: boolean; hasEnvironment: boolean };
type Skill = { name: string; description: string };

const skills = ref<Skill[]>([]);
const skillPath = ref("");
const skillError = ref("");
const serverError = ref("");
const servers = ref<Server[]>([]);
const busy = ref(false);
const editing = ref(false);
const originalName = ref("");
const token = ref("");
const environment = ref("");
const draft = reactive({ name: "", transport: "stdio", command: "", args: "[]", url: "", enabled: false });

async function loadSkills() {
  try {
    const config = await DriveService.AISkillsSettings();
    skillPath.value = config.path;
    skills.value = config.skills || [];
    skillError.value = "";
  } catch (error) { skillError.value = String(error); }
}
async function saveSkills() {
  busy.value = true;
  try {
    const config = await DriveService.SetAISkillsPath(skillPath.value);
    skillPath.value = config.path;
    skills.value = config.skills || [];
    skillError.value = "";
  } catch (error) { skillError.value = String(error); }
  finally { busy.value = false; }
}
async function loadServers() {
  try { servers.value = (await DriveService.AIMCPServers()) || []; serverError.value = ""; }
  catch (error) { serverError.value = String(error); }
}
onMounted(() => { void loadSkills(); void loadServers(); });

function editServer(server?: Server) {
  originalName.value = server?.name || "";
  Object.assign(draft, { name: server?.name || "", transport: server?.transport || "stdio", command: server?.command || "", args: JSON.stringify(server?.args || []), url: server?.url || "", enabled: server?.enabled || false });
  token.value = "";
  environment.value = "";
  serverError.value = "";
  editing.value = true;
}
async function saveServer() {
  let args: unknown;
  try { args = JSON.parse(draft.args); } catch { serverError.value = t("参数必须是字符串组成的 JSON 数组。"); return; }
  if (!Array.isArray(args) || !args.every((arg) => typeof arg === "string")) { serverError.value = t("参数必须是字符串组成的 JSON 数组。"); return; }
  busy.value = true;
  try {
    await DriveService.AISetMCPServer({ name: draft.name, transport: draft.transport, command: draft.transport === "stdio" ? draft.command : "", args: draft.transport === "stdio" ? args : [], url: draft.transport === "http" ? draft.url : "", enabled: draft.enabled, hasSecret: false, hasEnvironment: false });
    editing.value = false;
    await loadServers();
  } catch (error) { serverError.value = String(error); }
  finally { busy.value = false; }
}
async function removeServer(name: string) {
  if (!window.confirm(t("确定删除此 MCP 服务器及其凭据吗？"))) return;
  busy.value = true;
  try { await DriveService.AIRemoveMCPServer(name); if (originalName.value === name) editing.value = false; await loadServers(); }
  catch (error) { serverError.value = String(error); }
  finally { busy.value = false; }
}
async function saveCredential(kind: "token" | "environment", clear: boolean) {
  if (!originalName.value) return;
  busy.value = true;
  try {
    if (kind === "token") { await DriveService.AISetMCPSecret(originalName.value, clear ? "" : token.value); token.value = ""; }
    else { await DriveService.AISetMCPEnvironment(originalName.value, clear ? "" : environment.value); environment.value = ""; }
    await loadServers();
  } catch (error) { serverError.value = String(error); }
  finally { busy.value = false; }
}
</script>

<template>
  <div class="extensions">
    <section class="extension-card" aria-labelledby="skills-title">
      <h3 id="skills-title">{{ t("Agent Skills 技能") }}</h3>
      <p>{{ t("技能的说明和引用文件会按需发送给模型；不会执行技能脚本。") }}</p>
      <form @submit.prevent="saveSkills">
        <label class="field"><span>{{ t("技能根目录") }}</span><input v-model="skillPath" type="text" spellcheck="false" autocomplete="off" /></label>
        <p class="hint">{{ t("目录中的每个技能应包含自己的 SKILL.md；留空可禁用。") }}</p>
        <button type="submit" :disabled="busy">{{ t("保存") }}</button>
      </form>
      <p v-if="skillError" class="error" role="alert">{{ skillError }}</p>
      <h4>{{ t("已发现的技能") }}</h4>
      <p v-if="!skills.length" class="hint">{{ t("没有发现技能。") }}</p>
      <ul v-else class="items"><li v-for="skill in skills" :key="skill.name"><strong>{{ skill.name }}</strong><span>{{ skill.description }}</span></li></ul>
    </section>

    <section class="extension-card" aria-labelledby="mcp-title">
      <h3 id="mcp-title">{{ t("AI 的 MCP 服务器") }}</h3>
      <p>{{ t("启用 stdio 服务器会以当前用户权限运行本地代码。MCP 工具可能读取、更改数据或将数据发送到外部；每次工具调用都需要您批准。") }}</p>
      <p class="hint">{{ t("启用服务器即授权在后续对话中连接服务器或启动其命令。请只启用信任的服务器。") }}</p>
      <p v-if="serverError" class="error" role="alert">{{ serverError }}</p>
      <ul v-if="servers.length" class="items servers">
        <li v-for="server in servers" :key="server.name">
          <div><strong>{{ server.name }}</strong><span>{{ server.transport }} · {{ server.enabled ? t("已启用") : t("未启用") }}</span></div>
          <div class="actions"><button type="button" :disabled="busy" @click="editServer(server)">{{ t("编辑") }}</button><button type="button" :disabled="busy" @click="removeServer(server.name)">{{ t("删除") }}</button></div>
        </li>
      </ul>
      <button v-if="!editing" type="button" :disabled="busy" @click="editServer()">{{ t("添加 MCP 服务器") }}</button>
      <form v-else class="server-form" @submit.prevent="saveServer">
        <h4>{{ originalName ? t("编辑 MCP 服务器") : t("添加 MCP 服务器") }}</h4>
        <label class="field"><span>{{ t("服务器名称") }}</span><input v-model="draft.name" :disabled="!!originalName || busy" required autocomplete="off" /></label>
        <label class="field"><span>{{ t("连接方式") }}</span><select v-model="draft.transport" :disabled="busy"><option value="stdio">stdio</option><option value="http">HTTP</option></select></label>
        <template v-if="draft.transport === 'stdio'">
          <label class="field"><span>{{ t("命令") }}</span><input v-model="draft.command" required autocomplete="off" spellcheck="false" /></label>
          <label class="field"><span>{{ t("参数（JSON 字符串数组）") }}</span><textarea v-model="draft.args" rows="2" spellcheck="false" /></label>
        </template>
        <label v-else class="field"><span>HTTP URL</span><input v-model="draft.url" type="url" required autocomplete="off" spellcheck="false" /></label>
        <label class="check"><input v-model="draft.enabled" type="checkbox" :disabled="busy" />{{ t("启用此服务器") }}</label>
        <div class="actions"><button type="submit" :disabled="busy">{{ t("保存") }}</button><button type="button" :disabled="busy" @click="editing = false">{{ t("取消") }}</button></div>
        <template v-if="originalName">
          <div v-if="draft.transport === 'http'" class="credential">
            <label class="field"><span>{{ t("HTTP Bearer 令牌") }}</span><input v-model="token" type="password" autocomplete="new-password" spellcheck="false" /></label>
            <p class="hint">{{ servers.find(s => s.name === originalName)?.hasSecret ? t("已保存凭据；不会显示其内容。") : t("尚未保存凭据。") }}</p>
            <div class="actions"><button type="button" :disabled="busy || !token" @click="saveCredential('token', false)">{{ t("保存凭据") }}</button><button type="button" :disabled="busy" @click="saveCredential('token', true)">{{ t("清除凭据") }}</button></div>
          </div>
          <div v-else class="credential">
            <label class="field"><span>{{ t("环境变量（JSON 对象）") }}</span><input v-model="environment" type="password" autocomplete="new-password" spellcheck="false" /></label>
            <p class="hint">{{ servers.find(s => s.name === originalName)?.hasEnvironment ? t("已保存凭据；不会显示其内容。") : t("尚未保存凭据。") }}</p>
            <div class="actions"><button type="button" :disabled="busy || !environment" @click="saveCredential('environment', false)">{{ t("保存凭据") }}</button><button type="button" :disabled="busy" @click="saveCredential('environment', true)">{{ t("清除凭据") }}</button></div>
          </div>
          <p class="hint">{{ t("凭据保存在系统安全存储中。") }}</p>
        </template>
        <p v-else class="hint">{{ t("保存服务器后可设置凭据。") }}</p>
      </form>
    </section>
  </div>
</template>

<style scoped>
.extensions { display: grid; gap: 14px; margin-top: 14px; }
.extension-card { padding: 20px; border: 1px solid var(--line); border-radius: 16px; background: var(--surface); min-width: 0; }
h3, h4 { margin: 0 0 10px; }
h4 { margin-top: 18px; }
p { margin: 0 0 12px; color: var(--fg-dim); line-height: 1.5; }
.hint { font-size: 13px; }
.error { color: var(--danger, #c43d3d); overflow-wrap: anywhere; }
.field { display: grid; gap: 6px; margin: 12px 0; font-size: 13px; font-weight: 600; }
.field input, .field textarea, .field select { box-sizing: border-box; width: 100%; min-width: 0; padding: 10px 12px; border: 1px solid var(--line); border-radius: 10px; background: transparent; color: var(--fg); font: inherit; }
textarea { resize: vertical; }
.items { list-style: none; padding: 0; margin: 0 0 14px; }
.items li { padding: 10px 0; border-top: 1px solid var(--line); }
.items li span { display: block; margin-top: 4px; color: var(--fg-dim); font-size: 13px; overflow-wrap: anywhere; }
.servers li { display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.actions { display: flex; flex-wrap: wrap; gap: 8px; }
.server-form, .credential { border-top: 1px solid var(--line); margin-top: 16px; padding-top: 4px; }
.check { display: flex; align-items: center; gap: 8px; margin: 14px 0; }
button { padding: 7px 12px; }
</style>
