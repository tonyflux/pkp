import { markRaw, reactive } from "vue";
import { DriveService } from "../bindings/github.com/tonyflux/pkp/internal/services";
import type { Entry, PlaybackSyncResult, RecentPlay } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { splitName, titleKey, versionTag, type MediaGroup } from "./media";
import { parseVideoSteps } from "./parse";
import { clearedPlay, comparePlayTime, compareProgress, playFinished, playHasProgress } from "./plays";
import { t } from "./i18n";

export interface LibraryAncestor { id: string; name: string }
export interface LibraryFile { entry: Entry; ancestors: LibraryAncestor[] }
export interface LibraryOverride { workId: string; title: string; type: "movie" | "series"; year: number; season: number; episode: number }
export interface LibraryVersion {
  entry: Entry;
  ancestors: readonly LibraryAncestor[];
  version: string;
  history: RecentPlay | null;
  finished: boolean;
  progress: boolean;
}
export interface LibraryEpisode { key: string; season: number; episode: number; versions: LibraryVersion[]; finished: boolean; progress: boolean }
export interface LibraryWork {
  key: string;
  title: string;
  type: "movie" | "series" | "unknown";
  year: number;
  manual: boolean;
  episodes: LibraryEpisode[];
  finished: boolean;
  progress: boolean;
}
export interface LibraryScope { folderId?: string; starred?: boolean }
const natural = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

function singleton(file: LibraryFile, id: string): MediaGroup {
  const { ext } = splitName(file.entry.name);
  const media = { id: file.entry.id, name: file.entry.name, dir: file.ancestors.map((a) => a.name), ext: ext.slice(1).toLowerCase(), size: file.entry.size, modified: file.entry.modifiedTime, numbers: [] };
  return { id, kind: "video", pattern: file.entry.name, files: [media], dirs: [media.dir], exts: { [media.ext]: 1 }, size: { min: media.size, max: media.size }, variables: [], samples: [media] };
}

function ancestryKey(file: LibraryFile, key: string, series: boolean): string {
  if (!series) return file.entry.parentId;
  // A named work folder is an identity boundary, including two same-named folders.
  for (let i = file.ancestors.length - 1; i >= 0; i--) {
    const ancestor = file.ancestors[i];
    const name = titleKey(ancestor.name);
    if (key.length > 1 && name.includes(key)) return ancestor.id;
  }
  const last = file.ancestors.at(-1);
  // Season folders without a named work folder still share only their real parent.
  if (last && /^(?:season[ ._-]*\d+|s\d+|第[\d一二三四五六七八九十零〇]+季|specials?)$/iu.test(last.name.trim())) { // i18n-ignore: filename grammar
    return file.ancestors.at(-2)?.id ?? "";
  }
  return file.entry.parentId;
}

/** Every file is read literally: varying years/versions can never become episode variables. */
export function groupLibrary(files: readonly LibraryFile[], histories: readonly RecentPlay[], overrides: Readonly<Record<string, LibraryOverride>> = {}): LibraryWork[] {
  const steps = groupLibrarySteps(files, histories, overrides);
  for (;;) {
    const step = steps.next();
    if (step.done) return step.value;
  }
}

function latestHistory(histories: readonly RecentPlay[]) {
  const history = new Map<string, RecentPlay>();
  for (const record of histories) {
    const old = history.get(record.fileId);
    if (!old || compareProgress(record, old) > 0) history.set(record.fileId, record);
  }
  return history;
}

function updateEpisode(episode: LibraryEpisode) {
  episode.finished = episode.versions.some((v) => v.finished);
  episode.progress = !episode.finished && episode.versions.some((v) => v.progress);
}

function updateWork(work: LibraryWork) {
  work.finished = work.episodes.every((e) => e.finished);
  work.progress = !work.finished && work.episodes.some((e) => e.finished || e.progress);
}

