<script setup lang="ts">
import { computed, ref } from "vue";
import Icon from "./Icon.vue";
import { bytes, stamp } from "../format";
import { N_, t } from "../i18n";
import { stateLabel as transferStateLabel, transferState } from "../transfers";
import type { ResourcesCard, ResourceRow } from "../agent";

const props = defineProps<{ card: ResourcesCard; turnId: string; live?: boolean }>();
const expanded = ref(false);
const shown = computed(() => (expanded.value ? props.card.rows : props.card.rows.slice(0, 6)));
const resourceLabel = computed(() => (props.card.resource === "trash" ? t("回收站") : props.card.resource === "shares" ? t("分享记录") : t("传输任务")));
const SHARE_STATES: Record<string, string> = { active: N_("分享中"), expired: N_("已过期"), canceled: N_("已取消"), blocked: N_("不可访问") };

function resourceMeta(row: ResourceRow): string {
  const kind = row.kind === "trash_folder" ? t("回收站文件夹") : row.kind === "trash_file" ? t("回收站文件") : row.kind === "share" ? t("分享") : row.kind === "task" ? t("云添加任务") : row.kind === "upload" ? t("上传") : t("下载");
  const transfer = row.kind === "task" || row.kind === "upload" || row.kind === "download";
  let state = row.kind === "share" ? t(SHARE_STATES[row.state] ?? N_("未知")) : "";
  if (row.kind === "task" || row.kind === "upload" || row.kind === "download") {
    const k = row.kind === "task" ? "cloud" : row.kind;
    state = transferStateLabel({ kind: k, state: transferState(k, row.state) });
  }
  return [kind, state, transfer && Number.isFinite(row.progress) ? `${Math.round(Math.min(100, Math.max(0, row.progress)))}%` : "", !row.folder && row.size > 0 ? bytes(row.size, "") : "", stamp(row.modified, "")].filter(Boolean).join(" · ");
}
</script>

<template>
  <section class="operations-card" :aria-label="card.title">
    <header>
      <div class="heading"><h3>{{ card.title }}</h3></div>
      <span class="status">{{ t("已加载 {n} 项", { n: card.rows.length }) }}</span>
    </header>

    <ul v-if="card.rows.length" class="rows" :aria-label="resourceLabel">
      <li v-for="(row, index) in shown" :key="`${row.id}:${index}`">
        <span class="file-icon"><Icon :name="row.folder ? 'folder' : 'file'" :size="16" /></span>
        <div class="row-copy"><strong>{{ row.name }}</strong><small>{{ resourceMeta(row) }}</small></div>
      </li>
    </ul>
    <p v-else class="line">{{ t("本页没有项目") }}</p>
    <button v-if="card.rows.length > 6" class="quiet more" type="button" :aria-expanded="expanded" @click="expanded = !expanded">{{ expanded ? t("收起 ↑") : t("查看其余 {n} 项 ↓", { n: card.rows.length - 6 }) }}</button>
    <p v-if="card.nextPageToken" class="line">{{ t("下方仍有更多结果，可让 AI 继续查询下一页。") }}</p>
    <p v-if="card.note" class="line note">{{ card.note }}</p>
  </section>
</template>

<style scoped>
.operations-card { min-width: 0; max-width: 100%; margin: 0 0 14px; border: 1px solid var(--line-strong); border-radius: 16px; background: color-mix(in srgb, var(--fg) 4%, transparent); overflow: hidden; }
header { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 12px; padding: 18px 20px 14px; }
.heading { min-width: 0; flex: 1; }
h3 { margin: 4px 0 0; font-size: 15px; font-weight: 620; }
.status { font-size: 11px; color: var(--fg-dim); }
.line { display: flex; align-items: flex-start; gap: 7px; margin: 0; padding: 0 20px 12px; font-size: 12px; line-height: 1.6; }
.note { color: var(--fg-dim); }
.rows { padding: 0; margin: 0; list-style: none; }
.rows li { display: flex; align-items: flex-start; gap: 10px; padding: 10px 20px; border-top: 1px solid var(--line); min-width: 0; }
.file-icon { flex: none; display: grid; place-items: center; width: 30px; height: 30px; border-radius: 8px; color: var(--accent); background: var(--accent-soft); }
.row-copy { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.row-copy strong { font-size: 12px; font-weight: 550; line-height: 1.5; }
.row-copy small { font-size: 11px; color: var(--fg-dim); line-height: 1.6; }
h3, .line, .row-copy, .status { overflow-wrap: anywhere; -webkit-user-select: text; user-select: text; --default-contextmenu: show; }
.more { display: block; max-width: calc(100% - 40px); margin: 8px 20px 12px; font-size: 12px; white-space: normal; }
</style>
