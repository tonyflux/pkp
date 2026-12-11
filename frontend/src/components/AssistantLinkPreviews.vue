<script setup lang="ts">
// Visual Link Preview Gallery Card (WhatsLink metadata + lazy proxied screenshots + Lightbox + Cloud Add).
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from "vue";
import type { LinkPreview } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { bytes } from "../format";
import { t } from "../i18n";
import { fetchLinkImage, fetchLinkPreview, formatShotTime, shortLinkHash, type LinkCloudStatus } from "../linkpreview";
import { linkCloudStatus, openCloudAddLink, openTransfers, viewFile } from "../store";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";

const props = defineProps<{
  links: readonly string[];
  compact?: boolean;
}>();

interface PreviewEntry {
  status: "loading" | "ready" | "error";
  data: LinkPreview | null;
  error: string;
  activeIdx: number;
  images: Record<string, string>;
  imageErrors: Record<string, boolean>;
}

const EMPTY_ENTRY: PreviewEntry = { status: "loading", data: null, error: "", activeIdx: 0, images: {}, imageErrors: {} };
const entries = reactive<Record<string, PreviewEntry>>({});
const linkTokens = new Map<string, number>();
let unmounted = false;
const copiedUrl = ref("");
let copyTimer: number | null = null;
const lightbox = ref<{ url: string; index: number } | null>(null);
const lightboxEl = ref<HTMLElement>();

function ensureEntry(url: string): PreviewEntry {
  if (!entries[url]) {
    entries[url] = { status: "loading", data: null, error: "", activeIdx: 0, images: {}, imageErrors: {} };
  }
  return entries[url];
}

async function loadShot(url: string, shotUrl: string, token: number) {
  const entry = ensureEntry(url);
  if (!shotUrl || entry.images[shotUrl] || entry.imageErrors[shotUrl]) return;
  try {
    const img = await fetchLinkImage(shotUrl);
    if (unmounted || linkTokens.get(url) !== token) return;
    entry.images[shotUrl] = img;
  } catch {
    if (unmounted || linkTokens.get(url) !== token) return;
    entry.imageErrors[shotUrl] = true;
  }
}

async function loadLink(url: string, force = false) {
  const entry = ensureEntry(url);
  const token = (linkTokens.get(url) ?? 0) + 1;
  linkTokens.set(url, token);
  entry.status = "loading";
  entry.error = "";
  if (force) entry.imageErrors = {};
  try {
    const data = await fetchLinkPreview(url, force);
    if (unmounted || linkTokens.get(url) !== token) return;
    const shots = (data.screenshots ?? []).filter((s) => !!s.screenshot);
    data.screenshots = shots;
    entry.data = data;
    entry.status = "ready";
    entry.activeIdx = 0;
    for (const s of shots) void loadShot(url, s.screenshot, token);
  } catch (err) {
    if (unmounted || linkTokens.get(url) !== token) return;
    entry.status = "error";
    entry.error = err instanceof Error ? err.message : String(err);
  }
}

const cardViews = computed(() =>
  props.links.map((url) => ({
    url,
    entry: entries[url] ?? EMPTY_ENTRY,
    cloudStatus: linkCloudStatus(url),
  })),
);

watch(
  () => props.links.slice(),
  (list) => {
    for (const url of list) {
      if (!entries[url]) void loadLink(url);
    }
  },
  { immediate: true },
);

function typeLabel(entry: PreviewEntry): { text: string; icon: string } {
  const ft = (entry.data?.fileType || entry.data?.type || "").toLowerCase();
  if (ft === "video") return { text: t("视频"), icon: "film" };
  if (ft === "folder") return { text: t("文件夹"), icon: "folder" };
  if (ft === "archive") return { text: t("压缩包"), icon: "archive" };
  if (ft === "image") return { text: t("图片"), icon: "image" };
  if (ft === "audio") return { text: t("音频"), icon: "audio" };
  return { text: t("资源"), icon: "magnet" };
}

function selectShot(url: string, idx: number) {
  const entry = ensureEntry(url);
  entry.activeIdx = idx;
  const shot = entry.data?.screenshots?.[idx];
  if (shot) void loadShot(url, shot.screenshot, linkTokens.get(url) ?? 0);
}