function* groupLibrarySteps(files: readonly LibraryFile[], histories: readonly RecentPlay[], overrides: Readonly<Record<string, LibraryOverride>>): Generator<void, LibraryWork[]> {
  const history = latestHistory(histories);
  const first = new Map<string, number>();
  const multiEpisode = new Map<LibraryWork, Map<string, LibraryEpisode>>();
  const out: LibraryWork[] = [];
  yield* parseVideoSteps(files.length, i => singleton(files[i], String(i)), (i, identity) => {
    const file = files[i];
    const override = Object.prototype.hasOwnProperty.call(overrides, file.entry.id) ? overrides[file.entry.id] : undefined;
    let type: LibraryWork["type"] = "unknown";
    if (override) type = override.type;
    else if (identity?.type === "movie") type = "movie";
    else if (identity?.type === "series" || identity?.type === "special") type = "series";
    const title = override?.title ?? (type === "unknown" ? file.entry.name : identity!.title);
    const year = override?.year ?? identity?.year ?? 0;
    const season = type === "series" ? override?.season ?? identity?.season ?? 1 : 0;
    const episode = type === "series" ? override?.episode ?? identity?.episode ?? 0 : 0;
    // Unknown identities and unnumbered episodes are never coalesced.
    const normalized = titleKey(title);
    const separate = type === "unknown" || type === "movie" && !year || type === "series" && !episode;
    const boundary = override ? override.workId : separate ? file.entry.id : ancestryKey(file, normalized, type === "series");
    const key = JSON.stringify([override ? "manual" : separate ? "file" : "rules", boundary, type, normalized, year]);
    const index = first.get(key);
    const episodeKey = `${season}:${episode}`;
    const record = history.get(file.entry.id) ?? null;
    const finished = !!record && playFinished(record.position, record.duration);
    const version = { entry: file.entry, ancestors: file.ancestors, version: versionTag(file.entry.name), history: record, finished, progress: !!record && !finished && playHasProgress(record.position, record.duration) };
    if (index === undefined) {
      const item = { key: episodeKey, season, episode, versions: [version], finished, progress: version.progress };
      out[i] = { key, title, type, year, manual: !!override, episodes: [item], finished, progress: version.progress };
      first.set(key, i);
      return;
    }
    const work = out[index];
    // An unnamed special can resolve last but supply the first spelling and stable sort position.
    if (i < index) {
      work.title = title;
      out[i] = work;
      first.set(key, i);
    }
    const head = work.episodes[0];
    if (head.key === episodeKey) {
      head.versions.push(version);
      return;
    }
    let byEpisode = multiEpisode.get(work);
    if (!byEpisode) multiEpisode.set(work, byEpisode = new Map());
    const item = byEpisode.get(episodeKey);
    if (item) item.versions.push(version);
    else {
      const episodeItem = { key: episodeKey, season, episode, versions: [version], finished, progress: version.progress };
      byEpisode.set(episodeKey, episodeItem);
      work.episodes.push(episodeItem);
    }
  });
  multiEpisode.clear();
  let count = 0;
  for (let i = 0; i < out.length; i++) {
    if (i % 64 === 63) yield;
    const work = out[i];
    if (!work || first.get(work.key) !== i) continue;
    out[count++] = work;
    if (work.episodes.length === 1 && work.episodes[0].versions.length === 1) continue;
    if (work.episodes.length > 1) work.episodes.sort((a, b) => a.season - b.season || a.episode - b.episode);
    for (const episode of work.episodes) {
      if (episode.versions.length > 1) {
        episode.versions.sort((a, b) => natural.compare(a.entry.name, b.entry.name) || a.entry.id.localeCompare(b.entry.id));
        updateEpisode(episode);
      }
      yield;
    }
    updateWork(work);
  }
  out.length = count;
  first.clear();
  const compare = (a: LibraryWork, b: LibraryWork) => natural.compare(a.title, b.title) || a.year - b.year || a.key.localeCompare(b.key);
  // Bound native sort calls too: a drive full of unrelated videos can have one work per file.
  for (let start = 0; start < out.length; start += 256) {
    const run = out.slice(start, start + 256).sort(compare);
    for (let i = 0; i < run.length; i++) out[start + i] = run[i];
    yield;
  }
  if (out.length <= 256) return out;
  let sorted = out;
  let buffer = new Array<LibraryWork>(out.length);
  for (let width = 256; width < out.length; width *= 2) {
    for (let start = 0; start < out.length; start += width * 2) {
      const middle = Math.min(start + width, out.length);
      const end = Math.min(start + width * 2, out.length);
      let left = start;
      let right = middle;
      for (let i = start; i < end; i++) {
        buffer[i] = right >= end || left < middle && compare(sorted[left], sorted[right]) <= 0 ? sorted[left++] : sorted[right++];
        if (i % 64 === 63) yield;
      }
    }
    [sorted, buffer] = [buffer, sorted];
  }
  return sorted;
}

