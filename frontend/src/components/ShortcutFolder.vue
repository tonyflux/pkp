<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue";
import { Window } from "@wailsio/runtime";
import { DriveService, ExternalOpenService, type Entry } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { onMac } from "../dom";
import { bytes, kindLabel } from "../format";
import { intlTag, t } from "../i18n";
import { preferences } from "../preferences";
import { appLocked, type SortKey } from "../store";
import FileViewSwitch from "./FileViewSwitch.vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import Thumb from "./Thumb.vue";

const props = defineProps<{ root: Entry; owner: string }>();
const emit = defineEmits<{ (event: "title", name: string): void }>();
const layout = ref<"grid" | "list">(preferences.getItem("pkp.folderLayout") === "grid" ? "grid" : "list");
const grid = computed(() => layout.value === "grid");
const list = ref<HTMLElement>();
const filter = ref<HTMLInputElement>();
const sort = ref<SortKey>("name");
const asc = ref(true);
const columns = computed(() => ({ name: t("名称"), modified: t("修改时间"), size: t("大小") }));
const query = ref("");
const entries = shallowRef<Entry[]>([]);
const rows = computed(() => {
  const text = query.value.trim().toLowerCase();
  return text ? entries.value.filter(e => e.name.toLowerCase().includes(text)) : entries.value;
});
const dates = computed(() => new Intl.DateTimeFormat(intlTag(), { year: "numeric", month: "2-digit", day: "2-digit" }));
function modified(time: string) {
  const ms = Date.parse(time);
  return Number.isFinite(ms) ? dates.value.format(ms) : "—";
}

// Keep only names, page cursors and return positions, never the contents of past folders.
function locationOf({ id, name }: Entry) {
  return { id, name, pages: [""], selected: "", top: 0 };
}
const trail = ref([locationOf(props.root)]);
const depth = ref(0);
const folder = computed(() => trail.value[depth.value]);
const next = ref("");
const busy = ref(false);
const error = ref("");
let request: ReturnType<typeof DriveService.ShortcutChildren> | undefined;