async function copyLink(url: string) {
  try {
    await navigator.clipboard.writeText(url);
    copiedUrl.value = url;
    if (copyTimer !== null) window.clearTimeout(copyTimer);
    copyTimer = window.setTimeout(() => {
      if (copiedUrl.value === url) copiedUrl.value = "";
    }, 1800);
  } catch {
    // Ignore clipboard rejection in restricted contexts.
  }
}

const activeLightbox = computed(() => {
  const lb = lightbox.value;
  if (!lb) return null;
  const entry = entries[lb.url];
  const shots = entry?.data?.screenshots ?? [];
  if (!shots.length) return null;
  const idx = Math.max(0, Math.min(shots.length - 1, lb.index));
  const shot = shots[idx];
  return {
    url: lb.url,
    title: entry?.data?.name || shortLinkHash(lb.url),
    index: idx,
    total: shots.length,
    time: formatShotTime(shot.time),
    src: entry?.images[shot.screenshot] ?? "",
  };
});

function handleCloudAction(url: string, status: LinkCloudStatus | null) {
  if (!status || status.state === "failed") {
    openCloudAddLink(url);
    return;
  }
  if (status.state === "done" && status.fileId) {
    void viewFile({ account: status.account, fileId: status.fileId });
    return;
  }
  openTransfers("cloud", status.state === "done" ? "done" : "", status.taskId ? `cloud:${status.account}:${status.taskId}` : "");
}

function openLightbox(url: string, index: number) {
  lightbox.value = { url, index };
}

function stepLightbox(delta: number) {
  const lb = activeLightbox.value;
  if (!lb || lb.total <= 1) return;
  const next = (lb.index + delta + lb.total) % lb.total;
  lightbox.value = { url: lb.url, index: next };
  selectShot(lb.url, next);
}

function onLightboxKey(e: KeyboardEvent) {
  if (!lightbox.value) return;
  if (e.key === "Escape") {
    e.preventDefault();
    e.stopImmediatePropagation();
    lightbox.value = null;
  } else if (e.key === "ArrowLeft") {
    e.preventDefault();
    e.stopImmediatePropagation();
    stepLightbox(-1);
  } else if (e.key === "ArrowRight") {
    e.preventDefault();
    e.stopImmediatePropagation();
    stepLightbox(1);
  }
}

watch(
  () => !!activeLightbox.value,
  (open) => {
    if (open) {
      window.addEventListener("keydown", onLightboxKey, true);
      void nextTick(() => lightboxEl.value?.focus());
    } else {
      window.removeEventListener("keydown", onLightboxKey, true);
    }
  },
);

onBeforeUnmount(() => {
  unmounted = true;
  window.removeEventListener("keydown", onLightboxKey, true);
  if (copyTimer !== null) window.clearTimeout(copyTimer);
});
</script>

