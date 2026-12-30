<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onBeforeUpdate, onMounted, onUpdated, ref, watch } from "vue";
import { gridStep, useFileSection } from "../fileWindows";
import AggregateFiles from "./AggregateFiles.vue";
import ConfirmInline from "./ConfirmInline.vue";
import { lazyView } from "../lazyView";
import SaveSearch from "./SaveSearch.vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import SelectMenu from "./SelectMenu.vue";
import SelectionBar from "./SelectionBar.vue";
import Thumb from "./Thumb.vue";
import { bytes, clock, day, shownPath, stamp } from "../format";
import { t } from "../i18n";
import { WORKSPACE_QUERY, isTyping, modKey, onMac, useMedia, useOutsideClick } from "../dom";
import { vSlide } from "../slide";
import { exportShortcuts } from "../shortcut-export";
import {
  accounts,
  canPasteHere,
  clearSelection,
  clipboard,
  copyDownloadLink,
  copyToClipboard,
  currentFolderId,
  currentId,
  deleteForever,
  downloadEntries,
  drive,
  emptyTrash,
  entryIndex,
  filesPlace,
  folderCovers,
  freedText,
  goToCrumb,
  hasMore,
  indexReady,
  isPicked,
  listedEntry,
  loadMore,
  localSearchShown,
  loadTrashSummary,
  nowPlaying,
  openCreateShare,
  openExtract,
  openFolder,
  openRelocate,
  openComic,
  openViewer,
  organizeEntries,
  pasteClipboard,
  pickAll,
  pickAndUpload,
  pickRange,
  pickedEntries,
  play,
  player,
  refresh,
  relocate,
  removalSize,
  rename,
  renameSheet,
  restore,
  select,
  setLayout,
  setScope,
  setStarred,
  setVideoLayout,
  videoWorksShown,
  shares,
  showCover,
  showInfo,
  sorts,
  toggleStar,
  togglePick,
  trash,
  trashSummary,
  ui,
  visibleFiles,
  wholeDrive,
  visibleFolders,
  type CategoryFilter,
  type FilesScope,
  type Cover,
  type FilesAnchor,
} from "../store";
import type { Entry } from "../../bindings/github.com/tonyflux/pkp/internal/services";

// These replace the listing only when that search or layout is active.
const FilesSearch = lazyView(() => import("./FilesSearch.vue"));
const VideoWorksView = lazyView(() => import("./VideoWorksView.vue"));
const multiAccount = computed(() => accounts.list.length > 1);
const aggregate = computed(() => ui.view === "all" && ui.scope === "accounts");

const selected = computed(() => drive.selectedId ? listedEntry(drive.selectedId) : undefined);
// Two or more picked: checkboxes stay up and the batch bar floats over the list.
const multi = computed(() => pickedEntries.value.length > 1);
const workspaceNarrow = useMedia(WORKSPACE_QUERY);
// The server reads nothing inside the recycle bin (400 file_in_recycle_bin
// for any single entry), so play, preview, star and links are not offered
// there; opening an entry selects it, which brings up Restore and Delete permanently.
const inBin = computed(() => ui.view === "trash");
const recent = computed(() => ui.view === "recent");
const mediaGrid = computed(() => !inBin.value && (ui.category === "image" || ui.category === "video"));

const chips: { key: CategoryFilter; label: string }[] = [
  { key: "all", get label() { return t("全部"); } },
  { key: "video", get label() { return t("视频"); } },
  { key: "audio", get label() { return t("chip|音频"); } },
  { key: "image", get label() { return t("图片"); } },
  { key: "document", get label() { return t("chip|文档"); } },
  { key: "other", get label() { return t("其他"); } },
];

// Browse scope: first where to look, then the kind of file.
const scopes = computed<{ key: FilesScope; label: string }[]>(() => [
  { key: "folder", label: t("当前文件夹") },
  { key: "drive", label: t("整个云盘") },
  ...(multiAccount.value ? [{ key: "accounts" as const, label: t("所有账号") }] : []),
]);
const scopeShown = computed(() => ui.view === "all" && (aggregate.value || !(ui.query.trim() && indexReady.value)));
const scopeWarning = computed(() => ui.scope === "drive" && !indexReady.value);

const sortLabel = computed(() => sorts.find((s) => s.key === ui.sortKey)?.label ?? sorts[0].label);

const heading = computed(() => {
  const query = ui.query.trim();
  if (aggregate.value) return { title: query ? t("搜索结果") : t("全部文件"), sub: t("所有账号") };
  if (recent.value) return { title: t("最近添加"), sub: query ? t("「{query}」· 全盘", { query }) : "" };
  if (query && indexReady.value) return { title: t("搜索结果"), sub: t("「{query}」· 全盘", { query }) };
  if (ui.view === "starred") return { title: t("星标"), sub: t("你标记过的文件与文件夹") };
  if (ui.view === "trash") return { title: t("回收站"), sub: t("删除的内容会保留一段时间") };
  if (wholeDrive.value) return { title: t("全部文件"), sub: "" };
  const crumb = drive.trail.at(-1);
  return crumb ? { title: crumb.name, sub: "" } : { title: t("全部文件"), sub: "" };
});

const folderPath = computed(() => ui.view === "all" && drive.trail.length > 0 && !wholeDrive.value && !aggregate.value && !(ui.query.trim() && indexReady.value));

// Rows that carry where they live (search, the whole drive from the
// index) show it in place of the date.
const located = computed(() => !recent.value && !drive.live && (wholeDrive.value || (!!ui.query.trim() && indexReady.value)));

// Search results come from the whole drive, so each row says where it
// lives instead of when it changed.
const emptyText = computed(() => {
  if (recent.value) return ui.query.trim() ? t("没有匹配的文件") : ui.category === "all" ? t("云盘里还没有文件") : t("云盘里没有这类文件");
  if (wholeDrive.value && !ui.query) return ui.category === "all" ? t("云盘里还没有文件") : t("云盘里没有这类文件");
  if (!ui.query) return t("这里还没有内容");
  if (drive.live) return wholeDrive.value ? t("索引建立中，只能筛选已读取的文件") : t("索引建立中，暂时只能筛选当前文件夹");
  return t("没有匹配的文件");
});

// An indexed page knows the whole view's size; a live page only its own.
const countText = computed(() => {
  if (drive.listLoading && !drive.entries.length) return t("正在加载…");
  if (recent.value && drive.listError) return t("列表加载失败，请刷新重试");
  if (wholeDrive.value) {
    if (!drive.live && drive.total >= 0) return t("整个云盘 · {n} 个文件", { n: drive.total });
    return t("已读取 {n} 个文件 · 结果可能不完整", { n: drive.entries.length });
  }
  if (!drive.live && drive.total >= 0) return t("{n} 项", { n: drive.total });
  const parts: string[] = [];
  if (visibleFolders.value.length) parts.push(t("{n} 个文件夹", { n: visibleFolders.value.length }));
  parts.push(t("{n} 个文件", { n: visibleFiles.value.length }));
  return parts.join(" · ");
});

// The date beside a row: where it lives (search) or when it changed; in the
// bin, when the server will clear it — its delete_time, never a fixed
// number of days. A card spells that out; the list's column says it.
function when(entry: Entry, spelled = false): string {
  if (recent.value) return day(entry.createdTime);
  if (inBin.value) return spelled ? t("预计 {date} 清理", { date: stamp(entry.deleteTime) }) : stamp(entry.deleteTime);
  return entry.path ? shownPath(entry.path) : day(entry.modifiedTime);
}

// Two different waits. Opening a folder clears the rows, so an empty list
// plus the flag means "skeleton"; refreshing keeps the rows, so the same
// flag means "dim what is there and run the hairline".
const firstLoad = computed(() => drive.listLoading && !drive.entries.length);
const refreshing = computed(() => drive.listLoading && drive.entries.length > 0);
// Enough placeholders to fill a first screen, never a "page" of them.
const ghosts = { folders: 3, files: 8 };


/* ---------- folder covers ---------- */

// A card shows up to three of its folder's direct children from the index.
// The bin's folders keep the plain cover (the index's cover reads live rows
// only), as every card does until the index is ready.
function coverOf(folder: Entry): Cover | null {
  return inBin.value ? null : (folderCovers.get(folder.id) ?? null);
}


function folderLine(folder: Entry): string {
  const c = coverOf(folder);
  const count = !c ? "" : c.children ? t("{n} 项", { n: c.children }) : t("暂无内容");
  return [count, when(folder, true)].filter(Boolean).join(" · ");
}


// Covers are asked for while their card is on screen; the store batches
// the cards entering together into one call.
const coverWatch = new IntersectionObserver((seen) => {
  for (const e of seen) {
    const id = (e.target as HTMLElement).dataset.entry;
    if (id) showCover(id, e.isIntersecting && !inBin.value);
  }
});
const vCover = {
  mounted: (el: HTMLElement) => coverWatch.observe(el),
  unmounted: (el: HTMLElement) => {
    coverWatch.unobserve(el);
    if (el.dataset.entry) showCover(el.dataset.entry, false);
  },
};
onBeforeUnmount(() => coverWatch.disconnect());

function isPlaying(entry: Entry): boolean {
  return player.presentation !== "off" && (!player.owner || player.owner === currentId.value) && nowPlaying.value?.id === entry.id;
}

function activate(entry: Entry) {
  if (inBin.value) {
    select(entry);
    return;
  }
  if (entry.folder) {
    void openFolder(entry);
    return;
  }
  if (entry.playable) {
    void play(entry);
    return;
  }
  if (entry.category === "archive" && !entry.preview) {
    openExtract(entry);
    return;
  }
  // Everything else opens in the viewer: a picture, a document, text — or
  // the plain word that this kind cannot be shown.
  void openViewer(entry);
}

/* ---------- picking ---------- */

// Finder's rules: a click picks one, ⌘/Ctrl adds or removes, ⇧ extends.
function pick(entry: Entry, ev: MouseEvent) {
  if (ev.metaKey || ev.ctrlKey) togglePick(entry);
  else if (ev.shiftKey) pickRange(entry);
  else select(entry);
}