async function load() {
  if (appLocked.value) return;
  void request?.cancel();
  const place = folder.value;
  const pages = place.pages;
  busy.value = true;
  error.value = next.value = query.value = "";
  entries.value = [];
  emit("title", place.name);
  list.value?.focus({ preventScroll: true });
  const read = request = DriveService.ShortcutChildren({
    view: "all", parentId: place.id, pageToken: pages[pages.length - 1], sort: sort.value,
    asc: asc.value, query: "", category: "all", offset: 0,
  });
  try {
    const page = await read;
    if (request !== read) return;
    if (page.nextPageToken && pages.includes(page.nextPageToken)) throw new Error(t("文件列表未能继续加载"));
    entries.value = page.entries ?? [];
    next.value = page.nextPageToken;
    if (!entries.value.some(e => e.id === place.selected)) place.selected = "";
    await nextTick();
    if (list.value && request === read) list.value.scrollTop = place.top;
  } catch (err) {
    if (request === read) error.value = err instanceof Error ? err.message : t("发生了意外错误");
  } finally {
    if (request === read) {
      request = undefined;
      busy.value = false;
    }
  }
}
function navigate(index: number) {
  if (!trail.value[index] || index === depth.value) return;
  folder.value.top = list.value?.scrollTop ?? 0;
  depth.value = index;
  void load();
}
function page(forward: boolean) {
  const place = folder.value;
  if (forward) place.pages.push(next.value);
  else place.pages.pop();
  place.top = 0;
  place.selected = "";
  void load();
}
function order(key: SortKey) {
  asc.value = key === sort.value ? !asc.value : key === "name";
  sort.value = key;
  // Server page tokens belong to one sort order.
  for (const place of trail.value) {
    place.pages = [""];
    place.top = 0;
  }
  void load();
}
async function open(row: Entry) {
  if (appLocked.value || busy.value) return;
  folder.value.selected = row.id;
  if (row.folder) {
    trail.value.splice(depth.value + 1, Infinity, locationOf(row));
    navigate(depth.value + 1);
    return;
  }
  try {
    await ExternalOpenService.OpenFolderFile(folder.value.id, row.id);
  } catch (err) {
    error.value = err instanceof Error ? err.message : t("发生了意外错误");
  }
}
function keydown(e: KeyboardEvent) {
  if (appLocked.value || e.isComposing || e.defaultPrevented) return;
  const mod = onMac ? e.metaKey : e.ctrlKey;
  const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
  if (mod && key === "f") { filter.value?.focus(); filter.value?.select(); }
  else if (mod && key === "w") void Window.Close();
  else if ((mod && key === "r") || key === "F5") void load();
  else if (e.target === filter.value) {
    if (key === "Escape") query.value = "";
    else if (key !== "ArrowDown" && key !== "Enter") return;
    list.value?.focus();
    folder.value.selected = rows.value[0]?.id ?? "";
  } else if ((mod && key === "[") || (e.altKey && key === "ArrowLeft") || key === "Backspace" || ((onMac ? mod : e.altKey) && key === "ArrowUp")) {
    navigate(depth.value - 1);
  } else if ((mod && key === "]") || (e.altKey && key === "ArrowRight")) navigate(depth.value + 1);
  else if (key === "Escape") folder.value.selected = "";
  else if (e.target instanceof Element && e.target.closest("button")) return;
  else {
    const index = rows.value.findIndex(row => row.id === folder.value.selected);
    if (key === "Enter" || mod && (key === "o" || key === "ArrowDown")) {
      if (index >= 0 && !e.repeat) void open(rows.value[index]);
    } else {
      if (!list.value || !rows.value.length || !["ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End"].includes(key)) return;
      const stride = grid.value ? getComputedStyle(list.value).gridTemplateColumns.split(" ").length : 1;
      const delta = key === "ArrowUp" ? -stride : key === "ArrowDown" ? stride : key === "ArrowLeft" ? -1 : 1;
      const to = key === "End" ? rows.value.length - 1 : key === "Home" || index < 0 ? 0 : Math.max(0, Math.min(rows.value.length - 1, index + delta));
      folder.value.selected = rows.value[to].id;
      list.value.focus({ preventScroll: true });
      list.value.children[to]?.scrollIntoView({ block: "nearest" });
    }
  }
  e.preventDefault();
}
watch(layout, value => preferences.setItem("pkp.folderLayout", value));
watch(appLocked, locked => {
  if (!locked) {
    void load();
    return;
  }
  void request?.cancel();
  request = undefined;
  entries.value = [];
}, { flush: "sync" });
onMounted(() => {
  window.addEventListener("keydown", keydown);
  void load();
});
onBeforeUnmount(() => {
  window.removeEventListener("keydown", keydown);
  void request?.cancel();
  request = undefined;
});
</script>