async function groupLibraryAsync(files: readonly LibraryFile[], histories: readonly RecentPlay[], overrides: Readonly<Record<string, LibraryOverride>>, current: () => boolean): Promise<LibraryWork[] | null> {
  const steps = groupLibrarySteps(files, histories, overrides);
  let deadline = performance.now() + 8;
  while (current()) {
    const step = steps.next();
    if (step.done) return step.value;
    if (performance.now() >= deadline) {
      // macOS 12 WebKit has no scheduler.yield or Promise.withResolvers.
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      deadline = performance.now() + 8;
    }
  }
  return null;
}

// Share whole branches. Only a partial match needs a new list and new watch-state totals.
function visibleItems<T>(items: T[], pick: (item: T) => T | null): T[] | null {
  let result: T[] | null = null;
  let unchanged = true;
  for (let i = 0; i < items.length; i++) {
    const value = pick(items[i]);
    if (unchanged && value === items[i]) continue;
    if (unchanged && i) result = items.slice(0, i);
    unchanged = false;
    if (value) (result ??= []).push(value);
  }
  return unchanged ? items : result;
}

/** Filter individual versions first, so a folder/search view never plays a hidden sibling. */
export function filterLibrary(works: readonly LibraryWork[], query: string, scope: LibraryScope = {}): readonly LibraryWork[] {
  const needle = query.trim().toLocaleLowerCase();
  if (!needle && !scope.folderId && !scope.starred) return works;
  const inFolder = (ancestor: LibraryAncestor) => ancestor.id === scope.folderId;
  const visible = (v: LibraryVersion) =>
    (!scope.starred || v.entry.starred) &&
    (!scope.folderId || v.entry.parentId === scope.folderId || v.ancestors.some(inFolder)) &&
    (!needle || v.entry.name.toLocaleLowerCase().includes(needle)) ? v : null;
  const match = (episode: LibraryEpisode) => {
    const versions = visibleItems(episode.versions, visible);
    if (!versions) return null;
    if (versions === episode.versions) return episode;
    const item = { ...episode, versions };
    updateEpisode(item);
    return item;
  };
  const result: LibraryWork[] = [];
  for (const work of works) {
    const episodes = visibleItems(work.episodes, match);
    if (!episodes) continue;
    if (episodes === work.episodes) result.push(work);
    else {
      const item = { ...work, episodes };
      updateWork(item);
      result.push(item);
    }
  }
  return result;
}

// A tie keeps the first version in playlist order, as in a stable sort.
function latestProgress(episode: LibraryEpisode, best?: LibraryVersion) {
  for (const version of episode.versions) {
    if (!version.progress) continue;
    const row = version.history!, previous = best?.history;
    if (!previous || comparePlayTime(row.revision || row.playedAt, previous.revision || previous.playedAt) > 0) best = version;
  }
  return best;
}

export function preferredVersion(episode: LibraryEpisode): LibraryVersion {
  return latestProgress(episode) ?? episode.versions[0];
}

export function continueLibrary(work: LibraryWork): LibraryVersion {
  let first: LibraryEpisode | undefined;
  let best: LibraryVersion | undefined;
  for (const episode of work.episodes) {
    if (episode.finished) continue;
    first ??= episode;
    best = latestProgress(episode, best);
  }
  return best ?? first?.versions[0] ?? preferredVersion(work.episodes[0]);
}

/** One version per episode; the explicitly selected copy wins its own slot. */
export function libraryQueue(work: LibraryWork, selected: LibraryVersion): Entry[] {
  return work.episodes.map(episode => (episode.versions.find(v => v.entry.id === selected.entry.id) ?? preferredVersion(episode)).entry);
}

export const mediaLibrary = reactive({
  account: "", files: [] as LibraryFile[], history: [] as RecentPlay[], overrides: {} as Record<string, LibraryOverride>, works: [] as LibraryWork[],
  loading: false, ready: false, loaded: false, total: 0, read: 0, historyLoading: false, error: "", historyError: "", revision: "", sourceRevision: "",
});
let serial = 0;
let activeLoad: { account: string; revision: string; promise: Promise<void> } | null = null;

/** Keep completed snapshots, but do not parse a hidden view or publish its late replies. */
export function cancelMediaLibraryLoad(): void {
  if (!mediaLibrary.loading) return;
  serial++;
  activeLoad = null;
  mediaLibrary.loading = false;
  mediaLibrary.historyLoading = false;
}

export function dropAccountMediaLibrary(account: string) {
  if (mediaLibrary.account !== account) return;
  livePosition = null;
  serial++;
  activeLoad = null;
  Object.assign(mediaLibrary, { account: "", files: [], history: [], overrides: {}, works: [], loading: false, ready: false, loaded: false, total: 0, read: 0, historyLoading: false, error: "", historyError: "", revision: "", sourceRevision: "" });
}

