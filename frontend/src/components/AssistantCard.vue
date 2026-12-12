<script setup lang="ts">
// AffectUI Clean result cards (Files rows, interactive Stacked Breakdown stats, and Resources delegation).
import { computed, ref } from "vue";
import Icon from "./Icon.vue";
import AssistantOperations from "./AssistantOperations.vue";
import { bytes, stamp } from "../format";
import { t, num } from "../i18n";
import { classify } from "../media";
import type { Card, CardRow, StatsCard } from "../agent";
import { assistant, revealFile, viewFile } from "../store";

const props = defineProps<{
  card: Card;
  turnId: string;
  number: number;
  live?: boolean;
  displayedCount?: number;
  extraStats?: readonly StatsCard[];
}>();

const ROW_PREVIEW = 6;
const expanded = ref(false);

const rows = computed(() => (props.card.kind === "files" ? props.card.rows : []));
const shown = computed(() => (expanded.value ? rows.value : rows.value.slice(0, ROW_PREVIEW)));

function rowIcon(row: Pick<CardRow, "name" | "folder">): string {
  if (row.folder) return "folder";
  const kind = classify({ name: row.name, category: "" });
  return kind === "video" ? "film" : kind === "subtitle" ? "subtitles" : kind === "audio" ? "audio" : "file";
}

function rowMeta(row: CardRow): string {
  return [row.path ? row.path.split("/").join(" / ") : t("全部文件"), row.folder ? "" : bytes(row.size, ""), stamp(row.modified, ""), row.played]
    .filter(Boolean)
    .join(" · ");
}

function locate(row: Pick<CardRow, "id" | "account">) {
  void revealFile({ account: row.account || assistant.account, fileId: row.id });
}

function open(row: CardRow) {
  void viewFile({ account: row.account || assistant.account, fileId: row.id });
}

/* ---------- Stacked Breakdown Stats ---------- */

const CATEGORY_LABEL: Record<string, () => string> = {
  video: () => t("视频"),
  image: () => t("图片"),
  audio: () => t("音频"),
  document: () => t("文档"),
  archive: () => t("压缩包"),
  other: () => t("其他"),
};

const CATEGORY_TONE: Record<string, string> = {
  video: "info",
  image: "violet",
  audio: "ok",
  document: "warn",
  archive: "danger",
  other: "muted",
};

const hoveredCat = ref<string | null>(null);
const largestOpen = ref(false);
const subsOpen = ref(false);

const categories = computed(() => {
  const c = props.card;
  if (c.kind !== "stats" || !c.stats) return [];
  const list = (c.stats.categories ?? []).filter((x) => x.count > 0);
  const totalSize = Math.max(1, list.reduce((acc, x) => acc + x.size, 0));
  return list.map((x) => ({
    ...x,
    label: CATEGORY_LABEL[x.category]?.() ?? x.category,
    tone: CATEGORY_TONE[x.category] ?? "muted",
    stackPct: Math.max(3, Math.round((x.size / totalSize) * 100)),
  }));
});
</script>