<template>
  <section v-if="links.length" class="link-previews" :class="{ compact }">
    <div class="link-grid" :class="{ 'is-single': links.length === 1 && !compact }">
      <article v-for="(item, idx) in cardViews" :key="`${idx}:${item.url}`" class="link-card">
        <template v-for="{ url, entry, cloudStatus: status } in [item]" :key="`in-${idx}:${url}`">
          <!-- Visual Screenshot Stage -->
          <div class="media-stage" :class="{ 'is-placeholder': !(entry.status === 'ready' && entry.data?.screenshots?.length) }">
            <div v-if="entry.status === 'loading'" class="stage-skeleton" role="status">
              <div class="stage-shimmer" />
              <span>{{ t("正在加载预览") }}</span>
            </div>

            <template v-else-if="entry.status === 'ready' && entry.data?.screenshots?.length">
              <template v-for="shot in [entry.data.screenshots[entry.activeIdx] ?? entry.data.screenshots[0]]" :key="shot.screenshot">
                <button
                  v-if="entry.images[shot.screenshot]"
                  type="button"
                  class="hero-btn"
                  :aria-label="t('查看大图')"
                  @click="openLightbox(url, entry.activeIdx)"
                >
                  <img :src="entry.images[shot.screenshot]" :alt="entry.data.name || url" decoding="async" />
                  <span class="zoom-pill"><Icon name="expand" :size="11" /></span>
                </button>
                <div v-else-if="entry.imageErrors[shot.screenshot]" class="stage-empty">
                  <Icon :name="typeLabel(entry).icon" :size="20" />
                  <span>{{ t("暂无截图") }}</span>
                </div>
                <div v-else class="stage-skeleton">
                  <div class="stage-shimmer" />
                </div>

                <span class="stage-counter tnum">{{ entry.activeIdx + 1 }} / {{ entry.data.screenshots.length }}{{ formatShotTime(shot.time) ? ` · ${formatShotTime(shot.time)}` : "" }}</span>
              </template>
            </template>

            <div v-else class="stage-empty">
              <Icon :name="entry.status === 'error' ? 'alert' : typeLabel(entry).icon" :size="20" />
              <span>{{ entry.status === "error" ? t("无法获取链接预览") : t("暂无截图") }}</span>
            </div>

            <span class="type-pill">
              <Icon :name="typeLabel(entry).icon" :size="11" />
              {{ typeLabel(entry).text }}
            </span>
          </div>

          <!-- Interactive Multi-Frame Filmstrip -->
          <div v-if="entry.data?.screenshots && entry.data.screenshots.length > 1" class="thumb-strip">
            <button
              v-for="(shot, idx) in entry.data.screenshots"
              :key="`${idx}:${shot.screenshot}`"
              type="button"
              class="thumb-btn"
              :class="{ active: idx === entry.activeIdx }"
              @mouseenter="selectShot(url, idx)"
              @click="selectShot(url, idx)"
            >
              <img v-if="entry.images[shot.screenshot]" :src="entry.images[shot.screenshot]" :alt="`${idx + 1}`" decoding="async" />
              <span v-else class="thumb-dot" />
            </button>
          </div>

          <!-- Metadata & Quick Actions -->
          <div class="link-body" :class="{ 'is-grow': !!(entry.status === 'ready' && entry.data?.screenshots?.length) }">
            <h4 class="link-title" :title="entry.data?.name || url">
              {{ entry.data?.name || shortLinkHash(url) }}
            </h4>
            <p class="link-meta tnum">
              <template v-if="entry.data?.size">{{ bytes(entry.data.size, "0 B", 2) }}</template>
              <template v-if="entry.data?.size && entry.data?.count"> · </template>
              <template v-if="entry.data?.count">{{ t("{n} 个文件", { n: entry.data.count }) }}</template>
              <template v-if="entry.data?.size || entry.data?.count"> · </template>
              <code class="mono">{{ shortLinkHash(url) }}</code>
            </p>
            <div class="link-actions">
              <button type="button" class="act-btn" @click="copyLink(url)">
                <Icon :name="copiedUrl === url ? 'check' : 'copy'" :size="12" />
                {{ copiedUrl === url ? t("assistant|已复制") : t("复制链接") }}
              </button>
              <button v-if="entry.status === 'error'" type="button" class="act-btn" @click="loadLink(url, true)">
                <Icon name="refresh" :size="12" />
                {{ t("重试") }}
              </button>
              <button
                v-if="status === null"
                type="button"
                class="act-btn pri"
                @click="handleCloudAction(url, null)"
              >
                <Icon name="cloudAdd" :size="12" />
                {{ t("云添加") }}
              </button>
              <button
                v-else-if="status.state === 'pending' || status.state === 'running'"
                type="button"
                class="act-btn task-active"
                :class="{ tnum: status.state === 'running' }"
                :title="t('在传输中心查看')"
                @click="handleCloudAction(url, status)"
              >
                <Orbit :size="12" aria-hidden="true" />
                {{ status.state === "running" ? t("添加中 {n}%", { n: status.progress ?? 0 }) : t("已添加") }}
              </button>
              <button
                v-else-if="status.state === 'done'"
                type="button"
                class="act-btn task-done"
                :title="status.fileId ? t('点击查看云盘文件') : t('在传输中心查看')"
                @click="handleCloudAction(url, status)"
              >
                <Icon name="check" :size="12" />
                {{ t("已保存到云盘") }}
              </button>
              <button
                v-else
                type="button"
                class="act-btn task-failed"
                :title="status.error || t('点击重试云添加')"
                @click="handleCloudAction(url, status)"
              >
                <Icon name="alert" :size="12" />
                {{ t("云添加失败") }}
              </button>
            </div>
          </div>
        </template>
      </article>
    </div>

    <!-- Lightbox Modal -->
    <Teleport to="body">
      <div v-if="activeLightbox" ref="lightboxEl" class="link-lightbox scrim" tabindex="-1" role="dialog" aria-modal="true" :aria-label="activeLightbox.title" @click.self="lightbox = null">
        <div class="lb-panel">
          <header class="lb-head">
            <strong :title="activeLightbox.title">{{ activeLightbox.title }}</strong>
            <span class="lb-count tnum">{{ activeLightbox.index + 1 }} / {{ activeLightbox.total }}{{ activeLightbox.time ? ` · ${activeLightbox.time}` : "" }}</span>
            <button type="button" class="lb-close" :aria-label="t('关闭')" @click="lightbox = null">
              <Icon name="close" :size="15" />
            </button>
          </header>
          <div class="lb-stage">
            <button v-if="activeLightbox.total > 1" type="button" class="lb-nav prev" :aria-label="t('上一张')" @click="stepLightbox(-1)">
              <Icon name="chevronLeft" :size="18" />
            </button>
            <img v-if="activeLightbox.src" :src="activeLightbox.src" :alt="activeLightbox.title" />
            <div v-else class="stage-skeleton" role="status">
              <Orbit :size="18" />
              <span>{{ t("正在加载预览") }}</span>
            </div>
            <button v-if="activeLightbox.total > 1" type="button" class="lb-nav next" :aria-label="t('下一张')" @click="stepLightbox(1)">
              <Icon name="chevronRight" :size="18" />
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.link-previews { margin: 8px 0 12px; }
.link-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(248px, 1fr));
  gap: 10px;
}
.link-grid.is-single { max-width: 440px; grid-template-columns: minmax(0, 1fr); }
.link-previews.compact .link-grid { grid-template-columns: minmax(0, 1fr); }