// A double click while extending a selection is two picks, not an open.
function open(entry: Entry, ev: MouseEvent) {
  if (ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
  activate(entry);
}

/* ---------- the ··· menu ---------- */

// One menu at a time, anchored to the button that opened it. It is
// teleported to <body> so the list's scroll clip and fade never cut it.
// It opens below the button, or above it when it does not fit below and
// there is more room above (a card at the window's foot); where neither
// side holds it, it scrolls within the larger one.
const MENU_GAP = 6;
const MENU_MARGIN = 12;
const menu = ref<{
  entries: Entry[];
  x: number;
  top: number;
  bottom: number;
  point: boolean;
  up: boolean;
  height: number;
  confirming: boolean;
} | null>(null);
const menuEntry = computed(() => menu.value?.entries.length === 1 ? menu.value.entries[0] : null);
const menuEl = ref<HTMLElement>();
const renameName = ref("");
const renameField = ref<HTMLInputElement>();
const renaming = ref(false);
const renameWorking = ref(false);

async function startRename() {
  const entry = menuEntry.value;
  if (!entry) return;
  renameName.value = entry.name;
  renaming.value = true;
  await nextTick();
  renameField.value?.focus();
  const dot = entry.folder ? -1 : entry.name.lastIndexOf(".");
  renameField.value?.setSelectionRange(0, dot > 0 ? dot : entry.name.length);
}

async function submitRename() {
  const entry = menuEntry.value;
  const name = renameName.value.trim();
  if (!entry || !name || renameWorking.value) return;
  if (name === entry.name) { closeMenu(); return; }
  renameWorking.value = true;
  let saved = false;
  try {
    saved = await rename(entry, name);
  } finally {
    renameWorking.value = false;
  }
  if (saved) closeMenu();
  else { await nextTick(); renameField.value?.focus(); }
}

function showMenu(entries: Entry[], x: number, top: number, bottom?: number) {
  menuTop = scroller.value?.scrollTop ?? 0;
  renaming.value = false;
  menu.value = { entries, x, top, bottom: bottom ?? top, point: bottom === undefined, up: false, height: 0, confirming: false };
}

function openMenu(entry: Entry, ev: MouseEvent) {
  if (renameWorking.value) return;
  if (!menu.value?.point && menuEntry.value?.id === entry.id) return closeMenu();
  const rect = (ev.currentTarget as HTMLElement).getBoundingClientRect();
  showMenu([entry], rect.right, rect.top, rect.bottom);
}

function openContextMenu(entry: Entry, ev: MouseEvent) {
  if (renameWorking.value) return;
  if (!isPicked(entry)) select(entry);
  showMenu(pickedEntries.value.length > 1 ? [...pickedEntries.value] : [entry], ev.clientX, ev.clientY);
}

function openCanvasMenu(ev: MouseEvent) {
  if (renameWorking.value || (ev.target instanceof Element && ev.target.closest("[data-entry], button, a, input, [data-menu]"))) return;
  showMenu([], ev.clientX, ev.clientY);
}

async function keyboardMenu(entries: Entry[], rename = false) {
  if (renameWorking.value) return;
  if (!entries.length) {
    const box = scroller.value?.getBoundingClientRect();
    showMenu([], box ? box.left + 40 : 120, box ? box.top + 40 : 120);
    return;
  }
  const entry = entries.find(e => e.id === drive.pickAnchor) ?? entries[0];
  const account = currentId.value;
  const card = await revealEntry(entry.id);
  if (account !== currentId.value || !card) return;
  const rect = card.getBoundingClientRect();
  if (rename) {
    const x = Math.min(rect.left + 340, rect.right);
    const y = rect.top;
    showMenu(entries, x, y, Math.min(rect.bottom, y + 48));
    void startRename();
  } else {
    showMenu([...entries], Math.min(rect.left + 120, rect.right - 12), rect.top + Math.min(rect.height / 2, 32));
  }
}

// Only rename and permanent deletion keep the menu open.
const menuItems = computed(() => {
  const items: { icon: string; label: string; run: () => unknown; title?: string; filled?: boolean; stay?: boolean; disabled?: boolean }[] = [];
  const m = menu.value;
  if (!m || m.confirming || renaming.value) return items;
  const { entries } = m;
  const e = menuEntry.value;
  function add(icon: string, label: string, run: () => unknown, title?: string, filled?: boolean) {
    items.push({ icon, label, run, title, filled });
  }
  if (!entries.length) {
    if (!inBin.value) {
      if (ui.view === 'all' && !wholeDrive.value && !ui.query.trim()) {
        add('folderPlus', t('新建文件夹'), () => ui.newFolderOpen = true);
        add('upload', t('上传文件'), () => pickAndUpload('files'));
        add('folderUpload', t('上传文件夹'), () => pickAndUpload('folders'));
      }
      add('cloudAdd', t('云添加'), () => ui.cloudAddOpen = true);
      if (canPasteHere.value) {
        const move = clipboard.mode === 'move';
        add(move ? 'move' : 'copy', move ? t('移动 {n} 项到这里', { n: clipboard.items.length }) : t('粘贴 {n} 项到这里', { n: clipboard.items.length }), () => pasteClipboard());
      }
    }
    add('refresh', t('刷新'), refresh);
    add(ui.layout === 'grid' ? 'list' : 'grid', ui.layout === 'grid' ? t('列表') : t('网格'), () => setLayout(ui.layout === 'grid' ? 'list' : 'grid'));
    const n = visibleFolders.value.length + visibleFiles.value.length;
    if (n) add('check', t('全选已加载的 {n} 项'), pickAll);
    return items;
  }
  const info = () => { if (e) { select(e); showInfo(); } };
  if (inBin.value) {
    if (e) add('info', t('查看信息'), info);
    add('restore', t('还原'), () => restore(entries));
    items.push({ icon: 'trash', label: t('彻底删除'), stay: true, run: () => m.confirming = true });
    return items;
  }
  if (e?.folder) add('folder', t('打开'), () => openFolder(e));
  if (e?.playable) add('play', t('播放'), () => play(e));
  if (e?.preview) add('eye', t('预览'), () => openViewer(e));
  if (e?.folder || e?.preview === 'image') add('image', t('作为漫画阅读'), () => openComic(e));
  if (e?.category === 'archive' && !e.folder) add('archive', t('在线解压'), () => openExtract(e));
  add('spark', t('整理这些'), () => organizeEntries(entries), e ? t('按文件名整理成影视文件夹结构，执行前可逐项检查') : undefined);
  if (e) add('info', t('查看信息'), info);
  else add('text', t('按规则改名'), () => renameSheet.entries = [...entries]);
  add('share', t('分享'), () => openCreateShare(entries));
  const starred = entries.every(row => row.starred);
  function addStar() {
    add('star', starred ? t('取消星标') : t('action|星标'), () => setStarred(entries, !starred), undefined, starred);
  }
  if (e) addStar();
  if (e && !e.folder) add('link', t('复制直链'), () => copyDownloadLink(e));
  add('download', t('下载到电脑'), () => downloadEntries(entries));
  items.push({
    icon: 'popout', label: t('创建快捷方式'), disabled: !!ui.shortcutExport, run: () => exportShortcuts(entries),
    title: t('将创建 {n} 个本机快捷方式，不会下载原文件。保存到同步目录可能暴露文件名和本机路径。', { n: entries.length }),
  });
  add('copy', t('复制'), () => copyToClipboard('copy', entries));
  add('move', t('剪切'), () => copyToClipboard('move', entries));
  if (e) items.push({ icon: 'text', label: t('重命名'), stay: true, run: startRename });
  add('move', t('移动到'), () => openRelocate('move', entries));
  add('copy', t('复制到'), () => openRelocate('copy', entries));
  if (!e) addStar();
  add('trash', t('移到回收站'), () => trash(entries), e ? t('可以在回收站还原；空间要等彻底删除后才释放（{key}）', { key: onMac ? `${modKey}⌫` : 'Delete' }) : undefined);
  return items;
});

function confirmMenu() {
  const m = menu.value;
  closeMenu();
  if (m?.confirming) void deleteForever(m.entries);
}

// Measure again when an inline question changes the height.
watch(
  [menu, () => menu.value?.confirming, renaming],
  async () => {
    await nextTick();
    const m = menu.value;
    if (!m || !menuEl.value) return;
    const gap = m.point ? 2 : MENU_GAP;
    const below = window.innerHeight - m.bottom - gap - MENU_MARGIN;
    const above = m.top - gap - MENU_MARGIN;
    const el = menuEl.value;
    el.scrollTop = 0;
    m.height = el.scrollHeight + el.offsetHeight - el.clientHeight;
    m.up = m.height > below && above > below;
  },
);

const menuStyle = computed(() => {
  const m = menu.value;
  if (!m) return {};
  const width = renaming.value ? 340 : m.confirming ? 280 : 196;
  const gap = m.point ? 2 : MENU_GAP;
  const maxH = window.innerHeight - MENU_MARGIN * 2;
  const pos = m.point
    ? { left: `${Math.max(MENU_MARGIN, Math.min(m.x, window.innerWidth - width - MENU_MARGIN))}px` }
    : { right: `${Math.max(MENU_MARGIN, Math.min(window.innerWidth - m.x, window.innerWidth - width - MENU_MARGIN))}px` };
  if (m.point && m.height) {
    const h = Math.min(m.height, maxH);
    const rawTop = m.up ? m.top - gap - h : m.bottom + gap;
    return {
      ...pos,
      top: `${Math.max(MENU_MARGIN, Math.min(rawTop, window.innerHeight - MENU_MARGIN - h))}px`,
      maxHeight: `${maxH}px`,
    };
  }
  const room = Math.max(m.up ? m.top - gap - MENU_MARGIN : window.innerHeight - m.bottom - gap - MENU_MARGIN, 120);
  return {
    ...pos,
    ...(m.up ? { bottom: `${window.innerHeight - m.top + gap}px` } : { top: `${m.bottom + gap}px` }),
    ...(m.height ? { maxHeight: `${room}px` } : {}),
  };
});

function closeMenu() {
  if (renameWorking.value) return;
  renaming.value = false;
  menu.value = null;
}

useOutsideClick("[data-menu]", () => !!menu.value, closeMenu);

/* ---------- the recycle bin ---------- */

// Empty Trash asks with the index's count and size; before the index is
// ready it says what the list holds.
const emptying = ref(false);
const emptyTrashText = computed(() => {
  const count = trashSummary.ready ? trashSummary.count : drive.total >= 0 && !drive.live ? drive.total : drive.entries.length;
  const size = trashSummary.ready ? trashSummary.size : removalSize(drive.entries);
  return t("清空回收站？{n} 项 · {size}，无法撤销。", { n: count, size: bytes(size, "0 B") });
});

function askEmptyTrash() {
  emptying.value = true;
  void loadTrashSummary();
}

function confirmEmptyTrash() {
  emptying.value = false;
  void emptyTrash();
}

watch(
  [inBin, currentId],
  ([bin]) => {
    closeMenu();
    emptying.value = false;
    if (bin) void loadTrashSummary();
  },
  { immediate: true },
);

// Delete / ⌘⌫ in the bin deletes for good, so it asks first, in a bar where
// the batch bar floats; Keep takes focus (Delete then Enter never deletes)
// and Esc puts it away.
const keyConfirm = ref<Entry[] | null>(null);
const keyConfirmEl = ref<HTMLElement>();

watch(keyConfirm, async (entries) => {
  if (!entries) return;
  await nextTick();
  keyConfirmEl.value?.querySelector<HTMLButtonElement>("button.quiet")?.focus();
});
watch([() => drive.picked, () => ui.view], () => (keyConfirm.value = null));


function confirmKeyDelete() {
  const entries = keyConfirm.value;
  keyConfirm.value = null;
  if (entries) void deleteForever(entries);
}

// What Delete acts on: the picks, else the focused card or row.
function eraseTargets(): Entry[] {
  if (pickedEntries.value.length) return pickedEntries.value;
  const id = document.activeElement instanceof HTMLElement ? document.activeElement.closest<HTMLElement>("[data-entry]")?.dataset.entry : "";
  const focused = id ? listedEntry(id) : null;
  return focused ? [focused] : selected.value ? [selected.value] : [];
}

/* ---------- keyboard ---------- */

const folders = useFileSection(visibleFolders, () => ui.layout);
const files = useFileSection(visibleFiles, () => ui.layout === "grid" && mediaGrid.value ? "media" : ui.layout);
const { element: folderList, cells: folderCells } = folders;
const { element: fileList, cells: fileCells } = files;

function moveSelectionByKey(key: string, extend: boolean): boolean {
  const count = visibleFolders.value.length;
  const last = count + visibleFiles.value.length - 1;
  if (last < 0) return false;
  const current = (extend ? drive.picked.at(-1) : drive.pickAnchor) || drive.picked[0];
  const idx = current ? entryIndex.value.get(current) : undefined;
  const back = key === "ArrowUp" || key === "ArrowLeft";
  let next: number;
  if (key === "Home") next = 0;
  else if (key === "End") next = last;
  else if (idx === undefined) next = back ? last : 0;
  else if (ui.layout === "list" || key === "ArrowLeft" || key === "ArrowRight") {
    next = Math.max(0, Math.min(last, idx + (back ? -1 : 1)));
  } else {
    next = gridStep(idx, !back, count, visibleFiles.value.length, folders.columns(), files.columns());
  }
  const target = next < count ? visibleFolders.value[next] : visibleFiles.value[next - count];
  if (extend) pickRange(target);
  else select(target);
  void revealEntry(target.id);
  return true;
}

function onKeydown(ev: KeyboardEvent) {
  if (ev.target instanceof Element && ev.target.closest('[aria-modal="true"]')) return;
  // The Delete confirm owns the keys while it is up: Esc puts it away, the
  // rest reach its buttons.
  if (keyConfirm.value) {
    if (ev.key === "Escape") {
      ev.preventDefault();
      keyConfirm.value = null;
    }
    return;
  }
  // Esc closes the innermost thing first: the menu, then the selection.
  if (ev.key === "Escape" && menu.value) {
    closeMenu();
    return;
  }
  if (ev.key === "Escape" && emptying.value) {
    emptying.value = false;
    return;
  }
  if (menu.value?.confirming || (ev.target instanceof Node && menuEl.value?.contains(ev.target)) || isTyping(ev)) return;
  // Focused task and card buttons own their keys, not the selection behind them.
  if (document.activeElement?.closest("[data-file-tasks], [data-file-task-entry], .card button")) return;
  // Selection keys belong to the page only while it is in front and no
  // sheet is up; the page also sits, hidden, under the viewer.
  const sheetUp = !!relocate.mode || !!shares.targets.length || ui.cloudAddOpen || ui.newFolderOpen || renameSheet.entries.length > 0;
  const pageKeys = ui.route === "files" && !sheetUp && !localSearchShown.value && !videoWorksShown.value && !aggregate.value;
  const mod = (onMac ? ev.metaKey && !ev.ctrlKey : ev.ctrlKey && !ev.metaKey) && !ev.altKey && !ev.shiftKey;
  const key = ev.key.length === 1 ? ev.key.toLowerCase() : ev.key;
  if (pageKeys && mod && key === "a") {
    ev.preventDefault();
    pickAll();
    return;
  }
  // Copy / Cut / Paste entries within the drive when no text is selected.
  if (pageKeys && !inBin.value && mod && (key === "c" || key === "x") && !window.getSelection()?.toString()) {
    const targets = eraseTargets();
    if (targets.length) {
      ev.preventDefault();
      copyToClipboard(key === "x" ? "move" : "copy", targets);
    }
    return;
  }
  if (pageKeys && !inBin.value && canPasteHere.value) {
    if (mod && key === "v") {
      ev.preventDefault();
      void pasteClipboard();
      return;
    }
    if (onMac && ev.metaKey && !ev.ctrlKey && ev.altKey && !ev.shiftKey && (key === "v" || ev.code === "KeyV")) {
      ev.preventDefault();
      void pasteClipboard("move");
      return;
    }
  }
  // F2 renames the selected entry, or opens Rename by Rule when several are picked.
  if (pageKeys && !inBin.value && ev.key === "F2" && !ev.metaKey && !ev.ctrlKey && !ev.altKey && !ev.shiftKey) {
    const targets = eraseTargets();
    if (!targets.length) return;
    ev.preventDefault();
    if (targets.length === 1) keyboardMenu(targets, true);
    else renameSheet.entries = [...targets];
    return;
  }
  // ContextMenu key or Shift+F10 opens the context menu for the selection (or canvas).
  if (
    pageKeys &&
    ((ev.key === "ContextMenu" && !ev.metaKey && !ev.ctrlKey && !ev.altKey && !ev.shiftKey) ||
      (ev.key === "F10" && ev.shiftKey && !ev.metaKey && !ev.ctrlKey && !ev.altKey))
  ) {
    ev.preventDefault();
    keyboardMenu(eraseTargets());
    return;
  }
  // Shift+Delete or ⌥⌘⌫ deletes permanently (with confirmation), bypassing Trash.
  const shiftDelete = ev.key === "Delete" && ev.shiftKey && !ev.metaKey && !ev.ctrlKey && !ev.altKey;
  const optCmdBackspace = onMac && ev.key === "Backspace" && ev.metaKey && ev.altKey && !ev.ctrlKey && !ev.shiftKey;
  if (pageKeys && (shiftDelete || optCmdBackspace)) {
    const targets = eraseTargets();
    if (!targets.length) return;
    ev.preventDefault();
    keyConfirm.value = [...targets];
    return;
  }
  // Delete / ⌘⌫ (Ctrl+Backspace): to the bin; in the bin, for good, after asking.
  const plainDelete = ev.key === "Delete" && !ev.metaKey && !ev.ctrlKey && !ev.altKey && !ev.shiftKey;
  if (pageKeys && (plainDelete || (mod && ev.key === "Backspace"))) {
    const targets = eraseTargets();
    if (!targets.length) return;
    ev.preventDefault();
    if (inBin.value) keyConfirm.value = [...targets];
    else void trash(targets);
    return;
  }
  if (pageKeys && ev.key === "Escape" && drive.picked.length) {
    clearSelection();
    return;
  }
  // Arrow keys and Home/End move or extend the selection across folders and files.
  if (
    pageKeys &&
    !ev.metaKey &&
    !ev.ctrlKey &&
    !ev.altKey &&
    (ev.key === "ArrowUp" || ev.key === "ArrowDown" || ev.key === "ArrowLeft" || ev.key === "ArrowRight" || ev.key === "Home" || ev.key === "End")
  ) {
    if (document.activeElement?.closest("[data-playback]")) return;
    if (moveSelectionByKey(ev.key, ev.shiftKey)) {
      ev.preventDefault();
    }
    return;
  }
  // macOS Finder's ⌘↓ opens the selected item (symmetric with ⌘↑ to go up).
  if (pageKeys && onMac && ev.metaKey && !ev.ctrlKey && !ev.altKey && !ev.shiftKey && ev.key === "ArrowDown") {
    const current = selected.value;
    if (current) {
      ev.preventDefault();
      activate(current);
    }
    return;
  }

  // Space and Enter open what the list has picked: only while it is in front.
  if (ui.route !== "files" || aggregate.value) return;
  if (ev.key !== " " && ev.key !== "Enter") return;
  if (ev.metaKey || ev.ctrlKey || ev.altKey || localSearchShown.value || videoWorksShown.value) return;
  if (document.activeElement?.closest("[data-playback]")) return;
  const current = selected.value;
  if (!current) return;
  if (ev.key === " ") {
    if (current.folder || current.playable || inBin.value) return;
    ev.preventDefault();
    void openViewer(current);
    return;
  }
  ev.preventDefault();
  activate(current);
}

onMounted(() => window.addEventListener("keydown", onKeydown));
onBeforeUnmount(() => window.removeEventListener("keydown", onKeydown));

/* ---------- keeping the place when the layout moves ---------- */

// Picking never changes the grid (the context column is always there). Two
// things do: the column being put away or brought back, and the window
// being resized. Then the columns reflow, and the card the user is about —
// the focused or picked one while it is in view, else the first in view —
// keeps its height on screen with the least scroll that keeps the
// place. The browser's own scroll anchoring is off (`overflow-anchor`), so
// this is the only correction.
const scroller = ref<HTMLElement>();
let anchor: FilesAnchor | null = null;
let anchorWidth = 0;

// Resolve only mounted entries. This map changes at window boundaries,
// never on a scroll frame or a selection change.
const mountedEntries = new Map<string, HTMLElement>();
const vEntry = {
  mounted(el: HTMLElement) { mountedEntries.set(el.dataset.entry!, el); },
  unmounted(el: HTMLElement) {
    const id = el.dataset.entry!;
    if (mountedEntries.get(id) === el) mountedEntries.delete(id);
  },
};

function cardOf(id: string): HTMLElement | null {
  return mountedEntries.get(id) ?? null;
}

function inView(root: HTMLElement, el: HTMLElement): boolean {
  const box = root.getBoundingClientRect();
  const b = el.getBoundingClientRect();
  return b.bottom > box.top && b.top < box.bottom;
}

function anchorCard(): HTMLElement | null {
  const root = scroller.value;
  if (!root) return null;
  const focused = document.activeElement instanceof HTMLElement ? document.activeElement.closest<HTMLElement>("[data-entry]") : null;
  if (focused && root.contains(focused) && inView(root, focused)) return focused;
  const picked = drive.pickAnchor || drive.picked[0];
  const card = picked ? cardOf(picked) : null;
  if (card && inView(root, card)) return card;
  const top = root.getBoundingClientRect().top;
  return folders.first(top) ?? files.first(top);
}

function noteAnchor() {
  // A spacer swap during reflow can itself emit a scroll before the
  // ResizeObserver runs. Keep the pre-resize anchor until it consumes it.
  const root = scroller.value;
  if (root && root.clientWidth === anchorWidth) anchor = savePlace();
}

let keepBottom = false;
function draw() {
  const root = scroller.value;
  if (!root) return;
  folders.draw(root);
  files.draw(root);
}

function measure(held?: FilesAnchor | null) {
  const root = scroller.value;
  if (!root?.clientWidth) return;
  const origin = root.getBoundingClientRect().top - root.scrollTop;
  const card = held && cardOf(held.id);
  const correction = folders.measure(root, origin, card, held?.offset) + files.measure(root, origin, card, held?.offset);
  if (keepBottom) root.scrollTop = root.scrollHeight;
  else if (correction) root.scrollTop += correction;
  if (keepBottom || (correction && !card)) draw();
}

// WebKit can clamp scrollTop as Vue removes a tall spacer, before the
// replacement rows/spacers are inserted. Restore only on the same list;
// a new directory, hidden viewer or layout change has its own anchor.
let patchTop = 0;
onBeforeUpdate(() => { patchTop = scroller.value?.scrollTop ?? 0; });
onMounted(() => measure());
onUpdated(() => {
  const root = scroller.value;
  if (root && patchTop && root.scrollTop < patchTop) root.scrollTop = patchTop;
  measure();
});

let menuTop = 0;
let scrollFrame = 0;
function onScroll() {
  if (menu.value && menuTop !== scroller.value?.scrollTop) closeMenu();
  if (!scrollFrame) scrollFrame = requestAnimationFrame(updateWindow);
}

function updateWindow() {
  scrollFrame = 0;
  const root = scroller.value;
  if (!root) return;
  // A jump to the bottom must still land there if the last screen has
  // more two-line names than the rows already measured.
  keepBottom = root.scrollTop > 0 && root.scrollHeight - root.clientHeight - root.scrollTop < 1;
  draw();
  void nextTick(() => {
    keepBottom = false;
    noteAnchor();
  });
}

// Set when the user shows or puts away the column: after that reflow the
// picked card is also brought into view if it left it, keeping it visible
// after View info. Done in the resize pass, after the anchor, so
// neither undoes the other.
let revealPick = false;

// After a reflow, before paint: put the anchor back where it was.
const resizes = new ResizeObserver(([change]) => {
  const width = (change.target as HTMLElement).clientWidth;
  if (!width) return;
  const held = anchorWidth && width !== anchorWidth ? anchor : null;
  const reveal = revealPick;
  revealPick = false;
  anchorWidth = width;
  folders.resize();
  files.resize();
  measure(held);
  const id = drive.pickAnchor || drive.picked[0];
  if (held) {
    void restorePlace(held).then(() => {
      if (reveal && id) void revealEntry(id);
    });
  } else if (reveal && id) void revealEntry(id);
  else void nextTick(noteAnchor);
});

watch(scroller, (el, before) => {
  patchTop = 0;
  if (before) resizes.unobserve(before);
  anchorWidth = 0;
  anchor = null;
  if (el) resizes.observe(el);
}, { flush: "sync" });
watch(
  () => drive.picked,
  () => void nextTick(noteAnchor),
);
// The place is taken again just before the column moves.
watch(
  () => ui.panelOpen,
  () => {
    noteAnchor();
    revealPick = true;
  },
  { flush: "pre" },
);
watch(() => ui.layout, () => {
  const place = savePlace();
  if (place) void restorePlace(place);
});
onBeforeUnmount(() => {
  resizes.disconnect();
  cancelAnimationFrame(scrollFrame);
});

// Switching accounts keeps each account's place in its list: the
// store asks for it on the way out and hands it back on the way in.
function savePlace(): FilesAnchor | null {
  const root = scroller.value;
  const card = anchorCard();
  if (!root || !card) return null;
  const id = card.dataset.entry;
  if (!id) return null;
  return { id, offset: card.getBoundingClientRect().top - root.getBoundingClientRect().top, top: root.scrollTop };
}

// Mount a distant target first, then align its actual box, not an estimate.
async function mountEntry(root: HTMLElement, id: string) {
  const card = cardOf(id);
  if (card) return card;
  const index = entryIndex.value.get(id);
  if (index === undefined) return null;
  const count = visibleFolders.value.length;
  root.scrollTop = index < count ? folders.position(index) : files.position(index - count);
  draw();
  await nextTick();
  return cardOf(id);
}

async function restorePlace(place: FilesAnchor | null) {
  await nextTick();
  const root = scroller.value;
  if (!root) return;
  const card = place ? await mountEntry(root, place.id) : null;
  if (place && card) {
    const bounds = card.getBoundingClientRect();
    // A partly visible tall card can turn into a much shorter table row.
    // Keep it readable rather than restoring the whole row above the fold.
    const offset = place.offset <= -bounds.height ? 0 : place.offset;
    root.scrollTop += bounds.top - root.getBoundingClientRect().top - offset;
  } else root.scrollTop = place?.top ?? 0;
  draw();
  void nextTick(noteAnchor);
}

async function revealEntry(id: string) {
  await nextTick();
  const root = scroller.value;
  if (!root) return null;
  const card = await mountEntry(root, id);
  card?.scrollIntoView({ block: "nearest" });
  draw();
  await nextTick();
  noteAnchor();
  return card;
}

watch(aggregate, (combined) => {
  if (combined) return;
  filesPlace.save = savePlace;
  filesPlace.restore = (place) => void restorePlace(place);
  filesPlace.reveal = (id) => void revealEntry(id);
}, { immediate: true, flush: "sync" });
onBeforeUnmount(() => {
  filesPlace.save = () => null;
  filesPlace.restore = () => {};
  filesPlace.reveal = () => {};
});

// Hidden under the viewer or the Info page, the list is display:none and a
// box that is not laid out has no scroll position to keep; it is put back
// when the list shows again.
const shown = computed(() => ui.route === "files" && !(ui.workspace === "info" && workspaceNarrow.value));
let parkedTop = 0;
watch(
  shown,
  async (now) => {
    if (!now) {
      parkedTop = scroller.value?.scrollTop ?? 0;
      return;
    }
    await nextTick();
    if (scroller.value) scroller.value.scrollTop = parkedTop;
    measure();
  },
  { flush: "pre" },
);
</script>

<template>
  <section class="files canvas">
    <!-- Conditions in the search box (type, size, playback…): the index answers them
         on a page of its own; plain words keep the list as it always was. -->
    <FilesSearch v-if="localSearchShown" />
    <template v-else>
    <header class="head">
      <div class="heading-location">
        <template v-if="folderPath">
          <nav class="crumbs" :aria-label="t('文件夹位置')" tabindex="0" @keydown.stop>
            <button class="quiet" @click="goToCrumb(0)">{{ t("全部文件") }}</button>
            <template v-for="(crumb, i) in drive.trail.slice(0, -1)" :key="crumb.id">
              <Icon name="chevronRight" :size="14" />
              <button class="quiet" :title="crumb.name" @click="goToCrumb(i + 1)">{{ crumb.name }}</button>
            </template>
          </nav>
          <Icon class="path-separator" name="chevronRight" :size="16" />
          <h1 class="title" :title="heading.title">{{ heading.title }}</h1>
        </template>
        <template v-else>
          <h1 class="title" :title="heading.title">{{ heading.title }}</h1>
          <p v-if="heading.sub" class="sub">{{ heading.sub }}</p>
        </template>
      </div>
    </header>

    <div class="controls">
    <div v-if="scopeShown" class="scope-row">
        <div v-slide class="segments scope glass-well" role="group" :aria-label="t('浏览范围')">
          <button
            v-for="s in scopes"
            :key="s.key"
            :class="{ on: ui.scope === s.key }"
            :aria-pressed="ui.scope === s.key"
            @click="setScope(s.key)"
          >
            {{ s.label }}
          </button>
        </div>
        <span v-if="scopeWarning" class="scope-hint" role="status">{{ t("本地索引建立中，结果可能不完整") }}</span>
    </div>
    <template v-if="!aggregate">
      <!-- Category filters share a compact control. -->
      <div v-slide class="segments kinds glass-well" role="tablist" :aria-label="t('分类')">
        <button
          v-for="chip in chips"
          :key="chip.key"
          role="tab"
          :aria-selected="ui.category === chip.key"
          :class="{ on: ui.category === chip.key }"
          @click="ui.category = chip.key"
        >
          {{ chip.label }}
        </button>
      </div>
      <div v-if="ui.category === 'video' && !inBin && !recent" v-slide class="segments glass-well video-layout" role="group" :aria-label="t('视频视图')">
        <button :class="{ on: !videoWorksShown }" :aria-pressed="!videoWorksShown" @click="setVideoLayout('files')">{{ t("按文件") }}</button>
        <button :class="{ on: videoWorksShown }" :aria-pressed="videoWorksShown" @click="setVideoLayout('works')">{{ t("按作品") }}</button>
      </div>

      <span class="spacer" />
      <SaveSearch v-if="ui.query.trim() && indexReady && ui.view !== 'trash' && !recent" />

      <div v-if="!videoWorksShown" class="view-options">
        <div v-slide class="segments compact glass-well">
          <button :class="{ on: ui.layout === 'grid' }" :title="t('网格')" :aria-pressed="ui.layout === 'grid'" @click="setLayout('grid')">
            <Icon name="grid" :size="18" />
          </button>
          <button :class="{ on: ui.layout === 'list' }" :title="t('列表')" :aria-pressed="ui.layout === 'list'" @click="setLayout('list')">
            <Icon name="list" :size="18" />
          </button>
        </div>

        <div v-if="!recent" class="sort glass-well">
          <SelectMenu
            v-model="ui.sortKey"
            class="picker"
            :title="t('排序方式')"
            :label="t('排序方式')"
            :options="sorts.map((s) => ({ value: s.key, label: s.label }))"
          >
            <span>{{ sortLabel }}</span>
            <Icon name="chevronDown" :size="16" />
          </SelectMenu>
          <span class="divider" aria-hidden="true" />
          <button class="quiet icon dir" :class="{ asc: ui.sortAsc }" :title="ui.sortAsc ? t('升序') : t('降序')" @click="ui.sortAsc = !ui.sortAsc">
            <Icon name="sort" :size="18" />
          </button>
        </div>
      </div>

      <!-- Trash's one page-wide action ends the control row at the wells'
           height, as the other pages put theirs beside their controls. -->
      <button
        v-if="inBin"
        class="purge"
        :class="{ on: emptying }"
        :disabled="!drive.entries.length"
        :aria-expanded="emptying"
        @click="emptying ? (emptying = false) : askEmptyTrash()"
      >
        <Icon name="trash" :size="17" />{{ t("清空回收站") }}
      </button>
    </template>
    </div>
    <AggregateFiles v-if="aggregate" />
    <template v-else>

    <VideoWorksView
      v-if="videoWorksShown"
      :folder-id="!ui.query.trim() && ui.view === 'all' && ui.scope === 'folder' ? currentFolderId : undefined"
      :starred="ui.view === 'starred'"
      :query="ui.query"
    />
    <template v-else>
    <ConfirmInline
      v-if="inBin && emptying"
      class="purge-confirm"
      :message="emptyTrashText"
      :confirm-label="t('清空回收站')"
      :cancel-label="t('保留')"
      danger
      irreversible
      @cancel="emptying = false"
      @confirm="confirmEmptyTrash"
    />

    <!-- Finder drops land here (main.go's WindowFilesDropped handler reads
         data-upload-parent). Only the browsable tree accepts them: starred,
         trash, search results and the whole drive are not folders to upload
         into. -->
    <div
      class="body"
      v-bind="
        ui.view === 'all' && ui.scope === 'folder'
          ? { 'data-file-drop-target': '', 'data-drop-label': t('拖放到这里上传'), 'data-upload-parent': currentFolderId, 'data-upload-account': currentId }
          : {}
      "
    >
      <div v-if="refreshing" class="hairline late" aria-hidden="true" />

      <div v-if="firstLoad" class="scroll ghost late" aria-busy="true" :aria-label="t('正在加载')">
        <!-- The whole drive lays out files only. -->
        <template v-if="!wholeDrive && !recent">
        <div class="skel ghost-h2" />
        <div v-if="ui.layout === 'grid'" class="folders">
          <div v-for="i in ghosts.folders" :key="i" class="folder ghost-folder" :style="{ '--i': i }">
            <span class="skel ghost-icon" />
            <span class="folder-meta">
              <span class="folder-text">
                <span class="skel ghost-line" style="width: 62%" />
                <span class="skel ghost-line thin" style="width: 38%" />
              </span>
            </span>
          </div>
        </div>
        <div v-else class="ghost-rows">
          <div v-for="i in ghosts.folders" :key="i" class="ghost-row" :style="{ '--i': i }">
            <span class="skel ghost-icon small" />
            <span class="skel ghost-line" :style="{ width: 24 + ((i * 23) % 30) + '%' }" />
            <span class="spacer" />
            <span class="skel ghost-line thin" style="width: 84px" />
          </div>
        </div>
        </template>
        <div class="skel ghost-h2" />
        <div v-if="ui.layout === 'grid'" class="grid" :class="{ 'media-grid': mediaGrid }">
          <div v-for="i in ghosts.files" :key="i" class="card ghost-card" :style="{ '--i': i + ghosts.folders }">
            <div class="thumb skel" />
            <div class="meta">
              <span class="skel ghost-line" :style="{ width: 48 + ((i * 37) % 40) + '%' }" />
              <span class="skel ghost-line thin" style="width: 40%" />
            </div>
          </div>
        </div>
        <div v-else class="ghost-rows">
          <div v-for="i in ghosts.files" :key="i" class="ghost-row" :style="{ '--i': i + ghosts.folders }">
            <span class="skel ghost-icon small" />
            <span class="skel ghost-line" :style="{ width: 30 + ((i * 29) % 40) + '%' }" />
            <span class="spacer" />
            <span class="skel ghost-line thin" style="width: 64px" />
            <span class="skel ghost-line thin" style="width: 84px" />
          </div>
        </div>
      </div>

      <div v-else ref="scroller" class="scroll" :class="{ stale: refreshing, selecting: multi }" @scroll.passive="onScroll" @focusin="draw" @contextmenu.prevent="openCanvasMenu">
        <template v-if="visibleFolders.length && !(recent && !indexReady)">
          <h2>{{ t("section|文件夹") }} <span class="count">({{ visibleFolders.length }})</span></h2>
          <div v-if="ui.layout === 'grid'" ref="folderList" class="folders">
            <template v-for="{ item: folder, space, index, spacerKey } in folderCells" :key="folder?.id ?? spacerKey">
            <div v-if="!folder" aria-hidden="true" :style="{ height: `${space}px`, gridColumn: '1 / -1' }" />
            <button
              v-else
              v-entry
              v-cover
              :data-index="index"
              :data-entry="folder.id"
              class="folder"
              :class="{ picked: isPicked(folder), starred: folder.starred }"
              :title="folder.name"
              :aria-pressed="isPicked(folder)"
              @dblclick="open(folder, $event)"
              @click="pick(folder, $event)"
              @contextmenu.prevent.stop="openContextMenu(folder, $event)"
            >
              <span class="check" :class="{ on: isPicked(folder) }" aria-hidden="true" @click.stop="togglePick(folder)" @dblclick.stop>
                <Icon name="check" :size="13" />
              </span>
              <span class="folder-cover" aria-hidden="true">
                <Icon class="folder-placeholder" name="folder" :size="40" />
                <span v-for="(item, index) in coverOf(folder)?.items" :key="item.id" class="cover-tile" :class="{ hero: index === 0 }">
                  <Thumb :src="item.folder ? '' : item.thumbnail" alt="" lazy>
                    <Icon class="cover-tile-placeholder" :name="item.folder ? 'folder' : item.category" :size="index === 0 ? 30 : 22" />
                  </Thumb>
                </span>
              </span>
              <span class="folder-meta">
                <span class="folder-mark" aria-hidden="true"><Icon name="folder" :size="20" /></span>
                <span class="folder-text">
                  <span class="folder-name">
                    <span v-if="folder.starred" class="star-mark" role="img" :aria-label="t('已加星标')" :title="t('已加星标')">
                      <Icon name="star" :size="12" filled />
                    </span>
                    <strong>{{ folder.name }}</strong>
                  </span>
                  <small :title="folder.path">{{ folderLine(folder) }}</small>
                </span>
              </span>
            </button>
            </template>
          </div>

          <table v-else class="rows" :class="{ located, bin: inBin }" :aria-rowcount="visibleFolders.length + 1">
            <thead>
              <tr><th>{{ t("名称") }}</th><th class="num">{{ t("大小") }}</th><th class="dim">{{ inBin ? t("预计清理时间") : located ? t("column|位置") : t("修改时间") }}</th><th class="actions"></th></tr>
            </thead>
            <tbody ref="folderList">
              <template v-for="{ item: folder, space, index, spacerKey } in folderCells" :key="folder?.id ?? spacerKey">
              <tr v-if="!folder" aria-hidden="true" :style="{ height: `${space}px` }"><td /></tr>
              <tr
                v-else
                v-entry
                :data-index="index"
                :aria-rowindex="index + 2"
                :data-entry="folder.id"
                :class="{ picked: isPicked(folder) }"
                :aria-selected="isPicked(folder)"
                @click="pick(folder, $event)"
                @dblclick="open(folder, $event)"
                @contextmenu.prevent.stop="openContextMenu(folder, $event)"
              >
                <td class="name">
                  <div class="cell">
                    <span class="check" :class="{ on: isPicked(folder) }" aria-hidden="true" @click.stop="togglePick(folder)" @dblclick.stop>
                      <Icon name="check" :size="12" />
                    </span>
                    <Icon class="folder-icon" name="folder" :size="18" filled />
                    <span class="label" :title="folder.name">{{ folder.name }}</span>
                  </div>
                </td>
                <td class="num">{{ bytes(folder.size) }}</td>
                <td class="dim" :title="folder.path">{{ when(folder) }}</td>
                <td class="actions">
                  <div v-if="!inBin" class="cell end">
                    <button
                      class="quiet icon"
                      :class="{ starred: folder.starred }"
                      :title="folder.starred ? t('取消星标') : t('action|星标')"
                      :aria-pressed="folder.starred"
                      @click.stop="toggleStar(folder)"
                      @dblclick.stop
                    >
                      <Icon name="star" :size="16" :filled="folder.starred" />
                    </button>
                    <!-- The file rows' More sits here: keeps the stars of both tables in one column. -->
                    <span class="slot" aria-hidden="true" />
                  </div>
                </td>
              </tr>
              </template>
            </tbody>
          </table>
        </template>

        <template v-if="visibleFiles.length && !(recent && !indexReady)">
          <h2>{{ t("section|文件") }} <span class="count">({{ visibleFiles.length }})</span></h2>

          <div v-if="ui.layout === 'grid'" ref="fileList" class="grid" :class="{ 'media-grid': mediaGrid }">
            <template v-for="{ item: file, space, index, spacerKey } in fileCells" :key="file?.id ?? spacerKey">
            <div v-if="!file" aria-hidden="true" :style="{ height: `${space}px`, gridColumn: '1 / -1' }" />
            <article
              v-else
              v-entry
              :data-index="index"
              :data-entry="file.id"
              class="card"
              :class="{ picked: isPicked(file) }"
              :title="file.name"
              @click="pick(file, $event)"
              @dblclick="open(file, $event)"
              @contextmenu.prevent.stop="openContextMenu(file, $event)"
            >
              <span class="check" :class="{ on: isPicked(file) }" aria-hidden="true" @click.stop="togglePick(file)" @dblclick.stop>
                <Icon name="check" :size="13" />
              </span>
              <div class="thumb" :class="`type-${file.category}`">
                <Thumb :src="file.thumbnail" :alt="file.name" lazy>
                  <span class="file-fallback" aria-hidden="true">
                    <Icon :name="file.category" :size="21" />
                  </span>
                </Thumb>
                <span v-if="file.duration && !isPlaying(file)" class="duration">{{ clock(file.duration) }}</span>
                <span v-if="isPlaying(file)" class="playing" role="img" :aria-label="t('正在播放')">
                  <Icon :name="player.state.paused ? 'play' : 'pause'" :size="13" filled />
                </span>
              </div>
              <div class="meta">
                <div class="name-row">
                  <span v-if="file.starred" class="star-mark" role="img" :aria-label="t('已加星标')" :title="t('已加星标')">
                    <Icon name="star" :size="12" filled />
                  </span>
                  <strong :title="file.name">{{ file.name }}</strong>
                </div>
                <!-- The whole drive: the line under the name says where it lives. -->
                <template v-if="recent">
                  <small>{{ t("保存时间") }} · {{ day(file.createdTime) }}</small>
                  <small v-if="file.path" class="path" :title="shownPath(file.path)">{{ shownPath(file.path) }}</small>
                </template>
                <small v-else-if="wholeDrive && file.path" class="path" :title="shownPath(file.path)">{{ shownPath(file.path) }}</small>
                <small v-else :title="file.path">{{ bytes(file.size) }} · {{ when(file, true) }}</small>
                <button v-if="!inBin && file.playable" class="quiet icon play" :title="t('播放')" :aria-label="t('播放')" @click.stop="play(file)" @dblclick.stop>
                  <Icon name="play" :size="15" filled />
                </button>
                <button v-else-if="!inBin && file.preview" class="quiet icon play" :title="t('预览')" :aria-label="t('预览')" @click.stop="openViewer(file)" @dblclick.stop>
                  <Icon name="eye" :size="15" />
                </button>
              </div>
              <button
                class="quiet icon more"
                :class="{ open: menuEntry?.id === file.id }"
                :title="t('更多')"
                :aria-label="t('更多')"
                aria-haspopup="menu"
                :aria-expanded="menuEntry?.id === file.id"
                data-menu
                @click.stop="openMenu(file, $event)"
                @dblclick.stop
              >
                <Icon name="more" :size="18" filled />
              </button>
            </article>
            </template>
          </div>

          <table v-else class="rows" :class="{ located, bin: inBin }" :aria-rowcount="visibleFiles.length + 1">
            <thead>
              <tr><th>{{ t("名称") }}</th><th class="num">{{ t("大小") }}</th><th class="dim">{{ recent ? t("保存时间") : inBin ? t("预计清理时间") : located ? t("column|位置") : t("修改时间") }}</th><th class="actions"></th></tr>
            </thead>
            <tbody ref="fileList">
              <template v-for="{ item: file, space, index, spacerKey } in fileCells" :key="file?.id ?? spacerKey">
              <tr v-if="!file" aria-hidden="true" :style="{ height: `${space}px` }"><td /></tr>
              <tr
                v-else
                v-entry
                :data-index="index"
                :aria-rowindex="index + 2"
                :data-entry="file.id"
                :class="{ picked: isPicked(file) }"
                :aria-selected="isPicked(file)"
                @click="pick(file, $event)"
                @dblclick="open(file, $event)"
                @contextmenu.prevent.stop="openContextMenu(file, $event)"
              >
                <td class="name">
                  <div class="cell">
                    <span class="check" :class="{ on: isPicked(file) }" aria-hidden="true" @click.stop="togglePick(file)" @dblclick.stop>
                      <Icon name="check" :size="12" />
                    </span>
                    <span v-if="isPlaying(file)" class="playing inline" role="img" :aria-label="t('正在播放')">
                      <Icon :name="player.state.paused ? 'play' : 'pause'" :size="13" filled />
                    </span>
                    <Icon v-else :name="file.category" :size="18" />
                    <span v-if="recent" class="recent-name">
                      <span class="label" :title="file.name">{{ file.name }}</span>
                      <small v-if="file.path" :title="shownPath(file.path)">{{ shownPath(file.path) }}</small>
                    </span>
                    <span v-else class="label" :title="file.name">{{ file.name }}</span>
                  </div>
                </td>
                <td class="num">{{ bytes(file.size) }}</td>
                <td class="dim" :title="file.path">{{ when(file) }}</td>
                <td class="actions">
                  <div class="cell end">
                  <template v-if="!inBin">
                  <button v-if="file.playable" class="quiet icon" :title="t('播放')" @click.stop="play(file)">
                    <Icon name="play" :size="16" />
                  </button>
                  <button v-else-if="file.preview" class="quiet icon" :title="t('预览')" @click.stop="openViewer(file)">
                    <Icon name="eye" :size="16" />
                  </button>
                  <button
                    class="quiet icon"
                    :class="{ starred: file.starred }"
                    :title="file.starred ? t('取消星标') : t('action|星标')"
                    :aria-pressed="file.starred"
                    @click.stop="toggleStar(file)"
                    @dblclick.stop
                  >
                    <Icon name="star" :size="16" :filled="file.starred" />
                  </button>
                  </template>
                  <button
                    class="quiet icon"
                    :class="{ open: menuEntry?.id === file.id }"
                    :title="t('更多')"
                    aria-haspopup="menu"
                    :aria-expanded="menuEntry?.id === file.id"
                    data-menu
                    @click.stop="openMenu(file, $event)"
                    @dblclick.stop
                  >
                    <Icon name="more" :size="18" filled />
                  </button>
                  </div>
                </td>
              </tr>
              </template>
            </tbody>
          </table>
        </template>

        <p v-if="recent && !indexReady" class="empty" role="status">
          <Icon name="clock" :size="28" />
          {{ t("本地索引尚未就绪，最近添加将在索引就绪后显示。") }}
        </p>
        <p v-else-if="!visibleFolders.length && !visibleFiles.length && !drive.listLoading" class="empty">
          <Icon name="folder" :size="28" />
          {{ recent && drive.listError ? t("列表加载失败，请刷新重试") : emptyText }}
          <small v-if="ui.view === 'all' && ui.scope === 'folder' && !ui.query">{{ t("用左侧「新建」上传或新建文件夹，也可以把文件直接拖进来") }}</small>
        </p>

        <div v-if="hasMore" class="more-row">
          <button :class="{ working: drive.loadingMore }" :disabled="drive.loadingMore" @click="loadMore">
            <Orbit v-if="drive.loadingMore" :size="15" />
            {{ drive.loadingMore ? t("正在加载…") : t("加载更多") }}
          </button>
        </div>
      </div>

      <SelectionBar v-if="multi && !keyConfirm" />
      <div v-if="keyConfirm" ref="keyConfirmEl" class="key-confirm glass glass-sheet" role="alertdialog" :aria-label="t('彻底删除')">
        <ConfirmInline
          :message="
            keyConfirm.length === 1
              ? t('彻底删除「{name}」？无法撤销，{freed}。', { name: keyConfirm[0].name, freed: freedText(keyConfirm) })
              : t('彻底删除 {n} 项？无法撤销，{freed}。', { n: keyConfirm.length, freed: freedText(keyConfirm) })
          "
          :confirm-label="t('确认删除')"
          :cancel-label="t('保留')"
          danger
          irreversible
          @cancel="keyConfirm = null"
          @confirm="confirmKeyDelete"
        />
      </div>
    </div>

    <!-- The count and selection row is always present, so picking does not shift adjacent content. -->
    <footer class="foot">
      <span class="tnum">{{ countText }}</span>
      <span class="picks">
        <template v-if="pickedEntries.length">
          <span class="tnum">{{ t("已选 {n} 项", { n: pickedEntries.length }) }}</span>
          <button class="quiet clear" @click="clearSelection">{{ t("取消选择") }}</button>
        </template>
        <span v-else>{{ t("未选择文件") }}</span>
      </span>
    </footer>
    </template>
    </template>
    </template>


    <Teleport to="body">
      <div
        v-if="menu"
        ref="menuEl"
        class="menu glass-sheet"
        :class="{ confirming: !!menu.confirming, renaming, up: menu.up }"
        :role="renaming ? 'dialog' : 'menu'"
        :aria-label="renaming ? t('重命名') : undefined"
        data-menu
        :style="menuStyle"
        @click.stop
        @contextmenu.prevent.stop
      >
        <ConfirmInline
          v-if="!renaming && menu.confirming"
          :message="
            menu.entries.length === 1
              ? t('彻底删除「{name}」？无法撤销，{freed}。', { name: menu.entries[0].name, freed: freedText(menu.entries) })
              : t('彻底删除 {n} 项？无法撤销，{freed}。', { n: menu.entries.length, freed: freedText(menu.entries) })
          "
          :confirm-label="t('确认删除')"
          :cancel-label="t('保留')"
          danger
          irreversible
          @cancel="closeMenu"
          @confirm="confirmMenu"
        />
        <form v-if="renaming" class="rename-form" @submit.prevent="submitRename" @keydown.stop @keydown.esc.stop.prevent="closeMenu">
          <label for="file-rename">{{ t("新名称") }}</label>
          <input id="file-rename" ref="renameField" v-model="renameName" autocomplete="off" spellcheck="false" :disabled="renameWorking" />
          <div class="rename-actions">
            <button type="button" :disabled="renameWorking" @click="closeMenu">{{ t("取消") }}</button>
            <button type="submit" class="primary" :disabled="!renameName.trim() || renameWorking"><Orbit v-if="renameWorking" :size="14" />{{ t("保存") }}</button>
          </div>
        </form>
        <button v-for="item in menuItems" :key="item.label" class="quiet" role="menuitem" :disabled="item.disabled"
          :class="{ 'danger danger-separated': item.icon === 'trash' }" :title="item.title" @click="if (!item.stay) closeMenu(); item.run()">
          <Icon :name="item.icon" :size="17" :filled="item.filled" /> {{ item.label }}
        </button>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.files {
  --surface: color-mix(in srgb, var(--canvas-flat) 96%, var(--fg) 4%);
  --surface-hover: color-mix(in srgb, var(--canvas-flat) 92%, var(--fg) 8%);
  --card-fill: color-mix(in srgb, var(--fg) 3%, transparent);
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  /* Keep room for the reading canvas beside the navigation and information panel. */
  padding: 20px 24px 0;
  overflow: hidden;
  container: files / inline-size;
}

:root[data-theme="light"] .files {
  --card-fill: color-mix(in srgb, var(--fg) 2.5%, transparent);
}

/* The canvas foot: counts on the left, the selection on the right. */
.foot {
  flex: none;
  height: 40px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin: 0 -24px;
  padding: 0 24px;
  border-top: 1px solid var(--line);
  font-size: 12px;
  color: var(--fg-dim);
}

.picks {
  display: flex;
  align-items: center;
  gap: 8px;
}

.picks .clear {
  min-height: 40px;
  margin: 0 -8px;
  padding: 0 16px;
  font-size: 12px;
  color: var(--accent);
}

.head {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.heading-location {
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  gap: 6px;
}

.title {
  flex: 0 1 auto;
  min-width: 0;
  max-width: 100%;
  margin: 0;
  font-size: 24px;
  line-height: 30px;
  font-weight: 600;
  letter-spacing: -0.01em;
  /* Folder names run to a full sentence; the name belongs on one line and
     Details shows it whole. */
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sub {
  min-width: 0;
  margin: 0;
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 20px;
  color: var(--fg-dim);
}

.crumbs {
  flex: 0 1 auto;
  display: flex;
  align-items: center;
  gap: 2px;
  min-width: 0;
  max-width: 45%;
  min-height: 36px;
  color: var(--fg-dim);
  overflow-x: auto;
  scrollbar-width: thin;
}

.crumbs:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}

.crumbs button {
  display: block;
  flex: 0 0 auto;
  max-width: 244px;
  min-height: 36px;
  padding: 0 8px;
  font-size: 13px;
  text-align: left;
  overflow: hidden;
  text-overflow: ellipsis;
}

.crumbs svg,
.path-separator {
  flex: none;
  color: var(--fg-dim);
}

.heading-location:has(.crumbs) .title {
  flex: 1 1 0;
}

@container files (max-width: 500px) {
  .crumbs {
    max-width: 35%;
  }
}

/* ---------- Browse scope ---------- */

.scope-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  min-width: 0;
  max-width: 100%;
  flex: 0 1 auto;
}


.segments.scope {
  flex: 0 1 auto;
  max-width: 100%;
  height: auto;
  min-height: 36px;
  flex-wrap: wrap;
}

.segments.scope button {
  padding: 0 12px;
  max-width: 100%;
  white-space: normal;
  overflow-wrap: anywhere;
  font-size: 13px;
}

.segments.scope::before {
  background: var(--accent-soft);
  box-shadow: none;
}

.segments.scope button.on {
  color: var(--fg);
}

.scope-hint {
  max-width: 20rem;
  font-size: 12px;
  line-height: 17px;
  color: var(--warning);
}

/* ---------- controls ---------- */

.controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  margin: 14px 0 16px;
  transition: padding-right var(--dur) var(--ease);
}

