<script setup lang="ts">
// Account overview: storage, transfers and recent playback use backend data only.
import { computed } from "vue";
import { N_, t } from "../i18n";
import Icon from "./Icon.vue";
import Thumb from "./Thumb.vue";
import MembershipBadge from "./MembershipBadge.vue";
import { ago, bytes, clock, share } from "../format";
import {
  currentId,
  currentIncompleteTasks,
  currentDownloads,
  currentUploads,
  drive,
  forgetPlay,
  loadQuota,
  openHistory,
  openTransfers,
  resumePlay,
} from "../store";
import { fromDownload, fromTask, fromUpload, groupOf, stateLabel, transferState, type TransferItem, type TransferState } from "../transfers";
import type { RecentPlay } from "../../bindings/github.com/tonyflux/pkp/internal/services";

/* ---------- storage ---------- */


type Kind = "video" | "image" | "document" | "other";
const KINDS: { key: Kind; label: string }[] = [
  { key: "video", label: N_("视频") },
  { key: "image", label: N_("图片") },
  { key: "document", label: N_("文档") },
  { key: "other", label: N_("其他") },
];

const quota = computed(() => drive.quota);
const unlimited = computed(() => !!quota.value?.isUnlimited);
const used = computed(() => Math.max(0, quota.value?.usage ?? 0));
const limit = computed(() => Math.max(0, quota.value?.limit ?? 0));
const remaining = computed(() => Math.max(0, limit.value - used.value));
const full = computed(() => !unlimited.value && limit.value > 0 && remaining.value === 0);
const breakdown = computed(() => quota.value?.breakdown ?? null);

// Bound each segment so a stale or inconsistent breakdown never overflows.
const segments = computed(() => {
  if (unlimited.value || limit.value <= 0) return [];
  const parts = breakdown.value
    ? KINDS.map((kind) => ({ key: kind.key, value: Math.max(0, breakdown.value![kind.key]) }))
    : [{ key: "used", value: used.value }];
  let remaining = Math.max(limit.value, used.value);
  return parts.map((part) => {
    const value = Math.min(remaining, part.value);
    remaining -= value;
    return { key: part.key, width: value / Math.max(limit.value, used.value) * 100 };
  });
});
const ringLabel = computed(() =>
  unlimited.value
    ? t("不限容量，已用 {used}", { used: bytes(used.value, "0 B", 1) })
    : t("总容量 {limit}，已用 {used}，剩余 {left}", {
        limit: bytes(limit.value, "0 B", 1),
        used: bytes(used.value, "0 B", 1),
        left: bytes(remaining.value, "0 B", 1),
      }),
);