.link-card {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-width: 0;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  overflow: hidden;
}

.media-stage {
  position: relative;
  flex: none;
  aspect-ratio: 16 / 9;
  background: var(--aui-tray);
  overflow: hidden;
}
.media-stage.is-placeholder {
  flex: 1 0 auto;
}
.hero-btn {
  display: block;
  width: 100%;
  height: 100%;
  padding: 0;
  border: 0;
  background: transparent;
  cursor: zoom-in;
}
.hero-btn img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  transition: transform 220ms ease;
}
.hero-btn:hover img { transform: scale(1.02); }

.zoom-pill {
  position: absolute;
  top: 8px;
  right: 8px;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 999px;
  background: rgba(12, 14, 18, 0.56);
  backdrop-filter: blur(8px);
  color: #fff;
  opacity: 0;
  transition: opacity 150ms ease;
}
.hero-btn:hover .zoom-pill { opacity: 1; }

.type-pill,
.stage-counter {
  position: absolute;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0 7px;
  border-radius: 999px;
  background: rgba(12, 14, 18, 0.58);
  backdrop-filter: blur(8px);
  color: rgba(255, 255, 255, 0.92);
  font-size: 10.5px;
  font-weight: 560;
  pointer-events: none;
}
.type-pill { top: 8px; left: 8px; }
.stage-counter { right: 8px; bottom: 8px; }

.stage-skeleton,
.stage-empty {
  position: relative;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  color: var(--fg-dim);
  font-size: 11px;
}
.stage-shimmer {
  position: absolute;
  inset: 0;
  background: linear-gradient(90deg, transparent 20%, var(--aui-subtle-hover) 50%, transparent 80%);
  background-size: 200% 100%;
  animation: link-shimmer 1.4s infinite linear;
}
@keyframes link-shimmer {
  0% { background-position: 200% 0; }
  100% { background-position: -200% 0; }
}