<template>
  <AssistantOperations v-if="card.kind === 'resources'" :card="card" :turn-id="turnId" :live="live" />

  <!-- Local results -->
  <section v-else-if="card.kind === 'files' && (card.rows.length || card.aggregate.some(row => row.count > 0))" class="ai-card rows-card">
    <div class="card-head">
      <div>
        <span class="kicker">{{ t("本地索引") }}</span>
        <h3>{{ card.title }}</h3>
      </div>
      <span class="count tnum">{{ displayedCount === undefined ? t("{n} 项", { n: card.total }) : t("展示 {n} 项", { n: displayedCount }) }}</span>
    </div>
    <slot name="metadata" />
    <ul class="rows">
      <li v-for="row in shown" :key="row.id">
        <span class="file-icon small"><Icon :name="rowIcon(row)" :size="15" /></span>
        <span class="row-copy">
          <strong :title="row.name">
            {{ row.name }}
            <span v-if="row.accountLabel" class="account-chip">{{ row.accountLabel }}</span>
          </strong>
          <small>{{ rowMeta(row) }}</small>
        </span>
        <span class="row-actions">
          <button class="quiet" type="button" @click="locate(row)">{{ t("定位") }}</button>
          <button class="quiet" type="button" @click="open(row)">{{ t("打开") }}</button>
        </span>
      </li>
    </ul>
    <button v-if="rows.length > ROW_PREVIEW" class="more" type="button" :aria-expanded="expanded" @click="expanded = !expanded">
      {{ expanded ? t("收起 ↑") : t("查看其余 {n} 项 ↓", { n: rows.length - ROW_PREVIEW }) }}
    </button>
    <table v-if="card.aggregate.length" class="aggregate">
      <thead>
        <tr><th>{{ t("分组") }}</th><th class="num">{{ t("数量") }}</th><th class="num">{{ t("大小") }}</th></tr>
      </thead>
      <tbody>
        <tr v-for="a in card.aggregate" :key="a.key">
          <td>{{ a.label }}</td>
          <td class="num tnum">{{ num(a.count) }}</td>
          <td class="num tnum">{{ bytes(a.size, "0 B", 1) }}</td>
        </tr>
      </tbody>
    </table>
    <p v-if="card.note" class="card-note">{{ card.note }}</p>
    <slot name="actions" />
  </section>

  <!-- What's here: High-Density Compact Overview Card -->
  <section v-else-if="card.kind === 'stats'" class="ai-card stats-card">
    <div class="stats-head">
      <div class="stats-title">
        <Icon name="folder" :size="14" />
        <h3 :title="card.path ? card.path.split('/').join(' / ') : t('整个云盘')">{{ card.path ? card.path.split("/").join(" / ") : t("整个云盘") }}</h3>
      </div>
      <span v-if="card.stats" class="stats-total tnum">
        {{ card.stats.folders ? t("{files} 个文件 · {folders} 个文件夹 · {size}", { files: card.stats.files, folders: card.stats.folders, size: bytes(card.stats.size, "0 B", 1) }) : t("{files} 个文件 · {size}", { files: card.stats.files, size: bytes(card.stats.size, "0 B", 1) }) }}
      </span>
    </div>

    <template v-if="card.stats">
      <div v-if="categories.length" class="stack-bar" role="presentation">
        <div
          v-for="c in categories"
          :key="`seg-${c.category}`"
          class="stack-seg"
          :class="[`tone-${c.tone}`, { dim: hoveredCat && hoveredCat !== c.category }]"
          :style="{ width: `${c.stackPct}%` }"
          @mouseenter="hoveredCat = c.category"
          @mouseleave="hoveredCat = null"
        />
      </div>

      <ul v-if="categories.length" class="bars stat-legend">
        <li
          v-for="c in categories"
          :key="c.category"
          :class="{ hl: hoveredCat === c.category }"
          @mouseenter="hoveredCat = c.category"
          @mouseleave="hoveredCat = null"
        >
          <i class="cat-dot" :class="`tone-${c.tone}`" />
          <span class="bar-label">{{ c.label }}</span>
          <span class="bar-figure tnum">{{ num(c.count) }} · {{ bytes(c.size, "0 B", 1) }}</span>
        </li>
      </ul>

      <div v-if="card.stats.dupGroups || card.stats.unfinished" class="stats-badges">
        <span v-if="card.stats.dupGroups" class="stats-chip warn tnum">
          {{ t("重复 {n} 组，可回收 {size}", { n: card.stats.dupGroups, size: bytes(card.stats.dupWaste, "0 B", 1) }) }}
        </span>
        <span v-if="card.stats.unfinished" class="stats-chip tnum">
          {{ t("没看完的视频 {n} 个", { n: card.stats.unfinished }) }}
        </span>
      </div>

      <div v-if="card.stats.largest?.length || extraStats?.length" class="stats-foot">
        <button
          v-if="card.stats.largest?.length"
          type="button"
          class="stats-toggle"
          :aria-expanded="largestOpen"
          @click="largestOpen = !largestOpen"
        >
          <Icon name="chevronDown" :size="12" class="chev" :class="{ open: largestOpen }" />
          {{ t("最大文件（{n}）", { n: card.stats.largest.length }) }}
        </button>
        <button
          v-if="extraStats?.length"
          type="button"
          class="stats-toggle"
          :aria-expanded="subsOpen"
          @click="subsOpen = !subsOpen"
        >
          <Icon name="chevronDown" :size="12" class="chev" :class="{ open: subsOpen }" />
          {{ t("已查子目录（{n}）", { n: extraStats.length }) }}
        </button>
      </div>

      <ul v-if="largestOpen && card.stats.largest?.length" class="stats-sublist">
        <li v-for="row in card.stats.largest" :key="row.id || row.name">
          <Icon :name="rowIcon(row)" :size="13" class="sublist-icon" />
          <span class="sublist-name" :title="row.name">{{ row.name }}</span>
          <span class="sublist-meta tnum">{{ bytes(row.size, "0 B", 1) }}</span>
          <button v-if="row.id" type="button" class="sublist-act" @click="locate(row)">{{ t("定位") }}</button>
        </li>
      </ul>

      <ul v-if="subsOpen && extraStats?.length" class="stats-sublist">
        <li v-for="sub in extraStats" :key="sub.folderId || sub.path || sub.id">
          <Icon name="folder" :size="13" class="sublist-icon" />
          <span class="sublist-name" :title="sub.path">{{ sub.path ? sub.path.split("/").join(" / ") : sub.title }}</span>
          <span v-if="sub.stats" class="sublist-meta tnum">
            {{ t("{files} 个文件 · {size}", { files: sub.stats.files, size: bytes(sub.stats.size, "0 B", 1) }) }}
          </span>
        </li>
      </ul>
    </template>
    <p v-if="card.note" class="card-note">{{ card.note }}</p>
  </section>