<template>
  <section class="browser" :aria-label="folder.name">
    <header :class="{ inset: onMac }">
      <button :disabled="!depth" :title="t('返回')" :aria-label="t('返回')" @click="navigate(depth - 1)"><Icon name="chevronLeft" /></button>
      <button :disabled="depth + 1 === trail.length" :title="t('前进')" :aria-label="t('前进')" @click="navigate(depth + 1)"><Icon name="chevronRight" /></button>
      <h1 :title="folder.name">{{ folder.name }}</h1>
      <button :title="t('刷新')" :aria-label="t('刷新')" :disabled="busy" @click="load"><Orbit v-if="busy" :size="15" /><Icon v-else name="refresh" :size="16" /></button>
      <FileViewSwitch v-model="layout" />
      <label><Icon name="search" :size="15" /><input ref="filter" v-model="query" type="search" :aria-label="t('筛选本页')" :placeholder="t('筛选本页')" @input="folder.selected = ''" /></label>
    </header>
    <div v-if="!grid" class="columns fields">
      <button v-for="(text, key) in columns" :key="key" :class="key" :title="text" :aria-label="sort === key ? `${text} · ${asc ? t('升序') : t('降序')}` : text" @click="order(key)">
        {{ text }} <Icon v-if="sort === key" name="chevronDown" :size="13" :class="{ up: asc }" />
      </button>
      <span class="kind">{{ t('类型') }}</span>
    </div>
    <div v-if="error" class="status" role="alert">{{ error }} <button @click="load">{{ t('重试') }}</button></div>
    <div ref="list" role="listbox" class="contents" :class="{ grid }" tabindex="0" :aria-label="t('文件列表')" :aria-busy="busy"
      :aria-activedescendant="folder.selected ? `row-${folder.selected}` : undefined" @click.self="folder.selected = ''">
      <div v-for="row in rows" :id="`row-${row.id}`" :key="row.id" role="option" class="row" :class="{ fields: !grid }" :aria-selected="folder.selected === row.id"
        :title="row.name" @click="folder.selected = row.id; list?.focus({ preventScroll: true })" @dblclick="open(row)">
        <span class="name">
          <span class="preview" aria-hidden="true">
            <template v-if="row.folder">
              <Icon name="folder" class="folder" :size="grid ? 72 : 21" filled />
              <Thumb v-if="grid && row.thumbnail" class="cover" :src="row.thumbnail" alt="" lazy />
            </template>
            <Thumb v-else :src="row.thumbnail" alt="" lazy>
              <Icon :name="row.category" :class="row.category" :size="grid ? 50 : 19" />
            </Thumb>
            <Icon v-if="grid && row.category === 'video' && row.thumbnail" class="play" name="play" :size="21" filled />
          </span>
          <span class="filename">{{ row.name }}</span>
        </span>
        <template v-if="!grid">
          <span class="modified">{{ modified(row.modifiedTime) }}</span>
          <span class="size">{{ row.folder ? '—' : bytes(row.size, '0 B') }}</span>
          <span class="kind">{{ kindLabel(row) }}</span>
        </template>
      </div>
    </div>
    <p v-if="!busy && !error && !rows.length" role="status">{{ query ? t('没有匹配的文件') : next || folder.pages.length > 1 ? t('暂无内容') : t('这个文件夹是空的。') }}</p>
    <footer>
      <span class="owner" :title="owner"><Icon name="user" :size="14" /><span>{{ owner }}</span></span>
      <nav :aria-label="t('返回上一级')">
        <template v-for="(place, i) in trail.slice(0, depth + 1)" :key="place.id">
          <Icon name="chevronRight" :size="12" />
          <button :title="place.name" :disabled="i === depth" @click="navigate(i)"><span>{{ place.name }}</span></button>
        </template>
      </nav>
      <span class="count" role="status">{{ t('{n} 项', { n: rows.length }) }} · {{ t('只读') }}</span>
      <template v-if="next || folder.pages.length > 1">
        <button :disabled="busy || folder.pages.length === 1" :title="t('上一页')" :aria-label="t('上一页')" @click="page(false)"><Icon name="chevronLeft" :size="15" /></button>
        {{ folder.pages.length }}
        <button :disabled="busy || !next" :title="t('下一页')" :aria-label="t('下一页')" @click="page(true)"><Icon name="chevronRight" :size="15" /></button>
      </template>
    </footer>
  </section>
</template>