/** Either the local snapshot or the cloud reply can arrive after a pause. */
function withLivePosition(rows: RecentPlay[]): RecentPlay[] {
  const live = livePosition;
  if (!live) return rows;
  const i = rows.findIndex(r => r.fileId === live.fileId);
  if (i < 0) return [live, ...rows];
  if (rows[i] === live || compareProgress(live, rows[i]) < 0) return rows;
  const updated = rows.slice();
  updated[i] = live;
  return updated;
}

function applyLibraryHistory(rows: RecentPlay[]): void {
  mediaLibrary.history = markRaw(withLivePosition(rows));
  const works = mediaLibrary.works;
  if (works.length && updateHistory(works)) mediaLibrary.works = markRaw(works.slice());
}

/** Enrich grouped snapshots without parsing every filename again. */
function updateHistory(works: LibraryWork[]): boolean {
  const history = latestHistory(mediaLibrary.history);
  let changed = false;
  for (let i = 0; i < works.length; i++) {
    const work = works[i];
    let workChanged = false;
    for (const episode of work.episodes) {
      let episodeChanged = false;
      for (const version of episode.versions) {
        const record = history.get(version.entry.id) ?? null;
        if (version.history === record) continue;
        version.history = record;
        version.finished = !!record && playFinished(record.position, record.duration);
        version.progress = !!record && !version.finished && playHasProgress(record.position, record.duration);
        episodeChanged = true;
      }
      if (episodeChanged) {
        updateEpisode(episode);
        workChanged = true;
      }
    }
    if (workChanged) {
      // Invalidate computed details for the affected work, not every card.
      const updated = { ...work, episodes: work.episodes.slice() };
      updateWork(updated);
      works[i] = updated;
      changed = true;
    }
  }
  return changed;
}

function publishWorks(works: LibraryWork[], history: RecentPlay[]) {
  if (history !== mediaLibrary.history) updateHistory(works);
  mediaLibrary.works = markRaw(works);
}

let historyRequest = 0;
let positionRequest = 0;
let livePosition: RecentPlay | null = null;

// A pause or collapse can precede the next disk save. Ask only for this
// file's live local position, never another drive scan or cloud history walk.
export function refreshLibraryPosition(account: string, fileId?: string) {
  if (!fileId || !account || account !== mediaLibrary.account) return;
  const request = ++positionRequest, load = serial;
  void DriveService.LocalPlaybackPosition(account, fileId).then(row => {
    if (load !== serial || request !== positionRequest || account !== mediaLibrary.account || !row?.available) return;
    livePosition = row;
    applyLibraryHistory(mediaLibrary.history);
  }, () => {
    if (load === serial && request === positionRequest && account === mediaLibrary.account) refreshLibraryHistory(account);
  });
}

export function refreshLibraryHistory(account: string, removal?: "clear" | Pick<PlaybackSyncResult, "clearedAt" | "forgotten">) {
  if (!account || account !== mediaLibrary.account) return;
  const request = ++historyRequest, load = serial;
  positionRequest++;
  livePosition = null;
  mediaLibrary.historyError = "";
  // Invalidate in-flight reads before exposing a cached view, even if the next read fails.
  if (removal === "clear") {
    mediaLibrary.historyLoading = false;
    applyLibraryHistory([]);
    return;
  }
  if (removal?.clearedAt || removal?.forgotten?.length) {
    const ids = new Set(removal.forgotten);
    applyLibraryHistory(mediaLibrary.history.filter(row => !ids.has(row.fileId) &&
      (!removal.clearedAt || !clearedPlay(row, removal.clearedAt))));
  }
  const current = () => request === historyRequest && load === serial && account === mediaLibrary.account;
  mediaLibrary.historyLoading = true;
  void DriveService.MediaLibraryHistory(account).then((rows) => {
    if (!current()) return;
    mediaLibrary.historyLoading = false;
    applyLibraryHistory(rows ?? []);
  }, (error: unknown) => {
    if (!current()) return;
    mediaLibrary.historyLoading = false;
    mediaLibrary.historyError = String(error);
  });
}