.thumb-strip {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(0, 1fr));
  gap: 4px;
  padding: 6px 10px 0;
  background: var(--aui-surface);
}
.thumb-btn {
  aspect-ratio: 16 / 9;
  min-height: 0;
  padding: 0;
  border: 0;
  border-radius: 5px;
  overflow: hidden;
  background: var(--aui-subtle);
  opacity: 0.68;
  cursor: pointer;
  transition: opacity 120ms ease, box-shadow 120ms ease;
}
.thumb-btn:hover,
.thumb-btn.active {
  opacity: 1;
  box-shadow: 0 0 0 1.5px var(--aui-info);
}
.thumb-btn img { display: block; width: 100%; height: 100%; object-fit: cover; }
.thumb-dot { display: block; width: 100%; height: 100%; background: var(--aui-subtle-hover); }

.link-body { padding: 10px 12px 11px; flex: 0 0 auto; display: flex; flex-direction: column; gap: 6px; }
.link-body.is-grow { flex: 1; }
.link-title {
  margin: 0;
  font-size: 12.5px;
  font-weight: 600;
  line-height: 1.38;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  overflow-wrap: anywhere;
}
.link-meta {
  margin: 0;
  font-size: 11px;
  color: var(--fg-dim);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 3px;
}
.mono { font-family: var(--font-mono, monospace); font-size: 10.5px; }

.link-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; margin-top: auto; padding-top: 4px; }
.act-btn {
  min-height: 0;
  height: 26px;
  padding: 0 9px;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  color: var(--fg-dim);
  font-size: 11px;
  font-weight: 560;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  white-space: nowrap;
  flex-shrink: 0;
}
.act-btn:hover { background: var(--aui-subtle-hover); color: var(--fg); }
.act-btn.pri,
.act-btn.task-active,
.act-btn.task-done,
.act-btn.task-failed { margin-left: auto; }
.act-btn.pri {
  background: var(--aui-primary);
  box-shadow: none;
  color: var(--aui-on-primary);
}
.act-btn.pri:hover { background: var(--aui-primary-hover); color: var(--aui-on-primary); }
.act-btn.task-active { --act-tone: var(--aui-info); }
.act-btn.task-done { --act-tone: var(--aui-ok); }
.act-btn.task-failed { --act-tone: var(--danger, #c43d3d); }
.act-btn.task-active,
.act-btn.task-done,
.act-btn.task-failed {
  background: color-mix(in srgb, var(--act-tone) 14%, transparent);
  box-shadow: 0 0 0 0.5px color-mix(in srgb, var(--act-tone) 42%, transparent);
  color: var(--act-tone);
}
.act-btn.task-active:hover,
.act-btn.task-done:hover,
.act-btn.task-failed:hover {
  background: color-mix(in srgb, var(--act-tone) 20%, transparent);
  color: var(--act-tone);
}

/* Lightbox Modal */
.link-lightbox {
  position: fixed;
  inset: 0;
  z-index: 950;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgba(8, 10, 14, 0.78);
  backdrop-filter: blur(10px);
}
.lb-panel {
  display: flex;
  flex-direction: column;
  max-width: min(960px, 94vw);
  max-height: 90vh;
  width: 100%;
  border-radius: var(--aui-r-lg);
  background: var(--glass-sheet, rgba(24, 27, 34, 0.94));
  box-shadow: 0 24px 64px rgba(0, 0, 0, 0.55), 0 0 0 1px var(--aui-ring);
  overflow: hidden;
}
.lb-head {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  border-bottom: 1px solid var(--line);
}
.lb-head strong {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
}
.lb-count { flex: none; font-size: 11.5px; color: var(--fg-dim); }
.lb-close,
.lb-nav {
  min-height: 0;
  width: 30px;
  height: 30px;
  padding: 0;
  border: 0;
  border-radius: var(--aui-r-md);
  display: grid;
  place-items: center;
  background: var(--aui-subtle);
  color: var(--fg);
}
.lb-close:hover,
.lb-nav:hover { background: var(--aui-subtle-hover); }
.lb-stage {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 280px;
  padding: 16px;
  background: rgba(0, 0, 0, 0.35);
}
.lb-stage img { max-width: 100%; max-height: 76vh; border-radius: var(--aui-r-sm); object-fit: contain; }
.lb-nav {
  position: absolute;
  top: 50%;
  transform: translateY(-50%);
  width: 36px;
  height: 36px;
  border-radius: 999px;
  background: rgba(12, 14, 18, 0.72);
  color: #fff;
}
.lb-nav.prev { left: 16px; }
.lb-nav.next { right: 16px; }
</style>