<style scoped>
.browser { position: relative; flex: 1; min-width: 0; display: flex; flex-direction: column; background: var(--canvas-flat); color: var(--fg); font-size: 13px; }
header, footer, nav, .name, .owner, .status { display: flex; align-items: center; }
header, footer { padding: 0 14px; gap: 3px; background: var(--glass-toolbar); }
header { height: 52px; flex: none; border-bottom: 1px solid var(--line); --wails-draggable: drag; }
header.inset { padding-left: 88px; }
header > :not(h1) { --wails-draggable: no-drag; }
.browser button { min-height: 28px; border: 0; padding: 4px 6px; border-radius: 6px; background: transparent; cursor: default; transition: none; }
.browser button:hover:not(:disabled) { background: var(--glass-control); }
h1, .row > span, .filename, footer span { text-overflow: ellipsis; overflow: hidden; white-space: nowrap; }
h1 { margin: 0 10px; flex: 1; font-size: 14px; font-weight: 600; }
label { position: relative; width: clamp(112px, 21vw, 210px); margin-left: 9px; }
label .icon { position: absolute; top: 8px; left: 8px; color: var(--fg-dim); pointer-events: none; }
input { width: 100%; height: 31px; padding: 0 6px 0 27px; border-radius: 7px; background: var(--glass-inset); }
.fields { display: grid; grid-template-columns: minmax(0, 1fr) 140px 102px 128px; align-items: center; }
.columns, footer { font-size: 12px; color: var(--fg-dim); }
.columns { border-bottom: 1px solid var(--line); padding: 0 8px; }
.columns button, .columns .kind { color: inherit; justify-content: space-between; padding: 0 12px; border-radius: 0; border-right: 1px solid var(--line); }
.columns .kind { border: none; }
.up { transform: rotate(180deg); }
.contents { flex: 1; min-height: 0; overflow: auto; padding: 5px 8px; outline: none; }
.row { border-radius: 5px; height: 30px; color: var(--fg-dim); }
.row > span { padding: 0 12px; }
.row:nth-child(even) { background: var(--glass-inset); }
.name { gap: 7px; color: var(--fg); }
.preview { position: relative; flex: none; width: 21px; height: 21px; border-radius: 4px; overflow: hidden; pointer-events: none; }
.preview :deep(.skel::after) { display: none; }
.name .icon { color: var(--fg-dim); }
.name .folder { color: #53a5e7; }
.name .audio { color: var(--tint-violet); }
.name .video { color: var(--accent); }
.name .image { color: var(--success); }
.row[aria-selected=true] { background: var(--accent-soft); }
.contents:focus .row[aria-selected=true] { background: var(--accent); color: var(--on-accent); }
.contents:focus .row[aria-selected=true] .name, .contents:focus .row[aria-selected=true] .icon { color: var(--on-accent); }
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(118px, 1fr)); align-content: start; gap: 8px; padding: 14px; }
.grid .row { height: 132px; padding: 9px 0; background: transparent; }
.grid .row[aria-selected=true] { background: var(--accent-soft); }
.grid .name { flex-direction: column; text-align: center; padding: 0 6px; }
.grid .preview { width: 100%; height: 70px; border-radius: 6px; display: grid; place-items: center; }
.grid .preview :deep(.thumb-img:not(.cover) img) { width: auto; height: auto; max-width: 100%; max-height: 100%; margin: auto; border-radius: 5px; }
.preview .cover { inset: 24px 0 auto; width: 44px; height: 26px; margin: auto; border-radius: 3px; overflow: hidden; }
.cover.loaded { box-shadow: 0 0 0 2px #fff, 0 2px 4px #0004; }
.preview .play { display: none; }
.preview .loaded + .play { display: block; position: absolute; inset: 0; margin: auto; padding: 4px; border-radius: 50%; background: #0008; fill: white; stroke: none; }
.grid .filename { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; white-space: normal; overflow-wrap: anywhere; }
.status { justify-content: center; gap: 8px; color: var(--danger); padding: 6px 14px; overflow-wrap: anywhere; }
p { position: absolute; inset: 50% 0 auto; margin: 0; text-align: center; color: var(--fg-dim); pointer-events: none; }
footer { min-height: 34px; border-top: 1px solid var(--line); }
.owner { gap: 6px; max-width: 22%; }
nav { flex: 1; min-width: 0; overflow: hidden; }
nav button { min-width: 0; max-width: 240px; }
nav button:disabled { color: var(--fg); opacity: 1; }
.count { flex: none; }
@media (max-width: 670px) {
  .fields { grid-template-columns: minmax(0, 1fr) 120px 90px; }
  .kind { display: none; }
  header { padding-right: 8px; gap: 0; }
  h1 { margin: 0 4px; }
  label { margin-left: 5px; }
}
</style>