.spacer {
  flex: 1;
}

.view-options {
  display: flex;
  align-items: center;
  gap: 12px;
  max-width: 100%;
}

@container files (max-width: 739px) {
  .controls > .spacer {
    display: none;
  }

  .view-options {
    margin-left: auto;
  }
}

.segments,
.sort {
  display: flex;
  align-items: center;
  height: 36px;
  padding: 3px;
  border: 1px solid transparent;
  border-radius: 8px;
  background: color-mix(in srgb, var(--fg) 4%, transparent);
  box-shadow: none;
  backdrop-filter: none;
  -webkit-backdrop-filter: none;
}

.segments button {
  min-height: 28px;
  padding: 0 14px;
  border: none;
  border-radius: 5px;
  background: none;
  box-shadow: none;
  color: var(--fg-dim);
  font-size: 13px;
  font-weight: 500;
}

.segments button:hover:not(.on) {
  background: color-mix(in srgb, var(--fg) 7%, transparent);
  color: var(--fg);
}

.segments::before {
  border-radius: 5px;
  background: var(--accent-soft);
  box-shadow: none;
}

.segments button.on {
  background: transparent;
  color: var(--accent);
  font-weight: 600;
}

.segments.kinds {
  flex: 0 1 auto;
  gap: 2px;
  min-width: 0;
  max-width: 100%;
  min-height: 36px;
  height: auto;
  flex-wrap: wrap;
  padding: 0;
  border-color: transparent;
  background: transparent;
}