export function loadMediaLibrary(account: string, refresh = true, revision = mediaLibrary.sourceRevision): Promise<void> {
  if (account !== mediaLibrary.account) {
    dropAccountMediaLibrary(mediaLibrary.account);
    mediaLibrary.account = account;
  }
  if (!account) return Promise.resolve();
  if (activeLoad?.account === account && activeLoad.revision === revision) return activeLoad.promise;
  if (!refresh && mediaLibrary.loaded && mediaLibrary.sourceRevision === revision && !mediaLibrary.error) return Promise.resolve();
  const request = ++serial;
  const promise = readMediaLibrary(account, request, revision);
  activeLoad = { account, revision, promise };
  void promise.finally(() => { if (activeLoad?.promise === promise) activeLoad = null; });
  return promise;
}

async function readMediaLibrary(account: string, request: number, sourceRevision: string): Promise<void> {
  const current = () => request === serial && mediaLibrary.account === account;
  mediaLibrary.loading = true;
  mediaLibrary.loaded = false;
  mediaLibrary.error = "";
  mediaLibrary.read = 0;
  // Cloud history never gates local files, progress, or the first card.
  refreshLibraryHistory(account);
  const initialHistory = historyRequest;
  try {
    const [saved, local] = await Promise.all([DriveService.MediaLibraryOverrides(account), DriveService.LocalPlayHistory(account)]);
    if (!current()) return;
    const overrides = saved as Record<string, LibraryOverride>;
    mediaLibrary.overrides = overrides;
    if (historyRequest === initialHistory && (mediaLibrary.historyLoading || mediaLibrary.historyError)) mediaLibrary.history = markRaw(withLivePosition(local ?? []));
    let after = "";
    let revision: string | null = null;
    let total = 0;
    const files: LibraryFile[] = [];
    const seen = new Set<string>();
    // IPC repeats the complete ancestor chain on every file under a parent.
    const paths = new Map<string, LibraryAncestor[]>();
    let previewed = false;
    for (;;) {
      const page = await DriveService.MediaLibraryPage(account, after, previewed ? 2000 : 500);
      if (!current()) return;
      if (page.account !== account) throw new Error(t("媒体库所属账号已切换，请重试"));
      if (!page.ready) {
        Object.assign(mediaLibrary, { ready: false, loaded: true, files: [], works: [], total: 0, read: 0 });
        return;
      }
      if (revision !== null && (revision !== page.revision || total !== page.total)) throw new Error(t("媒体库索引已更新，请刷新"));
      revision = page.revision;
      total = page.total;
      for (const file of page.files ?? []) {
        const { entry } = file;
        if (seen.has(entry.id)) continue;
        seen.add(entry.id);
        let ancestors = paths.get(entry.parentId);
        if (!ancestors) {
          ancestors = file.ancestors ?? [];
          paths.set(entry.parentId, ancestors);
        }
        files.push({ entry, ancestors });
      }
      mediaLibrary.read = files.length;
      mediaLibrary.total = total;
      if (!previewed && page.next) {
        const history = mediaLibrary.history;
        const works = await groupLibraryAsync(files, history, overrides, current);
        if (!current() || !works) return;
        publishWorks(works, history);
        mediaLibrary.ready = true;
        previewed = true;
        // macOS 12 WebKit lacks Promise.withResolvers; yield with its native Promise API.
        await new Promise<void>((resolve) => setTimeout(resolve, 0));
        if (!current()) return;
      }
      if (!page.next) break;
      if (page.next <= after) throw new Error(t("媒体库索引已更新，请刷新"));
      after = page.next;
    }
    if (files.length !== total) throw new Error(t("媒体库索引已更新，请刷新"));
    if (!current()) return;
    seen.clear();
    paths.clear();
    const history = mediaLibrary.history;
    const works = await groupLibraryAsync(files, history, overrides, current);
    if (!current() || !works) return;
    publishWorks(works, history);
    Object.assign(mediaLibrary, { files: markRaw(files), total, ready: true, loaded: true, revision: revision ?? "", sourceRevision });
  } catch (error) {
    if (current()) mediaLibrary.error = String(error);
  } finally {
    if (current()) mediaLibrary.loading = false;
  }
}

export async function saveLibraryOverride(account: string, fileId: string, value: LibraryOverride | null): Promise<boolean> {
  if (account !== mediaLibrary.account) return false;
  const request = serial;
  await DriveService.SetMediaLibraryOverride(account, fileId, value);
  const current = () => account === mediaLibrary.account && request === serial;
  if (!current()) return false;
  if (value) mediaLibrary.overrides[fileId] = value;
  else delete mediaLibrary.overrides[fileId];
  const history = mediaLibrary.history;
  const works = await groupLibraryAsync(mediaLibrary.files, history, mediaLibrary.overrides, current);
  if (!current() || !works) return false;
  publishWorks(works, history);
  return true;
}