</template>

<style scoped>
.ai-card {
  min-width: 0;
  margin: 0 0 12px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  overflow: hidden;
}

.card-head h3,
.row-copy strong,
.row-copy small,
.aggregate th,
.aggregate td,
.card-note,
.stats-title h3,
.stats-total,
.stats-chip,
.sublist-name,
.sublist-meta,
.bar-label,
.bar-figure {
  -webkit-user-select: text;
  user-select: text;
  --default-contextmenu: show;
}

.kicker { font-size: 10px; font-weight: 600; letter-spacing: 0.08em; color: var(--fg-dim); }

.file-icon { display: grid; place-items: center; flex: none; width: 32px; height: 32px; border-radius: var(--aui-r-md); color: var(--aui-info); background: var(--aui-info-bg); }
.file-icon.small { width: 28px; height: 28px; }

.card-note { margin: 0; padding: 0 16px 10px; font-size: 11px; line-height: 1.55; color: var(--fg-dim); overflow-wrap: anywhere; }

.card-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; padding: 13px 16px 8px; }
.card-head > div { min-width: 0; }
.card-head h3 { margin: 3px 0 0; font-size: 14px; font-weight: 600; overflow-wrap: anywhere; }
.count { flex: none; font-size: 11px; color: var(--fg-dim); }

.rows { margin: 0; padding: 0; list-style: none; border-top: 0.5px solid var(--line); }
.rows li { display: flex; align-items: center; gap: 10px; min-height: 46px; padding: 7px 16px; border-bottom: 0.5px solid var(--line); }
.row-copy { flex: 1; min-width: 0; }
.row-copy strong, .row-copy small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.row-copy strong { font-size: 12px; font-weight: 560; }
.account-chip { display: inline-block; margin-left: 6px; padding: 1px 6px; border-radius: 999px; font-size: 10px; color: var(--aui-info); background: var(--aui-info-bg); }
.row-copy small { margin-top: 1px; font-size: 11px; color: var(--fg-dim); }
.row-actions { flex: none; display: flex; gap: 3px; }
.row-actions button { min-height: 0; height: 26px; padding: 0 8px; border-radius: var(--aui-r-sm); font-size: 11px; color: var(--fg-dim); }
.row-actions button:hover { background: var(--aui-subtle-hover); color: var(--fg); }

.more { width: 100%; justify-content: flex-start; min-height: 34px; padding: 0 16px 0 54px; border: 0; border-radius: 0; background: transparent; font-size: 11px; color: var(--fg-dim); }
.more:hover:not(:disabled) { background: var(--aui-subtle); color: var(--fg); }