.segments.kinds::before {
  background: var(--accent-soft);
  border-radius: 7px;
}

.video-layout { flex: 0 1 auto; max-width: 100%; height: auto; min-height: 36px; flex-wrap: wrap; }
.video-layout button { max-width: 100%; white-space: normal; overflow-wrap: anywhere; }
.video-layout::before { background: var(--accent-soft); box-shadow: none; }
.video-layout button.on { color: var(--fg); }

.segments.compact button {
  width: 34px;
  padding: 0;
  border-radius: 4px;
}

.segments.compact::before {
  background: var(--accent-soft);
  box-shadow: none;
}

.segments.compact button.on {
  color: var(--fg);
}

/* Keep filters reachable as the reading canvas narrows, including translated labels. */
.segments.kinds button {
  flex: none;
  min-width: 44px;
  max-width: 100%;
  white-space: normal;
  overflow-wrap: anywhere;
}

@container files (max-width: 679px) {
  .segments.kinds button {
    padding-inline: 10px;
  }
}

.sort {
  gap: 2px;
  padding-left: 8px;
}

.picker {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: 28px;
  padding: 0 8px;
  border-radius: 4px;
  font-size: 13px;
  font-weight: 500;
  color: var(--fg);
  white-space: nowrap;
}

.picker svg {
  color: var(--fg-dim);
}