function hm(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "" : `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

// Why there is no split by kind: the index is still being built, or it was
// built but its sums did not match the account's figure at the same time.
const noSplitReason = computed(() =>
  drive.indexProgress?.ready ? t("分类统计暂不可用：与账号用量不一致") : t("分类统计暂不可用：本地索引建立后显示"),
);

/* ---------- transfers ---------- */

// The account on screen only. Cloud tasks are live too: the
// store polls an account's list while one of its tasks is moving.
// Only two rows need formatting. Membership depends on state, so progress
// in one of those rows doesn't rebuild or rescan the history.
function summarize<T>(tasks: T[], stateOf: (task: T) => TransferState, format: (task: T) => TransferItem) {
  const running: TransferItem[] = [], waiting: TransferItem[] = [];
  let active = 0, attention = 0;
  for (const task of tasks) {
    const state = stateOf(task);
    const group = groupOf(state);
    if (group === "attention") attention++;
    if (group !== "active") continue;
    active++;
    const target = state === "running" ? running : waiting;
    if (target.length < 2) target.push(format(task));
  }
  return { active, attention, running, waiting };
}
const cloud = computed(() => summarize(currentIncompleteTasks.value, task => transferState("cloud", task.phase), fromTask));
const upload = computed(() => summarize(currentUploads.value, task => transferState("upload", task.state), fromUpload));
const download = computed(() => summarize(currentDownloads.value, task => transferState("download", task.state), fromDownload));
const active = computed(() => {
  const groups = [upload.value, download.value, cloud.value];
  return [...groups.flatMap(g => g.running), ...groups.flatMap(g => g.waiting)].slice(0, 2);
});
const activeCount = computed(() => upload.value.active + download.value.active + cloud.value.active);
const attention = computed(() => cloud.value.attention + upload.value.attention + download.value.attention);

function kindLabel(item: TransferItem): string {
  return item.kind === "upload" ? t("上传") : item.kind === "download" ? t("下载") : t("云添加");
}

function openAttention() {
  openTransfers(cloud.value.attention ? "cloud" : upload.value.attention ? "upload" : "download", "attention");
}

/* ---------- plays ---------- */

// A play has a progress worth drawing once it is past the first seconds of
// a file whose length is known; otherwise it is only Recently Opened.
function hasProgress(play: RecentPlay): boolean {
  return play.duration > 0 && play.position >= 5;
}

function progressOf(play: RecentPlay): number {
  return Math.min(100, (play.position / play.duration) * 100);
}
</script>

<template>
  <div class="overview">
    <!-- ---------- Storage Space ---------- -->
    <section class="storage" aria-labelledby="ov-storage">
      <div class="title">
        <h2 id="ov-storage">{{ t("存储空间") }}</h2>
        <span v-if="drive.quotaAt" class="stamp">{{ t("更新于 {time}", { time: hm(drive.quotaAt) }) }}</span>
      </div>
      <!-- The plan the space comes with; keyed so another account reads its own. -->
      <MembershipBadge v-if="currentId" :key="currentId" :account="currentId" class="membership" />

      <div v-if="!quota && !drive.quotaError" class="storage-loading" aria-busy="true" :aria-label="t('正在读取容量')">
        <span class="skel storage-placeholder" />
        <span class="skel storage-placeholder bar-placeholder" />
      </div>

      <div v-else-if="!quota" class="unavailable">
        <p>{{ t("容量暂不可用") }}</p>
        <small>{{ drive.quotaError }}</small>
        <button class="retry" @click="loadQuota">{{ t("重试") }}</button>
      </div>

      <p v-else-if="!unlimited && limit === 0" class="unavailable">
        <span>{{ t("这个账号暂无可用空间") }}</span>
      </p>

      <template v-else>
        <div class="storage-summary" role="img" :aria-label="ringLabel">
          <small>{{ unlimited ? t("已用空间") : t("剩余空间") }}</small>
          <strong class="tnum">{{ bytes(unlimited ? used : remaining, "0 B", 1) }}</strong>
          <div v-if="!unlimited" class="storage-bar" aria-hidden="true">
            <span v-for="segment in segments" :key="segment.key" :class="segment.key" :style="{ width: `${segment.width}%` }" />
          </div>
        </div>

        <div class="caption">
          <span class="tnum">
            <strong>{{ bytes(used, "0 B", 1) }}</strong>
            <span class="dim"> / {{ unlimited ? t("不限容量") : bytes(limit, "0 B", 1) }}</span>
          </span>
          <span v-if="full" class="full">{{ t("空间已满") }}</span>
          <span v-else-if="!unlimited" class="dim">{{ t("已使用 {pct}", { pct: share(used / limit) }) }}</span>
        </div>

        <dl v-if="breakdown" class="legend">
          <div v-for="k in KINDS" :key="k.key">
            <dt><i :class="k.key" />{{ t(k.label) }}</dt>
            <dd class="tnum">{{ bytes(breakdown[k.key], "0 B", 1) }}</dd>
          </div>
        </dl>
        <template v-else>
          <dl class="legend">
            <div>
              <dt><i class="used" />{{ t("已用") }}</dt>
              <dd class="tnum">{{ bytes(used, "0 B", 1) }}</dd>
            </div>
            <div v-if="!unlimited">
              <dt><i class="free" />{{ t("剩余") }}</dt>
              <dd class="tnum">{{ bytes(remaining, "0 B", 1) }}</dd>
            </div>
          </dl>
          <p class="note">{{ noSplitReason }}</p>
        </template>
        <p v-if="breakdown" class="note">{{ t("分类按本地索引统计，含回收站 · {time} 同步", { time: hm(breakdown.syncedAt) }) }}</p>

        <p v-if="drive.quotaError" class="stale" role="status">
          {{ t("刷新失败，显示 {time} 的数据", { time: hm(drive.quotaAt) }) }}
          <button class="retry" @click="loadQuota">{{ t("重试") }}</button>
        </p>
      </template>
    </section>

    <!-- ---------- In Progress ---------- -->
    <section class="block" aria-labelledby="ov-active">
      <div class="title">
        <h2 id="ov-active">{{ t("正在进行") }} <span class="badge tnum">{{ activeCount }}</span></h2>
        <button class="link" @click="openTransfers()">{{ t("全部") }} <Icon name="chevronRight" :size="14" /></button>
      </div>

      <div v-for="item in active" :key="item.key" class="task">
        <div class="task-head">
          <Icon :name="item.kind === 'upload' ? 'upload' : item.kind === 'download' ? 'download' : 'cloudAdd'" :size="18" />
          <div class="task-text">
            <strong :title="item.name">{{ item.name }}</strong>
            <small>{{ kindLabel(item) }} · {{ stateLabel(item) }}</small>
          </div>
          <span v-if="item.progress !== null" class="tnum pct">{{ Math.floor(item.progress) }}%</span>
        </div>
        <div
          v-if="item.progress !== null"
          class="bar"
          role="progressbar"
          :aria-label="t('{name} 进度', { name: item.name })"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-valuenow="Math.floor(item.progress)"
        >
          <i :style="{ width: `${item.progress}%` }" />
        </div>
        <div v-if="(item.progress !== null && item.totalBytes > 0) || item.savedTo" class="task-meta">
          <span v-if="item.progress !== null && item.totalBytes > 0" class="tnum">
            {{ bytes(item.doneBytes, "0 B", 1) }} / {{ bytes(item.totalBytes, "0 B", 1) }}
          </span>
          <span v-if="item.savedTo" class="to" :title="t('保存到 {path}', { path: item.savedTo })">{{ t("保存到 {path}", { path: item.savedTo }) }}</span>
        </div>
      </div>

      <p v-if="!active.length" class="empty">
        {{ t("暂无进行中的任务") }}
        <button class="link" @click="openTransfers()">{{ t("前往传输中心") }}</button>
      </p>

      <button v-if="attention" class="attention" @click="openAttention">
        <Icon name="alert" :size="16" />
        <span>{{ t("{n} 项需要处理", { n: attention }) }}</span>
        <Icon name="chevronRight" :size="14" />
      </button>
    </section>

    <!-- ---------- Continue Watching ---------- -->
    <section class="block" aria-labelledby="ov-plays">
      <div class="title">
        <h2 id="ov-plays">{{ t("继续播放") }}</h2>
        <button class="link" @click="openHistory()">{{ t("播放历史") }} <Icon name="chevronRight" :size="14" /></button>
      </div>

      <template v-if="drive.playsLoaded">
        <div v-for="play in drive.plays.slice(0, 2)" :key="play.fileId" class="play" :class="{ gone: !play.available }">
          <button
            class="play-main"
            :disabled="!play.available"
            :title="play.available ? t('从 {time} 继续播放「{name}」', { time: clock(play.position), name: play.name }) : undefined"
            @click="resumePlay(play)"
          >
            <span class="thumb">
              <Thumb :src="play.thumbnail" :alt="play.name">
                <Icon name="video" :size="20" />
              </Thumb>
              <Icon v-if="play.available && play.thumbnail" class="glyph" name="play" :size="16" filled />
            </span>
            <span class="play-text">
              <strong :title="play.name">{{ play.name }}</strong>
              <small v-if="!play.available" :title="t('文件已删除或无权访问')">{{ t("记录不可用") }}</small>
              <small v-else-if="hasProgress(play)" class="tnum">{{ clock(play.position) }} / {{ clock(play.duration) }}</small>
              <small v-else>{{ t("最近打开 · {when}", { when: ago(play.playedAt) }) }}</small>
              <span v-if="play.available && hasProgress(play)" class="bar thin" aria-hidden="true">
                <i :style="{ width: `${progressOf(play)}%` }" />
              </span>
            </span>
          </button>
          <button v-if="!play.available" class="link remove danger-action" @click="forgetPlay(play)">{{ t("移除") }}</button>
        </div>
        <p v-if="!drive.plays.length" class="empty">{{ t("播放后可在这里继续观看") }}</p>
      </template>
      <div v-else class="play" aria-busy="true" :aria-label="t('正在读取播放记录')">
        <span class="thumb skel" />
        <span class="play-text">
          <span class="skel line" style="width: 70%" />
          <span class="skel line" style="width: 40%" />
        </span>
      </div>
    </section>
  </div>
</template>

<style scoped>
/* The chart's colours: named, so the legend and the arcs agree,
   and set per theme — the dark set loses its contrast on the light sheet. */
.overview {
  --chart-video: #275fad;
  --chart-image: #8256b8;
  --chart-document: #27725e;
  --chart-other: #95661c;
  --chart-remaining: rgba(83, 116, 148, 0.14);
  display: flex;
  flex-direction: column;
}

:root[data-theme="dark"] .overview {
  --chart-video: #83c7ff;
  --chart-image: #bca5f3;
  --chart-document: #8cdcc4;
  --chart-other: #f3c878;
  --chart-remaining: rgba(182, 201, 217, 0.18);
}

/* The heading and what sits at its end (Updated / Watch History / All) share a
   baseline: centred, the 12px stamp sat 2px above the 15px heading's. */
.title {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  min-height: 24px;
}

h2 {
  margin: 0;
  font-size: 15px;
  line-height: 22px;
  font-weight: 600;
}

.stamp {
  font-size: 12px;
  color: var(--fg-dim);
}

.membership {
  margin-top: 4px;
}

.dim {
  color: var(--fg-dim);
}

.storage-summary,
.storage-loading {
  display: flex;
  flex-direction: column;
  gap: 5px;
  margin: 16px 0 12px;
}

.storage-summary small {
  color: var(--fg-dim);
  font-size: 12px;
}

.storage-summary strong {
  font-size: 21px;
  line-height: 28px;
  font-weight: 600;
  letter-spacing: -0.02em;
}

.storage-bar {
  display: flex;
  height: 6px;
  margin-top: 7px;
  overflow: hidden;
  border-radius: 3px;
  background: var(--chart-remaining);
}

.storage-bar span { flex: none; }
.storage-bar .video { background: var(--chart-video); }
.storage-bar .image { background: var(--chart-image); }
.storage-bar .document { background: var(--chart-document); }
.storage-bar .other { background: var(--chart-other); }
.storage-bar .used { background: var(--accent); }

.storage-placeholder {
  width: 48%;
  height: 24px;
}

.bar-placeholder {
  width: 100%;
  height: 6px;
  margin-top: 7px;
}

.caption {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 2px 8px;
  font-size: 13px;
}

.caption .dim,
.caption > .dim {
  font-size: 12px;
}

.full {
  font-size: 12px;
  font-weight: 600;
  color: var(--danger);
}

.legend {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 108px), 1fr));
  gap: 6px 12px;
  margin: 10px 0 0;
  font-size: 12px;
}

.legend > div {
  display: flex;
  min-width: 0;
  justify-content: space-between;
  gap: 6px;
}

.legend dt {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 6px;
  overflow-wrap: anywhere;
  color: var(--fg-dim);
}

.legend dd {
  margin: 0;
  white-space: nowrap;
}

.legend i {
  width: 6px;
  flex: none;
  height: 6px;
  border-radius: 50%;
}

.legend i.video {
  background: var(--chart-video);
}

.legend i.image {
  background: var(--chart-image);
}

.legend i.document {
  background: var(--chart-document);
}

.legend i.other {
  background: var(--chart-other);
}

.legend i.used {
  background: var(--accent);
}

.legend i.free {
  background: var(--chart-remaining);
  box-shadow: inset 0 0 0 1px var(--line-strong);
}

.note {
  margin: 8px 0 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--fg-dim);
}

.unavailable {
  margin: 10px 0 0;
  padding: 8px 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 6px;
  text-wrap: balance;
  font-size: 13px;
}

.unavailable p {
  margin: 0;
  font-weight: 600;
}

.unavailable small {
  font-size: 12px;
  color: var(--fg-dim);
  overflow-wrap: anywhere;
}

.stale {
  margin: 10px 0 0;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 8px;
  font-size: 12px;
  color: var(--warning);
}

.retry {
  min-height: 32px;
  padding: 0 12px;
  font-size: 12px;
}

/* ---------- blocks ---------- */

.block {
  margin-top: 18px;
  padding-top: 14px;
  border-top: 1px solid var(--line);
}

.badge {
  margin-left: 3px;
  padding: 1px 6px;
  border-radius: 8px;
  font-size: 11px;
  font-weight: 500;
  color: var(--fg-dim);
  background: color-mix(in srgb, var(--fg) 8%, transparent);
}

.link {
  min-height: 40px;
  padding: 0 10px;
  gap: 2px;
  border-color: transparent;
  background: transparent;
  color: var(--accent);
  font-size: 12px;
  font-weight: 500;
}

/* The roomier hover pill hangs past the column edge; the words stay where they were. */
.title .link {
  margin-right: -6px;
}

.link:hover:not(:disabled) {
  background: var(--accent-soft);
  border-color: transparent;
}

.task {
  margin-top: 12px;
}

.task-head {
  display: flex;
  align-items: center;
  gap: 10px;
}

.task-head > svg {
  flex: none;
  color: var(--accent);
}

.task-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.task-text strong,
.play-text strong {
  font-size: 13px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.task-text small,
.play-text small {
  font-size: 12px;
  color: var(--fg-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pct {
  font-size: 12px;
}

.bar {
  display: block;
  height: 4px;
  margin-top: 10px;
  border-radius: 4px;
  overflow: hidden;
  background: color-mix(in srgb, var(--fg) 10%, transparent);
}

.bar i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--progress);
}

.bar.thin {
  height: 3px;
  margin-top: 6px;
}

.task-meta {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  margin-top: 8px;
  font-size: 11px;
  color: var(--fg-dim);
}

.task-meta > .tnum {
  flex: none;
  white-space: nowrap;
}

.task-meta .to {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.empty {
  margin: 2px 0 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px;
  font-size: 13px;
  color: var(--fg-dim);
}

.attention {
  width: 100%;
  min-height: 40px;
  margin-top: 12px;
  justify-content: flex-start;
  gap: 8px;
  border-radius: 12px;
  border-color: color-mix(in srgb, var(--danger) 26%, transparent);
  background: color-mix(in srgb, var(--danger) 8%, transparent);
  color: var(--danger);
  font-size: 13px;
  font-weight: 500;
}

.attention span {
  flex: 1;
  text-align: left;
}

/* ---------- plays ---------- */

.play {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 10px;
}

.play-main {
  flex: 1;
  min-width: 0;
  justify-content: flex-start;
  gap: 10px;
  padding: 4px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  text-align: left;
}

.play-main:hover:not(:disabled) {
  background: color-mix(in srgb, var(--fg) 5%, transparent);
}

.play-main:disabled {
  opacity: 1;
  cursor: default;
}

.thumb {
  position: relative;
  flex: none;
  width: 68px;
  height: 44px;
  display: grid;
  place-items: center;
  border-radius: 8px;
  overflow: hidden;
  background: color-mix(in srgb, var(--fg) 10%, transparent);
}

.thumb .glyph {
  position: relative;
  color: #ffffff;
  filter: drop-shadow(0 1px 3px rgba(0, 0, 0, 0.55));
}

.play-main:hover .thumb .glyph,
.play-main:focus-visible .thumb .glyph {
  transform: scale(1.12);
}

.play-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.gone .thumb,
.gone .play-text strong {
  opacity: 0.55;
}

.play .line {
  display: block;
  height: 10px;
  border-radius: 5px;
}

.remove {
  flex: none;
}
</style>