.aggregate { width: calc(100% - 32px); margin: 10px 16px; border-collapse: collapse; font-size: 11.5px; }
.aggregate th, .aggregate td { padding: 5px 0; border-bottom: 0.5px solid var(--line); text-align: left; }
.aggregate th { font-weight: 500; color: var(--fg-dim); }
.aggregate .num { padding-left: 12px; text-align: right; white-space: nowrap; }

/* High-Density Compact Stats Overview */
.stats-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 11px 14px 8px;
}
.stats-title {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
  color: var(--aui-info);
}
.stats-title svg { flex: none; }
.stats-title h3 {
  margin: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--fg);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.stats-total {
  flex: none;
  font-size: 11px;
  color: var(--fg-dim);
  white-space: nowrap;
}

.stack-bar {
  display: flex;
  gap: 1.5px;
  height: 6px;
  margin: 0 14px 8px;
  border-radius: 999px;
  overflow: hidden;
  background: var(--aui-subtle-hover);
}
.stack-seg { height: 100%; transition: opacity 120ms ease; cursor: pointer; }
.stack-seg.dim { opacity: 0.32; }

.tone-info { background: var(--aui-info); }
.tone-violet { background: var(--aui-violet); }
.tone-ok { background: var(--aui-ok); }
.tone-warn { background: var(--aui-warn); }
.tone-danger { background: var(--aui-danger); }
.tone-muted { background: var(--fg-dim); }

.stat-legend {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 10px;
  margin: 0;
  padding: 0 14px 9px;
  list-style: none;
}
.stat-legend li {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 6px;
  border-radius: var(--aui-r-sm);
  font-size: 11px;
  cursor: pointer;
  transition: background 120ms ease;
}
.stat-legend li.hl { background: var(--aui-subtle-hover); }
.cat-dot { width: 6px; height: 6px; border-radius: 50%; flex: none; }
.bar-label { color: var(--fg); }
.bar-figure { color: var(--fg-dim); white-space: nowrap; }

.stats-badges {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 0 14px 9px;
}
.stats-chip {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  color: var(--fg-dim);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
}
.stats-chip.warn {
  color: var(--aui-warn);
  background: var(--aui-warn-bg);
  box-shadow: none;
}

.stats-foot {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  padding: 6px 14px;
  border-top: 0.5px solid var(--line);
}
.stats-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 0;
  height: 24px;
  padding: 0 6px;
  border-radius: var(--aui-r-sm);
  font-size: 11px;
  color: var(--fg-dim);
}
.stats-toggle:hover { background: var(--aui-subtle-hover); color: var(--fg); }
.stats-toggle .chev { transition: transform 150ms ease; transform: rotate(-90deg); }
.stats-toggle .chev.open { transform: rotate(0deg); }

.stats-sublist {
  margin: 0;
  padding: 0;
  list-style: none;
  border-top: 0.5px solid var(--line);
}
.stats-sublist li {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  padding: 4px 14px;
  border-bottom: 0.5px solid var(--line);
  font-size: 11.5px;
}
.stats-sublist li:last-child { border-bottom: 0; }
.sublist-icon { flex: none; color: var(--fg-dim); }
.sublist-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sublist-meta { flex: none; font-size: 11px; color: var(--fg-dim); white-space: nowrap; }
.sublist-act {
  flex: none;
  min-height: 0;
  height: 22px;
  padding: 0 7px;
  border-radius: var(--aui-r-sm);
  font-size: 11px;
  color: var(--fg-dim);
}
.sublist-act:hover { background: var(--aui-subtle-hover); color: var(--fg); }

@media (max-width: 550px) {
  .card-head, .card-note { padding-left: 12px; padding-right: 12px; }
  .stats-head { flex-wrap: wrap; padding-left: 12px; padding-right: 12px; }
  .stat-legend, .stats-badges, .stats-foot { padding-left: 12px; padding-right: 12px; }
  .stats-sublist li { padding-left: 12px; padding-right: 12px; }
  .stack-bar { margin-left: 12px; margin-right: 12px; }
  .rows li { flex-wrap: wrap; padding: 8px 12px; }
}
</style>