.divider {
  width: 1px;
  height: 20px;
  margin: 0 2px;
  background: var(--line-strong);
}

.dir svg {
  transition: transform var(--dur) var(--ease);
}

.dir.asc svg {
  transform: scaleY(-1);
}

/* ---------- body ---------- */

.body {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

/* The runtime toggles this class while a Finder drag hovers the target. */
.body.file-drop-target-active::after {
  content: attr(data-drop-label);
  position: absolute;
  inset: 0;
  z-index: 2;
  display: grid;
  place-items: center;
  border-radius: var(--radius-lg, 18px);
  border: 2px dashed var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  font-size: 16px;
  font-weight: 600;
  pointer-events: none;
}

.body > .hairline {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  z-index: 1;
}

.scroll {
  flex: 1;
  overflow-y: auto;
  margin: 0 -24px;
  padding: 0 24px 24px;
  /* Short fade instead of a hard cut. */
  mask-image: linear-gradient(to bottom, transparent 0, #000 10px, #000 calc(100% - 14px), transparent 100%);
  transition: opacity var(--dur) var(--ease);
  /* The layout anchor above is the one scroll correction (WebKit has none
     of its own; Chromium's would correct twice). */
  overflow-anchor: none;
}

/* A refresh keeps the rows you were reading; they step back a little
   while the hairline runs, and nothing jumps when the answer lands. */
.scroll.stale {
  opacity: 0.55;
  pointer-events: none;
}

/* The batch bar floats over the bottom of the list; the last row must be
   able to scroll clear of it. */
.scroll.selecting {
  padding-bottom: 84px;
}

/* ---------- picking ---------- */

/* ⇧-click extends the selection; it must not also select the names' text. */
.folder,
.card,
.rows tbody tr {
  user-select: none;
  -webkit-user-select: none;
}

.folder {
  position: relative;
}

/* The pick box: shown on hover, and on every entry while two or more are
   picked, so adding one more needs no modifier key. The ring is a border:
   on a 1x screen WebKit draws a 1.5px inset-shadow ring lopsided (2px top
   and left, 1px bottom and right), while a border is snapped evenly. */
.check {
  position: absolute;
  top: 8px;
  left: 8px;
  z-index: 2;
  width: 22px;
  height: 22px;
  display: grid;
  place-items: center;
  border: 1.5px solid rgba(255, 255, 255, 0.9);
  border-radius: 50%;
  color: transparent;
  background: rgba(6, 16, 28, 0.32);
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.25);
  cursor: pointer;
  opacity: 0;
  pointer-events: none;
  transition: opacity var(--dur) var(--ease);
}

/* Drawn at 22px (18 in the table), hit at 40. */
.check::before {
  content: "";
  position: absolute;
  inset: calc(50% - 20px);
  border-radius: 50%;
}

.folder:hover .check,
.card:hover .check,
.rows tbody tr:hover .check,
.selecting .check,
.check.on {
  opacity: 1;
  pointer-events: auto;
}

/* border-box: the gradient runs under the ring instead of tiling into it. */
.check.on {
  color: var(--on-primary);
  background: var(--primary) border-box;
}

/* In the table the box sits in line, beside the type glyph. Relative only
   anchors the hit area: the overlay's top/left must not move the box. */
.rows .check {
  position: relative;
  inset: auto;
  flex: none;
  width: 18px;
  height: 18px;
  border-color: var(--fg-dim);
  background: transparent;
  box-shadow: none;
}

.rows .check.on {
  border-color: transparent;
  background: var(--primary) border-box;
}

/* ---------- ghosts: the list before the list ---------- */

/* Loading placeholders follow the final card geometry. */
.ghost {
  overflow: hidden;
}

.ghost-h2 {
  width: 96px;
  height: 16px;
  margin: 7px 0 17px;
}

.ghost-folder,
.ghost-card {
  cursor: default;
}

.ghost-folder {
  flex-direction: row;
  align-items: center;
  gap: 12px;
}

.ghost-folder .ghost-icon {
  width: 52px;
  height: 52px;
}

.ghost-folder .folder-meta {
  padding: 0;
}

.ghost-folder .folder-text {
  flex: 1;
}

.ghost-icon {
  flex: none;
  width: 56px;
  height: 48px;
  border-radius: 10px;
}

.ghost-icon.small {
  width: 18px;
  height: 18px;
  border-radius: 5px;
}

.ghost-line {
  display: block;
  height: 13px;
  border-radius: 6px;
}

.ghost-line.thin {
  height: 10px;
  margin-top: 7px;
}

.ghost-card .meta {
  gap: 0;
}

.ghost-rows {
  display: flex;
  flex-direction: column;
}

.ghost-row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 44px;
  padding: 0 12px;
  border-bottom: 1px solid var(--line);
}

.ghost-row .ghost-line.thin {
  margin-top: 0;
}

/* ---------- sections ---------- */

h2 {
  margin: 4px 0 12px;
  font-size: 14px;
  line-height: 20px;
  font-weight: 600;
}

h2 + .folders + h2,
.folders + h2,
.rows + h2 {
  margin-top: 20px;
}

.count {
  margin-left: 2px;
  font-weight: 500;
  color: var(--fg-dim);
}

/* ---------- folders ---------- */

/* Columns follow the available workspace width. */
.folders {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 216px), 1fr));
  gap: 12px;
  align-items: start;
}

/* Keep the folder preview and name together without a heavy card outline. */
.folder {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  justify-content: flex-start;
  gap: 0;
  min-width: 0;
  padding: 8px;
  border-radius: 11px;
  border: 1px solid transparent;
  background: var(--card-fill);
  box-shadow: none;
  text-align: left;
  transition: background var(--dur) var(--ease), border-color var(--dur) var(--ease);
}

.folder:hover:not(:disabled) {
  border-color: var(--line-strong);
  background: var(--surface-hover);
}

.folder.picked,
.folder.picked:hover {
  border-color: var(--accent);
  background: var(--accent-soft);
  box-shadow: none;
}

/* Selection controls sit over the card without intercepting ordinary clicks. */
.folder > .check,
.card > .check {
  top: 4px;
  left: 4px;
}


.folders {
  --cover-bg: color-mix(in srgb, var(--canvas-flat) 94%, var(--fg) 6%);
}

:root[data-theme="light"] .folders {
  --cover-bg: color-mix(in srgb, var(--accent) 3%, var(--canvas-flat));
}


.folder-cover {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1.68fr) minmax(0, 1fr);
  grid-template-rows: repeat(2, minmax(0, 1fr));
  gap: 2px;
  flex: none;
  height: 96px;
  margin-top: 0;
  padding: 0;
  overflow: hidden;
  border: 0;
  border-radius: 7px;
  background: var(--cover-bg);
}

:root[data-theme="light"] .folder-cover:not(:has(:deep(.thumb-img.loaded), :deep(.thumb-img.skel))) {
  background: transparent;
}


.folder-placeholder {
  position: absolute;
  top: 50%;
  left: 50%;
  transform: translate(-50%, -50%);
  color: var(--accent);
}

:root[data-theme="light"] .folder-placeholder {
  color: var(--fg-dim);
}

.folder-cover:not(:has(:deep(.thumb-img.loaded), :deep(.thumb-img.skel))) .folder-placeholder {
  z-index: 1;
}

.folder-cover:not(:has(:deep(.thumb-img.loaded), :deep(.thumb-img.skel))) .cover-tile {
  visibility: hidden;
}

.folder-cover:has(.cover-tile:only-of-type) {
  grid-template-columns: minmax(0, 1fr);
}

.cover-tile {
  position: relative;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  background: var(--cover-bg);
}

.cover-tile-placeholder {
  color: var(--fg-dim);
}

.cover-tile:first-of-type,
.cover-tile:first-of-type:nth-last-of-type(2) ~ .cover-tile {
  grid-row: span 2;
}

.cover-tile :deep(.thumb-img:not(.loaded):not(.skel)) {
  background: var(--cover-bg);
}

.cover-tile :deep(img) {
  filter: saturate(0.9) contrast(1.02);
}


.folder-mark {
  flex: none;
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: 7px;
  color: var(--accent);
  background: var(--accent-soft);
}

.folder-cover:not(:has(:deep(.thumb-img.loaded), :deep(.thumb-img.skel))) ~ .folder-meta .folder-mark {
  display: none;
}

.folder-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  width: 100%;
  padding: 10px 4px 3px;
}

.star-mark {
  flex: none;
  display: grid;
  place-items: center;
  height: 20px;
  color: var(--star);
}

/* In the list the row's own star button is the mark: gold when set. */
.rows .actions button.starred {
  color: var(--star);
}

.folder-icon {
  color: var(--accent);
}


.folder-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.folder-name {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
}

.folder-name strong {
  flex: 1;
  min-width: 0;
}

.folder-text strong,
.folder-text small {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.folder-text strong {
  font-size: 14px;
  line-height: 20px;
  font-weight: 600;
}

.folder-text small {
  margin-top: 1px;
  font-size: 13px;
  line-height: 19px;
  color: var(--fg-dim);
}

/* ---------- file grid ---------- */

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 216px), 1fr));
  gap: 12px;
}

.media-grid {
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 180px), 1fr));
  gap: 14px;
}

.media-grid .card {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 0;
  min-height: 0;
  padding: 0;
  overflow: hidden;
}

.media-grid .thumb {
  width: 100%;
  height: auto;
  aspect-ratio: 16 / 10;
  border-radius: 0;
}

.media-grid .file-fallback {
  background: color-mix(in srgb, var(--accent) 5%, var(--canvas-flat));
}

.media-grid .file-fallback svg {
  width: 30px;
  height: 30px;
}

.media-grid .meta {
  flex: none;
  padding: 8px 10px 11px;
}

.media-grid .duration {
  left: auto;
  right: 7px;
  bottom: 7px;
  padding: 2px 5px;
  font-size: 11px;
  line-height: 15px;
}

.media-grid .play {
  right: 10px;
  top: auto;
  bottom: 10px;
  color: var(--accent);
  background: var(--accent-soft);
}

.media-grid .play:hover:not(:disabled) {
  color: var(--accent);
  background: var(--accent-soft);
}

.media-grid .card > .check {
  top: 8px;
  left: 8px;
}


.media-grid .card:has(.play) .meta {
  padding-right: 48px;
}

.media-grid .more {
  top: 8px;
  right: 8px;
  bottom: auto;
}

@media (hover: none) {
  .media-grid .play {
    opacity: 1;
    pointer-events: auto;
  }
}


.card {
  position: relative;
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  min-height: 80px;
  padding: 9px 10px;
  border: 1px solid transparent;
  border-radius: 10px;
  background: var(--card-fill);
  cursor: pointer;
  transition: background var(--dur) var(--ease), border-color var(--dur) var(--ease);
}

.card:hover {
  border-color: var(--line-strong);
  background: var(--surface-hover);
}

.card.picked {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.thumb {
  /* Only the thumbnail has an exact size; card heights include wrapped text. */
  content-visibility: auto;
  position: relative;
  flex: none;
  width: 52px;
  height: 52px;
  border-radius: 8px;
  overflow: hidden;
  background: color-mix(in srgb, var(--accent) 9%, var(--canvas-flat));
  display: grid;
  place-items: center;
}

.thumb.type-audio,
.thumb.type-archive {
  background: color-mix(in srgb, var(--tint-violet) 10%, var(--canvas-flat));
}

.file-fallback {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  color: var(--accent);
}

.type-audio .file-fallback,
.type-archive .file-fallback {
  color: var(--tint-violet);
}

/* The rim sits over the picture; Thumb owns the sweep and fade. */
.thumb::after {
  content: "";
  position: absolute;
  inset: 0;
  border-radius: inherit;
  box-shadow: inset 0 0 0 1px var(--line);
  pointer-events: none;
}

.card.picked .thumb {
  box-shadow: inset 0 0 0 1px var(--accent);
}

.duration {
  position: absolute;
  left: 2px;
  right: 2px;
  bottom: 2px;
  padding: 1px 2px;
  border-radius: 4px;
  font-size: 9px;
  line-height: 12px;
  text-align: center;
  font-variant-numeric: tabular-nums;
  color: #fff;
  background: rgba(6, 16, 28, 0.75);
}


/* "This one is in the player": a different mark from selection, so both
   can show at once on different cards (mock 05). */
.playing {
  position: absolute;
  left: 3px;
  bottom: 3px;
  width: 24px;
  height: 24px;
  display: grid;
  place-items: center;
  border-radius: 7px;
  color: #fff;
  background: rgba(6, 16, 28, 0.7);
  backdrop-filter: blur(8px);
  -webkit-backdrop-filter: blur(8px);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.18);
}

.playing.inline {
  position: static;
  flex: none;
}

.play {
  position: absolute;
  right: 8px;
  bottom: 8px;
  width: 30px;
  height: 30px;
  min-height: 30px;
  padding: 0;
  border-radius: 8px;
  color: var(--accent);
  background: var(--accent-soft);
  border-color: transparent;
  box-shadow: none;
  opacity: 0;
  pointer-events: none;
  transition: opacity var(--dur) var(--ease);
}

.card:hover .play,
.card:focus-within .play {
  opacity: 1;
  pointer-events: auto;
}

.play:hover:not(:disabled) {
  color: var(--accent);
  background: var(--accent-soft);
  border-color: transparent;
}

.meta {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 0;
  min-width: 0;
}

.name-row {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
}

.name-row strong {
  flex: 1;
  min-width: 0;
  font-size: 14px;
  line-height: 20px;
  font-weight: 600;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
  overflow-wrap: anywhere;
  white-space: normal;
}

.meta small {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  line-height: 19px;
  color: var(--fg-dim);
}

.meta small.path {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  color: color-mix(in srgb, var(--accent) 55%, var(--fg-dim));
}

.more {
  position: absolute;
  top: 4px;
  right: 4px;
  z-index: 2;
  width: 28px;
  height: 28px;
  min-height: 28px;
  color: var(--fg-dim);
  border-color: transparent;
  background: var(--glass-panel);
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.12);
  opacity: 0;
  pointer-events: none;
}

.card:hover .name-row,
.card:focus-within .name-row,
.card:has(.more.open) .name-row {
  padding-right: 26px;
}

.media-grid .card:hover .name-row,
.media-grid .card:focus-within .name-row,
.media-grid .card:has(.more.open) .name-row {
  padding-right: 0;
}

@media (hover: none) {
  .more {
    opacity: 1;
    pointer-events: auto;
  }

  .grid:not(.media-grid) .name-row {
    padding-right: 26px;
  }
}

.card:hover .more,
.card:focus-within .more,
.more.open {
  opacity: 1;
  pointer-events: auto;
}

.more.open,
.actions .open {
  background: var(--accent-soft);
  color: var(--fg);
}

/* ---------- list ---------- */

.rows {
  width: 100%;
  table-layout: fixed;
  border-collapse: collapse;
  font-size: 15px;
}

.rows th,
.rows td {
  text-align: left;
  padding: 6px 10px;
  border-bottom: 1px solid var(--line);
}

.rows th {
  font-weight: 500;
  font-size: 13px;
  color: var(--fg-dim);
}

.rows tbody tr {
  cursor: pointer;
  transition: background var(--dur) var(--ease);
}

.rows tbody tr:hover {
  background: color-mix(in srgb, var(--fg) 4%, transparent);
}

.rows tbody tr[aria-hidden] {
  pointer-events: none;
}

.rows tbody tr[aria-hidden] td {
  padding: 0;
  border-color: transparent;
}

.rows tbody tr.picked {
  background: var(--accent-soft);
  box-shadow: inset 2px 0 0 var(--accent);
}

.rows tbody td:first-child {
  border-top-left-radius: 4px;
  border-bottom-left-radius: 4px;
}

.rows tbody td:last-child {
  border-top-right-radius: 4px;
  border-bottom-right-radius: 4px;
}

.rows .cell {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  min-height: 32px;
}

.rows .cell.end {
  justify-content: flex-end;
  gap: 2px;
}

.rows .name {
  font-weight: 500;
}

.rows .name > .cell > svg {
  color: var(--fg-dim);
}

/* A folder keeps the tint it has in the grid. */
.rows .name > .cell > .folder-icon {
  color: var(--t1);
}

.rows .label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rows .recent-name {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.rows .recent-name small {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--fg-dim);
  font-size: 12px;
  font-weight: 400;
}

.rows .num {
  width: 100px;
  text-align: right;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.rows .dim {
  width: 118px;
  color: var(--fg-dim);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* A path needs more room than a date. */
.rows.located .dim {
  width: 30%;
}

/* Beside the right panel a path, a size, a date's room and three buttons
   left the name a few letters: there the location replaces the size. */
@container files (max-width: 620px) {
  .rows.located .num {
    display: none;
  }
}

/* Room for Play/Preview, Starred and More at full size (3 × 32 + 2 × 2 gap + 24
   padding): at 116 they shrank to 29px and the stars of rows with and
   without a play button no longer lined up. */
.rows .actions {
  width: 124px;
  padding-top: 6px;
  padding-bottom: 6px;
}

/* The bin's rows carry More only; its date is a day and a time
   (Oct 27 03:32), wider than the day the other pages show. */
.rows.bin .actions {
  width: 56px;
}

.rows.bin .dim {
  width: 140px;
}

.rows .actions button {
  flex: none;
  width: 32px;
  height: 32px;
  min-height: 32px;
}

.rows .actions .slot {
  flex: none;
  width: 32px;
}

/* ---------- menu ---------- */

.menu {
  position: fixed;
  z-index: 60;
  min-width: 168px;
  overflow-y: auto;
  scrollbar-width: none;
  overscroll-behavior: contain;
  border: 1px solid var(--glass-edge);
  animation: menu-in 0.18s var(--ease) both;
}

.menu::-webkit-scrollbar {
  width: 0;
  height: 0;
}

/* Above the button it grows out of the button too: up, not down. */
.menu.up {
  animation-name: menu-in-up;
}

.menu button {
  flex-shrink: 0;
  gap: 10px;
  padding: 0 12px;
  font-size: 15px;
}

.menu.renaming {
  width: min(340px, calc(100vw - 24px));
  padding: 16px;
}

.rename-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.rename-form label {
  font-size: 14px;
  font-weight: 600;
}

.rename-form input {
  width: 100%;
  min-width: 0;
}

.rename-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.rename-actions button {
  min-height: 36px;
  font-size: 14px;
}

@keyframes menu-in {
  from {
    opacity: 0;
    transform: translateY(-4px) scale(0.98);
  }
}

@keyframes menu-in-up {
  from {
    opacity: 0;
    transform: translateY(4px) scale(0.98);
  }
}

/* ---------- empty / more ---------- */

.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  padding: 72px 0;
  color: var(--fg-dim);
  font-size: 15px;
  text-align: center;
  text-wrap: balance;
}

.empty small {
  max-width: 32em;
  margin-top: -4px;
  font-size: 13px;
  text-align: center;
  text-wrap: balance;
  opacity: 0.8;
}

.more-row {
  display: flex;
  justify-content: center;
  padding: 20px 0 4px;
}

/* ---------- the recycle bin ---------- */

/* Empty recycle bin keeps the control row's geometry; colors use the global danger action. */
.purge {
  flex: none;
  gap: 8px;
  min-height: 36px;
  padding: 0 12px;
  font-size: 13px;
  font-weight: 500;
}


/* The question takes its own line under the row, so the controls never
   squeeze: the consequence on the left, the answer on the right. (`.files`
   so it outranks ConfirmInline's own column.) */
.files .purge-confirm {
  flex-direction: row;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px 16px;
  margin: -8px 0 18px;
  padding: 10px 12px 10px 16px;
  border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
  border-radius: 7px;
  background: color-mix(in srgb, var(--danger) 8%, transparent);
}

.files .purge-confirm :deep(p) {
  font-size: 14px;
  color: var(--fg);
}

/* Delete in the bin asks here, where the batch bar floats. */
.key-confirm {
  position: absolute;
  left: 50%;
  bottom: 14px;
  z-index: 5;
  transform: translateX(-50%);
  max-width: calc(100% - 24px);
  padding: 6px 8px 6px 18px;
  border-radius: 8px;
  box-shadow: var(--shadow-sheet);
}


.key-confirm .confirm {
  flex-direction: row;
  align-items: center;
  gap: 10px;
  padding-top: 0;
  border-top: 0;
}

.key-confirm .confirm :deep(p) {
  font-size: 14px;
  color: var(--danger);
}

.menu.confirming {
  max-width: 280px;
  padding: 12px;
}

.menu.confirming .confirm {
  padding-top: 0;
  border-top: 0;
}
</style>
