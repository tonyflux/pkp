/*
 * One reactive store per window. Every field is either UI state or a value
 * that came back from Go — nothing here invents data the backend did not
 * provide. The main window's copy is the whole application; the separate
 * player window's copy only mirrors the playback session (see inPlayerWindow).
 */
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch, watchEffect } from "vue";
import { Browser, Clipboard, Dialogs, Events, Window } from "@wailsio/runtime";
import { applyLanguageState, i18n, N_, t, type LanguagePref } from "./i18n";
import { mainPage, windowRole } from "./windowRole";
import { preferences, roamingEditKey } from "./preferences";
import { outsideCredentials, pickLocalDirectory } from "./folderdialog";
import { enqueueFileTask, fileTasks, settleFileTask, stopFileTask, taskCounts, taskFinished, type FileTask, type FileTaskItemState } from "./filetasks";
import { clearedPlay, comparePlayTime, compareProgress, playFinished } from "./plays";
import { resumePolicy, rememberSpeed, savedSpeed, recordSpeed } from "./playbackprefs";
import { closeShareImport, openShareImport, shareImport, shareImportBusy, shareImportPending } from "./shareimport";
import { shareLink } from "./sharelink";
import { clearLinkPreviewCache, linkCanonicalKey, resolveLinkCloudStatus, type LinkCloudStatus, type OfflineLinkRecord } from "./linkpreview";
import { AppLockService, AppearanceService, DriveService, EdgeDockService, ExternalOpenService, MenuBarService, NotifyService, PlayerService, TelemetryService } from "../bindings/github.com/tonyflux/pkp/internal/services";
import type {
  AIChatReply,
  AIDelta,
  AISkillsConfig,
  MCPServerConfig,
  MCPTool,
  AIReply,
  AISearchHit,
  AISearchResult,
  AISettings,
  AITestResult,
  AccessToken,
  AccessTokenOptions,
  Account,
  AppLockResult,
  AppLockState,
  Arrival,
  ArchiveItem,
  AudioDetails,
  ConversationInfo,
  ConnectedApp,
  CreatedShare,
  DownloadTask,
  DriveStatus,
  DupCopy,
  DupGroup,
  DupPage,
  EdgeDockState,
  EmptyFolder,
  EmptyFolderPage,
  Entry,
  ExternalOpen,
  FileDetail,
  FileBatchReport,
  FileBatchProgress,
  FolderChoice,
  IndexProgress,
  LicenseStatus,
  ListRequest,
  LocalSettings,
  InboxChanged,
  Membership,
  MenuBarOpen,
  NotifyState,
  TelemetryState,
  OfflineResult,
  OrganizeProgress,
  OrganizeRecord,
  PlayerCommand,
  PlayerProgress,
  PlaybackSyncResult,
  PlayerSession,
  PlayerTrack,
  PlayerState,
  SubtitleStyle,
  ProxyInput,
  ProxySettings,
  ProxyTestResult,
  QuotaInfo,
  RecentPlay,
  ShareRequest,
  ShareSummary,
  SignInRequest,
  SignInResult,
  RemoveProgress,
  RemoveReport,
  RemoveResult,
  TaskSummary,
  UploadBatchResult,
  UploadTask,
  TextPreview,
  TorrentMeta,
  TransferPreferences,
  TransferQuota,
  WebDAVClient,
  WebDAVClientOptions,
  TMDBSettings,
  TMDBTestResult,
  TitleMatch,
  WebDAVInfo,
  ViewerReturnRequest,
  ViewerWindowState,
} from "../bindings/github.com/tonyflux/pkp/internal/services";
import { WORKSPACE_QUERY, keychainName, onLinux, onWindows, settingsAppName } from "./dom";
import { accountLabel, bytes } from "./format";
import { playingLabel } from "./quality";
import { active, edited, hasChange, nameError, PLAN_LIMIT, problems, summarize, toChanges, treeOf, type Change, type Tree } from "./organizer";
import { buildPlan, classify, emptiedFolders, groupMedia, type Identity, type MediaGroup, type MediaPlan } from "./media";
import {
  estimateTokens,
  followUp,
  formatTokens,
  identify,
  mergeIdentities,
  oneLine,
  parseIdentities,
  type ModelRequest,
  type TokenRange,
} from "./aiprompt";
import { applyMatches, parseGroups, titleQueries } from "./parse";
import {
  cardRows,
  cleanupForModel,
  fileInfoForModel,
  folderSummaryForModel,
  foldersForModel,
  Handles,
  indexBlocked,
  isContentRefused,
  mediaSummaryForModel,
  modelPath,
  planForModel,
  playsForModel,
  quotaForModel,
  ROW_LIMIT,
  retryable,
  runTurn,
  searchForModel,
  OPERATION_ACTIONS,
  operationHandleKinds,
  type HandleKind,
  resourcesForModel,
  type AIChatRequest,
  type ExternalTool,
  type AssistantScope,
  type Card,
  type CardRow,
  type DownloadCard,
  type FilesCard,
  type FolderRef,
  type HandleSnapshot,
  type ModelRow,
  type OfflineCard,
  type OperationAction,
  type OperationCard,
  type PlanCard,
  type ProposedItem,
  type SearchResultGroup,
  type ResourceRow,
  type ResourcesCard,
  type ShareCard,
  type StatsCard,
  type Target as AgentTarget,
  type ToolArgsMap,
  type ToolImpls,
  type Trace,
  type Turn,
  type TurnDisclosure,
} from "./agent";
import {
  arrivalBasis,
  arrivalLine,
  basisOf,
  cardSource,
  commonTrail,
  conversationBody,
  conversationTitle,
  findCard,
  hasPendingPlan,
  originOf,
  planCardOf,
  planCounts,
  planRoute,
  planTarget,
  planSample,
  proposedChanges,
  readConversation,
  type ConversationView,
  type PlanOrigin,
} from "./assistantcore";
import {
  cleanFileName,
  loadAutonomyMode,
  saveAutonomyMode,
  saveOrgRule,
  type AutonomyMode,
  type SavedOrgRule,
} from "./assistantux";
import { clampEdgeDockYRatio, loadEdgeDockPref, normalizeEdgeDockSide, saveEdgeDockPref, type EdgeDockSide } from "./edgedock";
import { AI_PRESETS, CUSTOM_PRESET_ID, presetOf } from "./aipresets";
import { renameChanges, type RenameRule } from "./renamerules";
import { namingFor, type Naming } from "./templates";
import { failureOf, picksOf, taskFailure, type Failure } from "./extract";
import { mergeMoving, pollDelay, retryLabel, taskMoving, transferKey, type TransferFilter, type TransferItem } from "./transfers";
import { emptyQuery, parseSearch, searchText, sentenceSearch, type AIQuery, type ParsedSearch } from "./searchquery";
import { viewerError, viewerKind, type ViewerKind } from "./viewer";
import type { FolderCover, FolderStats } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { dropAccountSavedSearches, loadSavedSearches, pruneSavedSearches, removeSavedSearch, renameSavedSearch, savedSearches, saveSearch, updateSavedSearch, type SavedSearch, type SavedSearchCategory, type SavedSearchRange } from "./savedsearches";
import { cancelMediaLibraryLoad, dropAccountMediaLibrary, loadMediaLibrary, refreshLibraryHistory, refreshLibraryPosition } from "./medialibrary";

// Mirrors the services.Event* names on the Go side.
const PlayerStateEvent = "player:state";
const PlayerProgressEvent = "player:progress";
const IndexProgressEvent = "drive:index";
const UploadStateEvent = "upload:state";
const DownloadStateEvent = "download:state";
const PlayerSessionEvent = "player:session";
const PlayerCommandEvent = "player:command";
const PlayerWindowClosedEvent = "player:window-closed";
const AccountsEvent = "drive:accounts";
const OrganizeProgressEvent = "organize:progress";
const RemoveProgressEvent = "drive:remove";
const MenuBarOpenEvent = "menubar:open";
const MenuBarWithdrawEvent = "menubar:withdraw";
const EdgeDockStateEvent = "edgedock:state";
const AIDeltaEvent = "ai:delta";
const InboxChangedEvent = "inbox:changed";
const AppLockStateEvent = "applock:state";

/**
 * inPlayerWindow is true in the separate player window's page. Its copy of
 * this store gets mpv's state straight from Go and the playback session from
 * the main window, which owns it; anything that changes the session is sent
 * back there to be done.
 */
const inPlayerWindow = windowRole === "player";
const inMenuBarWindow = windowRole === "menubar";
const inEdgeDockWindow = windowRole === "edgedock";
export const inViewerWindow = windowRole === "viewer";
// Standalone browser pages have no native placement handshake.
export const workspaceActive = ref(!mainPage);
// Visible intent can precede the lazy App.vue chunk and its first render.
export const workspaceRendered = ref(!mainPage);

export type Route = "files" | "transfers" | "player" | "shares" | "settings" | "viewer" | "assistant" | "cleanup" | "sync" | "history" | "lan";
export type LibraryView = "all" | "recent" | "starred" | "trash";
export type CategoryFilter = "all" | "video" | "image" | "document" | "audio" | "other";
/** All Files's Browse Scope: one folder, one drive, or every signed-in account. */
export type FilesScope = "folder" | "drive" | "accounts";
export type SortKey = "modified" | "name" | "size";
export const sorts: { key: SortKey; label: string }[] = [
  { key: "modified", get label() { return t("按修改时间"); } },
  { key: "name", get label() { return t("按名称"); } },
  { key: "size", get label() { return t("按大小"); } },
];

// Settings · General · Accent Color. The colours are style.css's Skins blocks; cobalt is
// the design's own and the default.
export type Skin = "cobalt" | "teal" | "violet" | "amber" | "rose" | "graphite";
export const skins: { key: Skin; label: string }[] = [
  { key: "cobalt", get label() { return t("钴蓝"); } },
  { key: "teal", get label() { return t("青碧"); } },
  { key: "violet", get label() { return t("紫晶"); } },
  { key: "amber", get label() { return t("琥珀"); } },
  { key: "rose", get label() { return t("樱粉"); } },
  { key: "graphite", get label() { return t("石墨"); } },
];
const savedSkin = preferences.getItem("pkp.skin");
const savedSort = preferences.getItem("pkp.sortKey");
const savedPlayMode = preferences.getItem("pkp.playMode");
const savedLayout = preferences.getItem("pkp.layout");

/** The right column's views. */
export type PanelTab = "overview" | "details" | "assistant";

export interface Crumb {
  id: string;
  name: string;
}

const emptyPlayerState: PlayerState = {
  sequence: 0,
  playId: 0,
  loadId: 0,
  running: false,
  idle: true,
  source: "",
  title: "",
  paused: false,
  position: 0,
  duration: 0,
  volume: 100,
  muted: false,
  speed: 1,
  width: 0,
  height: 0,
  buffering: false,
  cacheSeconds: 0,
  eof: false,
  error: "",
  bufferPercent: 0,
  cacheSpeed: 0,
  seeking: false,
  loading: false,
  quality: { options: [], current: "", choice: "auto", switching: "", failed: "", error: "", lowered: false },
  aiSubtitles: {
    available: false, requiresMembership: true, on: false, language: "", status: "", error: "", errorRevision: 0,
    quota: { account: "", known: false, exceeded: false, limit: 0, usage: 0, nextResetTime: "" },
  },
  subtitleStyle: { scale: 1, raise: 0, color: "#FFFFFF" },
  subtitleDelay: 0,
  audioDelay: 0,
};

// Appearance: a fixed light or dark, or whatever macOS is set to. Nothing stored
// (a first run) is Follow System.
export type ThemeMode = "system" | "light" | "dark";
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");
const savedTheme = preferences.getItem("pkp.theme");
const themeMode: ThemeMode = savedTheme === "light" || savedTheme === "dark" ? savedTheme : "system";
const DEFAULT_CONTENT_OPACITY = 80;
const savedContentOpacity = preferences.getItem("pkp.contentOpacity");
const parsedContentOpacity = savedContentOpacity === null || savedContentOpacity.trim() === "" ? NaN : Number(savedContentOpacity);
const contentOpacity = Number.isInteger(parsedContentOpacity) && parsedContentOpacity >= 0 && parsedContentOpacity <= 100
  ? parsedContentOpacity
  : DEFAULT_CONTENT_OPACITY;

const edgeDockPref = loadEdgeDockPref();

export const ui = reactive({
  themeMode,
  // The theme in force: the mode, with Follow System resolved.
  theme: (themeMode === "system" ? (systemDark.matches ? "dark" : "light") : themeMode) as "light" | "dark",
  // A skin from a newer or older build that this one does not know is cobalt.
  skin: skins.find((s) => s.key === savedSkin)?.key ?? "cobalt",
  // Empty means the theme's neutral background; a version identifies a custom image.
  wallpaper: preferences.getItem("pkp.wallpaper") ?? "",
  route: "files" as Route,
  view: "all" as LibraryView,
  layout: (savedLayout === "list" ? savedLayout : "grid") as "grid" | "list",
  category: "all" as CategoryFilter,
  videoLayout: "files" as "files" | "works",
  // Only All Files has it; the folder (drive.trail) is kept while the drive is shown.
  scope: "folder" as FilesScope,
  sortKey: sorts.find(s => s.key === savedSort)?.key ?? "modified",
  sortAsc: preferences.getItem("pkp.sortAsc") === "1",
  // The toolbar search is the page's own: files and folders (query), the
  // share list (shareQuery), the transfer list (transferQuery). One text
  // never filters another page behind the user's back.
  query: "",
  shareQuery: "",
  transferQuery: "",
  playQuery: "",
  cloudAddOpen: false,
  // New · New Folder: the sheet that names the folder.
  newFolderOpen: false,
  // The file page's right column stays there
  // unless the user put it away, a choice kept across launches. Overview is the
  // account's storage, transfers and recent plays; Details is what is picked.
  panelOpen: preferences.getItem("pkp.panel") !== "0",
  panelTab: "overview" as PanelTab,
  copilotOpen: false,
  // Under 960px there is no room for both: the files and the column become
  // two pages of one workspace, Files and Info.
  workspace: "files" as "files" | "info",
  busy: false,
  // Set when the very first Status() call fails: the boot splash shows it
  // with a retry instead of waiting forever.
  bootError: "",
  fullscreen: false,
  message: "",
  messageTone: "info" as "info" | "error" | "success",
  // Counts notices, so the same words posted again still read as a new one.
  messageSerial: 0,
  // Owns the menu from the picker onward; only a submitted export has an ID.
  shortcutExport: null as { id: number; done: number; total: number; stopping: boolean; discard(): void } | null,
  // Glass turned into solid surfaces (Settings · General): the manual twin of the
  // system's reduced-transparency setting, and the cheap mode on weak GPUs.
  reduceTransparency: preferences.getItem("pkp.reduceTransparency") === "1",
  contentOpacity,
  // The nav as an icon rail (Settings · General, ⌘\). Content narrower than 1080px
  // gets the rail whatever this says.
  navCompact: preferences.getItem("pkp.navCompact") === "1",
  edgeDock: edgeDockPref.enabled,
  edgeDockCollapsed: edgeDockPref.collapsed,
  edgeDockSide: edgeDockPref.side,
  edgeDockYRatio: edgeDockPref.yRatio,
  edgeDockLockedPosition: edgeDockPref.lockedPosition,
  // The Switch Account panel. One at a time, opened from the nav's
  // account button, the toolbar's under 960px, or a page asking to switch.
  accountsOpen: false,
});

// The independent sync page registers its account-owned draft without
// importing it here (syncstore itself consumes this account store).
export const syncDraft = reactive({ pending: false, busy: false, discard: null as null | (() => Promise<void>) });

/**
 * The Settings tab a page sends the user to — Manage Accounts opens Account Management. The page
 * reads it when it mounts or when it changes, and clears it.
 */
export const settingsFocus = reactive({ tab: "" as "" | "accounts" | "ai" | "ai-extensions" | "ai-mcp" | "network" | "keys" | "updates" | "privacy", request: 0 });

/** openSettings is Settings (⌘,), on `tab` when one is named. */
export function openSettings(tab: "" | "accounts" | "ai" | "ai-extensions" | "ai-mcp" | "network" | "keys" | "updates" | "privacy" = "") {
  if (!leaveSavedHistory(() => openSettings(tab))) return;
  ui.accountsOpen = false;
  settingsFocus.tab = tab;
  ui.route = "settings";
  settingsFocus.request += 1;
}

/** openAccountManager is Manage Accounts: Settings · Account Management. */
export function openAccountManager() {
  openSettings("accounts");
}

/** Navigation targets in the order of their number shortcuts. */
export type NavKey = LibraryView | "cleanup" | "assistant" | "sync" | "transfers" | "shares" | "history" | "lan";
export const NAV_KEYS: readonly NavKey[] = ["all", "starred", "cleanup", "assistant", "history", "transfers", "sync", "shares", "trash"];

/** openNav is a click on the nav's item (or its ⌘1…⌘9). */
export function openNav(key: NavKey) {
  if (!leaveSavedHistory(() => openNav(key))) return;
  switch (key) {
    case "history":
      openHistory();
      return;
    case "lan":
      ui.route = "lan";
      return;
    case "sync":
      ui.route = "sync";
      return;
    case "transfers":
      ui.route = "transfers";
      return;
    case "shares":
      void openShares();
      return;
    case "cleanup":
      openCleanup();
      return;
    case "assistant":
      openAssistant();
      return;
    default:
      void openView(key);
  }
}

export const drive = reactive({
  // The account on screen (DriveStatus.accountId), or the sign-in page when
  // there is none.
  status: null as DriveStatus | null,
  // Avatar URL of the account on screen; "" until fetched or when none.
  avatar: "",
  entries: [] as Entry[],
  trail: [] as Crumb[],
  // Paging. The index answers with a total and takes an offset; the server
  // (before the index is ready) hands out a token and no total.
  total: -1,
  offset: 0,
  live: false,
  nextPageToken: "",
  indexProgress: null as IndexProgress | null,
  quota: null as QuotaInfo | null,
  // When the quota last answered (ISO), and why the latest refresh failed:
  // a failure keeps the last good figures and says how old they are.
  quotaAt: "",
  quotaError: "",
  // Continue Playing: recent plays, newest first; `playsLoaded` once one answer came,
  // so the empty state is never shown for "not asked yet".
  plays: [] as RecentPlay[],
  playsLoaded: false,
  // Local queues span accounts, oldest first per account. Completed
  // history is fetched only for a visited Transfer Center tab.
  uploads: [] as UploadTask[],
  // Every account's downloads to this computer, each account's oldest
  // first; fed by DownloadStateEvent. A download names its account.
  downloads: [] as DownloadTask[],
  // The entry Details describes in full. Only ever one, and only while exactly
  // one entry is picked; with several it sums them up instead.
  selectedId: "",
  // The multi-selection, in pick order. A plain click replaces it; ⌘/Ctrl
  // toggles one entry and ⇧ extends from `pickAnchor` in drawing order.
  picked: [] as string[],
  pickAnchor: "",
  detail: null as FileDetail | null,
  lastBatch: [] as OfflineResult[],
  // Per-surface waits. `ui.busy` says *something* is in flight; these say
  // which panel should draw a skeleton, and survive an empty answer so the
  // empty state is never mistaken for the loading state.
  listLoading: false,
  listError: false,
  loadingMore: false,
  detailLoading: false,
  // Why FileDetail failed for the entry on show; said in the column.
  detailError: "",
});

/** Refreshes the combined listing after an explicit refresh or an index pass. */
export const aggregateRefresh = ref(0);

/** A queue item can retain its owner without changing ordinary Entry callers. */
export type OwnedEntry = Entry & { account?: string; shortcut?: boolean };
type Track = PlayerTrack & { shortcut?: boolean };

export function entryAccount(entry: PlayerTrack): string {
  return entry.account || currentId.value;
}

export function entryKey(entry: PlayerTrack): string {
  return JSON.stringify([entryAccount(entry), entry.id]);
}

/**
 * Dialogs of the account flows, one at a
 * time, hosted by AccountDialogs. The two questions resolve a promise the
 * asking action waits on.
 *
 *   signin   Add Account (account "") or Sign In Again of that account
 *   rename   Local Note
 *   remove   Sign Out and Remove, with what stops and what does not
 *   leave    an unsubmitted sheet belongs to the account on screen: stay, or
 *            discard it and switch (`what` names it)
 *   replace  another account's video is playing: stop it and play this one?
 */
export type AccountDialog =
  | { kind: "signin"; account: string; shortcut?: (success: boolean) => void }
  | { kind: "rename"; account: string }
  | { kind: "remove"; account: string }
  | (Question & { resolve: (go: boolean) => void });

export const accounts = reactive({
  // Every account on this computer, in the order added.
  list: [] as Account[],
  // The account a switch is on its way to; "" when the screen is settled.
  switching: "",
  // Continue Playing When Switching Accounts (LocalSettings.keepPlayingOnSwitch), off by default.
  keepPlaying: false,
  // PikPak shares a single OAuth return target across browser tabs. Keep the
  // reminder across form remounts, never the authorization URL.
  needsBrowserTabConfirmation: false,
  signInEpoch: 0,
  dialog: null as AccountDialog | null,
});

/** The overview tracks unfinished work and failures even before history is opened. */
export interface CloudTasks {
  tasks: TaskSummary[];
  incomplete: TaskSummary[];
  historyLoaded: boolean;
  readers: number;
  loading: boolean;
  // Tasks read so far by the walk in progress, for the page's progress.
  loaded: number;
  // When the list last answered (ISO), for the page's Updated At.
  updatedAt: string;
}

/**
 * Cloud tasks per account. A task list is the account's own and stays its
 * own, cached while another account is on screen and read again when it is
 * shown; All Accounts walks every signed-in account's.
 */
export const transfers = reactive({
  cloud: {} as Record<string, CloudTasks>,
});

// What the end of a file leads to. Decided here, not by mpv's own playlist.
export type PlayMode = "sequential" | "one" | "shuffle" | "stop";

// How the playback session is shown: the right of the file page is the
// context column's, so the picture lives on the immersive page or in the
// separate window, and browsing while it plays shows the bar. The session
// itself (playlist, cursor, mpv state) is independent of the file page: the
// file page's selection and the playing item may differ, and switching
// presentation never reloads the file.
//
//   off        no session
//   immersive  the full player page (route "player")
//   bar        picture hidden, audio continues; a 64px row under the page
//   window     the picture is in the separate player window; this window
//              keeps the session and shows the bar
export type Presentation = "off" | "immersive" | "bar" | "window";

export const player = reactive({
  state: { ...emptyPlayerState },
  playlist: [] as Track[],
  index: -1,
  mode: (savedPlayMode === "one" || savedPlayMode === "shuffle" || savedPlayMode === "stop" ? savedPlayMode : "sequential") as PlayMode,
  presentation: "off" as Presentation,
  // Belongs to this popout, not the track: a manual popout after returning home keeps playing.
  stopOnClose: false,
  resumeNotice: null as PlayerSession["resumeNotice"],
  // The route the immersive player returns to.
  returnRoute: "files" as Route,
  // The owner of the file currently playing; aggregate queues may span accounts.
  owner: "",
  // The separate window's copy of the owner, sent with the session.
  ownerInfo: null as Account | null,
  // Where the queue was started from, "All Files / Music" ("" when not known):
  // the music page's Playback Source.
  source: "",
});

// The rectangle the native video surface occupies, in CSS pixels of the
// window. Whoever hosts the picture (the immersive page or the separate
// window's player) reports it; the scene and the host cut this hole
// out of themselves so the surface below the webview shows through. `radius`
// is the hole's corner radius.
export const stage = reactive({ x: 0, y: 0, width: 0, height: 0, visible: false, radius: 0 });

export function setStage(rect: { x: number; y: number; width: number; height: number; visible: boolean }, radius: number) {
  Object.assign(stage, rect, { radius });
  const root = document.documentElement;
  if (rect.visible) {
    if (root.dataset.stage !== "on") root.dataset.stage = "on";
  } else delete root.dataset.stage;
  return PlayerService.SetStage(rect);
}

/**
 * holePath builds an even-odd clip path: `outer` filled, `hole` cut out with
 * rounded corners. Coordinates are relative to the clipped element's border
 * box; `outer` may extend past it so box shadows survive the clip.
 */
export function holePath(
  outer: { x: number; y: number; width: number; height: number },
  hole: { x: number; y: number; width: number; height: number },
  radius: number,
): string {
  const r = Math.max(0, Math.min(radius, hole.width / 2, hole.height / 2));
  const { x, y, width: w, height: h } = hole;
  const o = outer;
  const rect = `M${o.x} ${o.y}H${o.x + o.width}V${o.y + o.height}H${o.x}Z`;
  const round =
    `M${x + r} ${y}H${x + w - r}A${r} ${r} 0 0 1 ${x + w} ${y + r}V${y + h - r}` +
    `A${r} ${r} 0 0 1 ${x + w - r} ${y + h}H${x + r}A${r} ${r} 0 0 1 ${x} ${y + h - r}` +
    `V${y + r}A${r} ${r} 0 0 1 ${x + r} ${y}Z`;
  return `path(evenodd, "${rect} ${round}")`;
}

function syncWindowTheme() {
  if (inMenuBarWindow || inEdgeDockWindow || inPlayerWindow || inViewerWindow) return;
  try {
    void Events?.Emit?.("ui:theme", { dark: ui.theme === "dark" });
  } catch {}
}

function applyTheme() {
  ui.theme = ui.themeMode === "system" ? (systemDark.matches ? "dark" : "light") : ui.themeMode;
  document.documentElement.dataset.theme = ui.theme;
  syncWindowTheme();
}

export function setThemeMode(mode: ThemeMode) {
  ui.themeMode = mode;
  const saved = preferences.setPortable("pkp.theme", mode);
  applyTheme();
  return saved;
}

// macOS switching appearance (by hand, or Auto at dusk) reaches Follow System at once.
systemDark.addEventListener("change", () => {
  if (ui.themeMode === "system") applyTheme();
});

export function setSkin(skin: Skin) {
  ui.skin = skin;
  preferences.setPortable("pkp.skin", skin);
  document.documentElement.dataset.skin = skin;
}

// ---------- Interface Language ----------

/** setLanguage saves Interface Language for this computer; Go's text and every window follow. */
export async function setLanguage(pref: LanguagePref) {
  if (pref === i18n.pref) return;
  const state = await run(t("保存界面语言"), () => DriveService.SetLanguage(pref));
  if (state) await applyLanguageState(state);
}

/** A custom wallpaper URL, or an empty string for the default background. */
export const wallpaperSrc = computed(() => ui.wallpaper ? `/appearance/wallpaper?v=${ui.wallpaper}` : "");

function reportWallpaperSave(saved: boolean) {
  if (saved) return;
  const message = t("背景已更改，但无法保存设置，重启后可能不会保留。");
  if (ui.message !== message) notify(message, "error");
}

/** pickWallpaper asks for a picture and makes it the scene, on this computer. */
export async function pickWallpaper() {
  const path = await Dialogs.OpenFile({
    Title: t("选择壁纸"),
    Message: t("选一张图片作为窗口背景（JPEG、PNG、WebP 或 GIF）"),
    ButtonText: t("设为壁纸"),
    CanChooseFiles: true,
    CanChooseDirectories: false,
    Filters: [{ DisplayName: t("图片"), Pattern: "*.jpg;*.jpeg;*.png;*.webp;*.gif" }],
  });
  if (!path) return;
  const version = await run(t("设置壁纸"), () => AppearanceService.SetWallpaper(path));
  if (!version) return;
  ui.wallpaper = version;
  reportWallpaperSave(preferences.setItem("pkp.wallpaper", version));
}

export async function clearWallpaper() {
  const ok = await run(t("恢复默认背景"), async () => {
    await AppearanceService.ClearWallpaper();
    return true;
  });
  if (ok) {
    reportWallpaperSave(forgetWallpaper());
    setContentOpacity(DEFAULT_CONTENT_OPACITY);
  }
}

/** Forget a cleared or unreadable custom wallpaper. */
export function forgetWallpaper() {
  ui.wallpaper = "";
  return preferences.removeItem("pkp.wallpaper");
}

export function setLayout(layout: "grid" | "list") {
  ui.layout = layout;
  return preferences.setPortable("pkp.layout", layout);
}

export const videoWorksShown = computed(() => ui.view !== "trash" && ui.view !== "recent" && !(ui.view === "all" && ui.scope === "accounts") && ui.category === "video" && ui.videoLayout === "works" && !localSearchShown.value);

export function setVideoLayout(layout: "files" | "works"): void {
  if (layout === ui.videoLayout) return;
  clearSelection();
  ui.videoLayout = layout;
  ui.workspace = "files";
}

export function setReduceTransparency(on: boolean) {
  ui.reduceTransparency = on;
  preferences.setPortable("pkp.reduceTransparency", on ? "1" : "0");
  applyTransparency();
}

export function setContentOpacity(value: number) {
  if (!Number.isFinite(value)) return;
  ui.contentOpacity = Math.min(100, Math.max(0, Math.round(value)));
  preferences.setPortable("pkp.contentOpacity", String(ui.contentOpacity));
  applyTransparency();
}

export function setNavCompact(on: boolean) {
  ui.navCompact = on;
  preferences.setPortable("pkp.navCompact", on ? "1" : "0");
}

function persistEdgeDockUiPref() {
  saveEdgeDockPref({
    enabled: ui.edgeDock,
    collapsed: ui.edgeDockCollapsed,
    side: ui.edgeDockSide,
    yRatio: ui.edgeDockYRatio,
    lockedPosition: ui.edgeDockLockedPosition,
  });
}

export function setEdgeDock(enabled: boolean) {
  ui.edgeDock = enabled;
  if (enabled) ui.edgeDockCollapsed = false;
  persistEdgeDockUiPref();
  void EdgeDockService.SetEnabled(enabled).catch(() => {});
}

export function setEdgeDockCollapsed(collapsed: boolean) {
  ui.edgeDockCollapsed = collapsed;
  persistEdgeDockUiPref();
  void EdgeDockService.SetCollapsed(collapsed).catch(() => {});
}

export function setEdgeDockSide(side: EdgeDockSide) {
  const next = normalizeEdgeDockSide(side);
  ui.edgeDockSide = next;
  persistEdgeDockUiPref();
  void EdgeDockService.SetSide(next).catch(() => {});
}

export function setEdgeDockYRatio(yRatio: number) {
  const next = clampEdgeDockYRatio(yRatio);
  ui.edgeDockYRatio = next;
  persistEdgeDockUiPref();
  void EdgeDockService.SetYRatio(next).catch(() => {});
}

export function setEdgeDockLockedPosition(locked: boolean) {
  ui.edgeDockLockedPosition = locked;
  persistEdgeDockUiPref();
  void EdgeDockService.SetLockedPosition(locked).catch(() => {});
}

function applyTransparency() {
  document.documentElement.style.setProperty("--content-opacity", `${ui.contentOpacity}%`);
  document.documentElement.style.setProperty("--content-blur", ui.contentOpacity < 100 ? "blur(16px)" : "none");
  if (ui.reduceTransparency) document.documentElement.dataset.transparency = "reduced";
  else delete document.documentElement.dataset.transparency;
}

// A notice with a screen key can contain private names and local paths.
let screenNotice = false;
export function notify(message: string, tone: "info" | "error" | "success" = "info", screen?: string) {
  if (screen !== undefined && screen !== accountKey()) return;
  screenNotice = screen !== undefined;
  ui.message = message;
  ui.messageTone = tone;
  ui.messageSerial += 1;
}

/**
 * copyText puts text on the clipboard and says what was copied — never the
 * text itself, which may be a credential. The webview may refuse its own
 * clipboard; the native one is the fallback.
 */
export async function copyText(text: string, what: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    try {
      await Clipboard.SetText(text);
    } catch {
      notify(t("无法复制{what}，请手动选中后复制", { what }), "error");
      return false;
    }
  }
  notify(t("{what}已复制到剪贴板", { what }), "success");
  return true;
}

export function dismiss() {
  ui.message = "";
}

/** run funnels every backend call through one busy flag and one error surface. */
let inFlight = 0;
export async function run<T>(label: string, fn: () => Promise<T>): Promise<T | undefined> {
  // A count, not a flag: bootstrap fires three calls at once and the first
  // to finish must not declare the others done.
  inFlight += 1;
  ui.busy = true;
  try {
    const value = await fn();
    return value;
  } catch (err) {
    // A call that found the account's session dead has already ended it;
    // the account's page says so, not a toast about whichever call got
    // there first.
    if (await sessionLost()) return undefined;
    notify(t("{label}：{error}", { label, error: errorText(err) }), "error");
    return undefined;
  } finally {
    inFlight -= 1;
    ui.busy = inFlight > 0;
  }
}

// errorText is a failure in the page's words. Go answers in Chinese; a
// rejection from the PikPak API arrives as drive.APIError's text
// ("drive: POST /path: 400 name: description") and is said by its status and
// name; any other English message is a library's or the runtime's, kept for
// the console only.
function errorText(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  // Go may wrap it after words of its own (「Move failed: drive: …」); English
  // wrapping is dropped with the rest.
  const api = /drive: \S+ \S+: (\d{3})(?: ([\w.-]+))?(?:: (.*))?$/s.exec(raw);
  if (api) {
    const lead = raw.slice(0, api.index);
    return (goWords(lead) ? lead : "") + apiErrorText(Number(api[1]), api[2] ?? "", api[3] ?? "");
  }
  if (goWords(raw)) return raw;
  console.warn("untranslated error:", raw);
  return t("发生了意外错误");
}

// goWords tells Go's own words, which arrive in the page's language, from a
// library's English. In English the two look alike: everything is kept.
function goWords(text: string): boolean {
  if (i18n.locale === "en") return /\S/.test(text);
  return /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u.test(text);
}

// Error names seen from the real server.
const API_ERROR_NAMES: Record<string, string> = {
  file_duplicated_name: N_("已有同名的文件或文件夹"),
  file_space_not_enough: N_("云盘空间不足"),
  file_in_recycle_bin: N_("这一项已经在回收站里"),
};

/** apiErrorText says a PikPak API rejection in Chinese; the server's name stays as a code for support. */
function apiErrorText(status: number, name: string, description: string): string {
  const known = API_ERROR_NAMES[name];
  if (known) return t(known);
  // The server sometimes explains itself in Chinese already.
  if (/\p{Script=Han}/u.test(description)) return description;
  if (status === 404) return t("云端找不到这一项，可能已被移动或删除");
  if (status === 429) return t("请求太频繁，请稍后再试");
  if (status >= 500) return t("云端暂时出错，请稍后再试（{status}）", { status: String(status) });
  console.warn("untranslated API error:", status, name, description);
  return t("云端没有接受这次操作（{name}）", { name: name || String(status) });
}

/* ---------------- App Lock ---------------- */

// Go holds the lock (AppLockService): while it is up, every window's calls
// into Go wait for the owner, so a page here only shows the lock screen and
// asks Go to unlock. The system's own dialog does the asking; no password
// ever passes through a page.

/** Automatically Lock After Leaving App's ready-made choices, in minutes; Custom takes 1 to MAX_APP_LOCK_DELAY. */
export const APP_LOCK_PRESETS = [0, 5, 15, 30, 60];
export const MAX_APP_LOCK_DELAY = 24 * 60;

/** lockDelayLabel says a delay in minutes the way the menu does: Immediately, After 45 Minutes, After 1 Hour 30 Minutes. */
export function lockDelayLabel(minutes: number): string {
  if (minutes <= 0) return t("立即");
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  if (!h) return t("{m} 分钟后", { m });
  return m ? t("{h} 小时 {m} 分钟后", { h, m }) : t("{h} 小时后", { h });
}

export const appLock = reactive({
  state: null as AppLockState | null,
  /** What the last request that did not go through came to, in words; "" for nothing. */
  note: "",
});

const resettingAccounts = ref(false);
/** The lock screen is up in this window. */
export const appLocked = computed(() => resettingAccounts.value || !!appLock.state?.locked);
let lockListening = false;
let lockRevision = 0;

// A reset may have been initiated in a player/viewer which Go already closed.
// Never reveal a pre-reset document, even if storage or the initiating RPC fails.
function applyLockState(state: AppLockState) {
  const previous = appLock.state;
  if (resettingAccounts.value || (state.revision ?? 0) < (previous?.revision ?? 0) || (state.reset ?? 0) < (previous?.reset ?? 0)) return;
  if (previous && (state.reset ?? 0) !== (previous.reset ?? 0)) {
    void resetAccountWindow(state.enabled);
    return;
  }
  appLock.state = state;
  if (previous?.locked !== state.locked) appLock.note = "";
}

async function resetAccountWindow(partial: boolean) {
  if (resettingAccounts.value) return;
  resettingAccounts.value = true;
  document.documentElement.dataset.locked = "";
  if (inPlayerWindow || inViewerWindow) {
    await Window.Close().catch(() => undefined);
    return;
  }
  try {
    const remaining = partial ? await DriveService.Accounts() : [];
    const keep = new Set((remaining ?? []).map(a => a.id));
    let cleared = pruneAccountCaches(id => !keep.has(id));
    const prefix = roamingEditKey("");
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const key = localStorage.key(i);
      if (key?.startsWith(prefix) && !keep.has(key.slice(prefix.length)) && !preferences.removeItem(key)) cleared = false;
    }
    pruneSavedSearches(keep);
    if (!cleared) throw new Error("account storage unavailable");
  } catch (err) {
    console.warn("applock: local account cleanup failed", err);
    try { sessionStorage.setItem("pkp.cleanupFailed", "1"); } catch { /* storage unavailable */ }
  } finally {
    location.reload();
  }
}

function pruneAccountCaches(remove: (id: string) => boolean): boolean {
  for (const id of extensionConsents.keys()) if (remove(id)) extensionConsents.delete(id);
  for (const [key, task] of Object.entries(offlineLinkTasks)) {
    if (remove(task.account)) delete offlineLinkTasks[key];
  }
  const consents = saveExtensionConsents();
  return saveOfflineLinkTasks() && consents;
}

/** watchAppLock reads how the lock stands and follows it; every window but the menu bar panel calls it first. */
export async function watchAppLock(): Promise<void> {
  if (!lockListening) {
    lockListening = true;
    Events.On(AppLockStateEvent, ({ data }) => {
      lockRevision++;
      applyLockState(data);
    });
    // Under the lock screen nothing of the page is drawn, focused or read
    // out (style.css): the old page is replaced, not dimmed.
    watch(
      appLocked,
      (locked) => {
        if (locked) document.documentElement.dataset.locked = "";
        else delete document.documentElement.dataset.locked;
      },
      { immediate: true },
    );
  }
  const revision = ++lockRevision;
  try {
    const state = await AppLockService.State();
    if (revision === lockRevision) applyLockState(state);
  } catch (err) {
    console.warn("applock: state unread", err);
  }
}

/** What a request that had to prove the owner came to, for the line under its button. */
function lockNote(r: AppLockResult, locked: boolean): string {
  switch (r.result) {
    case "ok":
      return "";
    case "cancelled":
      return locked ? t("已取消验证，PKP 仍保持锁定") : t("已取消验证");
    case "busy":
      return t("系统身份验证已经打开，请在弹出的窗口里完成");
    case "wrong":
    case "cooldown":
      return r.message;
  }
  const reason = r.message || t("身份验证没有通过");
  return locked ? t("{reason}，PKP 仍保持锁定", { reason }) : reason;
}

/** lockCall runs one AppLockService request that may have to prove the owner; null when it threw (the note says why). */
async function lockCall(call: () => Promise<AppLockResult>): Promise<AppLockResult | null> {
  try {
    const r = await call();
    applyLockState(r.state);
    return r;
  } catch (err) {
    appLock.note = errorText(err);
    return null;
  }
}

/* ---------- Settings: the Independent Password sheet and the flows that need it ---------- */

export type LockSheetMode = "set" | "change" | "confirm";
type LockSheetInput = { current: string; next: string };

/** The Set/Change/Verify PKP Independent Password sheet (AppLockPasswordSheet). */
export const appLockSheet = reactive({
  mode: "" as "" | LockSheetMode,
  error: "",
  working: false,
  /** Change under System Authentication may also remove the backup password. */
  removable: false,
});
// What the sheet's answer goes on to do; not reactive (a function).
let sheetNext: ((input: LockSheetInput) => Promise<AppLockResult | null>) | null = null;

function openLockSheet(mode: LockSheetMode, next: (input: LockSheetInput) => Promise<AppLockResult | null>, removable = false) {
  sheetNext = next;
  Object.assign(appLockSheet, { mode, error: "", working: false, removable });
  // A password field is up: the window stays out of screenshots meanwhile.
  void AppLockService.ShieldEntry(true).catch(() => undefined);
}

export function closeLockSheet() {
  if (!appLockSheet.mode) return;
  sheetNext = null;
  appLockSheet.mode = "";
  void AppLockService.ShieldEntry(false).catch(() => undefined);
}

async function runLockSheet(step: () => Promise<AppLockResult | null>): Promise<void> {
  appLockSheet.working = true;
  appLockSheet.error = "";
  const r = await step();
  appLockSheet.working = false;
  if (!r) {
    appLockSheet.error = appLock.note;
    appLock.note = "";
    return;
  }
  if (r.result === "ok") closeLockSheet();
  // The sheet asks for the current password: a wrong one is just that.
  else appLockSheet.error = r.result === "wrong" ? t("当前密码不正确") : lockNote(r, false);
}

/** submitLockSheet hands the sheet's fields (already checked for nonempty input and repeat) to the flow that opened it. */
export function submitLockSheet(input: LockSheetInput): Promise<void> {
  const next = sheetNext;
  return next ? runLockSheet(() => next(input)) : Promise.resolve();
}

/** removeLockPassword is the sheet's Remove Password: the backup goes once its current password is proven. */
export function removeLockPassword(current: string): Promise<void> {
  return runLockSheet(() => lockCall(() => AppLockService.RemovePassword(current)));
}

/** Sets a new Independent Password, then goes on with it as the proof the next step needs. */
function thenWithNew(after: (password: string) => Promise<AppLockResult>) {
  return async ({ next }: LockSheetInput) => {
    const set = await lockCall(() => AppLockService.SetPassword("", next));
    if (!set || set.result !== "ok") return set;
    return lockCall(() => after(next));
  };
}

/** setAppLockEnabled is the App Lock switch: proven with the way in now — the system's dialog, or the Independent Password asked in the sheet. */
export async function setAppLockEnabled(on: boolean): Promise<void> {
  appLock.note = "";
  const s = appLock.state;
  if (!s) return;
  if (on && s.method === "password" && !s.hasPassword) {
    openLockSheet("set", thenWithNew((pw) => AppLockService.SetEnabled(true, pw)));
    return;
  }
  if (s.proveWith === "password") {
    openLockSheet("confirm", ({ current }) => lockCall(() => AppLockService.SetEnabled(on, current)));
    return;
  }
  const r = await lockCall(() => AppLockService.SetEnabled(on, ""));
  if (r) appLock.note = lockNote(r, false);
}

/** setAppLockMethod is Unlock Method. With the lock on, the Independent Password proves the switch to it, and the system's dialog the switch to System Authentication. */
export async function setAppLockMethod(method: "system" | "password"): Promise<void> {
  appLock.note = "";
  const s = appLock.state;
  if (!s || s.method === method) return;
  if (s.enabled && method === "password") {
    if (s.hasPassword) openLockSheet("confirm", ({ current }) => lockCall(() => AppLockService.SetMethod("password", current)));
    else openLockSheet("set", thenWithNew((pw) => AppLockService.SetMethod("password", pw)));
    return;
  }
  const r = await lockCall(() => AppLockService.SetMethod(method, ""));
  if (r) appLock.note = lockNote(r, false);
}

/** manageLockPassword is Set Password / Change Password. */
export function manageLockPassword(): void {
  appLock.note = "";
  const s = appLock.state;
  if (!s) return;
  if (s.hasPassword) {
    openLockSheet("change", ({ current, next }) => lockCall(() => AppLockService.SetPassword(current, next)), s.method === "system");
  } else {
    openLockSheet("set", ({ next }) => lockCall(() => AppLockService.SetPassword("", next)));
  }
}

/** setAppLockDelay saves Automatically Lock After Leaving App; false when Go refused it (the toast says why). */
export async function setAppLockDelay(minutes: number): Promise<boolean> {
  try {
    await AppLockService.SetDelay(minutes);
    applyLockState(await AppLockService.State());
    return true;
  } catch (err) {
    notify(t("无法保存自动锁定时间：{error}", { error: errorText(err) }), "error");
    return false;
  }
}

/** Lock PKP Now. */
export async function lockNow(): Promise<void> {
  try {
    await AppLockService.Lock();
  } catch (err) {
    appLock.note = errorText(err);
  }
}

/* ---------- the lock screen ---------- */

/** unlockApp asks the system (System Authentication). */
export async function unlockApp(): Promise<void> {
  appLock.note = "";
  const r = await lockCall(() => AppLockService.Unlock());
  if (r) appLock.note = lockNote(r, r.state.locked);
}

/** unlockWithPassword tries the Independent Password; the result says how many tries are left or how long to wait. */
export async function unlockWithPassword(password: string): Promise<AppLockResult | null> {
  appLock.note = "";
  return lockCall(() => AppLockService.UnlockWithPassword(password));
}

/** forgetAppLock is Forgot Password → Sign Out and Clear Local Data. The page starts afresh after: nothing of the old accounts stays in memory. */
export async function forgetAppLock(): Promise<string> {
  try {
    await AppLockService.ForgetAndSignOut();
  } catch (err) {
    return errorText(err);
  }
  await resetAccountWindow(false);
  return "";
}

// Keys never reach the page under the lock screen: shortcuts registered on
// the window (Space plays, ⌘K searches…) would act on it unseen. This runs
// before any of them, being registered as the store loads. Keys typed into
// the lock screen itself pass; LockScreen stops them from bubbling further.
if (typeof window !== "undefined" && !inMenuBarWindow && !inEdgeDockWindow) {
  const guard = (event: KeyboardEvent) => {
    if (!appLock.state?.locked) return;
    if (event.target instanceof Element && event.target.closest("[data-lock-screen]")) return;
    event.stopImmediatePropagation();
    event.preventDefault();
  };
  for (const type of ["keydown", "keyup", "keypress"] as const) window.addEventListener(type, guard, true);
}

/* ---------------- System Notifications (Settings · Notifications) ---------------- */

// Go decides and posts every notice (NotifyService): downloads, uploads and
// cloud adds that finish or fail, Organize and Delete runs that end, an account
// that has to sign in again. The page only shows and changes the settings.

export const systemNotices = reactive({
  state: null as NotifyState | null,
  saving: false,
  /** What the last test or permission request said, "" for nothing. */
  note: "",
});

export async function loadNotifySettings(): Promise<void> {
  try {
    systemNotices.state = await NotifyService.State();
  } catch (err) {
    systemNotices.note = errorText(err);
  }
}

async function noticeCall(call: () => Promise<NotifyState>, failed: string): Promise<void> {
  systemNotices.saving = true;
  systemNotices.note = "";
  try {
    systemNotices.state = await call();
  } catch (err) {
    notify(t("{what}：{error}", { what: failed, error: errorText(err) }), "error");
    await loadNotifySettings();
  } finally {
    systemNotices.saving = false;
  }
}

/** System Notifications on or off; on asks the system once for permission. */
export function setNotifyEnabled(on: boolean): Promise<void> {
  return noticeCall(() => NotifyService.SetEnabled(on), t("无法保存系统通知设置"));
}

/** Also Notify When PKP Is in the Foreground. */
export function setNotifyForeground(on: boolean): Promise<void> {
  return noticeCall(() => NotifyService.SetForeground(on), t("无法保存系统通知设置"));
}

/** Where the system's own settings let PKP notify, as the platform words it: a key, shown through t(). */
export const notifySettingsSteps = onWindows
  ? N_("请在 Windows 设置的「系统 › 通知」里找到 PKP，打开它的通知。")
  : onLinux
    ? N_("请在桌面环境的通知设置中允许 PKP；同时检查「请勿打扰」和通知服务是否运行。")
    : N_("请在系统设置的「通知」里找到 PKP，打开「允许通知」。");

/** Allow Notifications: asks the system again; macOS only asks the user the first time. */
export async function allowNotifications(): Promise<void> {
  await noticeCall(() => NotifyService.Allow(), t("无法请求通知权限"));
  if (systemNotices.state?.available && !systemNotices.state.allowed) {
    systemNotices.note = t("系统没有允许。{steps}", { steps: t(notifySettingsSteps) });
  }
}

/** Send Test Notification. */
export async function sendTestNotice(): Promise<void> {
  systemNotices.note = "";
  try {
    await NotifyService.SendTest();
    systemNotices.note = onWindows
      ? t("已发送。如未显示，请在 Windows 设置中检查 PKP 通知与「请勿打扰」。")
      : onLinux
        ? t("已发送。如未显示，请检查桌面通知设置、「请勿打扰」和通知服务。")
        : t("已发送。如未显示，请在系统设置中检查 PKP 通知样式与专注模式。");
  } catch (err) {
    systemNotices.note = errorText(err);
  }
  await loadNotifySettings();
}

/** Opens the system's notification settings. */
export function openNotifySettings(): void {
  void NotifyService.OpenSystemSettings().catch((err: unknown) =>
    notify(t("无法打开{app}：{error}", { app: settingsAppName, error: errorText(err) }), "error"),
  );
}

/* ---------------- Anonymous Usage Statistics (Settings · Privacy and Security) ---------------- */

/** Record foreground presence once per local day, including in separate playback/viewer windows. */
export function useTelemetryActivity(): void {
  let day = "";
  let pending = false;
  let timer: number | undefined;
  async function record() {
    if (pending || appLocked.value || document.visibilityState !== "visible" || !document.hasFocus()) return;
    const today = new Date().toDateString();
    if (day === today) return;
    pending = true;
    try {
      await TelemetryService.RecordActivity();
      day = today;
    } catch {
      // Statistics must never interrupt app use; the next foreground check can retry.
    } finally {
      pending = false;
    }
  }
  // Keep checking the local day across clock/time-zone changes, but only
  // while this window could actually count as foreground activity.
  function suspend() {
    window.clearInterval(timer);
    timer = undefined;
  }
  function foreground() {
    if (appLocked.value || document.visibilityState !== "visible" || !document.hasFocus()) return suspend();
    timer ??= window.setInterval(record, 60_000);
    void record();
  }
  watch(appLocked, foreground);
  onMounted(() => {
    window.addEventListener("focus", foreground);
    window.addEventListener("blur", suspend);
    document.addEventListener("visibilitychange", foreground);
    foreground();
  });
  onBeforeUnmount(() => {
    window.removeEventListener("focus", foreground);
    window.removeEventListener("blur", suspend);
    document.removeEventListener("visibilitychange", foreground);
    suspend();
  });
}

export const telemetry = reactive({
  state: null as TelemetryState | null,
  saving: false,
  error: "",
});

let telemetryRevision = 0;

export async function loadTelemetry(): Promise<void> {
  const revision = ++telemetryRevision;
  try {
    const state = await TelemetryService.State();
    if (revision === telemetryRevision && !telemetry.saving) telemetry.state = state;
  } catch {
    // Keep a known choice visible if refreshing the state fails.
  }
}

/** Persist the switch; turning off also forgets this installation's ID and pending days. */
export function setTelemetryEnabled(on: boolean): Promise<void> {
  return saveTelemetryState(() => TelemetryService.SetEnabled(on));
}

/** Dismiss the notice without enabling statistics or changing an existing opt-out. */
export function acknowledgeTelemetryNotice(): Promise<void> {
  return saveTelemetryState(() => TelemetryService.AcknowledgeNotice());
}

async function saveTelemetryState(change: () => Promise<TelemetryState>): Promise<void> {
  if (telemetry.saving) return;
  telemetryRevision++;
  telemetry.saving = true;
  telemetry.error = "";
  try {
    telemetry.state = await change();
  } catch (err) {
    telemetry.error = t("{what}：{error}", { what: t("无法保存使用统计设置"), error: errorText(err) });
    notify(telemetry.error, "error");
    try {
      telemetry.state = await TelemetryService.State();
    } catch {
      // Keep the last known choice if recovery fails.
    }
  } finally {
    telemetryRevision++;
    telemetry.saving = false;
  }
}

/* ---------------- accounts ---------------- */

/** The account on screen, "" when this computer has none. */
export const currentId = computed(() => drive.status?.accountId ?? "");
export const currentAccount = computed(() => accounts.list.find((a) => a.id === currentId.value) ?? null);

export function accountById(id: string): Account | null {
  return accounts.list.find((a) => a.id === id) ?? null;
}

/** accountName is accountLabel by id; "Original Account" for one no longer here. */
export function accountName(id: string): string {
  return accountLabel(accountById(id)) || t("原账号");
}

export async function refreshStatus() {
  const status = await DriveService.Status();
  accounts.signInEpoch = Math.max(accounts.signInEpoch, status.signInEpoch ?? 0);
  drive.status = status;
  return status;
}

// The avatar comes from a separate call: Status() is offline. The picture
// the account list kept stands in until it answers.
watch(
  () => (workspaceActive.value && drive.status?.configured ? drive.status.accountId : ""),
  async (id) => {
    drive.avatar = currentAccount.value?.avatar ?? "";
    if (!id) return;
    const profile = await DriveService.Profile().catch(() => null);
    if (profile && drive.status?.accountId === id) drive.avatar = profile.picture;
  },
  { immediate: true },
);

// Every change of what the screen shows — another account, or the one on
// screen signed out — moves this on. An answer to a request made before it
// is for a screen that is gone and is dropped: a late answer never
// lands on the account now shown.
let epoch = 0;

/** accountKey names the screen a request was made for. */
export function accountKey(): string {
  return `${currentId.value}#${epoch}`;
}

// A switch or sign-in refreshes the list itself. Replay a coalesced event
// only when it didn't (e.g. a refused sign-in or an unrelated late change).
let ownActions = 0;
let accountVersion = 0;
let appliedAccountVersion = 0;
async function own<T>(fn: () => Promise<T>): Promise<T> {
  ownActions += 1;
  try {
    return await fn();
  } finally {
    ownActions -= 1;
    if (!ownActions && appliedAccountVersion !== accountVersion) await loadAccounts();
  }
}

/**
 * loadAccounts reads the account list and the account on screen, and acts
 * on what changed behind the page's back: the account on screen whose
 * session ended loses what it showed and asks for its password in place
 * and a video whose account was signed out or removed stops.
 * A read that a switch overtook is dropped: it would put the account it
 * was answered for back on screen, and the switch reads again anyway.
 */
let enteringAccount = 0;

export async function loadAccounts() {
  const version = accountVersion;
  const seen = epoch;
  const [list, status] = await Promise.all([DriveService.Accounts(), DriveService.Status()]).catch(() => [null, null]);
  if (!list || !status || seen !== epoch || version !== accountVersion) return;
  accounts.signInEpoch = Math.max(accounts.signInEpoch, status.signInEpoch ?? 0);
  const before = accounts.list;
  accounts.list = list;
  for (const id of Object.keys(transfers.cloud)) {
    const account = accountById(id);
    if (!account || account.needsPassword) stopCloudReads(id, !account);
  }
  for (const id of Object.keys(accountLicenses)) {
    if (!list.some((a) => a.id === id && !a.needsPassword)) delete accountLicenses[id];
  }
  for (const id of Object.keys(identityChecks)) {
    if (!canRecheckIdentity(accountById(id))) delete identityChecks[id];
  }
  let scopeReset = false;
  if (list.length <= 1 && ui.scope === "accounts") {
    ui.scope = "folder";
    scopeReset = true;
  }
  // An account removed and added again in this run is back.
  for (const a of list) removedAccounts.delete(a.id);
  if (workspaceActive.value && scopeReset && !enteringAccount && status.configured && status.accountId === currentId.value && ui.view === "all") {
    void reload(true);
  }
  if (!inPlayerWindow && !inMenuBarWindow && !inEdgeDockWindow) {
    for (const a of list) if (a.id !== status.accountId) void loadInbox(a.id);
  }
  if (shortcutReview.value) {
    const owner = accountById(shortcutReview.value.account);
    if (!owner) shortcutReview.value.resolve(false);
    else if (owner.needsPassword) shortcutReview.value.resolve("signin");
  }
  if (player.owner && player.presentation !== "off") {
    const owner = list.find((a) => a.id === player.owner);
    if (!owner || owner.needsPassword) void ownerLost(before.find((a) => a.id === player.owner) ?? null, !owner);
  }
  const was = drive.status;
  // A successful receipt already installed its own status. A different
  // session (especially an expiry) must be replayed after the mutation.
  if (accounts.switching) return;
  if (ownActions) {
    if (was && status.accountId === was.accountId && status.configured === was.configured &&
        status.needsPassword === was.needsPassword) appliedAccountVersion = version;
    return;
  }
  appliedAccountVersion = version;
  if (status.accountId !== (was?.accountId ?? "")) {
    // Moved from elsewhere: show where the backend is.
    leaveScreen();
    await enterAccount(status, {});
    return;
  }
  drive.status = status;
  if (was?.configured && !status.configured && status.needsPassword) {
    // Keep where it was browsing for when it is signed back in.
    places.set(status.accountId, snapshotPlace());
    clearSession();
    notify(t("「{name}」的登录已失效，请重新登录", { name: accountName(status.accountId) }), "error");
  }
}

/**
 * sessionLost tells, after a failed call, whether the failure was the
 * session of the account on screen ending; loadAccounts then shows it.
 */
async function sessionLost(): Promise<boolean> {
  const was = drive.status;
  const status = await DriveService.Status().catch(() => null);
  if (!status || !was || status.accountId !== was.accountId || status.configured || !status.needsPassword) return false;
  await loadAccounts();
  return true;
}

/** ownerLost stops a video whose account was signed out or removed. */
async function ownerLost(owner: Account | null, removed: boolean) {
  if (!player.owner || player.presentation === "off") return;
  player.owner = "";
  const name = accountLabel(owner) || t("原账号");
  await stopPlayback();
  notify(
    removed
      ? t("已退出「{name}」，该账号的视频播放已停止", { name })
      : t("「{name}」的登录已失效，播放已停止；重新登录后可从「继续播放」恢复", { name }),
    "error",
  );
}

/* ---------- where each account was browsing ---------- */

/** The file page's place in its list: the card at the top and how far down it sat. */
export interface FilesAnchor {
  id: string;
  offset: number;
  top: number;
}

/** FilesView answers for the list's scroll: what it shows now, and putting a place back. */
export const filesPlace = {
  save: (): FilesAnchor | null => null,
  restore: (_anchor: FilesAnchor | null): void => {},
  /** Scrolls the entry's card or row into view, once drawn. */
  reveal: (_id: string): void => {},
};

interface Place {
  view: LibraryView;
  trail: Crumb[];
  query: string;
  category: CategoryFilter;
  scope: FilesScope;
  anchor: FilesAnchor | null;
}

const places = new Map<string, Place>();
const fileTrails = new Map<string, Crumb[]>();
let pendingAnchor: FilesAnchor | null = null;
// Set while a place is put back: the view's own watchers would reload it
// a second time.
let restoring = false;
// Where each Browse Scope was scrolled to when the user left it: going back
// shows the same folder at the same place.
const scopeAnchors: Record<FilesScope, FilesAnchor | null> = { folder: null, drive: null, accounts: null };

function snapshotPlace(): Place {
  return {
    view: ui.view,
    trail: drive.trail.map((c) => ({ ...c })),
    query: ui.query,
    category: ui.category,
    scope: ui.scope,
    anchor: filesPlace.save(),
  };
}

function restorePlace(id: string, fresh: boolean) {
  const place = fresh ? undefined : places.get(id);
  restoring = true;
  ui.view = place?.view ?? "all";
  drive.trail = place?.trail ?? [];
  ui.query = place?.query ?? "";
  ui.category = place?.category ?? "all";
  ui.scope = place?.scope ?? "folder";
  if (accounts.list.length <= 1 && ui.scope === "accounts") ui.scope = "folder";
  scopeAnchors.folder = scopeAnchors.drive = scopeAnchors.accounts = null;
  ui.route = "files";
  pendingAnchor = place?.anchor ?? null;
  void nextTick(() => (restoring = false));
}

/* ---------- switching ---------- */

type MenuDelivery = Pick<MenuBarOpen, "id" | "viewer">;

// Switches reach the backend one after another, in the order asked, so the
// last one asked is also the one on screen there.
let switchChain: Promise<unknown> | undefined;
let switchSerial = 0;

// Serialize native mutations, not the potentially slow file and quota reads.
function orderedSwitch<T>(change: () => Promise<T>): Promise<T> {
  const call = switchChain ? switchChain.then(change) : change();
  const tail = call.then(done, done);
  switchChain = tail;
  function done() { if (switchChain === tail) switchChain = undefined; }
  return call;
}

/**
 * leaveScreen keeps where the account on screen was browsing, while it
 * shows anything, and drops all it showed.
 */
function leaveScreen() {
  rememberPlace();
  clearSession();
}

function rememberPlace() {
  const from = currentId.value;
  if (from && drive.status?.configured && !accounts.switching) places.set(from, snapshotPlace());
}

/**
 * enterAccount shows the account status names: where it was browsing, or
 * its root when `fresh` or new to this run, then its data.
 */
async function enterAccount(status: DriveStatus, opts: { fresh?: boolean; message?: string; tone?: "info" | "success" | "error"; viewer?: boolean }) {
  enteringAccount += 1;
  try {
    drive.status = status;
    accounts.switching = "";
    restorePlace(status.accountId, !!opts.fresh);
    const screen = epoch;
    await loadAccounts();
    if (screen !== epoch || accounts.switching) return;
    if (opts.message) notify(opts.message, opts.tone ?? "success");
    if (status.configured && workspaceActive.value) {
      // The viewer brings its own file and siblings. Don't hold its acknowledgement
      // behind the file browser's network requests.
      const loaded = loadAccountData();
      if (!opts.viewer) await loaded;
    }
  } finally {
    enteringAccount -= 1;
  }
}

/** loadAccountData fills the screen of the account on screen. */
async function loadAccountData() {
  const screen = epoch;
  const anchor = pendingAnchor;
  pendingAnchor = null;
  void loadIncompleteTasks();
  void loadPlays();
  await Promise.all([reload(true), loadQuota(), loadIndexProgress()]);
  if (screen !== epoch || accounts.switching) return;
  if (ui.view === "recent" && ui.route === "files" && indexReady.value) await refreshRecentPage();
  await nextTick();
  if (screen === epoch && !accounts.switching) filesPlace.restore(anchor);
}

/**
 * switchAccount puts another account on screen. What the leaving account
 * has not submitted is settled first — stay, or discard it — and a video of
 * it is paused with its position kept unless Keep Playing When Switching Accounts is on. The
 * page then drops what it showed and shows the other account's own place.
 * Of several quick switches only the last lands: the others' answers are
 * dropped. Nothing of the leaving account's uploads or index stops.
 */
export async function switchAccount(id: string, delivery?: MenuDelivery): Promise<boolean> {
  ui.accountsOpen = false;
  if (!id || id === (accounts.switching || currentId.value)) return true;
  externalAccountChanges++;
  try {
    const screen = epoch;
    if (!(await leaveUnsubmitted(id, delivery))) return false;
    if (delivery && (screen !== epoch || menuBlocked.value)) return false;
    return await own(async () => {
      if (!delivery?.viewer || !savedHistoryDirty.value) rememberPlace();
      const localEdits = playbackRoaming.get(currentId.value)?.flush?.();
      accounts.switching = id;
      const serial = ++switchSerial;
      // Go checks a viewer delivery under the same lock as withdrawal. Keep
      // the old page, its drafts and playback intact until the switch commits.
      let status: DriveStatus | null;
      try {
        status = await orderedSwitch(async () => {
          if (localEdits) await localEdits;
          return delivery?.viewer ? MenuBarService.SwitchViewerAccount(delivery.id) : DriveService.SwitchAccount(id);
        });
      } catch (err) {
        if (serial !== switchSerial) return false;
        const back = await DriveService.Status().catch(() => null);
        if (serial !== switchSerial) return false;
        if (back && back.accountId !== currentId.value) {
          await settlePlayback(back.accountId);
          if (serial !== switchSerial) return false;
          clearSession();
          await enterAccount(back, {});
        } else {
          accounts.switching = "";
        }
        notify(t("无法切换到「{name}」：{error}", { name: accountName(id), error: errorText(err) }), "error");
        return false;
      }
      if (serial !== switchSerial) return false;
      if (!status) { accounts.switching = ""; return false; }
      if (delivery?.viewer && savedHistoryDirty.value && savedHistory.baseline) {
        const { query, category } = savedHistory.baseline;
        places.set(currentId.value, { ...snapshotPlace(), query, category });
      }
      const paused = await settlePlayback(id);
      if (serial !== switchSerial) return false;
      cloudAdd.draft = "";
      clearTorrent();
      clearSession();
      const name = accountLabel(accountById(status.accountId));
      const switched = status.needsPassword ? t("已切换到「{name}」 · 需要重新登录", { name }) : t("已切换到「{name}」", { name });
      const message = [switched, paused].filter(Boolean).join(" · ");
      await enterAccount(status, { message, tone: status.needsPassword ? "info" : "success", viewer: !!delivery?.viewer });
      return serial === switchSerial;
    });
  } finally {
    externalAccountChanges--;
    if (!externalAccountChanges) void stageExternalOpen();
  }
}

/* ---------- unsubmitted sheets ---------- */

/**
 * The cloud-add sheet: the link draft, and the torrent picked on the
 * Torrent tab with the files chosen from it. The draft survives closing the
 * sheet, so losing a pasted batch to a stray click is not possible; the
 * torrent survives with it for the same reason.
 */
export const cloudAdd = reactive({
  draft: "",
  tab: "link" as "link" | "torrent",
  torrent: null as TorrentMeta | null,
  // The indices of cloudAdd.torrent.files to fetch; a fresh torrent starts
  // with all of them.
  picked: new Set<number>(),
  reading: false,
  submitting: false,
  // Save to: the folder the tasks land in, [] for the server's own download
  // folder (drive.CreateOfflineTask without a parent). The sheet fills it
  // with the page's folder when it opens with nothing pending.
  dest: [] as Crumb[],
});

export function openCloudAddLink(url: string): void {
  const trimmed = url.trim();
  if (!trimmed) return;
  cloudAdd.tab = "link";
  if (!cloudAdd.draft.trim()) {
    cloudAdd.draft = trimmed;
  } else if (!cloudAdd.draft.includes(trimmed)) {
    cloudAdd.draft = `${cloudAdd.draft.trimEnd()}\n${trimmed}`;
  }
  if (currentFolderId.value && !cloudAdd.dest.length) {
    cloudAdd.dest = drive.trail.map((c) => ({ ...c }));
  }
  ui.cloudAddOpen = true;
}

// OS launches can arrive before login, unlock or the webview's subscriptions.
// Go retains them until this window has staged each one for confirmation.
// Cancel pauses automatic staging until a reopen or a new external request.
export const externalOpen = reactive({ pending: [] as ExternalOpen[], paused: false });
let externalListening = false;
let externalRead = 0;
let externalStaging = false;
let externalRetired = false;
let externalLock = 0;
// A hidden coordinator can see a mixed queue, not stage its workspace drafts.
let externalWorkspace = false;
// Includes the discard confirmation, before accounts.switching is set.
let externalAccountChanges = 0;
let clipboardShareRead = 0;
let clipboardShareSeen = "";
let clipboardShareOpened = "";

function canCheckClipboardShare(): boolean {
  return !externalRetired && workspaceRendered.value && document.visibilityState === "visible" && document.hasFocus() &&
    canOpenExternal() && !!currentAccount.value && !externalStaging && !externalOpen.pending.length &&
    !cloudAdd.reading && !cloudAdd.submitting && !ui.cloudAddOpen &&
    !shareImport.open && !shareImportBusy() && !document.querySelector(".scrim");
}

/** Sample on activation, not in the background; stale reads must not open a sheet. */
async function checkClipboardShare(): Promise<void> {
  const serial = ++clipboardShareRead;
  if (!canCheckClipboardShare()) return;
  const account = currentId.value, seen = epoch;
  try {
    const value = await ExternalOpenService.ClipboardShare();
    if (serial !== clipboardShareRead || account !== currentId.value || seen !== epoch || !canCheckClipboardShare()) return;
    const link = shareLink(value);
    if (!link) return;
    const handled = link.url === clipboardShareSeen || link.url === clipboardShareOpened;
    clipboardShareSeen = link.url;
    if (!handled) openPikPakShare(link.url);
  } catch {
    // Clipboard failures are optional intake, never a notification or a retry loop.
  }
}

function canOpenExternal(): boolean {
  return !!drive.status?.configured && !accounts.switching && !accounts.dialog && !externalAccountChanges && !appLocked.value;
}

/** Share intake never replaces another unconfirmed share or submits offline tasks. */
export function openPikPakShare(value: string): boolean {
  const link = shareLink(value);
  if (!link || !canOpenExternal() || !currentAccount.value || cloudAdd.submitting || cloudAdd.reading || shareImportBusy()) return false;
  if (shareImport.url && shareImport.url !== link.url) {
    shareImport.open = true;
    notify(t("请先处理当前分享，再打开另一个分享"), "info");
    return false;
  }
  ++clipboardShareRead;
  clipboardShareOpened = link.url;
  if (ui.route === "player") collapsePlayer();
  ui.cloudAddOpen = false;
  if (shareImport.url === link.url) shareImport.open = true;
  else void openShareImport(link.url);
  return true;
}

// An unfamiliar location needs an explicit decision, not a modal account switch.
type ShortcutDecision = boolean | "remember" | "signin";
export const shortcutReview = ref<{ account: string; name: string; path: string; canRemember: boolean; resolve: (open: ShortcutDecision) => void } | null>(null);

function raiseMain() {
  void MenuBarService.Open("app", "", "").catch(() => undefined);
}

function shortcutTrack(account: string, entry: Entry) {
  const path = `${accountName(account)} · ${t("快捷方式")}`;
  return { ...entry, account, path, shortcut: true };
}

async function openShortcutEntry(id: number, account: string, entry: Entry): Promise<OpenOutcome> {
  if (menuBlocked.value) return "cancelled";
  const owner = accountById(account);
  if (!owner || owner.needsPassword) throw new Error(t("需要重新登录"));
  if (entry.playable) {
    const item = shortcutTrack(account, entry);
    return requestPlay(account, entry.id, request => openTrack(item, request, undefined, undefined, id));
  }
  const source = entry.folder ? accountName(account) : `${accountName(account)} · ${t("快捷方式")}`;
  return await ExternalOpenService.OpenViewer(mainPage, id, source) ? "opened" : "cancelled";
}

// Restore the coordinator, never the file or a closed window.
function adoptShortcut(item: ExternalOpen): OpenOutcome {
  const playback = item.playback;
  if (!playback) return "opened";
  const { account, entry, windowId, playId } = playback;
  const owner = accountById(account);
  if (windowId <= lastClosedWindow || player.state.playId > playId || !owner || owner.needsPassword) return "cancelled";
  if (playerWindowID === windowId && player.owner === account && nowPlaying.value?.id === entry.id) return "opened";
  const track = shortcutTrack(account, entry);
  const playlist = markRaw([track]);
  cancelShortcutRead();
  temporaryWindow = undefined;
  playerWindowID = windowId;
  Object.assign(player, { presentation: "window", playlist, owner: account, index: 0, source: track.path, stopOnClose: true });
  void loadShortcutPlaylist(account, entry, playlist);
  return "opened";
}

function shortcutError(message: string) {
  raiseMain();
  if (ui.route === "player") collapsePlayer();
  notify(message, "error");
}

async function deliverShortcut(item: ExternalOpen): Promise<OpenOutcome | "retry"> {
  if (item.delivered) return adoptShortcut(item);
  const lock = externalLock;
  const interrupted = () => externalRetired || lock !== externalLock || appLocked.value;
  try {
    let target = await ExternalOpenService.ResolveOpen(mainPage, item.id, "");
    if (!target || interrupted()) return "retry";
    const account = target.account;
    let restored = false;
    let reviewed: Entry | undefined;
    while (!target.entry.id || target.confirm) {
      if (menuBlocked.value || externalAccountChanges) return "retry";
      raiseMain();
      let decision: ShortcutDecision = "signin";
      if (target.entry.id) {
        reviewed = target.entry;
        const { name } = reviewed, canRemember = !!target.remember;
        decision = await new Promise<ShortcutDecision>((resolve) => {
          const path = item.value.startsWith("--pkp-shortcut=") ? t("未知来源") : item.value;
          shortcutReview.value = { account, name, path, canRemember, resolve };
        });
        shortcutReview.value = null;
        if (interrupted()) return "retry";
        if (!decision) return "cancelled";
        if (menuBlocked.value || externalAccountChanges) return "retry";
      }
      if (decision === "signin") {
        if (restored || !accountById(account)) throw new Error(t("需要重新登录"));
        const signedIn = await new Promise<boolean>((shortcut) => { accounts.dialog = { kind: "signin", account, shortcut }; });
        if (interrupted()) return "retry";
        if (!signedIn) return "cancelled";
        restored = true;
      }
      // A login restores the owner, never the previous approval. Resolve again before opening.
      target = await ExternalOpenService.ResolveOpen(mainPage, item.id, decision === "remember" ? target.remember ?? "" : "");
      if (!target || interrupted()) return "retry";
      if (target.account !== account || (reviewed && target.entry.id && (target.entry.id !== reviewed.id || target.entry.name !== reviewed.name))) {
        throw new Error(t("快捷方式目标已变化，请重新打开"));
      }
      if (decision !== "signin" && target.entry.id) break;
    }
    if (menuBlocked.value || externalAccountChanges) return "retry";
    const result = await openShortcutEntry(item.id, account, target.entry);
    if (interrupted()) return "retry";
    if (result === "failed") shortcutError(ui.message || t("无法播放"));
    return result;
  } catch (err) {
    if (interrupted()) return "retry";
    shortcutError(t("无法读取外部打开请求：{error}", { error: errorText(err) }));
    return "failed";
  }
}

async function refreshExternalOpen(resume = true): Promise<void> {
  if (externalRetired) return;
  if (resume) externalOpen.paused = false;
  const serial = ++externalRead;
  try {
    const rendered = workspaceRendered.value;
    const pending = await ExternalOpenService.Pending(mainPage);
    if (serial !== externalRead) return;
    externalWorkspace = rendered && !!pending;
    externalOpen.pending = pending ?? [];
    if (!pending || appLocked.value) return;
    const needsMain = shortcutReview.value || accounts.dialog || savedHistory.dialog || (resumePrompt.value && !resumePromptInPlayer.value);
    if (pending.length && (ui.bootError || (resume && needsMain))) raiseMain();
    if (externalWorkspace && !externalOpen.paused && canOpenExternal() && pending.some((p) => p.kind !== "shortcut")) {
      if (ui.route === "player") collapsePlayer();
      if (externalOpen.pending.some((p) => p.kind === "magnet" || p.kind === "torrent") && !shareImport.open) ui.cloudAddOpen = true;
      else if (shareImport.url) shareImport.open = true;
    }
    await stageExternalOpen();
    void checkClipboardShare();
  } catch (err) {
    if (serial === externalRead) notify(t("无法读取外部打开请求：{error}", { error: errorText(err) }), "error");
  }
}

function externalAlreadyStaged(item: ExternalOpen): boolean {
  if (item.kind === "activate") return pendingLicenseCode.value === item.value;
  if (item.kind === "share") return shareImport.url === item.value;
  if (item.kind === "magnet") return cloudAdd.draft.split("\n").some((line) => line.trim() === item.value);
  return item.kind === "torrent" && cloudAdd.torrent?.path === item.value;
}

async function stageExternalOpen(): Promise<void> {
  if (externalRetired || externalStaging || menuBlocked.value || externalAccountChanges || resumePrompt.value) return;
  // A shortcut uses its own account, even if the browser account has expired.
  const canStage = externalWorkspace && workspaceRendered.value && !externalOpen.paused && canOpenExternal() && !cloudAdd.submitting && !cloudAdd.reading && !shareImportBusy();
  const item = externalOpen.pending.find((p) => {
    if (p.kind === "shortcut") return !!currentAccount.value;
    if (!canStage) return false;
    if (p.kind === "activate") return !drive.status?.licenseConfigured || (!!currentId.value && (!pendingLicenseCode.value || externalAlreadyStaged(p)));
    if (p.kind === "share") return externalAlreadyStaged(p) || !shareImport.url;
    if (shareImport.open) return false;
    if (externalAlreadyStaged(p)) return true;
    return p.kind === "magnet" ? !cloudAdd.draft.trim() : p.kind === "torrent" && !cloudAdd.torrent;
  });
  if (!item) return;
  externalStaging = true;
  const account = accountKey(), lock = externalLock;
  let handled = false;
  let interrupted = false;
  try {
    let contentOpened = false;
    if (item.kind === "shortcut") {
      const result = await deliverShortcut(item);
      if (result === "retry") { interrupted = true; return; }
      contentOpened = result === "opened" && !item.windowId && !menuBlocked.value && !unsubmitted() &&
        (player.presentation === "off" || player.presentation === "window");
    } else if (item.kind === "activate") {
      if (drive.status?.licenseConfigured) {
        pendingLicenseCode.value = item.value;
        if (ui.route === "player") collapsePlayer();
        ui.route = "settings";
        settingsFocus.tab = "accounts";
        if (currentId.value) void checkLicense(currentId.value);
      }
    } else if (item.kind === "share") {
      if (!openPikPakShare(item.value) || !externalAlreadyStaged(item)) return;
    } else {
      if (!cloudAdd.draft.trim() && !cloudAdd.torrent) {
        cloudAdd.dest = currentFolderId.value ? drive.trail.map((c) => ({ ...c })) : [];
      }
      if (ui.route === "player") collapsePlayer();
      ui.cloudAddOpen = true;
    }
    if (item.kind === "magnet") {
      cloudAdd.tab = "link";
      if (!cloudAdd.draft.trim()) cloudAdd.draft = item.value;
    } else if (item.kind === "torrent") {
      cloudAdd.tab = "torrent";
      if (!externalAlreadyStaged(item)) {
        cloudAdd.reading = true;
        try {
          if (!(await loadCloudTorrent(item.value))) {
            interrupted = true;
            return;
          }
        } finally {
          cloudAdd.reading = false;
        }
      }
    }
    // An unreadable torrent was reported by run(); it must not block the
    // remaining opens. A changed account, by contrast, keeps the request.
    await nextTick();
    if (externalRetired || appLocked.value) return;
    if (lock !== externalLock || (item.kind !== "shortcut" && (!externalWorkspace || !workspaceRendered.value || account !== accountKey() || !canOpenExternal()))) {
      interrupted = true;
      return;
    }
    if (!(await ExternalOpenService.Ack(mainPage, item.id, contentOpened))) {
      interrupted = true;
      return;
    }
    ++externalRead;
    externalOpen.pending = externalOpen.pending.filter((p) => p.id !== item.id);
    handled = true;
  } catch (err) {
    notify(t("无法读取外部打开请求：{error}", { error: errorText(err) }), "error");
  } finally {
    externalStaging = false;
    // The reading watcher may already have run while staging was locked.
    if (interrupted && !appLocked.value && !menuBlocked.value && !externalAccountChanges) void refreshExternalOpen(false);
  }
  if (handled) await refreshExternalOpen(false);
}

/** Only the main window consumes OS requests; other windows leave them in Go. */
export async function watchExternalOpen(): Promise<void> {
  if (inPlayerWindow || inMenuBarWindow || inEdgeDockWindow || inViewerWindow) return;
  if (!externalListening) {
    externalListening = true;
    window.addEventListener("pagehide", () => {
      externalRetired = true;
      ++externalRead;
      ++clipboardShareRead;
    });
    watch(workspaceRendered, rendered => {
      externalWorkspace = false;
      if (rendered) void refreshExternalOpen(false);
    }, { flush: "sync" });
    watch(appLocked, locked => {
      if (!locked) return;
      ++externalLock;
      ++externalRead;
      externalWorkspace = false;
      externalOpen.pending = [];
    }, { flush: "sync" });
    Events.On("external:open", () => {
      ++clipboardShareRead;
      void refreshExternalOpen();
    });
    const foreground = () => {
      ++clipboardShareRead;
      if (document.visibilityState === "visible" && document.hasFocus()) void refreshExternalOpen(false);
    };
    window.addEventListener("focus", foreground);
    window.addEventListener("blur", () => { ++clipboardShareRead; });
    document.addEventListener("visibilitychange", foreground);
    document.addEventListener("paste", (event) => {
      const target = event.target as HTMLElement | null;
      if (target?.closest("input, textarea, select, [contenteditable]:not([contenteditable=false])") || document.querySelector(".scrim")) return;
      const value = event.clipboardData?.getData("text/plain") ?? "";
      if (shareLink(value) && openPikPakShare(value)) event.preventDefault();
    });
    watch(
      [menuBlocked, resumePrompt],
      ([blocked, prompt]) => {
        if (!blocked && !prompt && externalOpen.pending.length) void stageExternalOpen();
      },
    );
    watch(
      [() => drive.status?.configured, () => drive.status?.accountId, () => accounts.switching, appLocked],
      () => {
        if (canOpenExternal()) void refreshExternalOpen();
        else ++clipboardShareRead;
      },
    );
    // Status can arrive before Accounts on cold start; keep shares queued
    // until their receiving account can be selected, without resuming a cancel.
    watch(currentAccount, () => void refreshExternalOpen(false));
    watch(
      () => ui.cloudAddOpen,
      (open) => {
        if (!open) return;
        externalOpen.paused = false;
        void stageExternalOpen();
      },
    );
    watch(
      [() => cloudAdd.draft, () => cloudAdd.torrent, () => cloudAdd.reading, () => cloudAdd.submitting, () => shareImport.url, () => shareImport.open, shareImportBusy, pendingLicenseCode],
      () => void stageExternalOpen(),
    );
  }
  await refreshExternalOpen();
}

/** What the account on screen has started and not submitted, "" for nothing. */
function unsubmitted(skipSearch = false): string {
  if (!skipSearch && savedHistoryDirty.value) return t("当前搜索尚有未保存的更改");
  if (syncDraft.pending) return t("尚未确认的文件夹同步");
  const incomingShare = shareImportPending();
  if (incomingShare) return incomingShare;
  if (cloudAdd.draft.trim()) return t("云添加的链接");
  if (cloudAdd.torrent) return t("云添加的种子");
  if (shares.targets.length && !shares.created) return t("创建中的分享");
  if (ui.newFolderOpen) return t("新建文件夹");
  const ai = assistantPending();
  if (ai) return ai;
  if (cleanupPending()) return t("清理页改过的勾选");
  return "";
}

/**
 * ask shows one of the account questions and resolves with the answer;
 * closing it is No. (The executor form: the project's TypeScript 4.9 has no
 * typings for Promise.withResolvers, and macOS 12's WebKit may lack it.)
 */
type Question =
  | { kind: "leave"; target: string; what: string; delivery?: number }
  | { kind: "replace"; owner: string; target: string };
function ask(question: Question): Promise<boolean> {
  return new Promise((resolve) => {
    const answer = (go: boolean) => {
      const d = accounts.dialog;
      if (d && "resolve" in d && d.resolve === answer) accounts.dialog = null;
      resolve(go);
    };
    accounts.dialog = { ...question, resolve: answer };
  });
}

/**
 * leaveUnsubmitted asks, when the account on screen has something not yet
 * submitted, whether to stay or to discard it: it is never carried over and
 * done in another account. target is the account asked for, "" a new one.
 */
async function leaveUnsubmitted(target: string, open?: MenuDelivery): Promise<boolean> {
  const delivery = open?.id;
  if (!(await waitSavedHistoryLeave(delivery, !!open?.viewer))) return false;
  if (delivery && menuBlocked.value) return false;
  if (syncDraft.busy) {
    notify(t("正在保存同步设置，请稍候再切换账号"), "info");
    return false;
  }
  if (shareImportBusy()) {
    notify(t("正在提交分享转存，请稍后再切换账号"), "info");
    return false;
  }
  const what = unsubmitted(!!open?.viewer);
  if (!what) return true;
  if (!(await ask({ kind: "leave", target, what, delivery }))) return false;
  if (delivery && (!(await MenuBarService.OpenPending(delivery)) || menuBlocked.value)) return false;
  if (syncDraft.busy || shareImportBusy()) return false;
  // A withdrawn viewer must not release an edit or its preview. Its switch
  // is conditional, so leave that work to clearSession after Go accepts it.
  if (syncDraft.pending && !open?.viewer) {
    try {
      await syncDraft.discard?.();
    } catch {
      return false;
    }
  }
  return true;
}

function discardAccountDrafts() {
  ui.cloudAddOpen = false;
  const paused = externalOpen.paused;
  closeShareImport();
  externalOpen.paused = paused;
  closeCreateShare();
  ui.newFolderOpen = false;
  resetAssistant();
  resetCleanup();
}

/* ---------- playback across accounts ---------- */

/** The account of the video playing, for the bar, the player and the separate window. */
export const playingOwner = computed<Account | null>(() => (inPlayerWindow ? player.ownerInfo : accountById(player.owner)));

/** Whether the video playing belongs to another account than the one on screen. */
export const playingElsewhere = computed(
  () => !inPlayerWindow && player.presentation !== "off" && !!player.owner && player.owner !== currentId.value,
);

let pausingOwner: Promise<string> | undefined;

/**
 * settlePlayback applies the playback preference to a switch towards
 * target. Off — the default — another account's video is paused for good:
 * its position goes into its own account's record and the player is put
 * away, so the new account shows none of it and the old one offers it under
 * Continue Playing. It returns what to say about that, "" when nothing changed.
 */
async function settlePlayback(target: string): Promise<string> {
  if (pausingOwner) return pausingOwner;
  if (inPlayerWindow || player.presentation === "off" || !player.owner || player.owner === target || accounts.keepPlaying) return "";
  pausingOwner = pauseOwner();
  try {
    return await pausingOwner;
  } finally {
    pausingOwner = undefined;
  }
}

/** pauseOwner stops the video playing and says whether its position was kept. */
async function pauseOwner(): Promise<string> {
  const name = accountName(player.owner);
  let saved: boolean | null;
  try {
    saved = await DriveService.SavePlayback();
  } catch {
    saved = null;
  }
  await stopPlayback();
  // Never Saved for a position that is not on disk.
  if (saved === null) return t("已暂停「{name}」的播放，但进度未能保存至本机", { name });
  return saved ? t("已暂停「{name}」的播放，进度已保存", { name }) : t("已暂停「{name}」的播放", { name });
}

/** returnToOwner is Return to Owning Account on the bar of another account's video. */
export function returnToOwner() {
  if (player.owner) void switchAccount(player.owner);
}

/**
 * setKeepPlaying saves Keep Playing When Switching Accounts. Turning it off while another
 * account's video plays pauses that video at once and keeps its position.
 */
export async function setKeepPlaying(on: boolean) {
  if (accounts.keepPlaying === on) return;
  accounts.keepPlaying = on;
  const ok = await run(t("保存播放偏好"), async () => {
    await DriveService.SetKeepPlayingOnSwitch(on);
    return true;
  });
  if (!ok) {
    accounts.keepPlaying = !on;
    return;
  }
  if (!on && playingElsewhere.value) {
    notify(await pauseOwner(), "info");
    return;
  }
  notify(on ? t("切换账号时继续播放 · 播放器会一直标明视频所属账号") : t("切换账号时暂停播放并保存进度"), "success");
}

/* ---------- signing in, renaming, removing ---------- */

/**
 * openSignIn opens Add Account (account "") or Sign In Again of an account. Either
 * ends with that account on screen, so what the account on screen has not
 * submitted is settled first.
 */
export async function openSignIn(account = "") {
  ui.accountsOpen = false;
  externalAccountChanges++;
  try {
    if (account !== currentId.value) {
      if (!(await leaveUnsubmitted(account))) return;
      if (unsubmitted()) {
        cloudAdd.draft = "";
        clearTorrent();
        discardAccountDrafts();
      }
    }
    accounts.dialog = { kind: "signin", account };
  } finally {
    externalAccountChanges--;
    if (!externalAccountChanges) void stageExternalOpen();
  }
}

/** closeAccountDialog closes the dialog without an answer; a question counts as No. */
export function closeAccountDialog() {
  const d = accounts.dialog;
  if (d && "resolve" in d) d.resolve(false);
  else {
    accounts.dialog = null;
    if (d?.kind === "signin") d.shortcut?.(false);
  }
}

/** PikPak's own sign-up page, opened in the browser: PKP has no sign-up form. */
const SIGN_UP_URL = "https://mypikpak.com/drive/login";

/** openSignUp is the sign-in page's Sign Up: PikPak's web page in the system browser. */
export function openSignUp(): void {
  void Browser.OpenURL(SIGN_UP_URL).catch((err: unknown) => notify(t("无法打开注册网页：{error}", { error: errorText(err) }), "error"));
}

// Like shortcut exports, each document owns a disjoint range across reloads.
let signInSequence = mainPage * 2 ** 32;
export function nextSignIn() { return ++signInSequence; }

export function submitSignIn(req: SignInRequest): Promise<SignInResult> {
  return signInWith(req.seq, () => DriveService.SignIn(req));
}

export function finishDeviceSignIn(id: string, seq: number): Promise<SignInResult> {
  return signInWith(seq, () => DriveService.FinishQRSignIn(id));
}

type SignInDialog = Extract<AccountDialog, { kind: "signin" }>;

async function restoreSignInOwner(login: SignInDialog | null, res: SignInResult, current: boolean) {
  try {
    const id = currentId.value;
    if (current && login?.account === id && res.status.accountId === id) {
      if (!drive.status?.configured && ui.route === "files" && places.has(id)) restorePlace(id, false);
      drive.status = res.status;
      void loadAccountData();
    }
    await loadAccounts();
  } finally {
    login?.shortcut?.(res.account.id === login.account && !res.account.needsPassword);
  }
}

function signInWith(seq: number, commit: () => Promise<SignInResult>) {
  const login = accounts.dialog?.kind === "signin" ? accounts.dialog : null;
  const before = switchSerial;
  return own(async () => {
    const res = await orderedSwitch(async () => {
      try {
        return await commit();
      } catch (err) {
        // A lost reply must never cause a second credential write.
        const receipt = await DriveService.RecoverSignIn(seq).catch(() => null);
        if (receipt && receipt.failure !== "cancelled") return receipt;
        return { failure: "other", message: errorText(err) } as SignInResult;
      }
    });
    if (res.failure) return res;
    externalAccountChanges++;
    try {
      const from = currentId.value;
      const id = res.status.accountId;
      const restoreOnly = !!login?.shortcut || (!!res.account.id && res.account.id !== id);
      const current = before === switchSerial;
      if (current && !restoreOnly) {
        rememberPlace();
        accounts.switching = id;
        switchSerial++;
      }
      const serial = switchSerial;
      if (login && accounts.dialog === login) accounts.dialog = null;
      if (current && !restoreOnly) removedAccounts.delete(id);
      refreshLocalQueues();
      if (restoreOnly) {
        await restoreSignInOwner(login, res, current);
        return res;
      }
      if (!current) return res;
      const paused = id !== from ? await settlePlayback(id) : "";
      if (serial !== switchSerial) return res;
      clearSession();
      const name = accountLabel(res.account);
      const switched = id === from ? t("「{name}」已重新登录", { name })
        : res.existed ? t("已切换到「{name}」", { name }) : t("已添加并切换到「{name}」", { name });
      await enterAccount(res.status, { fresh: !res.existed, message: [switched, paused].filter(Boolean).join(" · ") });
      return res;
    } finally {
      if (res.message) notify(res.message, "error");
      externalAccountChanges--;
      if (!externalAccountChanges) void refreshExternalOpen();
    }
  });
}

export function cancelSignIn(seq: number) {
  return DriveService.CancelSignIn(seq).catch(() => undefined);
}

/** renameAccount sets an account's Local Note. */
export async function renameAccount(id: string, label: string): Promise<boolean> {
  const account = await run(t("修改备注"), () => DriveService.RenameAccount(id, label));
  if (!account) return false;
  await loadAccounts();
  notify(t("本机备注已更新"), "success");
  return true;
}

/**
 * removeAccount is Sign Out and Remove: the account's local uploads and downloads stop
 * and it is forgotten on this computer (its unfinished downloads go, finished
 * files stay); its cloud tasks, files and shares are not
 * touched. Removing the account on screen puts the most recently used
 * signed-in account there, or the sign-in page after the last one.
 */
export async function removeAccount(id: string): Promise<boolean> {
  return own(async () => {
    const name = accountName(id);
    const onScreen = id === currentId.value;
    if (player.owner === id && player.presentation !== "off") {
      player.owner = "";
      await stopPlayback();
    }
    let status: DriveStatus;
    try {
      status = await DriveService.RemoveAccount(id);
    } catch (err) {
      // A partial cleanup may already have ended the session.
      notify(t("无法移除「{name}」：{error}", { name, error: errorText(err) }), "error");
      await loadAccounts();
      return false;
    }
    removedAccounts.add(id);
    window.clearTimeout(playbackRoaming.get(id)?.timer);
    playbackRoaming.delete(id);
    preferences.removeItem(roamingEditKey(id));
    let cleanupError = pruneAccountCaches(key => key === id) ? "" : t("部分本机记录未能清除，请检查本机存储权限。");
    dropAccountMediaLibrary(id);
    clearLinkPreviewCache();
    try {
      dropAccountSavedSearches(id);
    } catch (err) {
      cleanupError = errorText(err);
    }
    places.delete(id);
    fileTrails.delete(id);
    accountPhases.delete(id);
    stopCloudReads(id, true);
    delete memberships[id];
    delete accountLicenses[id];
    delete identityChecks[id];
    drive.uploads = drive.uploads.filter((t) => t.account !== id);
    drive.downloads = drive.downloads.filter((t) => t.account !== id);
    if (!onScreen) {
      await loadAccounts();
      notify(cleanupError || t("已退出并移除「{name}」", { name }), cleanupError ? "error" : "success");
      return true;
    }
    clearSession();
    if (!status.accountId) {
      drive.status = status;
      await loadAccounts();
      notify(cleanupError || t("已退出并移除「{name}」", { name }), cleanupError ? "error" : "success");
      return true;
    }
    const next = accountLabel(((await DriveService.Accounts().catch(() => null)) ?? []).find((a) => a.id === status.accountId));
    await enterAccount(status, { message: t("已退出并移除「{name}」 · 已切换到「{next}」", { name, next }) });
    if (cleanupError) notify(cleanupError, "error");
    return true;
  });
}

/* ---------- what an account shows ---------- */

/**
 * clearSession drops everything the screen showed of an account: files,
 * picks, details, storage, plays, shares, connections, previews, the
 * Cloud Organization plan — and the search with them. Requests still out for it are
 * answered into the void.
 */
function clearSession() {
  clearLinkPreviewCache();
  dropAccountMediaLibrary(currentId.value);
  clearFolderCovers();
  savedHistoryCancel?.();
  savedHistoryCancel = null;
  savedHistoryNext = null;
  savedHistory.dialog = null;
  detachSavedHistory();
  epoch += 1;
  ui.shortcutExport?.discard();
  if (screenNotice) dismiss();
  listSerial += 1;
  drive.entries = [];
  drive.total = -1;
  drive.offset = 0;
  drive.live = false;
  drive.nextPageToken = "";
  drive.listLoading = false;
  drive.listError = false;
  drive.loadingMore = false;
  drive.indexProgress = null;
  drive.quota = null;
  drive.quotaAt = "";
  drive.quotaError = "";
  drive.plays = [];
  drive.playsLoaded = false;
  playsSerial += 1;
  historySerial += 1;
  historyLoad = null;
  historyCloudAt = 0;
  Object.assign(playHistory, { account: "", list: [], loading: false, localLoading: false, syncing: false, loaded: false, pages: 0, error: "", clearing: false });
  drive.lastBatch = [];
  drive.trail = [];
  forgetDetail();
  drive.picked = [];
  localSearch.range = null;
  localSearch.force = false;
  localSerial += 1;
  localSearch.result = null;
  localSearch.loading = false;
  localSearch.error = "";
  localSearch.picked = [];
  drive.pickAnchor = "";
  restoring = true;
  ui.query = "";
  ui.shareQuery = "";
  ui.transferQuery = "";
  ui.playQuery = "";
  ui.category = "all";
  ui.videoLayout = "files";
  ui.scope = "folder";
  scopeAnchors.folder = scopeAnchors.drive = scopeAnchors.accounts = null;
  ui.view = "all";
  void nextTick(() => (restoring = false));
  ui.panelTab = "overview";
  ui.workspace = "files";
  if (ui.route === "player") player.returnRoute = "files";
  else ui.route = "files";
  shares.list = [];
  shares.nextPageToken = "";
  shares.selectedId = "";
  // The sheet is the account's; an extraction it started is still followed.
  closeExtract();
  connections.webdav = null;
  connections.apps = [];
  connections.quota = null;
  connections.prefs = null;
  connections.selectedClient = "";
  ui.copilotOpen = false;
  closeViewer();
  resetViewerCopilot();
  insightsSerial += 1;
  Object.assign(assistantInsights, {
    account: "",
    loading: false,
    dupGroups: 0,
    dupWaste: 0,
    unfinishedLarge: 0,
    failedCloudTasks: 0,
    usedBytes: 0,
    limitBytes: 0,
    topFolder: "",
    topFolderBytes: 0,
  });
  closeRelocate();
  discardAccountDrafts();
  void syncDraft.discard?.().catch((err) => notify(errorText(err), "error"));
}

/**
 * loadQuota reads the account's storage for the Overview. It is not a toast when
 * it fails: the chart keeps the last good figures, says how old they are and
 * offers Retry, or, with nothing to keep, says the figure is unavailable.
 */
export async function loadQuota() {
  const account = accountKey();
  try {
    const quota = await DriveService.Quota();
    if (account !== accountKey()) return;
    drive.quota = quota;
    drive.quotaAt = new Date().toISOString();
    drive.quotaError = "";
  } catch (err) {
    if ((await sessionLost()) || account !== accountKey()) return;
    drive.quotaError = errorText(err);
  }
}

/** One account's membership as last read: absent until asked, `error` when the read failed. */
export interface MembershipRead {
  value: Membership | null;
  loading: boolean;
  error: string;
}

/**
 * Memberships per account. They change on purchase or expiry, not while
 * browsing, so each is read once and again only when a page that shows it
 * opens (Settings · Account Management); a failed read keeps the last good one.
 */
export const memberships = reactive<Record<string, MembershipRead>>({});

export async function loadMembership(account = currentId.value) {
  if (!account) return;
  // Read back through the reactive record: the object just assigned is the
  // raw one, and writes to it would not reach the page.
  memberships[account] ??= { value: null, loading: false, error: "" };
  const read = memberships[account];
  if (read.loading) return;
  read.loading = true;
  try {
    const value = await DriveService.Membership(account);
    if (memberships[account] !== read) return;
    read.value = value;
    read.error = "";
  } catch (err) {
    if (memberships[account] === read) read.error = errorText(err);
  } finally {
    read.loading = false;
  }
}

// Only an existing consent can produce these two stopped identity states.
export function canRecheckIdentity(account: Account | null) {
  return !!account && !account.needsPassword && (account.pkpState === "conflict" || account.pkpState === "invalid");
}

export const identityChecks = reactive<Record<string, { pending: boolean; error: string }>>({});

export async function recheckIdentity(account: Account) {
  const id = account.id;
  if (accounts.switching || appLocked.value || accountById(id) !== account || !canRecheckIdentity(account) || identityChecks[id]?.pending) return;
  identityChecks[id] = { pending: true, error: "" };
  const check = identityChecks[id];
  try {
    await DriveService.RecheckPKPIdentity(id);
    // The call schedules work, not a successful login. The account events
    // own the result; bridge the gap if the pending event hasn't landed yet.
    if (identityChecks[id] === check) await loadAccounts();
  } catch (err) {
    if (identityChecks[id] === check) check.error = errorText(err);
  } finally {
    check.pending = false;
  }
}

export interface AccountLicenseRead {
  value: LicenseStatus | null;
  pending: "" | "check" | "activate" | "sync";
  error: string;
}

export const pendingLicenseCode = ref("");
export const accountLicenses = reactive<Record<string, AccountLicenseRead>>({});

export async function checkLicense(account: string): Promise<void> {
  if (!account || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return;
  accountLicenses[account] ??= { value: null, pending: "", error: "" };
  const read = accountLicenses[account];
  if (read.pending) return;
  read.pending = "check";
  read.error = "";
  try {
    const value = await DriveService.CheckLicense(account);
    if (accountLicenses[account] !== read || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return;
    read.value = value;
  } catch (err) {
    if (accountLicenses[account] !== read || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return;
    read.value = null;
    read.error = errorText(err);
  } finally {
    read.pending = "";
  }
}

export async function activateLicense(account: string, code: string, saveToCloud = true): Promise<boolean> {
  const trimmed = code.trim();
  if (!trimmed || !account || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return false;
  accountLicenses[account] ??= { value: null, pending: "", error: "" };
  const read = accountLicenses[account];
  if (read.pending) return false;
  read.pending = "activate";
  read.error = "";
  try {
    const value = await DriveService.ActivateLicense(account, trimmed, saveToCloud);
    if (accountLicenses[account] !== read || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return false;
    read.value = value;
    if (pendingLicenseCode.value === trimmed) pendingLicenseCode.value = "";
    return true;
  } catch (err) {
    if (accountLicenses[account] !== read || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return false;
    read.error = errorText(err);
    return false;
  } finally {
    read.pending = "";
  }
}

export async function syncLicenseToCloud(account: string): Promise<boolean> {
  if (!account || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return false;
  accountLicenses[account] ??= { value: null, pending: "", error: "" };
  const read = accountLicenses[account];
  if (read.pending) return false;
  read.pending = "sync";
  read.error = "";
  try {
    const value = await DriveService.SyncLicenseToCloud(account);
    if (accountLicenses[account] !== read || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return false;
    read.value = value;
    return value.cloudSaved;
  } catch (err) {
    if (accountLicenses[account] !== read || !accounts.list.some((a) => a.id === account && !a.needsPassword)) return false;
    // An upload-only failure returns the verified local status. A rejected
    // verification must not leave the previous activation visible.
    read.value = null;
    read.error = errorText(err);
    return false;
  } finally {
    read.pending = "";
  }
}

// Storage moves when uploads land, files are deleted for good or the index
// finishes a pass (which is also when the split by kind can be checked);
// a burst of those is one refresh.
let quotaTimer = 0;
function refreshQuotaSoon() {
  window.clearTimeout(quotaTimer);
  quotaTimer = window.setTimeout(() => void loadQuota(), 1500);
}

/**
 * loadPlays reads Continue Playing: recent plays, newest first, merged by the backend
 * from the account's cloud history and PKP's own records. A failure leaves
 * what was there.
 */
let playsSerial = 0;
export async function loadPlays() {
  if (!workspaceActive.value || playHistory.clearing) return;
  const account = accountKey();
  const serial = ++playsSerial;
  try {
    const plays = await DriveService.RecentPlays(2);
    if (account !== accountKey() || serial !== playsSerial) return;
    drive.plays = plays ?? [];
    drive.playsLoaded = true;
  } catch {
    // Not a toast: the Overview keeps its last list, or its empty state.
    if (await sessionLost()) return;
  }
}

export const playHistory = reactive({
  account: "",
  list: [] as RecentPlay[],
  loading: false,
  localLoading: false,
  syncing: false,
  loaded: false,
  pages: 0,
  error: "",
  clearing: false,
});
let historySerial = 0;
let historyCloudAt = 0;
let historyLoad: { account: string; promise: Promise<void> } | null = null;

// A remote clear must also retire cached official rows and reads that started before it.
export function refreshRoamedPlays(account: string, result: PlaybackSyncResult) {
  if (!result.historyChanged || appLocked.value) return;
  const target = playbackTarget;
  if (target?.account === account && target.history) {
    const lookup = target.history;
    lookup.changed = true;
    if (result.forgotten?.includes(target.id)) beginPlaybackRequest();
    else if (result.clearedAt) {
      if (lookup.record === undefined) {
        if (!lookup.cutoff || comparePlayTime(result.clearedAt, lookup.cutoff) > 0) lookup.cutoff = result.clearedAt;
      } else if (!lookup.record || clearedPlay(lookup.record, result.clearedAt)) beginPlaybackRequest();
    }
  }
  refreshLibraryHistory(account, result);
  if (account !== currentId.value || !workspaceActive.value || playHistory.clearing) return;
  historySerial++;
  historyLoad = null;
  historyCloudAt = 0;
  Object.assign(playHistory, { loading: false, syncing: false, localLoading: false, loaded: false, list: [] });
  drive.plays = [];
  void loadPlays();
  if (ui.route === "history") void loadPlayHistory();
}

export function openHistory(): void {
  if (!leaveSavedHistory(openHistory)) return;
  ui.route = "history";
}

/** Newer progress wins; a cloud-only row never strips the local-record marker. */
function mergeHistory(previous: readonly RecentPlay[], incoming: readonly RecentPlay[]): RecentPlay[] {
  const records = new Map(previous.map((record) => [record.fileId, record]));
  for (const record of incoming) {
    const old = records.get(record.fileId);
    if (!old) { records.set(record.fileId, record); continue; }
    const latest = compareProgress(record, old) >= 0 ? record : old;
    records.set(record.fileId, { ...latest, local: old.local || record.local });
  }
  return [...records.values()].sort((a, b) => comparePlayTime(b.revision || b.playedAt, a.revision || a.playedAt) || a.fileId.localeCompare(b.fileId));
}

/** Automatic opens refresh local progress but reuse cloud results for one minute. */
export function loadPlayHistory(refresh = true): Promise<void> {
  if (playHistory.clearing || !currentId.value) return Promise.resolve();
  const account = accountKey();
  if (historyLoad?.account === account) return historyLoad.promise;
  const owner = currentId.value;
  if (playHistory.account !== owner) {
    Object.assign(playHistory, { account: owner, list: [], loaded: false, pages: 0 });
    historyCloudAt = 0;
  }
  const cloud = refresh || !historyCloudAt || Date.now() - historyCloudAt >= 60_000 || !!playHistory.error;
  const serial = ++historySerial;
  const promise = readPlayHistory(owner, account, serial, cloud);
  historyLoad = { account, promise };
  void promise.finally(() => { if (historyLoad?.promise === promise) historyLoad = null; });
  return promise;
}

async function readPlayHistory(owner: string, account: string, serial: number, cloud: boolean): Promise<void> {
  const current = () => account === accountKey() && serial === historySerial;
  Object.assign(playHistory, { loading: true, localLoading: true, syncing: cloud, error: "", ...(cloud ? { pages: 0 } : {}) });
  let local: RecentPlay[] = [];
  let records: RecentPlay[] = [];
  let receivedPage = false;
  const unavailable = new Set<string>();
  const localRead = DriveService.LocalPlayHistory(owner).then((rows) => {
    if (!current()) return;
    local = rows ?? [];
    local = local.map((record) => unavailable.has(record.fileId) ? { ...record, available: false } : record);
    // An official winner can still have a PKP copy (local=true). Its absence
    // of a revision distinguishes it from that copy during a cached reopen.
    const previous = receivedPage ? records : playHistory.list.filter(record => !record.local ||
      (!record.revision && local.some(row => row.fileId === record.fileId && row.revision)));
    playHistory.list = mergeHistory(previous, local);
    playHistory.loaded = true;
  }, (err: unknown) => {
    if (current() && !playHistory.pages) playHistory.error = errorText(err);
  }).finally(() => { if (current()) playHistory.localLoading = false; });
  const cloudRead = async () => {
    if (!cloud) return;
    let token = "";
    const seen = new Set<string>();
    try {
      for (let page = 0; page < 4; page++) {
        const result = await DriveService.PlayHistoryPage(owner, token);
        if (!current()) return;
        if (result.account !== owner) throw new Error(t("播放记录所属账号不一致，请重试"));
        for (const id of result.unavailableIds ?? []) unavailable.add(id);
        local = local.map((record) => unavailable.has(record.fileId) ? { ...record, available: false } : record);
        const visible = (result.plays ?? []).filter((record) => !unavailable.has(record.fileId) || record.local)
          .map((record) => unavailable.has(record.fileId) ? { ...record, available: false } : record);
        records = mergeHistory(records.filter((record) => !unavailable.has(record.fileId) || record.local), visible);
        receivedPage = true;
        playHistory.list = mergeHistory(records, local);
        playHistory.list = playHistory.list.filter((record) => !unavailable.has(record.fileId) || record.local)
          .map((record) => unavailable.has(record.fileId) ? { ...record, available: false } : record);
        playHistory.loaded = true;
        playHistory.error = "";
        playHistory.pages = page + 1;
        const next = result.nextPageToken;
        if (!next || next === token || seen.has(next)) break;
        seen.add(token);
        token = next;
      }
      if (current()) historyCloudAt = Date.now();
    } catch (err) {
      if (!current() || await sessionLost() || !current()) return;
      historyCloudAt = 0;
      playHistory.error = errorText(err);
    } finally {
      if (current()) playHistory.syncing = false;
    }
  };
  await Promise.all([localRead, cloudRead()]);
  if (current()) playHistory.loading = false;
}

export async function clearPlayHistory(): Promise<boolean> {
  if (playHistory.clearing) return false;
  invalidateHistoryPlayback();
  const account = accountKey(), owner = currentId.value;
  playHistory.clearing = true;
  historySerial += 1;
  historyLoad = null;
  historyCloudAt = 0;
  playsSerial += 1;
  playHistory.loading = false;
  playHistory.localLoading = false;
  playHistory.syncing = false;
  try {
    const ok = await run(t("清除播放记录"), async () => {
      await DriveService.ClearPlays();
      return true;
    });
    if (!ok) return false;
    scheduleOwnerHistory(owner, 500);
    refreshLibraryHistory(owner, "clear");
    if (account !== accountKey()) return false;
    playHistory.list = [];
    playHistory.loaded = true;
    playHistory.error = "";
    playHistory.account = currentId.value;
    playHistory.pages = 0;
    historyCloudAt = Date.now();
    drive.plays = [];
    drive.playsLoaded = true;
    notify(t("已清除播放记录"), "success");
    return true;
  } finally {
    if (account === accountKey()) playHistory.clearing = false;
  }
}

/** Continue Playing explicitly resumes the latest record independently of the opening policy. */
export async function resumePlay(record: RecentPlay) {
  if (!record.available || playHistory.clearing) return;
  const account = accountKey();
  await requestPlay(currentId.value, record.fileId, async (request) => {
    if (playbackTarget) playbackTarget.history = { record };
    const detail = await run(t("继续播放"), () => DriveService.FileDetail(record.fileId));
    if (!detail || request !== playRequest || account !== accountKey()) return;
    if (!detail.playable) {
      notify(t("「{name}」现在无法播放", { name: record.name }), "error");
      return;
    }
    await openTrack(detail, request, [detail], playFinished(record.position, record.duration) ? "start" : "resume");
  });
}

/** forgetPlay removes PKP's own record of a play whose file is gone. */
export async function forgetPlay(record: RecentPlay) {
  invalidateHistoryPlayback(record.fileId);
  const account = accountKey(), owner = currentId.value;
  const ok = await run(t("移除记录"), async () => {
    await DriveService.ForgetPlay(record.fileId);
    return true;
  });
  if (!ok) return;
  scheduleOwnerHistory(owner, 500);
  refreshLibraryHistory(owner, { forgotten: [record.fileId] });
  if (account !== accountKey()) return;
  drive.plays = drive.plays.filter((p) => p.fileId !== record.fileId);
  historySerial += 1;
  playsSerial += 1;
  historyLoad = null;
  historyCloudAt = 0;
  playHistory.loading = false;
  playHistory.localLoading = false;
  playHistory.syncing = false;
  playHistory.list = playHistory.list.filter((p) => p.fileId !== record.fileId);
  if (ui.route === "history") void loadPlayHistory();
  void loadPlays();
}

/* ---------------- listing ---------------- */

/** Whether the local index can answer listings; false until a full walk completes. */
export const indexReady = computed(() => drive.indexProgress?.ready === true);

/**
 * indexText describes the index for the status pill and Settings · Local Index. A
 * full walk says how far it is: a share when an earlier index gives the
 * drive's size, else the month it has read up to (the walk goes oldest first).
 */
export function indexText(p: IndexProgress | null): string {
  if (!p) return t("未读取");
  if (p.phase === "full") {
    if (p.percent > 0) return t("正在建立索引 · {n} 项 · {percent}%", { n: p.done, percent: p.percent });
    const at = p.reached ? new Date(p.reached) : null;
    if (!at || Number.isNaN(at.getTime())) return t("正在建立索引 · {n} 项", { n: p.done });
    return t("正在建立索引 · {n} 项 · 已到 {year} 年 {month} 月", { n: p.done, year: String(at.getFullYear()), month: at.getMonth() + 1 });
  }
  if (p.phase === "incremental") return t("正在同步");
  if (!p.ready) return t("尚未建立");
  const at = p.syncedAt ? new Date(p.syncedAt) : null;
  if (!at || Number.isNaN(at.getTime())) return t("{n} 项 · 已就绪", { n: p.count });
  return t("{n} 项 · {time} 同步", { n: p.count, time: `${at.getHours()}:${String(at.getMinutes()).padStart(2, "0")}` });
}

/** Relative dates are resolved again when a saved search is opened or refreshed. */
const searchRevision = reactive({ value: 0 });
export const searchParse = computed<ParsedSearch>(() => {
  void searchRevision.value;
  return parseSearch(ui.query, new Date());
});

/**
 * What List searches for: the box as typed while it holds only words, so a
 * plain search is exactly what it always was; with conditions, only its
 * words (the conditions are FilesSearch's, from the index).
 */
const listQuery = computed(() => (searchParse.value.filtered ? searchParse.value.keywords.join(" ") : ui.query.trim()));

/**
 * listRequest describes the current view for the backend. A query turns the
 * view into a whole-drive search, but only once the index can answer it:
 * before that the folder (or, scoped to the drive, the tree) is fetched as
 * usual and `visible` filters it.
 */
function listRequest(offset: number, pageToken: string): ListRequest {
  const query = listQuery.value;
  return {
    view: ui.view === "recent" ? "recent" : query && indexReady.value ? "search" : ui.view === "all" && ui.scope === "drive" ? "files" : ui.view,
    parentId: drive.trail.at(-1)?.id ?? "",
    query,
    category: ui.category,
    sort: ui.view === "recent" ? "created" : ui.sortKey,
    asc: ui.view === "recent" ? false : ui.sortAsc,
    offset,
    pageToken,
  };
}

/** Whether All Files lays out every file of the drive, rather than a folder or search results. */
export const wholeDrive = computed(() => ui.view === "all" && ui.scope === "drive" && !(listQuery.value && indexReady.value));

function clearDriveList() {
  drive.entries = [];
  drive.total = -1;
  drive.offset = 0;
  drive.nextPageToken = "";
  drive.listLoading = false;
  drive.listError = false;
}

/** setScope switches All Files between the folder on screen and every file of the drive. */
export async function setScope(scope: FilesScope) {
  if (ui.scope === scope) return;
  scopeAnchors[ui.scope] = filesPlace.save();
  listSerial++;
  ui.scope = scope;
  clearSelection();
  localSearch.force = false;
  localSearch.range = null;
  if (scope !== "accounts") await reload(true);
  else clearDriveList();
  await nextTick();
  filesPlace.restore(scopeAnchors[scope]);
}

let listSerial = 0;
let listContextVersion = 0;
let recentRefreshVersion = 0;
let recentRefreshPromise: Promise<boolean> | null = null;
let pendingMore: Promise<void> | null = null;
let moreFetching = false;
let overlayPlace: { context: number; anchor: FilesAnchor; changed: boolean } | null = null;
const workspaceQuery = window.matchMedia(WORKSPACE_QUERY);
const workspaceNarrow = ref(workspaceQuery.matches);
workspaceQuery.addEventListener("change", (event) => { workspaceNarrow.value = event.matches; });

// The badge belongs to the account currently on screen; stale reads cannot
// overwrite a later refresh or an account switch.
const recentCounts = reactive(new Map<string, number>());
export const recentUnread = computed(() => recentCounts.get(currentId.value) ?? 0);
let recentReadSerial = 0;

const recentOnScreen = computed(() =>
  ui.route === "files" && ui.view === "recent" && !localSearchShown.value && !accounts.switching &&
  !drive.status?.needsPassword && !appLocked.value && !ui.query.trim() && ui.category === "all" &&
  !(workspaceNarrow.value && ui.workspace === "info"),
);

async function readRecentUnread(account: string, forPage = false) {
  if (!forPage && recentRefreshPromise) return undefined;
  const serial = ++recentReadSerial;
  try {
    const snapshot = await DriveService.RecentUnread(account);
    if (serial !== recentReadSerial || account !== currentId.value || accounts.switching) return undefined;
    recentCounts.set(account, snapshot.count);
    return snapshot;
  } catch {
    return serial !== recentReadSerial || account !== currentId.value || accounts.switching ? undefined : null;
  }
}
function recentListAvailable(): boolean {
  return ui.route === "files" || (ui.route === "viewer" && viewer.returnRoute === "files") ||
    (ui.route === "player" && (player.returnRoute === "files" || (player.returnRoute === "viewer" && viewer.returnRoute === "files")));
}

function captureRecentOverlayPlace() {
  if (inViewerWindow || inPlayerWindow || inMenuBarWindow || inEdgeDockWindow || ui.route !== "files" || ui.view !== "recent" || localSearchShown.value) return;
  const anchor = filesPlace.save();
  if (anchor) overlayPlace = { context: listContextVersion, anchor, changed: false };
  else if (overlayPlace?.context !== listContextVersion) overlayPlace = null;
}

function refreshRecentPage(fresh = false): Promise<boolean> {
  if (!recentListAvailable() || ui.view !== "recent" || !indexReady.value || localSearchShown.value) return Promise.resolve(false);
  clearTimeout(queryTimer);
  const version = ++recentRefreshVersion;
  const context = listContextVersion;
  const account = currentId.value;
  let serial = listSerial;
  const more = moreFetching ? pendingMore : null;
  if (fresh) {
    drive.entries = [];
    drive.total = -1;
    drive.offset = 0;
    drive.nextPageToken = "";
  }
  drive.listLoading = true;
  drive.listError = false;
  const current = () => version === recentRefreshVersion && context === listContextVersion && account === currentId.value && !accounts.switching && indexReady.value && recentListAvailable();
  const work = async (): Promise<boolean> => {
    try {
      if (more) await more;
      if (!current()) return false;
      serial = ++listSerial;
      const snapshot = await readRecentUnread(account, true);
      if (snapshot === undefined || !current() || serial !== listSerial) return false;
      const visible = recentOnScreen.value && document.visibilityState === "visible";
      const anchor = fresh ? null : (ui.route === "files" ? filesPlace.save() : null) ?? (overlayPlace?.context === context ? overlayPlace.anchor : null);
      const loaded = fresh ? 0 : drive.entries.length;
      const loadedIds = new Set(drive.entries.map((entry) => entry.id));
      const request = listRequest(0, "");
      let offset = 0;
      let token = "";
      let total = -1;
      let live = false;
      const entries: Entry[] = [];
      const found = new Set<string>();
      const checked = new Set<string>();
      const relevant = new Set<string>();
      do {
        const page = await run(t("加载列表"), () => DriveService.List({ ...request, offset, pageToken: token }));
        if (!current() || serial !== listSerial) return false;
        if (!page) {
          drive.listError = true;
          return false;
        }
        const rows = page.entries ?? [];
        entries.push(...rows);
        for (const row of rows) found.add(row.id);
        total = page.total;
        offset = page.offset + rows.length;
        token = page.nextPageToken;
        live = page.live;
        if (!rows.length || offset <= page.offset) break;
        if (entries.length >= loaded) {
          while (true) {
            const place = fresh ? null : (ui.route === "files" ? filesPlace.save() : null) ?? (overlayPlace?.context === context ? overlayPlace.anchor : null) ?? anchor;
            const wanted = [...new Set([...drive.picked, drive.pickAnchor, ...(place?.id ? [place.id] : [])])].filter((id) => loadedIds.has(id) && !found.has(id));
            const ids = wanted.filter((id) => !checked.has(id)).slice(0, 200);
            if (!ids.length) break;
            const matches = await run(t("加载列表"), () => DriveService.RelevantRecentIDs(account, ids, request.category, request.query));
            if (!current() || serial !== listSerial) return false;
            if (!matches) {
              drive.listError = true;
              return false;
            }
            for (const id of ids) checked.add(id);
            for (const id of matches) relevant.add(id);
          }
          const place = fresh ? null : (ui.route === "files" ? filesPlace.save() : null) ?? (overlayPlace?.context === context ? overlayPlace.anchor : null) ?? anchor;
          const wanted = [...drive.picked, drive.pickAnchor, ...(place?.id ? [place.id] : [])];
          if (!wanted.some((id) => !found.has(id) && relevant.has(id))) break;
        }
      } while (live ? !!token : offset < total);
      const place = fresh ? null : (ui.route === "files" ? filesPlace.save() : null) ?? anchor ?? (overlayPlace?.context === context ? overlayPlace.anchor : null);
      drive.entries = entries;
      drive.total = total;
      drive.offset = offset;
      drive.nextPageToken = token;
      drive.live = live;
      if (place) {
        if (ui.route === "files") filesPlace.restore(place);
        else if (overlayPlace?.context === context) overlayPlace.changed = true;
      }
      if (snapshot && visible && current() && serial === listSerial && recentOnScreen.value && document.visibilityState === "visible") {
        try {
          await DriveService.AcknowledgeRecent(account, snapshot.through);
        } catch {
          // Keep the badge until the acknowledgement can be saved.
        } finally {
          if (current() && serial === listSerial) await readRecentUnread(account, true);
        }
      }
      return current() && serial === listSerial;
    } finally {
      if (version === recentRefreshVersion && context === listContextVersion && serial === listSerial) drive.listLoading = false;
    }
  };
  const promise = work();
  recentRefreshPromise = promise;
  void promise.finally(() => { if (recentRefreshPromise === promise) recentRefreshPromise = null; });
  return promise;
}


/**
 * reload fetches the first page of the current view. `fresh` is for
 * navigation: the old folder's rows are dropped first so a skeleton stands in,
 * rather than the previous contents sitting there until the answer lands.
 * A plain refresh keeps the rows and only dims them.
 */
export async function reload(fresh = false): Promise<boolean> {
  recentRefreshVersion++;
  recentRefreshPromise = null;
  const serial = ++listSerial;
  if (fresh) {
    drive.entries = [];
    drive.nextPageToken = "";
    drive.total = -1;
    drive.offset = 0;
  }
  drive.listLoading = true;
  drive.listError = false;
  if (ui.view === "recent" && !indexReady.value) {
    drive.entries = [];
    drive.total = -1;
    drive.offset = 0;
    drive.nextPageToken = "";
    drive.listLoading = false;
    return false;
  }
  try {
    const page = await run(t("加载列表"), () => DriveService.List(listRequest(0, "")));
    // A slower answer for a folder the user already left must not replace
    // the one they are looking at.
    if (serial !== listSerial) return false;
    if (!page) {
      drive.listError = true;
      return false;
    }
    drive.entries = page.entries ?? [];
    drive.total = page.total;
    drive.offset = page.offset + drive.entries.length;
    drive.live = page.live;
    drive.nextPageToken = page.nextPageToken;
    return true;
  } finally {
    if (serial === listSerial) drive.listLoading = false;
  }
}

/** Whether another page exists for the current view. */
export const hasMore = computed(() => !drive.listError && !(ui.view === "recent" && !indexReady.value) && (drive.live ? !!drive.nextPageToken : drive.offset < drive.total));

export function loadMore(): Promise<void> {
  if (!hasMore.value || drive.loadingMore) return Promise.resolve();
  const context = listContextVersion;
  const refresh = recentRefreshPromise;
  const initialSerial = listSerial;
  drive.loadingMore = true;
  const work = async () => {
    try {
      let waiting = refresh;
      while (waiting) {
        const completed = await waiting;
        if (context !== listContextVersion) return;
        if (recentRefreshPromise && recentRefreshPromise !== waiting) {
          waiting = recentRefreshPromise;
          continue;
        }
        if (!completed) return;
        break;
      }
      if (context !== listContextVersion || (!refresh && initialSerial !== listSerial) || !hasMore.value) return;
      const serial = listSerial;
      moreFetching = true;
      const page = await run(t("加载列表"), () => DriveService.List(listRequest(drive.offset, drive.nextPageToken)));
      if (serial !== listSerial || context !== listContextVersion || !page) return;
      const rows = page.entries ?? [];
      drive.entries.push(...rows);
      drive.total = page.total;
      drive.offset = page.offset + rows.length;
      drive.nextPageToken = page.nextPageToken;
    } finally {
      if (pendingMore === promise) {
        moreFetching = false;
        pendingMore = null;
        drive.loadingMore = false;
      }
    }
  };
  const promise = work();
  pendingMore = promise;
  return promise;
}

/**
 * removeEntries drops rows the user just acted on without refetching. The
 * offset and total follow so the next page still lines up with the index.
 */
export function removeEntries(ids: string[]) {
  const gone = new Set(ids);
  const before = drive.entries.length;
  drive.entries = drive.entries.filter((e) => !gone.has(e.id));
  const removed = before - drive.entries.length;
  if (!drive.live && removed > 0) {
    drive.offset -= removed;
    drive.total -= removed;
  }
}

/**
 * refresh is the toolbar button: pull the server's changes into the index,
 * then show them. The list reloads at once for the live case; the indexed
 * case reloads again when the pass finishes (see the progress listener).
 */
let refreshPending = false;
export async function refresh() {
  if (ui.view === "all" && ui.scope === "accounts") {
    for (const account of accounts.list) if (!account.needsPassword) void DriveService.RequestSync(account.id);
    aggregateRefresh.value++;
    return;
  }
  if (indexReady.value) {
    refreshPending = true;
    try {
      await DriveService.RequestSync("");
    } catch {
      refreshPending = false;
    }
  }
  if (videoWorksShown.value) {
    await loadMediaLibrary(currentId.value);
    return;
  }
  if (ui.view === "recent" && !localSearchShown.value) await refreshRecentPage();
  else await reload(false);
  if (localSearchShown.value) await runLocalSearch();
}

// A file openFolderAt was sent to that the index did not have yet, and the
// folder it is in: picked once the pass that brings it in has landed.
let pendingPick = { folder: "", id: "" };

function pickPending() {
  const { folder, id } = pendingPick;
  pendingPick = { folder: "", id: "" };
  // The user moved on meanwhile: their page is left alone.
  if (!id || ui.route !== "files" || ui.view !== "all" || ui.scope !== "folder" || (drive.trail.at(-1)?.id ?? "") !== folder) return;
  const entry = drive.entries.find((e) => e.id === id);
  if (entry) {
    select(entry);
    filesPlace.reveal(entry.id);
  }
}

export async function rebuildIndex() {
  const ok = await run(t("重建索引"), async () => {
    await DriveService.RebuildIndex();
    return true;
  });
  if (ok) notify(t("正在重建本地索引，期间列表直接读取服务器"), "info");
}

/** Seeds the index state on start; the caller is already loading the list. */
export async function loadIndexProgress() {
  const account = accountKey();
  const progress = await DriveService.IndexProgress().catch(() => null);
  if (!progress || account !== accountKey()) return;
  const previousView = listRequest(0, "").view;
  drive.indexProgress = progress;
  accountPhases.set(progress.account, progress.phase);
  wasReady = progress.ready;
  lastPhase = "";
  if (progress.ready && ui.view === "recent" && ui.route === "files" && (drive.total < 0 || drive.live) && !drive.listLoading) await refreshRecentPage();
  else {
    if (progress.ready && previousView !== listRequest(0, "").view && !localSearchShown.value && !(ui.view === "all" && ui.scope === "accounts")) await reload(false);
    if (progress.ready && currentId.value) void readRecentUnread(currentId.value);
  }
}

let wasReady = false;
let lastPhase = "";
const accountPhases = new Map<string, string>();
function applyIndexProgress(progress: IndexProgress) {
  // Every signed-in account keeps its index current; the page follows the
  // one on screen.
  if (progress.account !== currentId.value && progress.ready && progress.syncedAt && arrivalIndexSyncs.get(progress.account) !== progress.syncedAt) {
    arrivalIndexSyncs.set(progress.account, progress.syncedAt);
    void loadInbox(progress.account);
  }
  const prevPhase = accountPhases.get(progress.account) ?? "";
  accountPhases.set(progress.account, progress.phase);
  const accountPassDone = progress.phase === "idle" && prevPhase !== "" && prevPhase !== "idle";
  if (ui.view === "all" && ui.scope === "accounts" && accountPassDone) aggregateRefresh.value++;
  if (progress.account !== currentId.value || !drive.status?.configured) return;
  drive.indexProgress = progress;
  if (!progress.ready && ui.view === "recent" && ui.route === "files") void reload(true);
  const becameReady = progress.ready && !wasReady;
  wasReady = progress.ready;
  // A pass that just finished is when the split of the storage by kind can
  // be checked against the account's total again.
  const passDone = progress.ready && progress.phase === "idle" && lastPhase !== "" && lastPhase !== "idle";
  lastPhase = progress.phase;
  if (passDone) refreshQuotaSoon();
  if (becameReady) {
    refreshPending = false;
    if (ui.view === "recent") {
      if (recentListAvailable() && !localSearchShown.value) void refreshRecentPage();
      else void readRecentUnread(progress.account);
    } else {
      if (!(ui.view === "all" && ui.scope === "accounts")) void reload(false);
      void readRecentUnread(progress.account);
    }
  } else if (progress.phase === "idle" && refreshPending && progress.ready) {
    refreshPending = false;
    if (ui.view === "recent") {
      if (recentListAvailable() && !localSearchShown.value) void refreshRecentPage().then(pickPending);
      else void readRecentUnread(progress.account);
    } else {
      void reload(false).then(pickPending);
      void readRecentUnread(progress.account);
    }
  } else if (passDone && !progress.error) {
    if (ui.view === "recent" && recentListAvailable() && !localSearchShown.value) void refreshRecentPage();
    else void readRecentUnread(progress.account);
  } else if (progress.phase === "idle" && progress.ready && !progress.error) {
    void readRecentUnread(progress.account);
  }
}

export async function openView(view: LibraryView) {
  const fromSearch = !!savedHistory.id || localSearch.force || (ui.route === "files" && localSearchShown.value);
  if (!leaveSavedHistory(() => void openView(view))) return;
  if (view === ui.view && !fromSearch) {
    const returning = ui.route !== "files";
    ui.route = "files";
    if (view === "recent" && returning) await refreshRecentPage();
    return;
  }
  clearTimeout(queryTimer);
  restoring = true;
  if (ui.view === "all") fileTrails.set(currentId.value, drive.trail.map((c) => ({ ...c })));
  ui.view = view;
  ui.route = "files";
  ui.query = "";
  localSearch.force = false;
  localSearch.range = null;
  drive.trail = view === "all" ? (fileTrails.get(currentId.value) ?? []).map((c) => ({ ...c })) : [];
  void nextTick(() => (restoring = false));
  clearSelection();
  if (view === "all" && ui.scope === "accounts") clearDriveList();
  else if (view === "recent" && indexReady.value) await refreshRecentPage(true);
  else await reload(true);
}

export async function openFolder(entry: Entry) {
  if (!leaveSavedHistory(() => void openFolder(entry))) return;
  if (ui.view === "starred") {
    await openFolderAt(entry.id, "");
    return;
  }
  drive.trail.push({ id: entry.id, name: entry.name });
  ui.query = "";
  clearSelection();
  await reload(true);
}

export async function goToCrumb(index: number) {
  if (!leaveSavedHistory(() => void goToCrumb(index))) return;
  drive.trail = drive.trail.slice(0, index);
  ui.query = "";
  clearSelection();
  await reload(true);
}

// Search is a view over the file list; Back leaves it before moving folders.
export const canGoBack = computed(() => localSearchShown.value || (ui.view === "all" && (ui.scope !== "folder" || drive.trail.length > 0)));

/** goBack is the toolbar's Back / Go Up / Return to Current Folder (⌘[). */
export function goBack() {
  if (!canGoBack.value) return;
  if (localSearchShown.value) void openView(ui.view);
  else if (ui.scope !== "folder") void setScope("folder");
  else void goToCrumb(drive.trail.length - 1);
}

/** The folder new folders, cloud-add tasks and uploads land in: the root while the whole drive is shown. */
export const currentFolderId = computed(() =>
  ui.view === "all" && ui.scope === "folder" ? (drive.trail.at(-1)?.id ?? "") : "",
);

/** What the page calls currentFolderId, for saying where something will land. */
export const currentFolderName = computed(() =>
  ui.view === "all" && ui.scope === "folder" ? (drive.trail.at(-1)?.name ?? t("全部文件")) : t("全部文件"),
);

/* ---------------- filtering & sorting ---------------- */

// Category, sort and search are the backend's job once the index answers.
// Before that the server still gets the sort (it honours order), while the
// category and the query are applied to the fetched page by `visible`.
watch([() => ui.category, () => ui.sortKey, () => ui.sortAsc], ([category], [previousCategory]) => {
  if (!workspaceActive.value || !drive.status?.configured || restoring || (ui.view === "all" && ui.scope === "accounts")) return;
  if (category !== previousCategory && recentOnScreen.value && indexReady.value && document.visibilityState === "visible" && !enteringAccount && (previousCategory !== "all" || !!recentRefreshPromise)) return;
  if (ui.view === "recent" && ui.route === "files" && indexReady.value && !localSearchShown.value) void refreshRecentPage();
  else void reload(false);
});

// The sort is a preference (Settings · General), so it outlives the session.
watch(() => ui.sortKey, key => preferences.setPortable("pkp.sortKey", key), { flush: "sync" });
watch(() => ui.sortAsc, asc => preferences.setPortable("pkp.sortAsc", asc ? "1" : "0"), { flush: "sync" });

// The list follows the words of the box; conditions alone do not refetch it
// (FilesSearch answers them from the index, see below).
let queryTimer: number | undefined;
watch(listQuery, () => {
  clearTimeout(queryTimer);
  if (!drive.status?.configured || !indexReady.value || restoring || (ui.view === "all" && ui.scope === "accounts")) return;
  const serial = listSerial;
  const context = listContextVersion;
  const version = recentRefreshVersion;
  queryTimer = setTimeout(() => {
    if (serial !== listSerial || context !== listContextVersion) return;
    if (ui.view === "recent" && ui.route === "files" && !localSearchShown.value) {
      if (version === recentRefreshVersion && !recentRefreshPromise) void refreshRecentPage();
    } else void reload(false);
  }, 250);
});

/* ---------- Local Search ---------- */

/**
 * FilesSearch stands in for the list while the box has conditions (Type,
 * Size, Time, Playback…) and the index can answer them. Everything here reads
 * this computer's index (SearchIndex): no model, nothing sent anywhere.
 */
export const localSearchShown = computed(() => !(ui.view === "all" && ui.scope === "accounts") && (localSearch.force || !!(localSearch.range?.account === currentId.value && (localSearch.range.folderId || localSearch.range.ids)) || (searchParse.value.filtered && indexReady.value)));

export const localSearch = reactive({
  /** The box text and account the result answers. */
  text: "",
  account: "",
  loading: false,
  error: "",
  result: null as AISearchResult | null,
  /** Ticked rows (ids), for Organize These. */
  picked: [] as string[],
  range: null as { account: string; ids?: string[]; folderId?: string; under: string } | null,
  force: false,
});

watch(() => {
  const request = listRequest(0, "");
  const query = indexReady.value || ui.view === "recent";
  if (!query) request.query = "";
  return JSON.stringify([currentId.value, accounts.switching, ui.scope, request, localSearchShown.value && (ui.view === "recent" || !!request.query)]);
}, () => {
  overlayPlace = null;
  listContextVersion++;
  recentReadSerial++;
  listSerial++;
  recentRefreshVersion++;
  recentRefreshPromise = null;
  pendingMore = null;
  moreFetching = false;
  drive.listLoading = false;
  drive.loadingMore = false;
}, { flush: "sync" });

watch(() => ui.route, (route, previous) => {
  const wasAvailable = previous === "files" || previous === "viewer" || previous === "player";
  if (!wasAvailable || ui.view !== "recent" || recentListAvailable()) return;
  recentReadSerial++;
  listSerial++;
  recentRefreshVersion++;
  recentRefreshPromise = null;
  pendingMore = null;
  moreFetching = false;
  drive.listLoading = false;
  drive.loadingMore = false;
}, { flush: "sync" });

watch(() => ui.route, (route, previous) => {
  if (route === "files" && (previous === "viewer" || previous === "player") && overlayPlace?.changed) {
    const saved = overlayPlace;
    void nextTick(() => {
      if (overlayPlace === saved && saved.context === listContextVersion && ui.route === "files") filesPlace.restore(saved.anchor);
      if (overlayPlace === saved) overlayPlace = null;
    });
  } else if (route !== "files" && route !== "viewer" && route !== "player") {
    overlayPlace = null;
  }
}, { flush: "sync" });

let advancedList: { account: string; view: LibraryView } | null = null;
watch(localSearchShown, (shown) => {
  if (shown) advancedList = { account: currentId.value, view: ui.view };
}, { flush: "sync" });

watch(localSearchShown, (shown, was) => {
  if (shown || !was || advancedList?.account !== currentId.value || advancedList.view !== ui.view || !listQuery.value || !indexReady.value || restoring || enteringAccount || !drive.status?.configured || accounts.switching || (ui.view === "all" && ui.scope === "accounts")) return;
  clearTimeout(queryTimer);
  if (ui.view === "recent") {
    if (recentListAvailable()) void refreshRecentPage();
  } else void reload(false);
});




watch(indexReady, (ready) => {
  if (ready || ui.view !== "recent") return;
  listContextVersion++;
  recentReadSerial++;
  listSerial++;
  recentRefreshVersion++;
  recentRefreshPromise = null;
  pendingMore = null;
  moreFetching = false;
  drive.listLoading = false;
  drive.loadingMore = false;
}, { flush: "sync" });

watch(recentOnScreen, (on, was) => {
  if (on && !was && indexReady.value && document.visibilityState === "visible" && !restoring && !enteringAccount) void refreshRecentPage();
});


watch([videoWorksShown, () => ui.route], ([shown, route]) => {
  if (!shown || route !== "files") cancelMediaLibraryLoad();
}, { flush: "sync" });

/** SearchIndex answers at most 200 rows; a filter page shows them all. */
const LOCAL_SEARCH_LIMIT = 200;

let localSerial = 0;

/** runLocalSearch asks the index for the box's conditions; a later run wins. */
export async function runLocalSearch(): Promise<void> {
  searchRevision.value += 1;
  const parsed = searchParse.value;
  const account = currentId.value;
  if (!localSearchShown.value || !indexReady.value || !account) return;
  const serial = ++localSerial;
  const text = ui.query;
  localSearch.loading = true;
  localSearch.error = "";
  try {
    const range = localSearch.range?.account === account ? localSearch.range : null;
    const result = await DriveService.SearchIndex(account, {
      ...parsed.query,
      ...(!parsed.filtered && ui.category !== "all" ? { category: ui.category === "other" ? "otherfiles" : ui.category } : {}),
      ...(range?.ids ? { ids: range.ids } : {}),
      ...(range?.folderId && range.under === parsed.query.under ? { folderId: range.folderId } : {}),
      limit: parsed.query.limit || LOCAL_SEARCH_LIMIT,
    });
    if (serial !== localSerial) return;
    const ids = new Set((result.hits ?? []).map((h) => h.id));
    if (localSearch.account !== account) localSearch.picked = [];
    localSearch.picked = localSearch.picked.filter((id) => ids.has(id));
    localSearch.result = result;
    localSearch.text = text;
    localSearch.account = account;
  } catch (err) {
    if (serial !== localSerial) return;
    localSearch.error = errorText(err);
  } finally {
    if (serial === localSerial) localSearch.loading = false;
  }
}

let localTimer: number | undefined;
watch([() => ui.query, () => localSearch.force, () => localSearch.range, () => ui.category, currentId, indexReady, () => drive.indexProgress?.syncedAt], () => {
  clearTimeout(localTimer);
  localSerial += 1;
  localSearch.loading = false;
  if (!ui.query.trim() && !currentSavedSearch.value) {
    localSearch.force = false;
    localSearch.range = null;
  }
  if (!localSearchShown.value || restoring) {
    // A box without conditions: the result is stale, and late answers are dropped.
    if (!localSearchShown.value) {
      localSerial++;
      localSearch.loading = false;
    }
    return;
  }
  localTimer = setTimeout(() => void runLocalSearch(), 250);
});

/** The ticked rows of the result, in its order. */
export const localSearchPicked = computed<AISearchHit[]>(() => {
  const picked = new Set(localSearch.picked);
  return (localSearch.result?.hits ?? []).filter((h) => picked.has(h.id));
});

export function toggleLocalPick(id: string): void {
  const at = localSearch.picked.indexOf(id);
  if (at >= 0) localSearch.picked.splice(at, 1);
  else localSearch.picked.push(id);
}

/**
 * openLocalSearch shows the file page searching for `text` across the
 * drive (AI Assistant's Find the Last Unfinished Video): the conditions open FilesSearch.
 */
export function openLocalSearch(text: string, keepRange = false): void {
  if (!leaveSavedHistory(() => openLocalSearch(text, keepRange))) return;
  localSearch.force = false;
  if (!keepRange) localSearch.range = null;
  const moved = ui.view !== "all" || ui.scope === "accounts" || drive.trail.length > 0;
  if (ui.scope === "accounts") ui.scope = "folder";
  ui.view = "all";
  ui.route = "files";
  ui.query = text;
  if (!moved) return;
  drive.trail = [];
  clearSelection();
  void reload(true);
}

type SavedHistoryDialog = { kind: "rename" | "delete" | "leave"; account: string; id: string; name: string; delivery?: number; deferDiscard?: boolean };
export const savedHistory = reactive({ account: "", id: "", baseline: null as SavedSearch | null, error: "", dialog: null as SavedHistoryDialog | null });
export const savedHistoryFocus = reactive({ serial: 0 });
let savedHistoryNext: (() => void) | null = null;
let savedHistoryCancel: (() => void) | null = null;

export const currentSavedSearch = computed(() => savedHistory.account === currentId.value && savedSearches.account === currentId.value
  ? savedSearches.items.find((item) => item.id === savedHistory.id) : undefined);

function savedHistoryDefinition(): { query: string; range: SavedSearchRange | null; category: SavedSearchCategory } {
  const range = localSearch.range?.account === currentId.value ? localSearch.range : null;
  return {
    query: ui.query,
    range: range?.folderId && range.under === searchParse.value.query.under ? { folderId: range.folderId, under: range.under } : null,
    category: searchParse.value.filtered ? "all" : ui.category,
  };
}

export const savedHistoryCanSave = computed(() => !!currentId.value && !!ui.query.trim() && !(localSearch.range?.account === currentId.value && localSearch.range.ids !== undefined));
export const savedHistoryDirty = computed(() => {
  const baseline = savedHistory.baseline;
  if (!currentSavedSearch.value || !baseline) return false;
  const draft = savedHistoryDefinition();
  return draft.query.trim() !== baseline.query.trim() || draft.category !== baseline.category || (draft.range?.folderId ?? "") !== (baseline.range?.folderId ?? "");
});

function bindSavedHistory(item: SavedSearch): void {
  Object.assign(savedHistory, { account: currentId.value, id: item.id, baseline: { ...item, range: item.range ? { ...item.range } : null }, error: "" });
}

function detachSavedHistory(): void {
  Object.assign(savedHistory, { account: "", id: "", baseline: null, error: "" });
}

/** Keep the stored ID through condition edits; applying a definition never writes storage. */
function applySavedHistory(item: SavedSearch): void {
  localSerial += 1;
  clearTimeout(localTimer);
  localSearch.result = null;
  localSearch.picked = [];
  localSearch.error = "";
  localSearch.loading = false;
  localSearch.range = item.range ? { account: currentId.value, ...item.range } : null;
  clearSelection();
  ui.category = item.category;
  ui.scope = "folder";
  ui.view = "all";
  drive.trail = [];
  ui.route = "files";
  ui.workspace = "files";
  ui.query = item.query;
  localSearch.force = true;
  searchRevision.value += 1;
  bindSavedHistory(item);
  void nextTick(() => {
    clearTimeout(localTimer);
    void runLocalSearch();
  });
}

function savedHistoryFailure(error: unknown): false {
  savedHistory.error = error instanceof Error ? error.message : String(error);
  return false;
}

function validateSavedHistoryDraft(): void {
  if (!ui.query.trim()) throw new Error(t("请输入搜索条件"));
  if (!savedHistoryCanSave.value) throw new Error(t("按勾选项目筛选的条件无法保存为动态搜索，请先移除范围限制。"));
}

export function saveSavedHistoryChanges(): boolean {
  const item = currentSavedSearch.value;
  if (!item) return savedHistoryFailure(t("未找到该已保存搜索，请重新打开列表"));
  try {
    validateSavedHistoryDraft();
    const draft = savedHistoryDefinition();
    const updated = updateSavedSearch(currentId.value, item.id, draft.query, draft.range, draft.category);
    bindSavedHistory(updated);
    return true;
  } catch (error) { return savedHistoryFailure(error); }
}

export function discardSavedHistoryChanges(): void {
  const item = currentSavedSearch.value;
  if (item) applySavedHistory(item);
}

export function saveSavedHistoryAs(name: string): boolean {
  try {
    validateSavedHistoryDraft();
    const draft = savedHistoryDefinition();
    const item = saveSearch(currentId.value, name, draft.query, draft.range, draft.category);
    bindSavedHistory(item);
    return true;
  } catch (error) { return savedHistoryFailure(error); }
}

/** Synchronous navigation stays synchronous until a dirty saved definition needs a decision. */
function leaveSavedHistory(next: () => void, delivery?: number, deferDiscard = false): boolean {
  if (!savedHistoryDirty.value) { detachSavedHistory(); return true; }
  if (savedHistory.dialog?.kind === "leave") return false;
  const item = currentSavedSearch.value!;
  savedHistoryNext = next;
  savedHistory.error = "";
  savedHistory.dialog = { kind: "leave", account: currentId.value, id: item.id, name: item.name, delivery, deferDiscard };
  return false;
}

function waitSavedHistoryLeave(delivery?: number, deferDiscard = false): Promise<boolean> {
  if (!savedHistoryDirty.value) {
    if (!deferDiscard) detachSavedHistory();
    return Promise.resolve(true);
  }
  if (savedHistory.dialog?.kind === "leave") return Promise.resolve(false);
  // macOS 12 WebKit lacks Promise.withResolvers.
  return new Promise((resolve) => {
    savedHistoryCancel = () => resolve(false);
    leaveSavedHistory(() => resolve(true), delivery, deferDiscard);
  });
}

export async function resolveSavedHistoryLeave(choice: "save" | "discard" | "stay"): Promise<void> {
  const dialog = savedHistory.dialog;
  if (dialog?.kind !== "leave" || dialog.account !== currentId.value) return;
  if (dialog.delivery && choice !== "stay") {
    const pending = await MenuBarService.OpenPending(dialog.delivery).catch(() => false);
    if (savedHistory.dialog !== dialog) return;
    if (!pending || appLocked.value || accounts.switching) choice = "stay";
  }
  if (choice === "save" && !saveSavedHistoryChanges()) return;
  const next = savedHistoryNext;
  const cancel = savedHistoryCancel;
  savedHistoryCancel = null;
  savedHistoryNext = null;
  savedHistory.dialog = null;
  savedHistory.error = "";
  if (choice === "stay" || dialog.account !== currentId.value) { cancel?.(); return; }
  // A viewer switch may still be refused by Go. clearSession owns discard
  // only after the backend has accepted this exact delivery.
  if (!dialog.deferDiscard) {
    if (choice === "discard") discardSavedHistoryChanges();
    detachSavedHistory();
  }
  next?.();
}

export function openSavedSearch(id: string, edit = false): void {
  if (!currentId.value || accounts.switching) return;
  if (savedSearches.account !== currentId.value) loadSavedSearches(currentId.value);
  const item = savedSearches.items.find((entry) => entry.id === id);
  if (!item) { savedHistoryFailure(t("未找到该已保存搜索，请重新打开列表")); return; }
  if (savedHistory.id === id && savedHistory.account === currentId.value) {
    if (!savedHistoryDirty.value && !edit) applySavedHistory(item);
    else ui.route = "files";
    if (edit) savedHistoryFocus.serial += 1;
    return;
  }
  if (!leaveSavedHistory(() => openSavedSearch(id, edit))) return;
  applySavedHistory(item);
  if (edit) savedHistoryFocus.serial += 1;
}

export function openSavedHistoryDialog(kind: "rename" | "delete", id: string): void {
  const item = savedSearches.account === currentId.value ? savedSearches.items.find((entry) => entry.id === id) : undefined;
  if (!item) return;
  savedHistory.error = "";
  savedHistory.dialog = { kind, account: currentId.value, id, name: item.name };
}

export function closeSavedHistoryDialog(): void {
  if (savedHistory.dialog?.kind === "leave") { resolveSavedHistoryLeave("stay"); return; }
  savedHistory.dialog = null;
  savedHistory.error = "";
}

export function renameSavedHistory(name: string): boolean {
  const dialog = savedHistory.dialog;
  if (dialog?.kind !== "rename" || dialog.account !== currentId.value) return false;
  try {
    renameSavedSearch(dialog.account, dialog.id, name);
    if (savedHistory.baseline?.id === dialog.id) savedHistory.baseline.name = name.trim();
    closeSavedHistoryDialog();
    return true;
  } catch (error) { return savedHistoryFailure(error); }
}

export function deleteSavedHistory(): boolean {
  const dialog = savedHistory.dialog;
  if (dialog?.kind !== "delete" || dialog.account !== currentId.value) return false;
  try {
    removeSavedSearch(dialog.account, dialog.id);
    if (savedHistory.id === dialog.id) detachSavedHistory();
    closeSavedHistoryDialog();
    return true;
  } catch (error) { return savedHistoryFailure(error); }
}

watch(currentId, () => {
  savedHistoryCancel?.();
  savedHistoryCancel = null;
  savedHistoryNext = null;
  savedHistory.dialog = null;
  detachSavedHistory();
});
watch(() => savedSearches.items, () => {
  if (savedHistory.id && savedSearches.account === savedHistory.account && !savedSearches.items.some((item) => item.id === savedHistory.id)) detachSavedHistory();
});

export const localSearchSelectionCount = computed(() => localSearch.range?.account === currentId.value ? localSearch.range.ids?.length : undefined);

export function clearLocalSearchRange() {
  localSearch.range = null;
  void runLocalSearch();
}

/** Re-run the original source query locally, not just its preview rows. */
export function openAssistantSearch(query: AIQuery): void {
  if (!idle() || assistant.account !== currentId.value) return;
  if (!leaveSavedHistory(() => openAssistantSearch(query))) return;
  localSearch.result = null;
  localSearch.picked = [];
  localSearch.range = {
    account: currentId.value,
    ...(query.ids !== undefined ? { ids: query.ids.slice() } : {}),
    ...(query.folderId ? { folderId: query.folderId } : {}),
    under: query.under,
  };
  openLocalSearch(searchText(query), true);
  void nextTick(() => {
    clearTimeout(localTimer);
    void runLocalSearch();
  });
}

/**
 * searchPreview is the ⌘K dropdown's instant results: up to six hits for
 * the box as typed, from the index; nothing before it is ready, nothing on
 * a failure (the dropdown is a shortcut, the page says what went wrong).
 */
export async function searchPreview(text: string): Promise<AISearchHit[]> {
  const account = currentId.value;
  if (!indexReady.value || !account || !text.trim()) return [];
  const { query } = parseSearch(text, new Date());
  try {
    const result = await DriveService.SearchIndex(account, { ...query, aggregate: null, limit: 6 });
    return account === currentId.value ? (result.hits ?? []).slice(0, 6) : [];
  } catch {
    return [];
  }
}

/**
 * Rename by Rule (SelectionBar): the entries the sheet renames, [] while it is
 * closed. The sheet only previews; openRenamePlan makes the plan the user
 * confirms on the assistant page.
 */
export const renameSheet = reactive({ entries: [] as Entry[] });

/* ---------- What's Here (folder stats in Details) ---------- */

/**
 * folderStats reads what a folder of the account on screen holds at any
 * depth ("" = the whole drive), from the index. A refusal (index not ready,
 * folder gone) comes back as its text, for the card to say in place.
 */
export async function folderStats(folderId: string): Promise<{ account: string; stats: FolderStats | null; error: string }> {
  const account = currentId.value;
  try {
    return { account, stats: await DriveService.FolderStats(account, folderId), error: "" };
  } catch (err) {
    return { account, stats: null, error: errorText(err) };
  }
}

/* ---------- Folder Cover ---------- */

/** A folder's cover with Go's nil slice normalised. */
export type Cover = Omit<FolderCover, "items"> & { items: Entry[] };

/**
 * The folder cards' covers for the account on screen, by folder id (Go
 * FolderCovers, from the index). A card asks for its own while it is on
 * screen (showCover). An index pass makes every cover stale: the cards on
 * screen read theirs again while still showing the old one, so a folder
 * that did not change never blinks. Another account starts empty.
 */
export const folderCovers = reactive(new Map<string, Cover>());
const coversShown = new Set<string>();
// Only off-screen covers compete for space. Keep a few screens warm for
// reverse scrolling, even when navigating through thousands of folders.
const spareCovers = new Set<string>();
const maxSpareCovers = 200;
// The stamp each cover was last asked at, set when the request goes out so
// a card scrolling out and back in meanwhile does not ask twice.
const coverAsked = new Map<string, string>();
const coverQueue = new Set<string>();
let coverFlush = false;
let coversAccount = "";

// "" while the index cannot answer (not walked yet, or rebuilding).
const coverStamp = computed(() => (indexReady.value ? `${currentId.value} ${drive.indexProgress?.syncedAt ?? ""}` : ""));

/** showCover tells the store a folder card came on screen (or left it). */
export function showCover(id: string, shown: boolean) {
  if (!shown) {
    if (!coversShown.delete(id)) return;
    coverQueue.delete(id);
    if (coverAsked.has(id) || folderCovers.has(id)) spareCovers.add(id);
    if (spareCovers.size > maxSpareCovers) forgetSpareCover(spareCovers.values().next().value);
    return;
  }
  spareCovers.delete(id);
  coversShown.add(id);
  askCover(id);
}

function forgetSpareCover(id: string) {
  spareCovers.delete(id);
  folderCovers.delete(id);
  coverAsked.delete(id);
}

function clearFolderCovers() {
  folderCovers.clear();
  coverAsked.clear();
  spareCovers.clear();
  coverQueue.clear();
}

function askCover(id: string) {
  const stamp = coverStamp.value;
  if (!stamp || coverAsked.get(id) === stamp) return;
  coverQueue.add(id);
  if (coverFlush) return;
  coverFlush = true;
  // The cards entering in one layout pass go out as one call.
  setTimeout(() => void flushCovers(), 0);
}

async function flushCovers() {
  coverFlush = false;
  const ids = [...coverQueue];
  coverQueue.clear();
  const stamp = coverStamp.value;
  const account = currentId.value;
  const at = epoch;
  if (!stamp || !ids.length) return;
  for (const id of ids) coverAsked.set(id, stamp);
  let covers: FolderCover[];
  try {
    covers = (await DriveService.FolderCovers(account, ids)) ?? [];
  } catch {
    if (at !== epoch || account !== currentId.value) return;
    // Asked again at the next stamp (the index readying or a pass ending).
    for (const id of ids) if (coverAsked.get(id) === stamp) coverAsked.delete(id);
    return;
  }
  if (at !== epoch || account !== currentId.value) return;
  for (const c of covers) {
    // A later index pass or eviction can overtake the request.
    if (coverAsked.get(c.id) === stamp) folderCovers.set(c.id, { ...c, items: c.items ?? [] });
  }
}

watch(coverStamp, () => {
  if (coversAccount !== currentId.value) {
    coversAccount = currentId.value;
    clearFolderCovers();
  }
  for (const id of coversShown) askCover(id);
});

/**
 * trailTo is the breadcrumb of a folder of the account on screen, its own
 * crumb last ([] = the root): from the page when the folder is on it, else
 * read from Go (a search result's folder). null when it could not be read.
 */
export async function trailTo(folderId: string, name: string): Promise<Crumb[] | null> {
  if (!folderId) return [];
  const crumbs = drive.trail.map((c) => ({ id: c.id, name: c.name }));
  const here = crumbs.findIndex((c) => c.id === folderId);
  if (ui.view === "all" && here >= 0) return crumbs.slice(0, here + 1);
  if (ui.view === "all" && !listQuery.value && drive.entries.some((e) => e.id === folderId)) return [...crumbs, { id: folderId, name }];
  const trail = await run(t("读取文件夹路径"), () => DriveService.FolderTrail(folderId));
  return trail ? trail.map((c) => ({ id: c.id, name: c.name })) : null;
}

/** The file page's Type chips: Other is every file none of the named chips takes. */
export function matchesCategory(entry: Entry, category: CategoryFilter): boolean {
  if (category === "all") return true;
  if (category === "other") {
    return !["video", "image", "document", "audio"].includes(entry.category);
  }
  return entry.category === category;
}

let fileNames: Intl.Collator | undefined;

/** sortEntries returns a sorted copy; `rows` is left as it came. */
export function sortEntries(rows: Iterable<Entry>, key: SortKey, asc: boolean): Entry[] {
  const dir = asc ? 1 : -1;
  if (key === "name") {
    const { compare } = fileNames ??= new Intl.Collator("zh");
    return [...rows].sort((a, b) => compare(a.name, b.name) * dir);
  }
  if (key === "size") return [...rows].sort((a, b) => (a.size - b.size) * dir);
  // Parse once per row, not twice per comparison. Invalid dates remain ties.
  return Array.from(rows, entry => ({ entry, time: Date.parse(entry.modifiedTime) }))
    .sort((a, b) => (a.time - b.time || 0) * dir)
    .map(row => row.entry);
}

/**
 * visible is the page as the list shows it. Indexed pages arrive already
 * filtered and sorted; a live page is filtered and sorted here, which is
 * also what makes the search box useful while the index is still building.
 */
const visible = computed(() => {
  if (!drive.live) return drive.entries;
  const needle = listQuery.value.toLowerCase();
  const rows = !needle && ui.category === "all" ? drive.entries : drive.entries.filter(
    (e) => matchesCategory(e, ui.category) && (!needle || e.name.toLowerCase().includes(needle)),
  );
  return sortEntries(rows, ui.sortKey, ui.sortAsc);
});

// Partition in one pass. A single section already has the drawing order.
const sections = computed(() => {
  const folders: Entry[] = [], files: Entry[] = [];
  for (const entry of visible.value) (entry.folder ? folders : files).push(entry);
  return { folders, files };
});
export const visibleFolders = computed(() => sections.value.folders);
export const visibleFiles = computed(() => sections.value.files);
/** Every visible row in the order the page draws them: folders, then files. */
const visibleOrder = computed(() => {
  const { folders, files } = sections.value;
  return !folders.length ? files : !files.length ? folders : folders.concat(files);
});

/* ---------------- selection & the context column ---------------- */

// One lazy index in display order for navigation, picks and the inspector.
// A live filter can hide a listed file without removing it from drive.entries.
export const entryIndex = computed(() => {
  const positions = new Map<string, number>();
  const rows = visibleOrder.value;
  for (let i = rows.length - 1; i >= 0; i--) positions.set(rows[i].id, i);
  return positions;
});

export function listedEntry(id: string): Entry | undefined {
  const index = entryIndex.value.get(id);
  if (index !== undefined) return visibleOrder.value[index];
  if (drive.live) return drive.entries.find(entry => entry.id === id);
}

const pickedSet = computed(() => new Set(drive.picked));

export function isPicked(entry: Entry): boolean {
  return pickedSet.value.has(entry.id);
}

/**
 * The picked entries the page still shows, in drawing order. A filter or
 * sort change can hide picked rows; batch actions only ever touch what the
 * user can see.
 */
export const pickedEntries = computed(() => {
  if (!drive.picked.length) return [];
  const rows = visibleOrder.value;
  const picked = pickedSet.value;
  // Scan dense selections and overlapping pages in display order. For
  // sparse selections only sort the picked positions, not the whole list.
  if (picked.size > 64 || entryIndex.value.size !== rows.length) return rows.filter(entry => picked.has(entry.id));
  const index = entryIndex.value;
  const positions: number[] = [];
  for (const id of picked) {
    const at = index.get(id);
    if (at !== undefined) positions.push(at);
  }
  return positions.sort((a, b) => a - b).map(at => rows[at]);
});

/**
 * setPicked replaces the selection. A different set brings
 * up Details and an empty one Overview; picking the set that is already picked
 * changes nothing, so an Overview the user chose stays until the set itself
 * changes. The column only changes what it shows: nothing here resizes,
 * reflows or scrolls the file page.
 */
function setPicked(ids: string[], anchor: string) {
  const changed = ids.length !== drive.picked.length || ids.some((id) => !pickedSet.value.has(id));
  drive.picked = ids;
  drive.pickAnchor = anchor;
  if (changed) ui.panelTab = ids.length ? "details" : "overview";
  syncDetail();
}

/** select picks exactly this entry. */
export function select(entry: Entry) {
  setPicked([entry.id], entry.id);
}

/** togglePick adds or removes one entry, keeping the rest (⌘/Ctrl-click, the pick box). */
export function togglePick(entry: Entry) {
  setPicked(pickedSet.value.has(entry.id) ? drive.picked.filter((id) => id !== entry.id) : [...drive.picked, entry.id], entry.id);
}

/** pickRange extends the selection from the anchor to this entry (⇧-click), in drawing order. */
export function pickRange(entry: Entry) {
  const rows = visibleOrder.value;
  const index = entryIndex.value;
  const from = index.get(drive.pickAnchor);
  const to = index.get(entry.id);
  if (from === undefined || to === undefined) {
    select(entry);
    return;
  }
  const range = rows.slice(Math.min(from, to), Math.max(from, to) + 1).map((e) => e.id);
  const included = new Set(range);
  const kept = drive.picked.filter((id) => !included.has(id));
  setPicked([...kept, ...range], drive.pickAnchor);
}

/** pickAll selects every row on the page (⌘/Ctrl-A). */
export function pickAll() {
  const ids = visibleOrder.value.map((e) => e.id);
  setPicked(ids, ids[0] ?? "");
}

/** clearSelection drops every pick; the column goes back to Overview. */
export function clearSelection() {
  setPicked([], "");
}

// A new filter or search is a new scope: the column goes back to Overview, and
// picks the new scope hides are dropped once the rows are in.
watch([() => ui.category, () => ui.query.trim()], () => {
  ui.panelTab = "overview";
});

watch(sections, () => {
  if (!drive.picked.length) return;
  const shown = entryIndex.value;
  const kept = drive.picked.filter((id) => shown.has(id));
  if (kept.length === drive.picked.length) return;
  drive.picked = kept;
  if (!kept.includes(drive.pickAnchor)) drive.pickAnchor = kept[0] ?? "";
  if (!kept.length) ui.panelTab = "overview";
  syncDetail();
});

/**
 * Details describes one entry in full; with several picked it sums them up
 * instead. While the viewer is up it describes the file being viewed, which
 * may not be in the list (a search hit, a transfer's file).
 */
function syncDetail() {
  const only = drive.picked.length === 1 ? listedEntry(drive.picked[0]) : undefined;
  const viewed = ui.route === "viewer" && drive.picked.every((id) => id === viewer.entry?.id) ? viewer.entry : null;
  const target = only ?? viewed;
  if (target) inspect(target);
  else forgetDetail();
}

function inspect(entry: Entry) {
  if (drive.selectedId === entry.id && (drive.detail?.id === entry.id || drive.detailLoading)) return;
  drive.selectedId = entry.id;
  drive.detail = null;
  void loadDetail(entry);
}

let detailSerial = 0;

function forgetDetail() {
  detailSerial += 1;
  drive.selectedId = "";
  drive.detail = null;
  drive.detailLoading = false;
  drive.detailError = "";
}

/**
 * loadDetail fills in what only FileDetail knows. Picking A and at once B
 * must not let A's late answer land on B, nor one account's on another's:
 * the answer has to belong to the latest request of the same account. The
 * wait and a failure are told in the column, not as a toast.
 */
async function loadDetail(entry: Entry) {
  const serial = ++detailSerial;
  const account = accountKey();
  drive.detailLoading = true;
  drive.detailError = "";
  try {
    const detail = await DriveService.FileDetail(entry.id);
    if (serial !== detailSerial || account !== accountKey()) return;
    drive.detail = detail;
  } catch (err) {
    if (serial !== detailSerial || (await sessionLost())) return;
    drive.detailError = errorText(err);
  } finally {
    if (serial === detailSerial) drive.detailLoading = false;
  }
}

/** retryDetail asks FileDetail again for the entry Details shows. */
export function retryDetail() {
  const entry = listedEntry(drive.selectedId) ?? (viewer.entry?.id === drive.selectedId ? viewer.entry : undefined);
  if (entry) void loadDetail(entry);
}

/** setPanelOpen shows or puts away the right column; the choice is kept across launches. */
export function setPanelOpen(open: boolean) {
  ui.panelOpen = open;
  preferences.setPortable("pkp.panel", open ? "1" : "0");
}


/**
 * showInfo is View Info and ⌘/Ctrl-I: the column comes back if it was put
 * away and shows Details. This is an explicit layout change, unlike picking;
 * under 960px it opens the Info page.
 */
export function showInfo() {
  setPanelOpen(true);
  ui.panelTab = "details";
  if (workspaceQuery.matches) ui.workspace = "info";
}

/* ---------------- file operations ---------------- */

function patchEntry(id: string, patch: Partial<Entry>) {
  const row = drive.entries.find((e) => e.id === id);
  if (row) Object.assign(row, patch);
  if (drive.detail?.id === id) Object.assign(drive.detail, patch);
}

function ids(entries: Entry[]): string[] {
  return entries.map((e) => e.id);
}

function applyStarred(targets: string[], starred: boolean) {
  const selected = new Set(targets);
  for (const row of drive.entries) if (selected.has(row.id)) row.starred = starred;
  if (drive.detail && selected.has(drive.detail.id)) drive.detail.starred = starred;
  if (localSearch.account === currentId.value) {
    for (const hit of localSearch.result?.hits ?? []) if (selected.has(hit.id)) hit.starred = starred;
  }
  if (ui.view === "starred" && !starred) {
    removeEntries(targets);
  }
}

export function setStarred(entries: Entry[], starred: boolean) {
  return queueFileAction(starred ? "star" : "unstar", entries);
}

export function toggleStar(entry: Entry) {
  return setStarred([entry], !entry.starred);
}

export async function rename(entry: Entry, name: string) {
  const updated = await run(t("重命名"), () => DriveService.RenameFile(entry.id, name));
  if (updated) patchEntry(entry.id, { name: updated.name });
  return !!updated;
}


/** removalSize is what deleting `entries` for good frees, as far as the list knows. */
export function removalSize(entries: Entry[]): number {
  return entries.reduce((sum, e) => sum + (e.size > 0 ? e.size : 0), 0);
}

/** freedText is the 「Free X Now」 of a permanent-delete confirm. */
export function freedText(entries: Entry[]): string {
  const size = removalSize(entries);
  return size > 0 ? t("立即释放 {size}", { size: bytes(size) }) : t("立即释放它们占用的空间");
}

type FileAction = "trash" | "restore" | "delete" | "empty" | "move" | "copy" | "star" | "unstar";
const FILE_ACTION_LABEL: Record<FileAction, string> = {
  trash: N_("移到回收站"), restore: N_("还原"), delete: N_("彻底删除"), empty: N_("清空回收站"),
  move: N_("移动"), copy: N_("复制"), star: N_("加星标"), unstar: N_("取消星标"),
};

function fileScreenKey(): string {
  return JSON.stringify([accountKey(), ui.view, ui.scope, currentFolderId.value, ui.query, localSearch.range?.folderId ?? ""]);
}

function fileResultState(state: string): FileTaskItemState {
  switch (state) {
    case "done": case "failed": case "unprocessed": return state;
    default: return "unknown";
  }
}

function fileTaskNotice(task: FileTask) {
  const counts = taskCounts(task);
  let text = t("「{action}」已结束：{done} / {total} 项成功", { action: task.label, done: counts.done, total: counts.total });
  if (task.account !== currentId.value) text = t("「{account}」{text}", { account: task.accountName, text });
  notify(text, counts.failed ? "error" : counts.unknown || counts.unprocessed ? "info" : "success");
}

/** The queue holds immutable source/destination snapshots, never the live selection. */
async function queueFileAction(action: FileAction, entries: Entry[], parentId = "", destination = "", account = currentId.value): Promise<FileTask | undefined> {
  if (action !== "empty" && entries.length > REMOVE_LIMIT) {
    notify(t("一次最多处理 {n} 项，请缩小范围或取消部分勾选", { n: REMOVE_LIMIT }), "info");
    return;
  }
  if (!entries.length || !account) return;
  const snapshot = entries.map((entry) => ({ ...entry }));
  const screen = fileScreenKey();
  const submission = enqueueFileTask({
    account, accountName: accountName(account), action, label: t(FILE_ACTION_LABEL[action]), destination, target: parentId,
    items: snapshot, errorText,
    stop: () => DriveService.StopRemove(account),
    retry: (failed) => { void queueFileAction(action, snapshot.filter((entry) => failed.includes(entry.id)), parentId, destination, account); },
    run: async (task) => {
      const report: FileBatchReport = await DriveService.RunFileBatch({
        id: task.id, account, action, parentId,
        items: snapshot.map((entry) => ({ id: entry.id, name: entry.name, parentId: entry.parentId })),
      });
      const results = report.items ?? [];
      settleFileTask(task, results.map((item) => ({ id: item.id, state: fileResultState(item.state), error: item.error ? errorText(item.error) : "" })));
      if (account !== currentId.value) return;
      const done = results.filter((item) => item.state === "done");
      const doneIds = done.map((item) => item.id);
      if (action === "star" || action === "unstar") {
        applyStarred(doneIds, action === "star");
      } else if (screen === fileScreenKey()) {
        if (action === "trash" || action === "delete" || action === "empty" || (action === "restore" && ui.view === "trash") ||
          (action === "move" && ui.view === "all" && !wholeDrive.value && !ui.query.trim())) {
          removeEntries(doneIds);
        } else {
          for (const item of done) if (item.entry) patchEntry(item.id, item.entry);
        }
      }
      if ((action === "delete" || action === "empty") && doneIds.length) refreshQuotaSoon();
      if (ui.view === "trash") void loadTrashSummary();
    },
  });
  if (submission.created) void submission.finished.then(fileTaskNotice);
  return submission.finished;
}

export function trash(entries: Entry[]) {
  return queueFileAction("trash", entries);
}

export function restore(entries: Entry[]) {
  return queueFileAction("restore", entries);
}

export function deleteForever(entries: Entry[]) {
  return queueFileAction("delete", entries);
}

/**
 * trashSummary is what Empty Trash would take, from the index: top-level
 * entries and the bytes of every trashed file. ready=false means unknown.
 */
export const trashSummary = reactive({ count: 0, size: 0, ready: false });
let trashSummaryAccount = "";

export async function loadTrashSummary() {
  const account = currentId.value;
  const screen = accountKey();
  if (account !== trashSummaryAccount) Object.assign(trashSummary, { count: 0, size: 0, ready: false });
  trashSummaryAccount = account;
  const summary = await DriveService.TrashSummary(account).catch(() => null);
  if (!summary || screen !== accountKey()) return;
  Object.assign(trashSummary, { count: summary.count, size: summary.size, ready: summary.ready });
}

/** Snapshot the confirmed bin now; a queued run must not include later arrivals. */
export async function emptyTrash() {
  const account = currentId.value;
  const entries = await run(t("正在读取回收站快照…"), () => DriveService.TrashSnapshot(account));
  if (entries) return queueFileAction("empty", entries, "", "", account);
}

/* ---------------- move & copy, and the folder to organize ---------------- */

/** trailPath names a folder by its trail from the root: "All Files / Work Files / Design Projects". */
export function trailPath(trail: Crumb[]): string {
  return [t("全部文件"), ...trail.map((c) => c.name)].join(" / ");
}

/**
 * The folder picker. It walks folders on its own trail, separate from the
 * page's, so choosing never navigates the file list. move / copy pick a
 * destination for `items`; organize picks the folder Media Organization works on;
 * cloudAdd picks where the Cloud Add sheet saves; cleanup picks the folder
 * Cleanup scans. A name typed in its search box is looked up across the drive;
 * New Folder makes a folder in the level on screen and walks into it.
 */
export const relocate = reactive({
  mode: "" as "" | "move" | "copy" | "cloudAdd" | "cleanup" | "sync" | "shareImport" | "assistant",
  account: "",
  error: "",
  items: [] as Entry[],
  trail: [] as Crumb[],
  folders: [] as Entry[],
  loading: false,
  working: false,
  query: "",
  results: [] as FolderChoice[],
  searching: false,
  /** False while the index is still being built: the drive cannot be searched yet. */
  searchable: true,
  /** The New Folder name row is open; creating while the server takes the name. */
  naming: false,
  creating: false,
});

let relocateSerial = 0;
let relocateSearchSerial = 0;
let relocateSearchTimer = 0;
let relocateChosen: ((trail: Crumb[]) => void) | null = null;

export function openSyncFolderPicker(account: string, folderId: string, choose: (trail: Crumb[]) => void) {
  closeRelocate();
  relocate.mode = "sync";
  relocate.account = account;
  relocateChosen = choose;
  void relocateTo(folderId ? [{ id: folderId, name: "" }] : []);
}

export function openShareFolderPicker(account: string, trail: Crumb[], choose: (trail: Crumb[]) => void) {
  closeRelocate();
  relocate.mode = "shareImport";
  relocate.account = account;
  relocateChosen = choose;
  void relocateTo(trail.map((crumb) => ({ ...crumb })));
}

export function openAssistantFolderPicker(onChosen?: () => void) {
  if (!currentId.value || accounts.switching || !idle() || relocate.mode) return;
  closeRelocate();
  const account = currentId.value;
  const screen = accountKey();
  const scope = assistant.scope;
  relocate.mode = "assistant";
  relocate.account = account;
  relocateChosen = (trail) => {
    if (account !== currentId.value || screen !== accountKey() || accounts.switching || !idle() || assistant.scope !== scope) return;
    assistant.scope = trail.length ? snapshotScope({ folder: trail }) : {};
    onChosen?.();
  };
  void relocateTo((scope.folder ?? []).map((crumb) => ({ ...crumb })));
}

watch(currentId, (id) => {
  if (relocate.mode === "assistant" && id !== relocate.account) closeRelocate();
}, { flush: "sync" });

export function openRelocate(mode: "move" | "copy", entries: Entry[]) {
  if (!entries.length) return;
  relocate.mode = mode;
  relocate.account = currentId.value;
  relocate.items = [...entries];
  relocate.working = false;
  void relocateTo([]);
}

function clearRelocateSearch() {
  relocateSearchSerial += 1;
  clearTimeout(relocateSearchTimer);
  relocate.query = "";
  relocate.results = [];
  relocate.searching = false;
}

export function closeRelocate() {
  relocateSerial += 1;
  clearRelocateSearch();
  relocate.mode = "";
  relocate.account = "";
  relocate.error = "";
  relocateChosen = null;
  relocate.items = [];
  relocate.trail = [];
  relocate.folders = [];
  relocate.loading = false;
  relocate.working = false;
  relocate.naming = false;
  relocate.creating = false;
}

/** relocateTo shows the folders under the last crumb of `trail` ([] = root), leaving any search. */
export async function relocateTo(trail: Crumb[]) {
  const serial = ++relocateSerial;
  clearRelocateSearch();
  relocate.naming = false;
  relocate.trail = trail;
  relocate.folders = [];
  relocate.error = "";
  relocate.loading = true;
  try {
    const account = relocate.account;
    if (relocate.mode === "sync" || relocate.mode === "shareImport") {
      const actual = await DriveService.SyncFolderTrail(account, trail.at(-1)?.id ?? "");
      if (serial !== relocateSerial) return;
      relocate.trail = actual ?? [];
    }
    const folders = relocate.mode === "sync" || relocate.mode === "shareImport" || relocate.mode === "assistant"
      ? await DriveService.SyncFolders(account, relocate.trail.at(-1)?.id ?? "")
      : await DriveService.ListFolders(trail.at(-1)?.id ?? "");
    if (serial !== relocateSerial) return;
    // Same collation as the page's name sort, so Documents/Photos/Movies read in pinyin order.
    relocate.folders = (folders ?? []).sort((a, b) => a.name.localeCompare(b.name, "zh"));
  } catch (error) {
    if (serial === relocateSerial) relocate.error = errorText(error);
  } finally {
    if (serial === relocateSerial) relocate.loading = false;
  }
}

/** searchRelocateFolders looks for folders anywhere in the drive, a moment after typing stops. */
export function searchRelocateFolders(query: string) {
  const serial = ++relocateSearchSerial;
  clearTimeout(relocateSearchTimer);
  relocate.query = query;
  relocate.naming = false;
  relocate.error = "";
  if (!query.trim()) {
    relocate.results = [];
    relocate.searching = false;
    return;
  }
  relocate.searching = true;
  relocateSearchTimer = window.setTimeout(async () => {
    try {
      const res = await DriveService.SearchFolders(relocate.account, query);
      if (serial !== relocateSearchSerial) return;
      relocate.searchable = res?.ready ?? true;
      // What is being moved or copied, and everything under it, is no
      // destination: a picked folder cannot be entered while browsing either.
      const picked = new Set(relocate.items.map((e) => e.id));
      const protectedScope = relocate.mode === "sync" || relocate.mode === "shareImport" || relocate.mode === "assistant";
      relocate.results = (res?.folders ?? []).filter(f => (!protectedScope || outsideCredentials(f)) && !f.trail?.some(c => picked.has(c.id)));
    } catch (error) {
      if (serial === relocateSearchSerial) relocate.error = errorText(error);
    } finally {
      if (serial === relocateSearchSerial) relocate.searching = false;
    }
  }, 200);
}

/** enterRelocateResult opens a search hit's folder and leaves the search. */
export function enterRelocateResult(folder: FolderChoice) {
  void relocateTo((folder.trail ?? []).map((c) => ({ id: c.id, name: c.name })));
}

/**
 * createRelocateFolder makes a folder in the level on screen and walks into
 * it, so it becomes the destination. It answers whether the server took the
 * name; on a refusal the name row stays open under the error notice.
 */
export async function createRelocateFolder(name: string): Promise<boolean> {
  if (relocate.creating || !relocate.mode || relocate.mode === "shareImport" || relocate.mode === "assistant") return false;
  const serial = relocateSerial;
  const parent = relocate.trail.map((c) => ({ ...c }));
  const parentId = parent.at(-1)?.id ?? "";
  const account = relocate.account;
  relocate.error = "";
  relocate.creating = true;
  let entry: Entry | undefined;
  try {
    entry = await DriveService.CreateFolder(account, parentId, name);
  } catch (error) {
    if (serial === relocateSerial) relocate.error = errorText(error);
  } finally {
    if (serial === relocateSerial) relocate.creating = false;
  }
  if (!entry) return false;
  notify(t("已新建文件夹「{name}」", { name: entry.name }), "success");
  // The page behind lists that folder: show the new one there too.
  if (account === currentId.value && ui.route === "files" && ui.view === "all" && !ui.query.trim() && !wholeDrive.value && currentFolderId.value === parentId) {
    void reload(false);
  }
  // Closed or walked elsewhere meanwhile: the folder is made, the picker stays where it is.
  if (serial === relocateSerial) void relocateTo([...parent, { id: entry.id, name: entry.name }]);
  return true;
}

export async function confirmRelocate() {
  const { mode, items } = relocate;
  if (!mode || relocate.working || relocate.creating || relocate.naming || relocate.loading || relocate.error || ((mode === "sync" || mode === "shareImport" || mode === "assistant") && relocate.query.trim())) return;
  if (mode === "sync" || mode === "shareImport" || mode === "assistant") {
    const trail = relocate.trail.map((c) => ({ ...c }));
    const choose = relocateChosen;
    closeRelocate();
    choose?.(trail);
    return;
  }
  if (mode === "cloudAdd") {
    cloudAdd.dest = relocate.trail.map((c) => ({ ...c }));
    closeRelocate();
    return;
  }
  if (mode === "cleanup") {
    const trail = relocate.trail.map((c) => ({ ...c }));
    closeRelocate();
    setCleanupScope(trail);
    return;
  }
  if (!items.length) return;
  const target = relocate.trail.at(-1);
  const targetId = target?.id ?? "";
  const where = target?.name ?? t("全部文件");
  const account = relocate.account;
  const snapshot = items.map((entry) => ({ ...entry }));
  closeRelocate();
  await queueFileAction(mode, snapshot, targetId, where, account);
}

/* ---------------- clipboard (copy / cut / paste) ---------------- */

export const clipboard = reactive({
  mode: "" as "" | "move" | "copy",
  account: "",
  items: [] as Entry[],
});

/** copyToClipboard records entries in the drive clipboard for pasting into a folder. */
export function copyToClipboard(mode: "move" | "copy", entries: Entry[]) {
  if (!entries.length || !currentId.value) return;
  clipboard.mode = mode;
  clipboard.account = currentId.value;
  clipboard.items = [...entries];
  notify(
    mode === "move"
      ? (entries.length === 1
          ? t("已剪切「{name}」，可在目标文件夹粘贴", { name: entries[0].name })
          : t("已剪切 {n} 项，可在目标文件夹粘贴", { n: entries.length }))
      : (entries.length === 1
          ? t("已复制「{name}」，可在目标文件夹粘贴", { name: entries[0].name })
          : t("已复制 {n} 项，可在目标文件夹粘贴", { n: entries.length })),
    "info",
  );
}

/** Whether the current view is a browsable folder that accepts pasting from the drive clipboard. */
export const canPasteHere = computed(
  () =>
    !!clipboard.mode &&
    clipboard.account === currentId.value &&
    clipboard.items.length > 0 &&
    ui.route === "files" &&
    ui.view === "all" &&
    !wholeDrive.value &&
    !ui.query.trim(),
);

/** pasteClipboard copies or moves the clipboard's entries into the current folder. */
export async function pasteClipboard(modeOverride?: "move" | "copy") {
  if (!canPasteHere.value) return;
  const mode = modeOverride ?? clipboard.mode;
  if (mode !== "move" && mode !== "copy") return;
  const items = [...clipboard.items];
  const targetId = currentFolderId.value;
  const where = trailPath(drive.trail);
  const pickedIds = new Set(items.map((e) => e.id));
  if (pickedIds.has(targetId) || drive.trail.some((c) => pickedIds.has(c.id))) {
    notify(mode === "move" ? t("不能移动到所选文件夹自身") : t("不能复制到所选文件夹自身"), "error");
    return;
  }
  if (items.some((e) => e.parentId === targetId)) {
    notify(t("所选项目已在这个文件夹里，请选择其他位置"), "info");
    return;
  }
  const account = clipboard.account;
  const snapshot = items.map((entry) => ({ ...entry }));
  // Submission closes the clipboard transaction; failures remain in its receipt.
  if (mode === "move") {
    clipboard.mode = "";
    clipboard.items = [];
  }
  await queueFileAction(mode, snapshot, targetId, where, account);
  // The pasted entries are new rows here: the queue removes the source rows
  // of a move and never adds a copy, so the destination is read again.
  if (account === currentId.value && currentFolderId.value === targetId && ui.route === "files" && ui.view === "all" && !ui.query.trim()) {
    await reload(false);
  }
}

/* ---------------- Extract Online ---------------- */

/**
 * The extraction sheet. It reads the archive first and lets the service's
 * answer decide what comes next: the contents to pick from, or a password
 * page that never shows the contents beside it. The password lives here
 * only while the sheet is open, for the listing and the extraction that
 * need it; closing drops it. The destination is the archive's folder or a
 * folder of the same account picked in the sheet's own folder browser.
 */
export type ExtractStage = "reading" | "password" | "failed" | "select" | "running" | "done" | "taskFailed";

export const extract = reactive({
  open: false,
  /** The account the archive belongs to; another account on screen closes the sheet. */
  account: "",
  entry: null as Entry | null,
  stage: "reading" as ExtractStage,
  password: "",
  passwordError: "",
  failure: null as Failure | null,
  items: [] as ArchiveItem[],
  /** Ticked items by path. */
  picked: [] as string[],
  /** The archive's folder (Current Folder); null until its trail is read. */
  here: null as Crumb[] | null,
  dest: "here" as "here" | "other",
  /** The folder last confirmed in the browser; kept while Current Folder is ticked again. */
  chosen: null as Crumb[] | null,
  /** Why Extract Selected did not start, said under the choices. */
  note: "",
  submitting: false,
  task: { id: "", files: 0, folder: "", place: "", progress: 0, fileId: "", error: "", stale: false },
  browser: {
    open: false,
    trail: [] as Crumb[],
    folders: [] as FolderChoice[],
    loading: false,
    error: "",
    query: "",
    results: [] as FolderChoice[],
    searching: false,
    /** false while the index is being built: the whole drive cannot be searched yet. */
    searchable: true,
  },
});

// extractSession ends with the sheet (or the account it was opened for);
// readSerial voids a listing overtaken by a newer one.
let extractSession = 0;
let readSerial = 0;

/** The folder the extraction goes to, from the root ([] = all files). */
export const extractTarget = computed<Crumb[] | null>(() => (extract.dest === "other" ? extract.chosen : extract.here));

/** openExtract starts online extraction for an archive of the account on screen. */
export function openExtract(entry: Entry) {
  if (entry.folder || entry.category !== "archive" || entry.trashed) return;
  closeExtract();
  const session = extractSession;
  Object.assign(extract, { open: true, account: currentId.value, entry, dest: "here", chosen: null, here: null });
  void DriveService.FolderTrail(entry.parentId)
    .then((trail) => {
      if (session === extractSession) extract.here = (trail ?? []).map((c) => ({ id: c.id, name: c.name }));
    })
    .catch(() => {
      if (session === extractSession) extract.note = t("无法读取压缩包所在文件夹，请选择其他文件夹。");
    });
  void readArchive("");
}

export function closeExtract() {
  extractSession += 1;
  clearTimeout(browserTimer);
  Object.assign(extract, {
    open: false,
    entry: null,
    stage: "reading",
    password: "",
    passwordError: "",
    failure: null,
    items: [],
    picked: [],
    note: "",
    submitting: false,
    task: { id: "", files: 0, folder: "", place: "", progress: 0, fileId: "", error: "", stale: false },
  });
  Object.assign(extract.browser, { open: false, trail: [], folders: [], loading: false, error: "", query: "", results: [], searching: false });
}

/** readArchive asks for the archive's contents; password is "" until the service wants one. */
export async function readArchive(password: string) {
  const entry = extract.entry;
  if (!entry) return;
  const session = extractSession;
  const serial = ++readSerial;
  const current = () => session === extractSession && serial === readSerial;
  extract.stage = "reading";
  extract.failure = null;
  try {
    const res = await DriveService.ArchiveContents(extract.account, entry.id, password);
    if (!current()) return;
    switch (res.status) {
      case "ok":
        extract.password = password;
        extract.passwordError = "";
        extract.items = res.items ?? [];
        extract.picked = extract.items.map((i) => i.path);
        if (extract.items.length) extract.stage = "select";
        else {
          extract.stage = "failed";
          extract.failure = { title: t("压缩包是空的"), detail: t("里面没有可以解压的文件。"), retry: false };
        }
        return;
      case "password":
      case "wrongPassword":
        extract.stage = "password";
        extract.passwordError = res.status === "wrongPassword" ? t("密码不正确，请检查后重试。") : "";
        return;
      case "running":
        showExtractTask(res.taskId, 0);
        return;
      default:
        extract.stage = "failed";
        extract.failure = failureOf(res.status, res.message);
    }
  } catch (err) {
    if (!current()) return;
    if (await sessionLost()) return closeExtract();
    if (!current()) return;
    extract.stage = "failed";
    extract.failure = failureOf("error", errorText(err));
  }
}

/** submitArchivePassword retries the listing with a password; an empty one sends nothing. */
export function submitArchivePassword(password: string) {
  if (!password) {
    extract.passwordError = t("请输入压缩包密码。");
    return;
  }
  void readArchive(password);
}

export function toggleExtractPick(path: string) {
  const picked = new Set(extract.picked);
  if (!picked.delete(path)) picked.add(path);
  extract.picked = extract.items.map((i) => i.path).filter((p) => picked.has(p));
  extract.note = "";
}

export function pickAllExtract(on: boolean) {
  extract.picked = on ? extract.items.map((i) => i.path) : [];
  extract.note = "";
}

/** setExtractHere goes back to current folder; the folder confirmed in the browser is kept for another switch. */
export function setExtractHere() {
  extract.dest = "here";
  extract.note = "";
}

/** openExtractBrowser shows the drive's folders in the sheet, from the folder last confirmed. */
export function openExtractBrowser() {
  extract.browser.open = true;
  extract.browser.query = "";
  extract.browser.results = [];
  extract.browser.searching = false;
  // The first time from the root; after that from the folder confirmed.
  void browseExtractTo(extract.chosen ?? []);
}

/** closeExtractBrowser returns to the sheet without changing the destination. */
export function closeExtractBrowser() {
  clearTimeout(browserTimer);
  extract.browser.open = false;
  extract.browser.query = "";
  extract.browser.results = [];
  extract.browser.searching = false;
}

let browserSerial = 0;
let browserTimer = 0;

/** browseExtractTo shows the folders under the last crumb of trail ([] = the root). */
export async function browseExtractTo(trail: Crumb[]) {
  const serial = ++browserSerial;
  const b = extract.browser;
  b.trail = trail;
  b.folders = [];
  b.error = "";
  b.loading = true;
  try {
    const folders = await DriveService.PickFolders(extract.account, trail.at(-1)?.id ?? "");
    if (serial !== browserSerial) return;
    b.folders = (folders ?? []).sort((x, y) => x.name.localeCompare(y.name, "zh"));
  } catch (err) {
    if (serial === browserSerial) b.error = errorText(err);
  } finally {
    if (serial === browserSerial) b.loading = false;
  }
}

/** searchExtractFolders looks for folders anywhere in the drive, a moment after typing stops. */
export function searchExtractFolders(query: string) {
  const b = extract.browser;
  b.query = query;
  clearTimeout(browserTimer);
  const serial = ++browserSerial;
  if (!query.trim()) {
    b.results = [];
    b.searching = false;
    b.error = "";
    // Typing then clearing must not leave the level half-loaded.
    if (b.loading) void browseExtractTo(b.trail);
    return;
  }
  b.searching = true;
  browserTimer = window.setTimeout(async () => {
    try {
      const res = await DriveService.SearchFolders(extract.account, query);
      if (serial !== browserSerial) return;
      b.searchable = res.ready;
      b.results = res.folders ?? [];
      b.error = "";
    } catch (err) {
      if (serial === browserSerial) b.error = errorText(err);
    } finally {
      if (serial === browserSerial) b.searching = false;
    }
  }, 200);
}

/** enterExtractResult opens a search hit's folder and leaves the search. */
export function enterExtractResult(folder: FolderChoice) {
  clearTimeout(browserTimer);
  extract.browser.query = "";
  extract.browser.results = [];
  extract.browser.searching = false;
  void browseExtractTo((folder.trail ?? []).map((c) => ({ id: c.id, name: c.name })));
}

/** confirmExtractBrowser makes the folder on screen the destination; nothing is extracted yet. */
export function confirmExtractBrowser() {
  extract.chosen = extract.browser.trail.map((c) => ({ ...c }));
  extract.dest = "other";
  extract.note = "";
  closeExtractBrowser();
}

/** A running extraction, read until it ends — also after the sheet closed, which then says how it ended. */
interface ExtractJob {
  account: string;
  name: string;
  /** The destination's name; "" for a task found already running, its destination unknown. */
  place: string;
  misses: number;
}

const extractJobs = new Map<string, ExtractJob>();

/** submitExtract starts extracting the ticked items into the destination. */
export async function submitExtract() {
  const entry = extract.entry;
  if (!entry || extract.submitting) return;
  const picked = new Set(extract.picked);
  if (!picked.size) {
    extract.note = t("请至少选择一个要解压的文件或文件夹。");
    return;
  }
  const target = extractTarget.value;
  if (!target) {
    extract.note = extract.dest === "other" ? t("请先选择目标文件夹。") : t("无法读取压缩包所在文件夹，请稍后或选择其他文件夹。");
    return;
  }
  const session = extractSession;
  const account = extract.account;
  const parentId = target.at(-1)?.id ?? "";
  const place = target.at(-1)?.name ?? t("全部文件");
  extract.note = "";
  extract.submitting = true;
  try {
    const res = await DriveService.ExtractArchive(account, {
      fileId: entry.id,
      password: extract.password,
      parentId,
      picks: picksOf(extract.items, picked),
    });
    // A task that started is followed even if the sheet closed meanwhile.
    if (res.status === "started") watchExtract(res.taskId, { account, name: entry.name, place, misses: 0 });
    if (session !== extractSession) return;
    switch (res.status) {
      case "started":
        extract.task.folder = res.folder;
        showExtractTask(res.taskId, res.files);
        return;
      case "running":
        showExtractTask(res.taskId, 0);
        return;
      case "nameTaken":
        extract.note = t("「{place}」里已有「{folder}」，解压会与它重名。请换一个文件夹，或先把已有的「{folder}」改名。", { place, folder: res.folder });
        return;
      case "destinationGone":
        extract.note = t("保存位置已不存在或已移到回收站，请重新选择。");
        return;
      case "password":
      case "wrongPassword":
        extract.password = "";
        extract.stage = "password";
        extract.passwordError = t("密码已失效，请重新输入。");
        return;
      default: {
        const f = failureOf(res.status, res.message);
        extract.note = `${f.title}。${f.detail}`;
      }
    }
  } catch (err) {
    if (session !== extractSession) return;
    if (await sessionLost()) return closeExtract();
    extract.note = t("无法开始解压：{error}", { error: errorText(err) });
  } finally {
    if (session === extractSession) extract.submitting = false;
  }
}

/** showExtractTask puts a running task on the sheet; it is read until it ends. */
function showExtractTask(taskId: string, files: number) {
  watchExtract(taskId, { account: extract.account, name: extract.entry?.name ?? "", place: "", misses: 0 });
  extract.task.id = taskId;
  extract.task.files = files;
  extract.task.place = extractJobs.get(taskId)?.place ?? "";
  extract.task.progress = 0;
  extract.task.stale = false;
  extract.stage = "running";
}

function watchExtract(taskId: string, job: ExtractJob) {
  if (extractJobs.has(taskId)) return;
  extractJobs.set(taskId, job);
  void pollExtract(taskId);
}

async function pollExtract(taskId: string) {
  const job = extractJobs.get(taskId);
  if (!job) return;
  let next: number;
  try {
    const state = await DriveService.ExtractProgress(job.account, taskId);
    job.misses = 0;
    if (extract.open && extract.task.id === taskId) {
      extract.task.progress = state.progress;
      extract.task.stale = false;
    }
    if (state.phase !== "running") {
      extractJobs.delete(taskId);
      finishExtract(taskId, job, state.phase === "done", state.fileId, state.error);
      return;
    }
    next = state.next;
  } catch {
    // A missed reading is not an outcome: the task runs on in the cloud.
    // Read less often, and give up quietly after a long while.
    job.misses += 1;
    if (extract.open && extract.task.id === taskId) extract.task.stale = true;
    if (job.misses >= 20) {
      extractJobs.delete(taskId);
      return;
    }
    next = Math.min(30, 2 * job.misses);
  }
  window.setTimeout(() => void pollExtract(taskId), next * 1000);
}

function finishExtract(taskId: string, job: ExtractJob, done: boolean, fileId: string, error: string) {
  if (extract.open && extract.task.id === taskId) {
    extract.task.fileId = fileId;
    extract.task.error = done ? "" : taskFailure(error);
    extract.stage = done ? "done" : "taskFailed";
  } else if (done) {
    notify(job.place ? t("「{name}」已解压到「{place}」", { name: job.name, place: job.place }) : t("「{name}」已解压完成", { name: job.name }), "success");
  } else {
    notify(t("「{name}」解压未完成：{error}", { name: job.name, error: taskFailure(error) }), "error");
  }
}

/** revealExtracted closes the sheet and shows what the extraction made, selected in its folder. */
export async function revealExtracted() {
  const { account } = extract;
  const { fileId } = extract.task;
  closeExtract();
  if (fileId) await revealFile({ account, fileId });
}

/** retryExtract goes back to the choices after a task that did not finish. */
export function retryExtract() {
  extract.task.id = "";
  extract.note = "";
  if (extract.items.length) extract.stage = "select";
  else void readArchive(extract.password);
}

/* ---------------- AI Settings (Settings · AI) ---------------- */

/**
 * Settings · AI as Go keeps it. The API key never lives here: the page only
 * learns `keyHint`; whatever the user typed is handed to SetAIKey and dropped.
 */
export const aiSettings = reactive({
  value: null as AISettings | null,
  loading: false,
  saving: false,
  testing: false,
  // The last Test Connection result; cleared when the connection or key changes.
  test: null as AITestResult | null,
});

/** A model is set and it can be asked (a key stored, or a keyless local service): AI requests may go out. */
export const aiReady = computed(() => !!aiSettings.value?.configured);

/** loadAISettings reads the local settings (no network). */
export async function loadAISettings(): Promise<void> {
  aiSettings.loading = true;
  try {
    const settings = await run(t("读取 AI 设置"), () => DriveService.AISettings());
    if (settings) aiSettings.value = settings;
  } finally {
    aiSettings.loading = false;
  }
}

async function saveAI(label: string, fn: () => Promise<AISettings>, resetTest: boolean): Promise<boolean> {
  aiSettings.saving = true;
  try {
    const settings = await run(label, fn);
    if (!settings) return false;
    aiSettings.value = settings;
    if (resetTest) aiSettings.test = null;
    return true;
  } finally {
    aiSettings.saving = false;
  }
}

/** saveAIConnection saves Provider / Base URL / Model Name; Go drops a key entered for another endpoint. */
export async function saveAIConnection(provider: string, baseUrl: string, model: string): Promise<boolean> {
  const hadKey = !!aiSettings.value?.keyHint;
  const ok = await saveAI(t("保存模型连接"), () => DriveService.SetAIConnection(provider, baseUrl, model), true);
  if (ok && hadKey && !aiSettings.value?.keyHint) notify(t("提供商或地址已更换，原来的 API Key 已删除，请重新填写"));
  return ok;
}

/** saveAIKey stores the key in the keychain; "" clears it. The caller empties its field. */
export async function saveAIKey(key: string): Promise<boolean> {
  const ok = await saveAI(key ? t("保存 API Key") : t("清除 API Key"), () => DriveService.SetAIKey(key), true);
  if (ok) notify(key ? t("API Key 已保存到{place}", { place: keychainName }) : t("API Key 已清除"), "success");
  return ok;
}

/** saveAITokenLimit is Per-Conversation Limit (0 = unlimited): a conversation's turns, follow-ups and identify runs share it. */
export function saveAITokenLimit(limit: number): Promise<boolean> {
  return saveAI(t("保存单个对话上限"), () => DriveService.SetAITokenLimit(limit), false);
}

/** tokensLeft is what may still be spent under `limit` (0 = unlimited) after `used`. */
function tokensLeft(limit: number, used: number): number {
  return limit > 0 ? limit - used : Infinity;
}

/** applyAIPreset is the Provider Preset menu: the preset's connection; Custom keeps the fields as they are. */
export async function applyAIPreset(id: string): Promise<boolean> {
  const preset = AI_PRESETS.find((p) => p.id === id);
  const s = aiSettings.value;
  if (!preset) return false;
  if (preset.id !== CUSTOM_PRESET_ID) return saveAIConnection(preset.provider, preset.baseUrl, preset.model);
  if (s?.provider === preset.provider) return true;
  return saveAIConnection(preset.provider, s?.baseUrl ?? "", s?.model ?? "");
}

export function saveAINaming(style: string, series: string, movie: string): Promise<boolean> {
  return saveAI(t("保存命名模板"), () => DriveService.SetAINaming(style, series, movie), false);
}

/**
 * testAIConnection makes the smallest real request and keeps what it found
 * in aiSettings.test; what it learned of tools and streaming (Go saved it)
 * applies at once.
 */
export async function testAIConnection(): Promise<void> {
  aiSettings.testing = true;
  aiSettings.test = null;
  try {
    const result = await run(t("测试连接"), () => DriveService.TestAIConnection());
    if (!result) return;
    aiSettings.test = result;
    const s = aiSettings.value;
    if (s) aiSettings.value = { ...s, tools: result.tools || s.tools, stream: result.stream || s.stream };
  } finally {
    aiSettings.testing = false;
  }
}

/**
 * setAIConsent is the account's Before Sending to AI for one data level: metadata
 * (names, paths, sizes, times) or content (subtitle text); always = Always Allow.
 * The list follows at once.
 */
export async function setAIConsent(account: string, level: "metadata" | "content", always: boolean): Promise<boolean> {
  const ok = await run(t("保存授权设置"), async () => {
    await DriveService.SetAIConsent(account, level, always);
    return true;
  });
  if (!ok) return false;
  const entry = accounts.list.find((a) => a.id === account);
  if (entry && level === "metadata") entry.aiConsent = always;
  else if (entry) entry.aiContentConsent = always;
  if (level === "metadata" && !always) {
    clearExtensionConsent(account);
  }
  return true;
}

/** openAISettings is every Set Up AI / Manage Consent Settings link: Settings · AI. */
export function openAISettings(): void {
  openSettings("ai");
}

/* ---------------- Network & Proxy (Settings · Network & Proxy) ---------------- */

/**
 * Settings · Network & Proxy as Go keeps it: only PKP's own connections, never the
 * computer's VPN or system proxy. The proxy password is not part of it —
 * ApplyProxy hands what the user typed to the keychain and the page only
 * ever learns `passwordHint`.
 */
export const proxySettings = reactive({
  value: null as ProxySettings | null,
  loading: false,
  saving: false,
  testing: false,
  // The last Test Connection result; it belongs to the draft that was tested, so
  // the page drops it as soon as that draft changes.
  test: null as ProxyTestResult | null,
});

/**
 * proxyDraftError is what Custom Proxy refuses, in the order the card is
 * filled in; "" means the draft may be tested and applied. Go checks the
 * same things, but answering here keeps a typo from reaching the network
 * stack and closing every idle connection for nothing.
 */
export function proxyDraftError(mode: string, host: string, port: number): string {
  if (mode !== "custom") return "";
  if (!host.trim()) return t("请填写代理服务器地址");
  if (!Number.isInteger(port) || port < 1 || port > 65535) return t("端口需要是 1 到 65535 之间的整数");
  return "";
}

/** loadProxySettings reads the saved settings and what Follow System resolves to (no network). */
export async function loadProxySettings(): Promise<void> {
  proxySettings.loading = true;
  try {
    const settings = await run(t("读取网络设置"), () => DriveService.ProxySettings());
    if (settings) proxySettings.value = settings;
  } finally {
    proxySettings.loading = false;
  }
}

/**
 * applyProxy is Apply Settings: until it returns, the draft is only a draft and
 * every request still takes the route that is in force. When Go refuses,
 * that route is untouched and run() has already said why.
 */
export async function applyProxy(input: ProxyInput): Promise<boolean> {
  const bad = proxyDraftError(input.mode, input.host, input.port);
  if (bad) {
    notify(bad, "error");
    return false;
  }
  proxySettings.saving = true;
  try {
    const settings = await run(t("应用网络设置"), () => DriveService.ApplyProxy(input));
    if (!settings) return false;
    proxySettings.value = settings;
    proxySettings.test = null;
    // A colour change is not a result: the toast names the route in force.
    notify(t("网络设置已应用，当前使用：{route}", { route: settings.active }), "success");
    return true;
  } finally {
    proxySettings.saving = false;
  }
}

/**
 * testProxy tries the draft without saving it. The result keeps the proxy
 * handshake and the PKP service request apart, so an upstream outage is
 * not read as a wrong address.
 */
export async function testProxy(input: ProxyInput): Promise<void> {
  const bad = proxyDraftError(input.mode, input.host, input.port);
  if (bad) {
    notify(bad, "error");
    return;
  }
  proxySettings.testing = true;
  proxySettings.test = null;
  try {
    const result = await run(t("测试连接"), () => DriveService.TestProxy(input));
    if (result) proxySettings.test = result;
  } finally {
    proxySettings.testing = false;
  }
}

/** forgetProxyPassword deletes the stored proxy password from the keychain. */
export async function forgetProxyPassword(): Promise<boolean> {
  proxySettings.saving = true;
  try {
    const settings = await run(t("清除代理密码"), () => DriveService.ForgetProxyPassword());
    if (!settings) return false;
    proxySettings.value = settings;
    proxySettings.test = null;
    notify(t("代理密码已从{place}清除", { place: keychainName }), "success");
    return true;
  } finally {
    proxySettings.saving = false;
  }
}

/** openProxySettings is every Check Network Settings link: Settings · Network & Proxy. */
export function openProxySettings(): void {
  openSettings("network");
}

/* ---------------- AI Assistant ---------------- */

/*
 * AI is a layer on the save → organize → play line, bound to the account it
 * was started for (assistant.account):
 *   - L0, no model: file-name rules and a TMDB exact match make Media Organization
 *     plans (localMediaPlan); a sentence without a model is answered from
 *     the local index first (localFallback).
 *   - a conversation: agent.ts runs each turn — the model calls read-only
 *     tools here, and write intents become plan cards; nothing touches the
 *     drive before Confirm Execution.
 *   - consent by data level: one sheet per task (a turn, an identify run, a
 *     follow-up), never per request, unless the account says Always Allow.
 * TMDB answers never reach a model request: identify sends only unresolved
 * groups; follow-ups and explicit whole-plan reviews send filename patterns
 * and prior rule/model identities, TMDB groups as 「Matched」. Tool results
 * describe plans without titles. A run goes on in its own
 * account whatever comes on screen.
 */

export type AssistantScreen = "home" | "chat" | "plan" | "receipt";

/** A plan on the plan screen: what buildPlan (or a proposal) made, the user's ticks and names on top by item id. */
export interface AssistantPlan {
  id: string;
  kind: "media" | "changes";
  origin: PlanOrigin;
  /** What the record calls the task: 「Media Organization · Uncategorized」. */
  title: string;
  basis: string;
  /** Groups the rules could not name; the model may identify them. */
  lowGroups: number;
  /** Arrivals included in this plan, retained across account switches. */
  arrivals: Arrival[];
  /** The Scope ([] = all files) and its name. */
  scope: Crumb[];
  scopeName: string;
  task: string;
  instructions: string;
  tree: Tree;
  groups: MediaGroup[];
  identities: Identity[];
  resolutions: ReadonlyMap<string, string>;
  /** Series keys whose guessed year the user adopted. */
  years: string[];
  /** Why unidentified groups stay. */
  missing: string;
  base: MediaPlan;
  picks: Record<string, boolean>;
  names: Record<string, string>;
  /** Canonical suggestions explicitly kept, loaded from this account's local inbox. */
  reviews: string[];
  /** base.changes with picks and names applied, Empty After Execution folders refreshed. */
  changes: Change[];
  /** The user ticked or renamed something. */
  touched: boolean;
  /** The ids the plan was asked for (a selection or an arrival); null = the whole scope. */
  ids: string[] | null;
  /** The low groups still unnamed. */
  low: string[];
  /** What the model said of groups, before TMDB matched them: kept so a reopened draft is named again the same way. */
  modelIdentities: Identity[];
  /** Tokens the plan's own model requests took (identify, follow-ups). */
  tokens: number;
  /** The conversation whose card shows it, "" for none. */
  conversation: string;
}

export interface ConsentSheet {
  accountName: string;
  level: "metadata" | "content";
  title: string;
  lede: string;
  sends: string;
  notSends: string;
  /** The first request. */
  estimate: TokenRange;
  /** The limit the task runs under. */
  limit: number;
  /** 「Send to DeepSeek · deepseek-chat」 */
  to: string;
  extensions?: boolean;
}

export interface ConnectSheet {
  /** Local Index: N Items Found (null = not applicable). */
  found: number | null;
  /** Rules: N Items Can Be Organized. */
  organizable: number | null;
  /** What the user asked. */
  text: string;
  /** 「View Local Plan First / View Local Results First」 is offered. */
  hasLocal: boolean;
  error: string;
  testing: boolean;
}

export type { ConversationView, PlanProposal } from "./assistantcore";

/** A local snapshot of the files or folder this request may read and organize. */
export type AskScope = AssistantScope;

export const assistant = reactive({
  account: "",
  screen: "home" as AssistantScreen,
  autonomy: loadAutonomyMode() as AutonomyMode,
  prompt: "",
  scope: {} as AskScope,
  conversation: null as ConversationView | null,
  conversations: [] as ConversationInfo[],
  /** The step in flight as the page says it; "" when idle. */
  busy: "",
  consent: null as ConsentSheet | null,
  externalApproval: null as { kind?: "mcp" | "skill"; server: string; tool: string; arguments: string; args?: string[] } | null,
  extensionSelection: null as null | { skills: string[]; servers: string[] },
  extensionFailure: null as null | { kind: "skill" | "skills" | "mcp" | "servers"; name: string; error: string },
  /** The turn in progress. */
  live: null as null | { turnId: string; user: string; scope?: AskScope; text: string; traces: Trace[]; cards: Card[]; resultGroups?: SearchResultGroup[] },
  freshCardIds: [] as string[],
  connect: null as ConnectSheet | null,
  // Raw: a plan holds the whole Scope; every edit replaces the object.
  plan: null as AssistantPlan | null,
  planDrawer: false,
  draftVersion: 0,
  planBack: "home" as "home" | "chat" | "files" | "transfers",
  confirming: false,
  running: false,
  undoing: false,
  stopping: false,
  runAccount: "",
  progress: { done: 0, total: 0 },
  receipt: null as OrganizeRecord | null,
  /** Keep Unchanged of the run on the receipt: kept and unticked items; 0 for a receipt opened from Recent Tasks. */
  receiptKept: 0,
  history: [] as OrganizeRecord[],
  historyError: "",
  notice: "",
  noticeTone: "info" as "info" | "success" | "warning" | "error",
});

// Bumped whenever the task in flight is dropped (another account, home, a
// new conversation): a reply or an answer still on its way then finds it
// moved on and does nothing.
let taskSerial = 0;
let aiRequestSerial = 0;
let planSerial = 0;
/** The AI request in flight (AIComplete or AIChat), for AICancel. */
let requestId = "";
let turnAbort: AbortController | null = null;
let consentAnswer: ((go: boolean, remember: boolean) => void) | null = null;
let externalAnswer: ((go: boolean) => void) | null = null;
let extensionAnswer: ((choice: "retry" | "skip" | "cancel") => void) | null = null;
/** Where ai:delta text of the request in flight goes. */
let deltaTo: { id: string; push: (text: string) => void } | null = null;
/** The open conversation's handles; snapshotted into it when saved. */
let handles = new Handles();
/** Draft plans of the open conversation's cards, by plan id. */
const drafts = new Map<string, AssistantPlan>();
const EXTENSION_CONSENT_KEY = "pkp.ai.extensionConsent";

function loadExtensionConsents(): Map<string, string> {
  const map = new Map<string, string>();
  try {
    const raw = localStorage.getItem(EXTENSION_CONSENT_KEY);
    if (!raw) return map;
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed === "object" && parsed !== null) {
      for (const [k, v] of Object.entries(parsed)) {
        if (typeof v === "string" && v) map.set(k, v);
      }
    }
  } catch {
    // Ignore storage errors in restricted contexts.
  }
  return map;
}

function saveExtensionConsents(): boolean {
  return extensionConsents.size
    ? preferences.setItem(EXTENSION_CONSENT_KEY, JSON.stringify(Object.fromEntries(extensionConsents)))
    : preferences.removeItem(EXTENSION_CONSENT_KEY);
}

/** Per-account persisted consent fingerprint for turns using skills or MCP tools. */
const extensionConsents = loadExtensionConsents();

export function rememberExtensionConsent(account: string, fingerprint: string): void {
  if (!account || !fingerprint) return;
  extensionConsents.set(account, fingerprint);
  saveExtensionConsents();
}

export function hasRememberedExtensionConsent(account: string, fingerprint: string): boolean {
  if (!account || !fingerprint) return false;
  let stored = extensionConsents.get(account);
  if (!stored) {
    const disk = loadExtensionConsents().get(account);
    if (disk) {
      extensionConsents.set(account, disk);
      stored = disk;
    }
  }
  return stored === fingerprint;
}

export function clearExtensionConsent(account?: string): void {
  if (account) extensionConsents.delete(account);
  else extensionConsents.clear();
  saveExtensionConsents();
}
/** The confirmed card owns its account and receipt until submission ends. */
let cardRun: { card: Card; account: string; stop: boolean } | null = null;
/** What the connect sheet holds back until a model is connected. */
type Held =
  | { kind: "turn"; text: string; scope?: AskScope; selection: { skills: string[]; servers: string[] } | null; plan: AssistantPlan | null; card: FilesCard | null }
  | { kind: "refine"; text: string; review: boolean }
  | { kind: "identify" };
let held: Held | null = null;

const LOW_REASON = N_("规则无法确定，可交给 AI 识别");
// Go's errNotIndexed (plantree.go): it reaches the page in the page's language.
const NOT_INDEXED = N_("新文件尚未进入本地索引，请稍后重试");

function say(text: string, tone: typeof assistant.noticeTone = "info") {
  assistant.notice = text;
  assistant.noticeTone = tone;
}

/** dropTask ends what the task was waiting for: the request in flight, the sheet on screen, the turn. */
function dropTask() {
  taskSerial += 1;
  turnAbort?.abort();
  turnAbort = null;
  if (requestId) void DriveService.AICancel(requestId).catch(() => undefined);
  requestId = "";
  deltaTo = null;
  assistant.busy = "";
  assistant.live = null;
  assistant.connect = null;
  held = null;
  const answer = consentAnswer;
  consentAnswer = null;
  assistant.consent = null;
  answer?.(false, false);
  answerExternalTool(false);
  answerExtensionFailure("cancel");
}

/** What the AI Assistant holds that a switch would drop, "" for nothing. */
function assistantPending(): string {
  if (assistant.account !== currentId.value) return "";
  if (assistant.live || assistant.consent || assistant.connect || assistant.externalApproval || assistant.extensionFailure || (assistant.busy && !assistant.running)) return t("AI 助手的任务");
  const hasTouchedDraft = [...drafts.values()].some((d) => d.touched);
  if ((assistant.plan?.touched && (assistant.screen === "plan" || assistant.planDrawer)) || hasTouchedDraft) return t("整理计划");
  return "";
}

/** resetAssistant drops the account's assistant (a switch, a sign-out); a run in flight finishes in its account. */
function resetAssistant() {
  dropTask();
  assistant.account = "";
  assistant.screen = "home";
  assistant.prompt = "";
  assistant.scope = {};
  assistant.extensionSelection = null;
  assistant.freshCardIds = [];
  assistant.conversation = null;
  assistant.conversations = [];
  handles = new Handles();
  drafts.clear();
  assistant.plan = null;
  assistant.planDrawer = false;
  assistant.confirming = false;
  if (!assistant.running) {
    assistant.undoing = false;
    assistant.stopping = false;
  }
  assistant.receipt = null;
  assistant.receiptKept = 0;
  assistant.history = [];
  assistant.historyError = "";
  say("");
  inbox.account = "";
  inbox.arrivals = [];
  inbox.loaded = false;
  inbox.summaries = {};
  arrivalPlans.clear();
}

/** openAssistant is the nav's AI Assistant. */
export function openAssistant() {
  if (!leaveSavedHistory(openAssistant)) return;
  ui.route = "assistant";
}

/** Sets the assistant autonomy tier and persists it locally. */
export function setAssistantAutonomy(mode: AutonomyMode) {
  assistant.autonomy = mode;
  assistant.freshCardIds = [];
  saveAutonomyMode(mode);
}

/** Whether a new task may start: nothing waits on the model, the user or a run. */
function idle(): boolean {
  return !assistant.busy && !assistant.consent && !assistant.connect && !assistant.live && !assistant.running && !assistant.externalApproval && !assistant.extensionFailure;
}

/** 「Send to DeepSeek · deepseek-chat」 / 「Send to OpenAI-Compatible Service (<host>) · <model>」 */
function modelLine(): string {
  const s = aiSettings.value;
  if (!s) return "";
  const preset = presetOf(s);
  if (preset.id !== CUSTOM_PRESET_ID) return t("发送给 {name} · {model}", { name: preset.label, model: s.model });
  let host = s.baseUrl;
  try {
    host = new URL(s.baseUrl).host;
  } catch {
    // Go keeps only http(s) URLs; the raw text is still the best name.
  }
  return t("发送给 OpenAI 兼容服务（{host}） · {model}", { host, model: s.model });
}

/**
 * askConsent shows the Per-Turn Consent sheet and resolves with the answer; Send and Always
 * Allow saves the account's metadata level first. A task dropped meanwhile
 * counts as Don't Send.
 */
function askConsent(
  sheet: Pick<ConsentSheet, "title" | "lede" | "sends" | "estimate" | "limit"> &
    Partial<Pick<ConsentSheet, "level" | "notSends" | "extensions">> & { onRemember?: () => void | Promise<void> },
): Promise<boolean> {
  const account = assistant.account;
  const serial = taskSerial;
  const { onRemember, ...view } = sheet;
  assistant.consent = {
    accountName: accountName(account),
    level: "metadata",
    notSends: t("工具查询不会主动读取并发送文件内容、字幕、账号凭据、下载或分享链接、提取码、本地路径或 TMDB 资料（除非在提问中主动提供）。"),
    to: modelLine(),
    ...view,
  };
  return new Promise((resolve) => {
    consentAnswer = (go, remember) => {
      consentAnswer = null;
      assistant.consent = null;
      void (async () => {
        if (go && remember && serial === taskSerial) {
          if (onRemember) await onRemember();
          else await setAIConsent(account, "metadata", true);
        }
        resolve(go && serial === taskSerial);
      })();
    };
  });
}

/** answerConsent is Don't Send / Send Once / Send and Always Allow. */
export function answerConsent(go: boolean, remember: boolean) {
  consentAnswer?.(go, remember);
}

/** Approval is scoped to one exact MCP tool and argument object. */
export function answerExternalTool(go: boolean) {
  const answer = externalAnswer;
  externalAnswer = null;
  assistant.externalApproval = null;
  answer?.(go);
}

export function answerExtensionFailure(choice: "retry" | "skip" | "cancel") {
  const answer = extensionAnswer;
  extensionAnswer = null;
  assistant.extensionFailure = null;
  answer?.(choice);
}

function askExtensionFailure(failure: NonNullable<typeof assistant.extensionFailure>, signal: AbortSignal): Promise<"retry" | "skip" | "cancel"> {
  if (signal.aborted) return Promise.resolve("cancel");
  assistant.extensionFailure = failure;
  // Older supported WebKit releases do not provide Promise.withResolvers.
  return new Promise((resolve) => {
    const dismiss = () => answerExtensionFailure("cancel");
    extensionAnswer = (choice) => { signal.removeEventListener("abort", dismiss); resolve(choice); };
    signal.addEventListener("abort", dismiss, { once: true });
    if (signal.aborted) dismiss();
  });
}

export function manageAssistantExtensions() {
  const mcp = assistant.extensionFailure?.kind === "mcp" || assistant.extensionFailure?.kind === "servers";
  answerExtensionFailure("cancel");
  openSettings(mcp ? "ai-mcp" : "ai-extensions");
}

async function runApprovedExtension(
  approval: NonNullable<typeof assistant.externalApproval>,
  idPrefix: string,
  runCall: (id: string) => Promise<string>,
  signal?: AbortSignal,
): Promise<string> {
  if (signal?.aborted) throw new Error(t("已取消。"));
  const serial = taskSerial;
  if (assistant.autonomy !== "auto") {
    // The app supports older WebKit releases that predate Promise.withResolvers.
    let resolveApproval!: (go: boolean) => void;
    const approvalPromise = new Promise<boolean>((resolve) => { resolveApproval = resolve; });
    const dismiss = () => answerExternalTool(false);
    externalAnswer = resolveApproval;
    assistant.externalApproval = approval;
    signal?.addEventListener("abort", dismiss, { once: true });
    if (signal?.aborted) dismiss();
    const approved = await approvalPromise;
    signal?.removeEventListener("abort", dismiss);
    if (!approved || signal?.aborted || serial !== taskSerial) throw new Error(t("已取消，没有执行任何操作。"));
  } else if (signal?.aborted || serial !== taskSerial) {
    throw new Error(t("已取消，没有执行任何操作。"));
  }
  const id = `${idPrefix}-${++aiRequestSerial}`;
  requestId = id;
  const cancel = () => void DriveService.AICancel(id).catch(() => undefined);
  signal?.addEventListener("abort", cancel);
  try {
    return await runCall(id);
  } finally {
    signal?.removeEventListener("abort", cancel);
    if (requestId === id) requestId = "";
  }
}

async function callExternalTool(tool: ExternalTool, args: string, signal?: AbortSignal): Promise<string> {
  return runApprovedExtension(
    { server: tool.server, tool: tool.tool, arguments: args },
    "mcp",
    (id) => DriveService.AICallMCPTool(id, tool.server, tool.tool, args, tool.revision),
    signal,
  );
}

async function runSkillScript(name: string, path: string, args: string[], signal?: AbortSignal): Promise<string> {
  return runApprovedExtension(
    { kind: "skill", server: name, tool: path, arguments: JSON.stringify(args), args: args.slice() },
    "skill",
    (id) => DriveService.AIRunSkillScript(id, name, path, args),
    signal,
  );
}

/** alwaysAllowed: the task's account sends metadata without asking (L1 Always Allow or Full Auto mode). */
function alwaysAllowed(): boolean {
  return assistant.autonomy === "auto" || !!accountById(assistant.account)?.aiConsent;
}

/** complete sends one structured request (identify, follow-up) and counts nothing: the caller does. */
async function complete(request: ModelRequest, busy: string): Promise<AIReply> {
  const id = `ai-${++aiRequestSerial}`;
  requestId = id;
  assistant.busy = busy;
  try {
    return await DriveService.AIComplete(id, request);
  } finally {
    if (requestId === id) requestId = "";
  }
}

/** chat is a turn's tools-mode request; streamed text arrives as ai:delta under the call's id. */
async function chat(request: AIChatRequest, onDelta: (text: string) => void, signal?: AbortSignal): Promise<AIChatReply> {
  const id = `ai-${++aiRequestSerial}`;
  requestId = id;
  deltaTo = { id, push: onDelta };
  const cancel = () => void DriveService.AICancel(id).catch(() => undefined);
  signal?.addEventListener("abort", cancel);
  try {
    return await DriveService.AIChat(id, request);
  } finally {
    signal?.removeEventListener("abort", cancel);
    if (deltaTo?.id === id) deltaTo = null;
    if (requestId === id) requestId = "";
  }
}

/** applyAIDelta routes an ai:delta event to the request it belongs to; others' are dropped. */
function applyAIDelta(d: AIDelta) {
  if (deltaTo && d.id === deltaTo.id && d.text) deltaTo.push(d.text);
}

/** cancelAssistantTask is Stop / Cancel: the request in flight is cancelled; what the turn found stays. */
export function cancelAssistantTask() {
  if (assistant.running) return;
  if (turnAbort) {
    turnAbort.abort();
    if (consentAnswer) answerConsent(false, false);
    if (requestId) void DriveService.AICancel(requestId).catch(() => undefined);
    return;
  }
  if (consentAnswer) {
    answerConsent(false, false);
    return;
  }
  if (!assistant.busy) return;
  taskSerial += 1;
  if (requestId) void DriveService.AICancel(requestId).catch(() => undefined);
  requestId = "";
  assistant.busy = "";
  say(t("已取消，没有执行任何操作。"));
}

/* ---------- conversations ---------- */

function newConversationView(): ConversationView {
  const now = new Date().toISOString();
  return {
    id: `c${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`,
    title: "",
    createdAt: now,
    updatedAt: now,
    usage: { used: 0, limit: aiSettings.value?.tokenLimit ?? 50000 },
    turns: [],
    handles: { records: [] },
    plans: {},
  };
}

/** loadConversations reads the account's saved conversations (local, newest first). */
export async function loadConversations() {
  const account = currentId.value;
  if (!account) return;
  try {
    const list = (await DriveService.Conversations(account)) ?? [];
    if (account === currentId.value) assistant.conversations = list;
  } catch {
    // The list is a convenience; the page works without it.
  }
}

/** saveConversation keeps the conversation on this computer after each turn or card change. */
async function saveConversation(conv: ConversationView, account = assistant.account, snapshot: HandleSnapshot = handles.snapshot()): Promise<boolean> {
  if (!account || !conv.turns.length) return false;
  conv.updatedAt = new Date().toISOString();
  conv.handles = snapshot;
  const info: ConversationInfo = {
    id: conv.id,
    title: conv.title,
    updatedAt: conv.updatedAt,
    turns: conv.turns.length,
    planPending: hasPendingPlan(conv.turns),
  };
  try {
    await DriveService.SaveConversation(account, info, conversationBody(conv));
  } catch (err) {
    if (account === currentId.value) say(t("无法保存对话：{error}", { error: errorText(err) }), "warning");
    return false;
  }
  if (account === currentId.value) assistant.conversations = [info, ...assistant.conversations.filter((c) => c.id !== info.id)];
  return true;
}

/** newConversation is New Conversation: the home's composer starts it. */
export function newConversation() {
  if (assistant.running) return;
  dropTask();
  assistant.account = currentId.value;
  assistant.conversation = null;
  assistant.scope = {};
  assistant.extensionSelection = null;
  assistant.freshCardIds = [];
  handles = new Handles();
  drafts.clear();
  assistant.plan = null;
  assistant.planDrawer = false;
  assistant.screen = "home";
  say("");
}

/** openConversation shows a saved conversation, its draft plans rebuilt when opened. */
export async function openConversation(id: string) {
  if (assistant.running) return;
  dropTask();
  assistant.freshCardIds = [];
  const account = currentId.value;
  const serial = taskSerial;
  let body: string;
  try {
    body = await DriveService.Conversation(account, id);
  } catch (err) {
    if (serial === taskSerial) say(errorText(err), "error");
    return;
  }
  if (serial !== taskSerial || account !== currentId.value) return;
  const view = readConversation(body, id);
  if (!view) {
    say(t("这段对话无法读取"), "error");
    return;
  }
  assistant.account = account;
  assistant.conversation = view;
  assistant.scope = snapshotScope(view.scope ?? view.turns.at(-1)?.scope ?? {});
  assistant.extensionSelection = null;
  handles = new Handles(view.handles);
  drafts.clear();
  assistant.plan = null;
  assistant.planDrawer = false;
  assistant.screen = "chat";
  say("");
}

/** deleteConversation removes a saved conversation; the open one closes. */
export async function deleteConversation(id: string) {
  const account = currentId.value;
  const ok = await run(t("删除对话"), async () => {
    await DriveService.DeleteConversation(account, id);
    return true;
  });
  if (!ok || account !== currentId.value) return;
  assistant.conversations = assistant.conversations.filter((c) => c.id !== id);
  if (assistant.conversation?.id === id) newConversation();
}

function extensionConsentFingerprint(
  account: string,
  s: AISettings,
  skills: { name: string; description?: string }[],
  tools: MCPTool[],
): string {
  return JSON.stringify({
    account,
    preset: presetOf(s).id,
    baseUrl: s.baseUrl,
    model: s.model,
    skills: skills.map((item) => [item.name, item.description ?? ""]).sort((a, b) => a[0].localeCompare(b[0])),
    tools: tools.map((item) => [item.server, item.tool, item.revision ?? ""]).sort((a, b) => a[0].localeCompare(b[0]) || a[1].localeCompare(b[1])),
  });
}

/* ---------- a turn ---------- */

function snapshotScope(scope: AskScope): AskScope {
  return {
    ...(scope.folder ? { folder: scope.folder.map(({ id, name }) => ({ id, name })) } : {}),
    ...(scope.entries ? { entries: scope.entries.map(({ id, name, folder }) => ({ id, name, folder })) } : {}),
  };
}

export function assistantScopeLabel(scope: AskScope): string {
  if (scope.entries) return t("已选 {n} 项", { n: scope.entries.length });
  if (scope.folder?.length) return scope.folder.map((c) => c.name).join(" / ");
  return t("整个云盘");
}

export function setAssistantScope(kind: "drive" | "folder" | "selection") {
  if (!idle()) return;
  if (kind === "selection" && !pickedEntries.value.length) return;
  assistant.scope = snapshotScope(kind === "selection" ? { entries: pickedEntries.value } : kind === "folder" ? { folder: drive.trail } : {});
}

/** Only names and short handles enter the prompt; scope ids stay local. */
function contextLine(scope: AskScope): string {
  if (scope.entries) {
    const shown = scope.entries.map((e) => `${handles.of(e.id, e.folder ? "folder" : "file")} ${oneLine(e.name)}${e.folder ? "/" : ""}`);
    return `Limited to the selected ${scope.entries.length} items:${shown.join("；")}. Do not expand the file scope.`;
  }
  if (scope.folder?.length) {
    const path = scope.folder.map((c) => c.name).join("/");
    const id = scope.folder.at(-1)!.id;
    return `Limited to folder ${handles.of(id, "folder", path)}（${oneLine(path)}) and its subfolders. Do not expand the file scope.`;
  }
  return "Entire cloud drive (root directory)";
}

/** askAssistant is every 「Ask AI」: a new conversation with that context, its first turn started. */
export async function askAssistant(text: string, scope?: AskScope) {
  if (!currentId.value || assistant.running) return;
  if (!leaveSavedHistory(() => void askAssistant(text, scope))) return;
  ui.route = "assistant";
  newConversation();
  assistant.scope = snapshotScope(scope ?? {});
  await startTurn(text, assistant.scope);
}

/**
 * submitComposer is the composer: on a media plan a follow-up refines it,
 * anywhere else the sentence is a turn of the open conversation (or of a
 * new one).
 */
export async function submitComposer() {
  const text = assistant.prompt.trim();
  if (!text || !idle()) return;
  const inPlan = (ui.route === "assistant" && assistant.screen === "plan") || assistant.planDrawer;
  if (inPlan && assistant.plan?.kind === "media" && assistant.account === currentId.value) {
    await refinePlan(text);
    return;
  }
  await startTurn(text, assistant.scope);
}

/** startTurn runs one turn of the conversation through agent.ts; without a model, the local fallback. */
async function startTurn(text: string, range: AskScope = assistant.scope, retrySelection?: { skills: string[]; servers: string[] } | null) {
  const scope = snapshotScope(range);
  const account = currentId.value;
  if (!account || !idle()) return;
  const chosen = retrySelection === undefined ? assistant.extensionSelection : retrySelection;
  const selection = chosen ? { skills: [...chosen.skills], servers: [...chosen.servers] } : null;
  if (assistant.autonomy === "local") {
    await localOnlyTurn(text, scope);
    return;
  }
  if (!aiReady.value) {
    await localFallback(text, scope, selection);
    return;
  }
  if (!assistant.conversation || assistant.account !== account) {
    dropTask();
    assistant.conversation = newConversationView();
    handles = new Handles();
    drafts.clear();
  }
  assistant.account = account;
  const conv = assistant.conversation!;
  assistant.scope = scope;
  conv.scope = scope;
  // The limit is the one set now: changing it in Settings · AI applies from the next turn, also in an open conversation.
  conv.usage.limit = aiSettings.value?.tokenLimit ?? 50000;
  if (!conv.title) conv.title = conversationTitle(text);
  const serial = taskSerial;
  const abort = new AbortController();
  turnAbort = abort;
  const turnId = `t${Date.now().toString(36)}${(++planSerial).toString(36)}`;
  const scopeSnapshot = snapshotScope(scope);
  assistant.screen = "chat";
  assistant.prompt = "";
  assistant.freshCardIds = [];
  say("");
  assistant.live = { turnId, user: text, scope: scopeSnapshot, text: "", traces: [], cards: [] };
  const spent = { turn: 0, tools: 0 };
  const s = aiSettings.value!;
  const context = contextLine(scope);
  const extra = scope?.entries?.length ? t("同时会发送文件页所选 {n} 项的名称。", { n: scope.entries.length }) : "";
  let skillConfig: AISkillsConfig = { path: "", skills: [], problems: [] };
  const externalTools: MCPTool[] = [];
  const discoveredServers: string[] = [];
  const selectedSkills = selection ? new Set(selection.skills) : null;
  const selectedServers = selection ? new Set(selection.servers) : null;
  const omittedSkills = new Set<string>();
  const selected = (names: Set<string> | null, name: string) => names === null || names.has(name);
  const recover = (kind: "skill" | "skills" | "mcp" | "servers", name: string, err: unknown) =>
    askExtensionFailure({ kind, name, error: kind === "mcp" && String(err).includes("MCP OAuth authorization required") ? t("需要 OAuth 授权。请在桌面应用中检查授权设置。") : errorText(err) }, abort.signal);
  let discoveryCancelled = false;
  while (!abort.signal.aborted) {
    if (selectedSkills?.size === 0) break;
    try {
      skillConfig = await DriveService.AISkillsSettings();
    } catch (err) {
      const choice = await recover("skills", "", err);
      if (choice === "retry") continue;
      skillConfig = { path: "", skills: [], problems: [] };
      if (choice === "cancel") discoveryCancelled = true;
      break;
    }
    const problem = (skillConfig.problems ?? []).find((name) => selected(selectedSkills, name) && !omittedSkills.has(name));
    if (!problem) break;
    const choice = await recover("skill", problem, new Error(t("技能说明无效或无法读取。")));
    if (choice === "cancel") { discoveryCancelled = true; break; }
    if (choice === "skip") omittedSkills.add(problem);
  }
  skillConfig.skills = (skillConfig.skills ?? []).filter((skill) => skill.enabled && selected(selectedSkills, skill.name) && !omittedSkills.has(skill.name) && !(skillConfig.problems ?? []).includes(skill.name));
  let servers: MCPServerConfig[] = [];
  while (!abort.signal.aborted && !discoveryCancelled && selectedServers?.size !== 0) {
    try {
      servers = (await DriveService.AIMCPServers()) ?? [];
      break;
    } catch (err) {
      const choice = await recover("servers", "", err);
      if (choice === "retry") continue;
      if (choice === "cancel") discoveryCancelled = true;
      break;
    }
  }
  for (const server of servers ?? []) {
    if (abort.signal.aborted || discoveryCancelled) break;
    if (!server.enabled || !selected(selectedServers, server.name)) continue;
    let transport = server.transport;
    while (!abort.signal.aborted) {
      const id = `mcp-${++aiRequestSerial}`;
      requestId = id;
      const cancel = () => void DriveService.AICancel(id).catch(() => undefined);
      abort.signal.addEventListener("abort", cancel, { once: true });
      try {
        const tools = (await DriveService.AIMCPServerTools(id, server.name, false, transport)) ?? [];
        if (externalTools.length + tools.length > 256) throw new Error(t("启用的 MCP 工具过多。"));
        externalTools.push(...tools);
        discoveredServers.push(server.name);
        break;
      } catch (err) {
        const choice = await recover("mcp", server.name, err);
        if (choice === "cancel") discoveryCancelled = true;
        if (choice !== "retry") break;
        try { transport = (await DriveService.AIMCPServers())?.find((item) => item.name === server.name && item.enabled)?.transport ?? transport; }
        catch { /* The next discovery reports the failure without skipping this server. */ }
      } finally {
        abort.signal.removeEventListener("abort", cancel);
        if (requestId === id) requestId = "";
      }
    }
  }
  if (abort.signal.aborted || discoveryCancelled || serial !== taskSerial) {
    if (turnAbort === abort) turnAbort = null;
    if (serial === taskSerial) {
      assistant.live = null;
      assistant.prompt = text;
      if (retrySelection === undefined) assistant.extensionSelection = selection;
      say(t("本轮尚未发送给模型，你的输入会保留。"));
    }
    return;
  }
  const hasExtensions = !!skillConfig.skills?.length || !!externalTools?.length;
  const extFingerprint = hasExtensions ? extensionConsentFingerprint(account, s, skillConfig.skills ?? [], externalTools) : "";
  // An account re-added under the same key has no native metadata consent.
  const extensionRemembered = hasExtensions && !!accountById(account)?.aiConsent && hasRememberedExtensionConsent(account, extFingerprint);
  const turn = await runTurn(
    {
      chat,
      json: (request) => complete(request, ""),
      tools: turnTools(account, serial, conv, () => tokensLeft(conv.usage.limit, conv.usage.used + spent.turn + spent.tools), (n) => (spent.tools += n), scope),
      skills: skillConfig.skills ?? [],
      readSkill: (name, path) => DriveService.AIReadSkill(name, path),
      runSkillScript,
      externalTools: externalTools ?? [],
      callExternal: callExternalTool,
      consent: (d: TurnDisclosure) =>
        askConsent({
          title: t("确认本轮发送给模型的内容"),
          lede: hasExtensions ? t("本轮将使用已启用的 AI 扩展；请检查发送范围。每次第三方工具调用还会单独确认。") : t("本轮仅确认这一次：AI 查询本地文件的结果也将一并发送，不会逐步弹窗确认。"),
          sends: d.sends + extra,
          notSends: d.notSent,
          extensions: hasExtensions,
          estimate: d.estimate,
          limit: conv.usage.limit,
          onRemember: hasExtensions
            ? async () => {
                rememberExtensionConsent(account, extFingerprint);
                await setAIConsent(account, "metadata", true);
              }
            : undefined,
        }),
      budget: Math.max(0, tokensLeft(conv.usage.limit, conv.usage.used)),
      describe: errorText,
    },
    { turns: conv.turns, handles },
    text,
    {
      mode: s.tools === "no" ? "json" : "tools",
      alwaysAllow: assistant.autonomy === "auto" ? true : (hasExtensions ? extensionRemembered : alwaysAllowed()),
      stream: s.stream !== "no",
      signal: abort.signal,
      context,
      id: turnId,
      onUpdate: (t) => {
        if (serial !== taskSerial) return;
        spent.turn = t.usage.input + t.usage.output;
        assistant.live = {
          turnId,
          user: t.user,
          scope: scopeSnapshot,
          text: t.text,
          traces: t.traces,
          cards: t.cards,
          ...(t.resultGroups === undefined ? {} : {
            resultGroups: t.resultGroups.map((group) => ({
              ...group,
              sourceIds: group.sourceIds.slice(),
              ...(group.fileIds === undefined ? {} : { fileIds: group.fileIds.slice() }),
            })),
          }),
        };
      },
    },
  );
  if (turnAbort === abort) turnAbort = null;
  assistant.busy = "";
  if (serial !== taskSerial || assistant.conversation?.id !== conv.id) return;
  if (turn.denied) turn.notice = t("未发送：保留本地结果。");
  turn.scope = scopeSnapshot;
  turn.extensionSelection = { skills: (skillConfig.skills ?? []).map((skill) => skill.name), servers: discoveredServers };
  conv.turns.push(turn);
  conv.usage.used += turn.usage.input + turn.usage.output + spent.tools;
  assistant.live = null;
  assistant.freshCardIds =
    assistant.autonomy === "smooth" && turn.stop === "end" && !turn.denied
      ? turn.cards.filter((c) => c.state === "draft").map((c) => c.id)
      : [];
  if (turn.modeNote) say(turn.modeNote);
  await saveConversation(conv);
  if (assistant.autonomy === "auto" && turn.stop === "end" && !turn.denied && serial === taskSerial && assistant.conversation?.id === conv.id) {
    for (const card of turn.cards) {
      if (serial !== taskSerial || assistant.conversation?.id !== conv.id || assistant.autonomy !== "auto") break;
      if (card.state !== "draft") continue;
      if (card.kind === "plan" && card.counts.conflicts === 0 && card.counts.changes > 0) {
        await approvePlanCardInline(turn.id, card.id);
      } else if (
        card.kind === "offline" ||
        card.kind === "download" ||
        (card.kind === "operation" && !["upload_files", "upload_folder", "upload_torrent", "extract_archive"].includes(card.action))
      ) {
        await runCard(turn.id, card.id);
      }
    }
  }
}

/** Retry stays offered on the idle conversation's last failed or index-blocked turn, even while the index builds. */
export const retryTurnId = computed(() => {
  const last = assistant.conversation?.turns.at(-1);
  return last && retryable(last) && idle() && assistant.account === currentId.value ? last.id : "";
});

/** retryTurn asks the same words and scope again in place, waiting for a blocked index to become ready. */
export async function retryTurn(turnId: string) {
  const conv = assistant.conversation;
  const last = conv?.turns.at(-1);
  if (!conv || !last || retryTurnId.value !== turnId) return;
  if (indexBlocked(last) && !indexReady.value) return;
  const scope = last.scope ?? {};
  conv.turns.pop();
  await startTurn(last.user, scope, last.extensionSelection ?? null);
}

/* ---------- the turn's tools ---------- */

/** rowOf is an entry as a tool reports it, `path` the folder it is in. */
function rowOf(e: Pick<Entry, "id" | "name" | "folder" | "size" | "modifiedTime">, path: string): ModelRow {
  return { id: e.id, name: e.name, folder: e.folder, path, size: e.size, modifiedTime: e.modifiedTime };
}

/** cardRowOf keeps a row on a card (real id, local only), uncut: a download or share card lists everything it acts on. */
function cardRowOf(e: Pick<Entry, "id" | "name" | "folder" | "size" | "modifiedTime">, path: string): CardRow {
  return { id: e.id, name: e.name, folder: e.folder, path, size: e.size, modified: e.modifiedTime, played: "" };
}

/** pathOfParent is the folder an entry is in, "Media/Documentaries" ("" = the root). */
async function pathOfParent(parentId: string): Promise<string> {
  if (!parentId) return "";
  const trail = (await DriveService.FolderTrail(parentId)) ?? [];
  return trail.map((c) => c.name).join("/");
}

/** resolveFolder turns the model's folder (a handle, or a path from the root) into an id and a path. */
async function resolveFolder(account: string, ref: FolderRef, scope: AskScope = {}): Promise<FolderRef> {
  if (ref.id || !ref.path) return ref;
  const found = scopeFolders((await DriveService.FindFolders(account, ref.path)) ?? [], scope);
  if (!found.length) throw new Error(`Could not find folder “${ref.path}」`);
  if (found.length !== 1) {
    throw new Error(`Multiple folders with the same name were found. Please select one using its full path or number:\n${foldersForModel(found, handles)}`);
  }
  return { id: found[0].id, path: modelPath(found[0].path) };
}

function scopeFolders<T extends { id: string; trail: Crumb[] | null }>(found: T[], scope: AskScope): T[] {
  if (scope.entries) {
    const selected = new Set(scope.entries.filter((entry) => entry.folder).map((entry) => entry.id));
    return found.filter((folder) => selected.has(folder.id));
  }
  const root = scope.folder?.at(-1)?.id;
  return root ? found.filter((folder) => folder.id === root || folder.trail?.some((crumb) => crumb.id === root)) : found;
}

/** trailOf is a folder's breadcrumb ([] = the root). */
async function trailOf(folderId: string): Promise<Crumb[]> {
  return folderId ? ((await DriveService.FolderTrail(folderId)) ?? []).map((c) => ({ id: c.id, name: c.name })) : [];
}

async function checkScopeTargets(scope: AskScope, targets: readonly AgentTarget[]): Promise<void> {
  if (scope.entries) {
    const ids = new Set(scope.entries.map((e) => e.id));
    if (targets.some((target) => !ids.has(target.id))) throw new Error(t("对象不在本轮范围内，请先切换范围"));
    return;
  }
  const root = scope.folder?.at(-1)?.id;
  if (!root) return;
  for (const target of targets) {
    const trail = target.folder ? await trailOf(target.id) : await trailOf((await DriveService.FileDetail(target.id)).parentId);
    if (!trail.some((c) => c.id === root)) throw new Error(t("对象不在本轮范围内，请先切换范围"));
  }
}

async function scopedQuery(account: string, query: AIQuery, scope: AskScope): Promise<AIQuery> {
  const local = { ...query };
  if (scope.entries) local.ids = scope.entries.map((e) => e.id);
  const root = scope.folder?.at(-1);
  if (query.under) {
    const folder = await resolveFolder(account, { id: "", path: query.under }, scope);
    if (root) await checkScopeTargets({ folder: scope.folder }, [{ id: folder.id, folder: true }]);
    local.folderId = folder.id;
    local.under = folder.path;
  } else if (root) {
    local.folderId = root.id;
    local.under = scope.folder!.map((c) => c.name).join("/");
  }
  return local;
}

const OPERATION_TITLES: Record<OperationAction, string> = {
  create_folder: N_("新建文件夹"), copy: N_("复制"), star: N_("加星标"), unstar: N_("取消星标"), restore: N_("从回收站恢复"),
  pause_download: N_("暂停下载"), resume_download: N_("继续下载"), restart_download: N_("重新下载"), cancel_download: N_("取消下载"), remove_download: N_("移除下载记录"),
  retry_upload: N_("重试上传"), cancel_upload: N_("取消上传"), remove_upload: N_("移除上传记录"),
  retry_cloud_task: N_("重试云添加任务"), remove_cloud_task: N_("移除云添加任务"), cancel_share: N_("取消分享"),
  upload_files: N_("上传文件"), upload_folder: N_("上传文件夹"), upload_torrent: N_("添加种子"),
  extract_archive: N_("在线解压"), open_file: N_("打开文件"),
};

function operationResource(action: OperationAction): ResourcesCard["resource"] | null {
  if (action === "restore") return "trash";
  if (action === "cancel_share") return "shares";
  return action.endsWith("_download") || action.endsWith("_upload") || action.endsWith("_cloud_task") ? "transfers" : null;
}

function requireDriveScope(scope: AskScope): void {
  if (scope.entries || scope.folder?.length) throw new Error(t("此查询需要将范围切换为整个云盘"));
}

async function resourcePage(account: string, resource: ResourcesCard["resource"], pageToken: string): Promise<ResourcesCard> {
  const page = await DriveService.AssistantResources(account, resource, pageToken);
  return {
    resource,
    kind: "resources", id: "", title: resource === "trash" ? t("回收站") : resource === "shares" ? t("我的分享") : t("传输任务"),
    state: "done", note: "", nextPageToken: page.nextPageToken,
    rows: (page.items ?? []).map((row) => ({
      id: row.id, name: row.name, kind: row.kind as ResourceRow["kind"], folder: row.folder,
      parentId: row.parentId, path: "", size: row.size, modified: row.modifiedTime, state: row.state, progress: row.progress,
    })),
  };
}

/** Resolve every requested resource, not merely the first catalog page. */
async function resourceTargets(account: string, resource: ResourcesCard["resource"], targets: readonly { id: string }[], kinds: readonly HandleKind[]): Promise<ResourceRow[]> {
  const wanted = new Set(targets.map((target) => target.id));
  const found = new Map<string, ResourceRow>();
  const seen = new Set<string>();
  let token = "";
  do {
    if (seen.has(token)) throw new Error(t("结果分页已变化，请重新查询"));
    seen.add(token);
    const page = await resourcePage(account, resource, token);
    for (const row of page.rows) if (kinds.includes(row.kind) && wanted.has(row.id)) found.set(row.id, row);
    token = page.nextPageToken;
  } while (token && found.size !== wanted.size);
  if (found.size !== wanted.size) throw new Error(t("操作对象已变化，请重新查询后确认"));
  return targets.map((target) => found.get(target.id)!);
}

async function operationFolder(account: string, ref: FolderRef | null, scope: AskScope): Promise<FolderRef> {
  const folder = await resolveFolder(account, ref ?? {
    id: scope.folder?.at(-1)?.id ?? "",
    path: scope.folder?.map((crumb) => crumb.name).join("/") ?? "",
  }, scope);
  await checkScopeTargets(scope, [{ id: folder.id, folder: true }]);
  if (folder.id) {
    const entry = await DriveService.FileDetail(folder.id);
    if (!entry.folder || entry.trashed) throw new Error(t("目标文件夹已变化，请重新选择"));
    return { id: entry.id, path: (await trailOf(entry.id)).map((crumb) => crumb.name).join("/") };
  }
  return { id: "", path: "" };
}

async function operationDraft(account: string, args: ToolArgsMap["propose_operation"], scope: AskScope): Promise<OperationCard> {
  const resource = operationResource(args.action);
  let rows: CardRow[];
  if (resource) {
    requireDriveScope(scope);
    rows = (await resourceTargets(account, resource, args.targets, operationHandleKinds(args.action))).map((row) => ({
      id: row.id, name: row.name, folder: row.folder, path: "", size: row.size, modified: row.modified, played: "",
    }));
  } else {
    const targets = args.targets.map((target) => ({ id: target.id, folder: target.kind === "folder" }));
    await checkScopeTargets(scope, targets);
    rows = await targetRows(targets);
  }
  const needsFolder = args.action === "copy" || args.action === "create_folder" || args.action.startsWith("upload_");
  const folder = needsFolder ? await operationFolder(account, args.folder, scope) : { id: "", path: "" };
  return {
    kind: "operation", id: "", title: t(OPERATION_TITLES[args.action]), state: "draft", note: "", action: args.action,
    rows, targetIds: args.targets.map((target) => target.id), folderId: folder.id, path: folder.path, name: args.name,
    scope: snapshotScope(scope), progress: { done: 0, total: Math.max(1, rows.length) }, results: [], stopped: false,
  };
}

/**
 * turnTools are the tools of one turn: read-only ones answer from the
 * index and the account at once; plan tools only build cards. `room` is
 * what the conversation may still spend, for organize_media's own identify
 * requests, which `spend` counts.
 */
function turnTools(account: string, serial: number, conv: ConversationView, room: () => number, spend: (n: number) => void, scope: AskScope): ToolImpls {
  return {
    search_files: async ({ query }) => {
      const local = await scopedQuery(account, query, scope);
      const result = await DriveService.SearchIndex(account, local);
      const forModel = searchForModel(result, local, handles);
      const card: FilesCard = {
        kind: "files",
        id: "",
        title: query.aggregate ? t("本地统计") : t("本地搜索结果"),
        state: "done",
        note: result.underMissing ? t("没有找到「{folder}」文件夹", { folder: query.under ?? "" }) : "",
        total: result.total,
        rows: cardRows(result.hits ?? []),
        aggregate: (result.aggregate ?? []).slice(0, ROW_LIMIT).map((a) => ({ key: a.key, label: a.label, size: a.size, count: a.count })),
        query: local,
      };
      return { forModel, trace: t("{n} 项", { n: result.total }), card };
    },
    search_all_accounts: async ({ keywords, category, limit }) => {
      requireDriveScope(scope);
      const query: AIQuery = { ...emptyQuery(), keywords, category: category as AIQuery["category"], limit };
      const req: ListRequest = {
        view: "search",
        parentId: "",
        query: keywords.join(" "),
        category: category || "all",
        sort: "modified",
        asc: false,
        offset: 0,
        pageToken: "",
      };
      const page = await DriveService.ListAllAccounts(req, "", query);
      const items = page.entries ?? [];
      const modelRows: ModelRow[] = items.slice(0, limit).map((item) => ({
        id: item.entry.id,
        name: item.entry.name,
        folder: item.entry.folder,
        path: item.account === account ? "" : accountName(item.account),
        size: item.entry.size,
        modifiedTime: item.entry.modifiedTime,
        position: 0,
        duration: item.entry.duration,
      }));
      const rows = cardRows(modelRows).map((row, idx) => ({
        ...row,
        account: items[idx].account,
        accountLabel: accountName(items[idx].account),
      }));
      const card: FilesCard = {
        kind: "files",
        id: "",
        title: t("跨账号检索结果"),
        state: "done",
        note: "",
        total: page.total,
        rows,
        aggregate: [],
        query: null,
      };
      const ownModelRows = modelRows.filter((_, idx) => items[idx].account === account);
      const foreignApprovedLines: string[] = [];
      let withheldForeign = 0;
      items.slice(0, limit).forEach((item) => {
        if (item.account === account) return;
        if (accountById(item.account)?.aiConsent) {
          foreignApprovedLines.push(`- [read-only · ${accountName(item.account)}] ${item.entry.name}${item.entry.folder ? " (folder)" : ""}`);
        } else {
          withheldForeign += 1;
        }
      });
      const ownText = ownModelRows.length
        ? searchForModel({ hits: ownModelRows, total: ownModelRows.length, aggregate: [], under: "" }, query, handles)
        : "No matches in the active account.";
      const parts = [ownText];
      if (foreignApprovedLines.length) {
        parts.push(`Other signed-in accounts with AI consent (read-only; switch account to inspect or modify):\n${foreignApprovedLines.join("\n")}`);
      }
      if (withheldForeign > 0) {
        parts.push(`${withheldForeign} match(es) in other signed-in account(s) are visible locally to the user, withheld from the model because AI metadata consent is not enabled for those account(s).`);
      }
      const forModel = parts.join("\n");
      return { forModel, trace: t("{n} 项", { n: page.total }), card };
    },
    find_folders: async ({ path }) => {
      const found = scopeFolders((await DriveService.FindFolders(account, path)) ?? [], scope);
      return { forModel: foldersForModel(found, handles), trace: t("{n} 个文件夹", { n: found.length }) };
    },
    folder_summary: async ({ folder }) => {
      const f = await resolveFolder(account, !folder.id && !folder.path && scope.folder?.length
        ? { id: scope.folder.at(-1)!.id, path: scope.folder.map((c) => c.name).join("/") } : folder, scope);
      if (scope.entries) throw new Error(t("统计文件夹前请将范围切换为当前文件夹"));
      await checkScopeTargets(scope, [{ id: f.id, folder: true }]);
      const [stats, inside] = await Promise.all([DriveService.FolderStats(account, f.id), DriveService.PlanTree(account, f.id, [], [])]);
      const children = (inside ?? []).filter((e) => e.parentId === f.id).map((e) => rowOf(e, f.path));
      const largest = (stats.largest ?? []).map((e) => rowOf(e, f.path));
      const card: StatsCard = {
        kind: "stats",
        id: "",
        title: t("「{name}」内容概览", { name: f.path.split("/").pop() || t("全部文件") }),
        state: "done",
        note: "",
        folderId: f.id,
        path: f.path,
        stats: { ...stats, largest },
      };
      return { forModel: folderSummaryForModel(f.path, { ...stats, largest }, children, handles), trace: t("{n} 个文件", { n: stats.files }), card };
    },
    file_info: async ({ target }) => {
      await checkScopeTargets(scope, [target]);
      const d = await DriveService.FileDetail(target.id);
      const path = await pathOfParent(d.parentId);
      const info = {
        ...rowOf(d, path),
        createdTime: d.createdTime,
        category: d.category,
        width: d.width,
        height: d.height,
        duration: d.duration,
        children: d.children >= 0 ? d.children : undefined,
      };
      return { forModel: fileInfoForModel(info, handles), trace: d.name };
    },
    recent_plays: async () => {
      if (scope.entries || scope.folder?.length) {
        const local = await scopedQuery(account, { ...parseSearch("", new Date()).query, played: "any", sort: "played", limit: ROW_LIMIT }, scope);
        const result = await DriveService.SearchIndex(account, local);
        const card: FilesCard = { kind: "files", id: "", title: t("最近播放"), state: "done", note: "", total: result.total, rows: cardRows(result.hits ?? []), aggregate: [], query: local };
        return { forModel: searchForModel(result, local, handles), trace: t("{n} 条", { n: result.total }), card };
      }
      const plays = (await DriveService.RecentPlays(ROW_LIMIT)) ?? [];
      const rows = plays
        .filter((p) => p.available)
        .map((p) => ({ id: p.fileId, name: p.name, folder: false, path: "", size: 0, modifiedTime: p.playedAt, position: p.position, duration: p.duration }));
      const card: FilesCard = { kind: "files", id: "", title: t("最近播放"), state: "done", note: "", total: rows.length, rows: cardRows(rows), aggregate: [], query: null };
      return { forModel: playsForModel(plays, handles), trace: t("{n} 条", { n: plays.length }), card };
    },
    transfer_status: async ({ pageToken }) => {
      requireDriveScope(scope);
      const card = await resourcePage(account, "transfers", pageToken);
      return { forModel: resourcesForModel(card.rows, card.nextPageToken, handles, card.resource), trace: t("{n} 项", { n: card.rows.length }), card };
    },
    storage_quota: async () => {
      const q = await DriveService.Quota();
      return { forModel: quotaForModel(q), trace: t("已读取") };
    },
    cleanup_results: async () => {
      if (scope.entries || scope.folder?.length) throw new Error(t("此查询需要将范围切换为整个云盘"));
      const mine = cleanup.account === account;
      return { forModel: cleanupForModel(mine ? cleanup.dup.page : null, mine ? cleanup.empty.page : null, handles), trace: t("已读取") };
    },
    list_trash: async ({ pageToken }) => {
      requireDriveScope(scope);
      const card = await resourcePage(account, "trash", pageToken);
      return { forModel: resourcesForModel(card.rows, card.nextPageToken, handles, card.resource), trace: t("{n} 项", { n: card.rows.length }), card };
    },
    list_shares: async ({ pageToken }) => {
      requireDriveScope(scope);
      const card = await resourcePage(account, "shares", pageToken);
      return { forModel: resourcesForModel(card.rows, card.nextPageToken, handles, card.resource), trace: t("{n} 项", { n: card.rows.length }), card };
    },
    propose_operation: async (args) => {
      const card = await operationDraft(account, args, scope);
      if (serial !== taskSerial || account !== currentId.value) throw new Error(t("操作范围或账号已变化，请重新发起"));
      return { forModel: "Confirmation card generated. Nothing has been submitted. The user must review and confirm in the card.", trace: card.title, card };
    },
    organize_media: async ({ folder, targets, instructions }) => {
      let plan: AssistantPlan;
      const selected = targets.length ? targets : !folder && scope.entries ? scope.entries : [];
      if (selected.length) {
        await checkScopeTargets(scope, selected);
        plan = selected.length === 1 && selected[0].folder
          ? await localMediaPlan({ account, scope: await trailOf(selected[0].id), instructions })
          : await selectionPlan(account, selected.map((target) => target.id), { instructions });
      } else {
        if (scope.entries) throw new Error(t("请明确选择本轮范围内的文件"));
        const f = folder ? await resolveFolder(account, folder, scope) : { id: scope.folder?.at(-1)?.id ?? "", path: "" };
        await checkScopeTargets(scope, [{ id: f.id, folder: true }]);
        plan = await localMediaPlan({ account, scope: await trailOf(f.id), instructions });
      }
      if (serial !== taskSerial) throw new Error("Canceled");
      // The low groups go to the model inside the turn the user agreed to, as long as the conversation has room.
      if (plan.low.length) {
        try {
          plan = await identifyPlan(plan, serial, room, spend);
        } catch (err) {
          if (serial !== taskSerial) throw err;
        }
      }
      // What the user asked of the layout (put in 「Documentaries」, put anime separately) is a follow-up over
      // every group: patterns and earlier answers only, TMDB-named groups as 「Matched」.
      if (plan.instructions.trim()) {
        const prepared = followUp(plan.identities, plan.groups, plan.instructions);
        if (prepared.disclosure.estimate.low <= room()) {
          try {
            const reply = await complete(prepared.request, t("正在更新计划…"));
            if (serial !== taskSerial) throw new Error("Canceled");
            spend(reply.input + reply.outputTokens);
            plan = await withFollowUp(plan, parseIdentities(reply.output, plan.groups), "", 0);
          } catch (err) {
            if (serial !== taskSerial) throw err;
          }
        }
      }
      plan.conversation = conv.id;
      drafts.set(plan.id, plan);
      assistant.draftVersion += 1;
      conv.plans[plan.id] = { kind: "media", scope: plan.scope, ids: plan.ids ?? [], instructions: plan.instructions, identities: plan.modelIdentities };
      const counts = planCounts(plan.changes, plan.base.kept.length, problems(plan.changes, plan.tree));
      const matched = new Set(plan.identities.filter((i) => i.source === "tmdb").map((i) => i.id));
      const card: PlanCard = {
        kind: "plan",
        id: plan.id,
        title: planRoute(plan.scope.length ? plan.scopeName : t("全部文件"), plan.changes),
        state: "draft",
        note: "",
        tool: "organize_media",
        planId: plan.id,
        scopeId: plan.scope.at(-1)?.id ?? "",
        scopePath: plan.scope.map((c) => c.name).join("/"),
        counts,
        sample: planSample(plan.changes),
        source: cardSource(plan.origin),
        recordId: "",
      };
      // The model receives uncertainty without permission to change those groups.
      const rest = plan.low.length ? `There are still ${plan.low.length} groups whose rules could not be determined; leave them unchanged.` : "";
      return { forModel: `${mediaSummaryForModel(plan.groups, matched)}\n${planForModel(counts, rest)}`, trace: t("{n} 项可整理", { n: counts.changes }), card };
    },
    propose_changes: async ({ title, items }) => {
      await checkScopeTargets(scope, items);
      const plan = await changesPlan(account, title, items);
      plan.conversation = conv.id;
      drafts.set(plan.id, plan);
      assistant.draftVersion += 1;
      conv.plans[plan.id] = { kind: "changes", title, items };
      const errors = problems(plan.changes, plan.tree);
      const counts = planCounts(plan.changes, 0, errors);
      const card: PlanCard = {
        kind: "plan",
        id: plan.id,
        title: oneLine(title),
        state: "draft",
        note: "",
        tool: "propose_changes",
        planId: plan.id,
        scopeId: "",
        scopePath: "",
        counts,
        sample: planSample(plan.changes),
        source: "",
        recordId: "",
      };
      const gone = items.length - plan.base.changes.length;
      return { forModel: planForModel(counts, gone ? `${gone} items are no longer in the index and were not included in the plan.` : ""), trace: t("{n} 项", { n: counts.changes }), card };
    },
    propose_rule_changes: async ({ title, folder, keywords, category, minSize, played, stripBoilerplate, targetPath, trash }) => {
      const resolvedFolder = folder ? await resolveFolder(account, folder, scope) : null;
      if (resolvedFolder) await checkScopeTargets(scope, [{ id: resolvedFolder.id, folder: true }]);
      const baseQuery: AIQuery = {
        ...emptyQuery(),
        keywords,
        category: category as AIQuery["category"],
        minSize,
        played,
        under: "",
        limit: 200,
      };
      const local = await scopedQuery(account, baseQuery, scope);
      if (resolvedFolder) {
        local.folderId = resolvedFolder.id;
        local.under = resolvedFolder.path;
      }
      local.limit = 200;
      const result = await DriveService.SearchIndex(account, local);
      const hits = result.hits ?? [];
      if (!hits.length) {
        return { forModel: "No files matched the rule criteria; no plan card was generated.", trace: t("{n} 项", { n: 0 }) };
      }
      const items: ProposedItem[] = [];
      for (const hit of hits) {
        const cleaned = stripBoilerplate && !hit.folder ? cleanFileName(hit.name) : "";
        const nextName = cleaned && cleaned !== hit.name ? cleaned : "";
        if (!trash && !nextName && targetPath === null) continue;
        items.push({ id: hit.id, folder: hit.folder, toPath: trash ? null : targetPath, name: nextName, trash });
      }
      if (!items.length) {
        return { forModel: "All matched filenames were already clean and no move/trash rule applied.", trace: t("{n} 项", { n: 0 }) };
      }
      const plan = await changesPlan(account, title, items);
      if (serial !== taskSerial) throw new Error("Canceled");
      plan.conversation = conv.id;
      drafts.set(plan.id, plan);
      assistant.draftVersion += 1;
      conv.plans[plan.id] = { kind: "changes", title, items };
      const errors = problems(plan.changes, plan.tree);
      const counts = planCounts(plan.changes, 0, errors);
      const scopeId = resolvedFolder ? resolvedFolder.id : scope.folder?.at(-1)?.id ?? "";
      const scopePath = resolvedFolder ? resolvedFolder.path : scope.folder?.map((c) => c.name).join("/") ?? "";
      const card: PlanCard = {
        kind: "plan",
        id: plan.id,
        title: oneLine(title),
        state: "draft",
        note: result.total > hits.length ? t("已按规则预览前 {n} 项（共命中 {total} 项）", { n: hits.length, total: result.total }) : "",
        tool: "propose_changes",
        planId: plan.id,
        scopeId,
        scopePath,
        counts,
        sample: planSample(plan.changes),
        source: "rules",
        recordId: "",
      };
      return { forModel: planForModel(counts), trace: t("{n} 项", { n: counts.changes }), card };
    },
    propose_offline_add: async ({ urls, taskIds, folder }) => {
      const f = folder ? await resolveFolder(account, folder, scope) : { id: scope.folder?.at(-1)?.id ?? "", path: scope.folder?.map((c) => c.name).join("/") ?? "" };
      const card: OfflineCard = { kind: "offline", id: "", title: t("云添加"), state: "draft", note: "", urls, taskIds, folderId: f.id, path: f.path };
      return {
        forModel: `Cloud add card generated:${urls.length + taskIds.length} items, saving to “${f.path || "Root directory"}”. Not yet executed; awaiting user confirmation.`,
        trace: t("{n} 项", { n: urls.length + taskIds.length }),
        card,
      };
    },
    propose_download: async ({ targets }) => {
      await checkScopeTargets(scope, targets);
      const rows = await targetRows(targets);
      const card: DownloadCard = { kind: "download", id: "", title: t("下载到电脑"), state: "draft", note: "", rows };
      return { forModel: `已生成下载卡片：${rows.length} 项。尚未执行，等待用户确认。`, trace: t("{n} 项", { n: rows.length }), card }; // i18n-ignore
    },
    propose_share: async ({ targets }) => {
      await checkScopeTargets(scope, targets);
      const rows = await targetRows(targets);
      const card: ShareCard = { kind: "share", id: "", title: t("创建分享"), state: "draft", note: "", rows };
      return { forModel: `已生成分享卡片：${rows.length} 项。尚未执行，等待用户确认。`, trace: t("{n} 项", { n: rows.length }), card }; // i18n-ignore
    },
  };
}

/** targetRows names what a download or share card acts on. */
async function targetRows(targets: readonly AgentTarget[]): Promise<CardRow[]> {
  const details = await Promise.all(targets.map(async (target) => {
    const entry = await DriveService.FileDetail(target.id);
    if (entry.trashed || entry.folder !== target.folder) throw new Error(t("操作对象已变化，请重新查询后确认"));
    return cardRowOf(entry, await pathOfParent(entry.parentId));
  }));
  return details;
}

/* ---------- cards ---------- */

/** setCard replaces a card of the open conversation and saves it. */
async function setCard(turnId: string, cardId: string, patch: Partial<Card>) {
  const conv = assistant.conversation;
  const turn = conv?.turns.find((t) => t.id === turnId);
  const at = turn ? turn.cards.findIndex((c) => c.id === cardId) : -1;
  if (!conv || !turn || at < 0) return;
  turn.cards.splice(at, 1, { ...turn.cards[at], ...patch } as Card);
  await saveConversation(conv);
}

/** entriesOf reads what card rows name again, as the drive has them now. */
async function entriesOf(rows: readonly CardRow[]): Promise<Entry[]> {
  return Promise.all(rows.map((r) => DriveService.FileDetail(r.id)));
}

/** Only the displayed, deduplicated ids enter this local draft; confirmation stays unchanged. */
export async function organizeAssistantResults(rows: readonly CardRow[]): Promise<void> {
  if (!idle() || assistant.account !== currentId.value || !rows.length) return;
  const unique = [...new Map(rows.map((row) => [row.id, row])).values()];
  await openPlan(t("正在读取所选文件…"), async (account) => unique.length === 1 && unique[0].folder
    ? localMediaPlan({ account, scope: await trailOf(unique[0].id) })
    : selectionPlan(account, unique.map((row) => row.id), {}));
}

/** Recheck the exact displayed names before making a local filename-cleanup preview. */
export async function cleanAssistantResults(rows: readonly CardRow[]): Promise<void> {
  if (!idle() || assistant.account !== currentId.value || !rows.length) return;
  const unique = [...new Map(rows.filter((row) => !row.folder).map((row) => [row.id, row])).values()];
  if (!unique.length) return;
  await openPlan(t("正在生成标题清洗预览…"), async (account) => {
    const entries = await entriesOf(unique);
    const items: ProposedItem[] = [];
    for (let i = 0; i < unique.length; i++) {
      const row = unique[i], entry = entries[i];
      if (entry.trashed || entry.folder || entry.name !== row.name || entry.size !== row.size || entry.modifiedTime !== row.modified) {
        throw new Error(t("操作对象已变化，请重新查询后确认"));
      }
      const name = cleanFileName(entry.name);
      if (name !== entry.name) items.push({ id: entry.id, folder: false, toPath: null, name, trash: false });
    }
    if (!items.length) throw new Error(t("所选文件名称已经较规范，无需清洗"));
    const plan = await changesPlan(account, t("清洗 {n} 项标题", { n: items.length }), items);
    plan.origin = "rules";
    plan.basis = t("按本地清洗规则生成，未请求模型；确认后才会改名。");
    return plan;
  });
}

/** Displayed folders stay single candidates; only explicitly selected items can reach execution. */
export async function cleanupAssistantResults(rows: readonly Pick<CardRow, "id" | "folder">[]): Promise<void> {
  if (!idle() || assistant.account !== currentId.value || !rows.length) return;
  const items: ProposedItem[] = [...new Map(rows.map((row) => [row.id, row])).values()]
    .map((row) => ({ id: row.id, folder: row.folder, toPath: null, name: "", trash: true }));
  await openPlan(t("正在读取所选文件…"), async (account) => {
    const plan = await changesPlan(account, t("清理展示的 {n} 项", { n: items.length }), items);
    plan.basis = t("根据展示结果生成清理预览；仅勾选并确认的项目会移到回收站，不会永久删除。");
    plan.base.changes = plan.base.changes.map((change) => ({ ...change, note: t("来自展示结果，确认后再勾选移到回收站") }));
    return rebuilt(plan, {});
  });
}

/** Fresh snapshots prevent a confirmed card from silently acting on changed files. */
async function checkedCardEntries(rows: readonly CardRow[], scope: AskScope, paths: boolean): Promise<Entry[]> {
  await checkScopeTargets(scope, rows);
  const entries = await entriesOf(rows);
  for (let i = 0; i < rows.length; i++) {
    const before = rows[i], now = entries[i];
    if (now.trashed || now.name !== before.name || now.folder !== before.folder || now.size !== before.size || now.modifiedTime !== before.modified ||
      (paths && await pathOfParent(now.parentId) !== before.path)) throw new Error(t("操作对象已变化，请重新查询后确认"));
  }
  return entries;
}

/** Stop affects only not-yet-submitted items; an accepted request is not rolled back. */
export function stopAssistantOperation(): void {
  if (!cardRun) return;
  cardRun.stop = true;
  assistant.stopping = true;
  if (cardRun.card.kind === "operation") cardRun.card.stopped = true;
}

async function executeOperationCard(account: string, card: OperationCard, scope: AskScope, check: () => void, persist: () => Promise<void>): Promise<void> {
  if (!OPERATION_ACTIONS.includes(card.action)) throw new Error(t("不支持的助手操作：{action}", { action: card.action }));
  const creates = card.action === "create_folder" || card.action.startsWith("upload_");
  if (card.targetIds.length > 200 || new Set(card.targetIds).size !== card.targetIds.length ||
    card.targetIds.length !== card.rows.length || card.targetIds.some((id, i) => id !== card.rows[i].id) ||
    (creates ? card.targetIds.length > 0 : !card.targetIds.length)) throw new Error(t("操作对象与所选动作不匹配"));
  const resource = operationResource(card.action);
  let entries: Entry[] = [];
  if (resource) {
    requireDriveScope(scope);
    const fresh = await resourceTargets(account, resource, card.rows, operationHandleKinds(card.action));
    // Size is stable while a transfer runs (its progress is not), and a
    // local queue number can be handed out again after a restart: the ID
    // alone would aim the card at whatever holds that number now.
    if (fresh.some((row, i) => row.name !== card.rows[i].name || row.folder !== card.rows[i].folder || row.size !== card.rows[i].size)) {
      throw new Error(t("操作对象已变化，请重新查询后确认"));
    }
  } else entries = await checkedCardEntries(card.rows, scope, true);
  check();
  const needsFolder = card.action === "copy" || creates;
  if (needsFolder) {
    const folder = await operationFolder(account, { id: card.folderId, path: card.path }, scope);
    if (modelPath(folder.path) !== modelPath(card.path)) throw new Error(t("目标文件夹已变化，请重新选择"));
    check();
  }
  card.progress = { done: 0, total: Math.max(1, card.targetIds.length) };
  card.results = [];
  if (card.action === "upload_files" || card.action === "upload_folder") {
    const paths = await Dialogs.OpenFile({
      ...uploadPickers[card.action === "upload_files" ? "files" : "folders"],
      Message: t("上传到「{name}」", { name: card.path || t("全部文件") }), ButtonText: t("上传"), AllowsMultipleSelection: true,
    });
    check();
    if (!paths?.length) {
      card.state = "cancelled";
      card.note = t("未选择文件，没有提交上传。");
      return;
    }
    const destination = await operationFolder(account, { id: card.folderId, path: card.path }, scope);
    if (destination.path !== card.path) throw new Error(t("目标文件夹已变化，请重新选择"));
    check();
    let batch: UploadBatchResult;
    try {
      batch = await DriveService.UploadFiles(account, paths, destination.id);
    } catch (err) {
      let message = errorText(err);
      for (const path of paths) message = message.split(path).join(t("所选文件"));
      throw new Error(message);
    }
    const added = batch.tasks ?? [];
    for (const task of added) applyUpload(task, true);
    card.results = [
      ...added.map((task) => ({ id: task.id, name: task.name, error: task.state === "failed" || task.state === "cancelled" ? t("失败") : "" })),
      ...(batch.failed ?? []).map((failure) => ({ id: "", name: failure.name, error: errorText(new Error(failure.error)) })),
    ];
    if (!card.results.length) throw new Error(t("服务未返回操作结果，请重新查询实际状态"));
    const failed = card.results.filter((result) => !!result.error).length;
    card.progress = { done: card.results.length, total: card.results.length };
    card.state = failed ? "failed" : "done";
    card.note = t("已提交 {n} 项，{failed} 项失败", { n: card.results.length - failed, failed });
    return;
  }
  if (card.action === "upload_torrent") {
    if (cloudAdd.draft.trim() || cloudAdd.torrent) throw new Error(t("云添加中有未提交的内容，请先完成或清除"));
    const path = await Dialogs.OpenFile({
      Title: t("选择种子文件"), Message: t("选择一个 .torrent 文件"), ButtonText: t("打开"),
      CanChooseFiles: true, CanChooseDirectories: false, Filters: [{ DisplayName: t("种子文件"), Pattern: "*.torrent" }],
    });
    check();
    if (!path) { card.state = "cancelled"; card.note = t("未选择种子，没有提交云添加。"); return; }
    const meta = await DriveService.ReadTorrent(path);
    const destination = await trailOf(card.folderId);
    check();
    if (cloudAdd.draft.trim() || cloudAdd.torrent) throw new Error(t("云添加中有未提交的内容，请先完成或清除"));
    cloudAdd.tab = "torrent";
    cloudAdd.torrent = meta;
    cloudAdd.picked = new Set((meta.files ?? []).map((file) => file.index));
    cloudAdd.dest = destination;
    ui.cloudAddOpen = true;
    card.note = t("已打开种子添加设置，尚未提交云添加。");
    card.progress.done = 1;
    card.state = "done";
    return;
  }
  if (card.action === "open_file" || card.action === "extract_archive") {
    if (entries.length !== 1) throw new Error(t("此操作一次只能选择一项"));
    check();
    if (card.action === "extract_archive") {
      if (entries[0].folder || entries[0].category !== "archive") throw new Error(t("请选择可在线解压的压缩包"));
      openExtract(entries[0]);
      card.note = t("已打开解压设置，尚未提交解压。");
    } else {
      const outcome = await viewEntry(entries[0]);
      if (outcome === "cancelled") {
        card.state = "cancelled";
        card.note = t("已取消打开文件，没有执行操作。");
        return;
      }
      if (outcome !== "opened") {
        card.state = "failed";
        card.note = t("文件未能打开，可能已移动或失效。");
        return;
      }
      card.note = t("已打开文件");
    }
    card.progress.done = 1;
    card.state = "done";
    return;
  }
  const ids = creates ? [""] : card.targetIds;
  for (const id of ids) {
    check();
    const name = card.rows.find((row) => row.id === id)?.name ?? card.name;
    const removal = card.action === "remove_upload" ? uploadRemoval({ account, id }) : null;
    try {
      const reply = await DriveService.AssistantOperate(account, { action: card.action, ids: id ? [id] : [], parentId: needsFolder ? card.folderId : "", name: card.name });
      if (reply.results?.length !== 1) throw new Error(t("服务未返回操作结果，请重新查询实际状态"));
      card.results.push(reply.results[0]);
      if (!reply.results[0].error) {
        if (card.action === "remove_download") forgetDownloads([{ account, id }]);
        else if (removal) forgetUploads([removal]);
        else if (card.action === "remove_cloud_task") {
          forgetCloudTasks(account, [id]);
        } else if (card.action === "retry_cloud_task") void refreshChangedTasks(account);
        else if (account === currentId.value) {
          if (card.action === "star" || card.action === "unstar") applyStarred([id], card.action === "star");
          else if (card.action === "cancel_share") removeCanceledShares(new Set([id]));
          else if (card.action === "restore" && ui.view === "trash") {
            removeEntries([id]);
            clearSelection();
            void loadTrashSummary();
          } else if (card.action === "create_folder" && ui.view === "all" && currentFolderId.value === card.folderId) void reload(false);
        }
      }
    } catch (err) {
      card.results.push({ id, name, error: errorText(err) });
    }
    card.progress.done += 1;
    await persist();
  }
  const failed = card.results.filter((result) => !!result.error).length;
  card.state = failed ? "failed" : "done";
  card.note = t("已提交 {n} 项，{failed} 项失败", { n: card.results.length - failed, failed });
}

/** Confirmed cards are pinned to their original conversation, account and scope. */
export async function runCard(turnId: string, cardId: string) {
  const conv = assistant.conversation;
  const found = conv ? findCard(conv.turns, cardId) : null;
  const card = found?.card;
  if (!conv || !found || found.turn.id !== turnId || !card || card.state !== "draft" || assistant.account !== currentId.value || !idle() ||
    !["operation", "offline", "download", "share"].includes(card.kind)) return;
  const account = assistant.account;
  const scope = snapshotScope(card.kind === "operation" ? card.scope : found.turn.scope ?? {});
  const snapshot = handles.snapshot();
  const run = { card, account, stop: false };
  cardRun = run;
  assistant.running = true;
  assistant.stopping = false;
  card.state = "running";
  card.note = "";
  const persist = async () => {
    if (!(await saveConversation(conv, account, snapshot))) throw new Error(t("保存状态失败，已暂停后续操作；已提交的操作无法撤回，建议查询最新状态。"));
  };
  const check = () => {
    if (run.stop || currentId.value !== account || assistant.conversation !== conv) {
      if (card.kind === "operation") card.stopped = true;
      throw new Error(t("已停止提交剩余项目；已发出的操作无法撤回，仍可能陆续完成。"));
    }
  };
  try {
    await persist();
    check();
    if (card.kind === "operation") await executeOperationCard(account, card, scope, check, persist);
    else if (card.kind === "offline") {
      const destination = await operationFolder(account, { id: card.folderId, path: card.path }, scope);
      if (modelPath(destination.path) !== modelPath(card.path)) throw new Error(t("目标文件夹已变化，请重新选择"));
      check();
      const tasks = new Map<string, TaskSummary>();
      const wanted = new Set(card.taskIds);
      const seen = new Set<string>();
      let token = "";
      while (tasks.size < wanted.size) {
        if (seen.has(token)) throw new Error(t("结果分页已变化，请重新查询"));
        seen.add(token);
        const page = await DriveService.Tasks(account, token);
        check();
        for (const task of page.tasks ?? []) if (wanted.has(task.id)) tasks.set(task.id, task);
        token = page.nextPageToken;
        if (!token) break;
      }
      check();
      // Only a failed BTIH task can be added again: a running or finished
      // one would duplicate its transfer, which is the rule retry_cloud_task
      // already enforces on the service side.
      const again = card.taskIds
        .map((id) => tasks.get(id))
        .filter((task): task is TaskSummary => !!task && task.phase === "PHASE_TYPE_ERROR")
        .map((task) => task.hash ?? "")
        .filter((hash) => hash);
      const missed = card.taskIds.length - again.length;
      const results = await DriveService.AddOfflineTasks(account, [...card.urls, ...again.map((hash) => `magnet:?xt=urn:btih:${hash}`)], destination.id);
      if (!results?.length) throw new Error(t("服务未返回操作结果，请重新查询实际状态"));
      recordOfflineLinkResults(account, results);
      const ok = results.filter((result) => result.ok).length;
      const failed = results.length - ok + missed;
      card.state = failed ? "failed" : "done";
      const note = t("已提交 {n} 项，{failed} 项失败", { n: ok, failed });
      card.note = missed ? t("{text}，{n} 个任务无法重新添加", { text: note, n: missed }) : note;
      void refreshChangedTasks(account);
    } else if (card.kind === "download" || card.kind === "share") {
      const entries = await checkedCardEntries(card.rows, scope, false);
      check();
      if (card.kind === "download") {
        const added = await DriveService.DownloadFiles(account, entries.map(downloadItem));
        if (!added?.length) throw new Error(t("服务未返回操作结果，请重新查询实际状态"));
        for (const task of added) applyDownload(task);
        const failed = added.filter((task) => task.state === "failed" || task.state === "cancelled").length;
        card.state = failed ? "failed" : "done";
        card.note = t("已提交 {n} 项，{failed} 项失败", { n: added.length - failed, failed });
      } else {
        openCreateShare(entries);
        card.state = "done";
        card.note = t("已打开分享设置");
      }
    }
  } catch (err) {
    card.state = "failed";
    card.note = errorText(err);
  } finally {
    await saveConversation(conv, account, snapshot);
    if (cardRun === run) {
      cardRun = null;
      assistant.running = false;
      assistant.stopping = false;
    }
  }
}

/** discardCard is Discard: the card stays in the conversation, marked so. */
export async function discardCard(turnId: string, cardId: string) {
  const found = assistant.conversation ? findCard(assistant.conversation.turns, cardId) : null;
  if (!found || found.card.state !== "draft") return;
  if (found.card.kind === "plan") drafts.delete(found.card.planId);
  await setCard(turnId, cardId, { state: "cancelled", note: t("已放弃") });
}

/** openPlanCard is View Full Plan: the draft (rebuilt from the saved proposal after a restart), or the run's receipt. */
export async function openPlanCard(cardId: string) {
  const conv = assistant.conversation;
  const found = conv ? findCard(conv.turns, cardId) : null;
  if (!conv || !found || found.card.kind !== "plan" || !idle()) return;
  const account = assistant.account || currentId.value;
  if (!account || account !== currentId.value) return;
  const serial = taskSerial;
  const card = found.card;
  if (card.recordId) {
    let record = assistant.history.find((r) => r.id === card.recordId);
    if (!record) {
      assistant.busy = t("正在读取执行记录…");
      try {
        const list = (await DriveService.OrganizeHistory(account).catch(() => null)) ?? [];
        record = list.find((r) => r.id === card.recordId);
      } finally {
        if (serial === taskSerial) assistant.busy = "";
      }
      if (serial !== taskSerial || account !== currentId.value || assistant.conversation?.id !== conv.id) return;
    }
    if (record) openAssistantRecord(record);
    else say(t("找不到这次整理的记录"), "warning");
    return;
  }
  if (card.state !== "draft") return;
  let plan = drafts.get(card.planId);
  assistant.busy = plan ? t("正在核对计划…") : t("正在重新生成计划…");
  try {
    if (!plan) {
      const proposal = conv.plans[card.planId];
      if (!proposal) {
        if (serial === taskSerial) assistant.busy = "";
        say(t("此计划已无法重新生成，请重新输入需求"), "warning");
        return;
      }
      plan =
        proposal.kind === "media"
          ? proposal.ids.length
            ? await selectionPlan(account, proposal.ids, { instructions: proposal.instructions, identities: proposal.identities, id: card.planId })
            : await localMediaPlan({ account, scope: proposal.scope, instructions: proposal.instructions, identities: proposal.identities, id: card.planId })
          : await changesPlan(account, proposal.title, proposal.items, card.planId);
      if (serial !== taskSerial || account !== currentId.value || assistant.conversation?.id !== conv.id) return;
      plan.conversation = conv.id;
      drafts.set(plan.id, plan);
    }
    plan = await loadPlanReviews(account, plan);
    if (serial !== taskSerial || account !== currentId.value || assistant.conversation?.id !== conv.id) return;
    drafts.set(plan.id, plan);
  } catch (err) {
    if (serial === taskSerial) say(errorText(err), "error");
    return;
  } finally {
    if (serial === taskSerial) assistant.busy = "";
  }
  assistant.plan = plan;
  assistant.planBack = "chat";
  assistant.planDrawer = false;
  assistant.screen = "plan";
  ui.copilotOpen = false;
  if (ui.route !== "assistant") ui.route = "assistant";
  say("");
}

/** Opens the full plan inside a slide-over drawer over the active conversation. */
export async function openPlanDrawer(cardId: string) {
  const conv = assistant.conversation;
  const found = conv ? findCard(conv.turns, cardId) : null;
  if (!conv || !found || found.card.kind !== "plan" || !idle()) return;
  if (found.card.recordId) {
    await openPlanCard(cardId);
    return;
  }
  await openPlanCard(cardId);
  if (assistant.plan && assistant.screen === "plan") {
    assistant.screen = "chat";
    assistant.planDrawer = true;
    ui.copilotOpen = false;
    if (ui.route !== "assistant") ui.route = "assistant";
  }
}

export function closePlanDrawer() {
  if (assistant.running) return;
  assistant.planDrawer = false;
  assistant.confirming = false;
  if (assistant.screen === "chat") {
    assistant.plan = null;
  }
}

/** Reactive lookup of an open draft plan for inline diff editing inside ApprovalCard. */
export function draftPlanOf(planId: string): AssistantPlan | null {
  void assistant.draftVersion;
  return drafts.get(planId) ?? null;
}

function updateDraftPlan(planId: string, patch: Partial<Pick<AssistantPlan, "picks" | "names">>) {
  const p = drafts.get(planId);
  if (!p) return;
  const next = { ...p, ...patch, touched: true };
  next.changes = withEdits(next);
  const refreshed = markRaw(next);
  drafts.set(planId, refreshed);
  assistant.draftVersion += 1;
  const cardFound = assistant.conversation ? planCardOf(assistant.conversation.turns, planId) : null;
  if (cardFound) {
    cardFound.card.counts = planCounts(refreshed.changes, refreshed.base.kept.length, problems(refreshed.changes, refreshed.tree));
    cardFound.card.sample = planSample(refreshed.changes);
  }
}

export function toggleDraftCardItem(planId: string, itemId: string, selected: boolean) {
  const p = drafts.get(planId);
  if (!p) return;
  updateDraftPlan(planId, { picks: { ...p.picks, [itemId]: selected } });
}

export function renameDraftCardItem(planId: string, itemId: string, name: string): boolean {
  const p = drafts.get(planId);
  const change = p?.changes.find((c) => c.item.id === itemId);
  if (!p || !change) return false;
  const wanted = name.trim();
  if (nameError(wanted)) return false;
  const names = { ...p.names };
  if (wanted === change.proposed) delete names[itemId];
  else names[itemId] = wanted;
  updateDraftPlan(planId, { names });
  return true;
}

/** Executes a PlanCard in-place inside the conversation so the card morphs into a compact receipt row. */
export async function approvePlanCardInline(turnId: string, cardId: string) {
  const conv = assistant.conversation;
  const found = conv ? findCard(conv.turns, cardId) : null;
  if (!conv || !found || found.turn.id !== turnId || found.card.kind !== "plan" || found.card.state !== "draft" || !idle()) return;
  const card = found.card;
  const account = assistant.account || currentId.value;
  if (!account || account !== currentId.value) return;
  const serial = taskSerial;
  const snap = handles.snapshot();
  let plan = drafts.get(card.planId);
  if (!plan) {
    const proposal = conv.plans[card.planId];
    if (!proposal) {
      await openPlanDrawer(cardId);
      return;
    }
    assistant.busy = t("正在核对计划…");
    try {
      plan = proposal.kind === "media"
        ? proposal.ids.length
          ? await selectionPlan(account, proposal.ids, { instructions: proposal.instructions, identities: proposal.identities, id: card.planId })
          : await localMediaPlan({ account, scope: proposal.scope, instructions: proposal.instructions, identities: proposal.identities, id: card.planId })
        : await changesPlan(account, proposal.title, proposal.items, card.planId);
      plan = await loadPlanReviews(account, plan);
    } catch (err) {
      if (serial === taskSerial) {
        assistant.busy = "";
        say(errorText(err), "error");
      }
      return;
    }
    if (serial !== taskSerial || account !== currentId.value || assistant.conversation?.id !== conv.id) {
      if (serial === taskSerial) assistant.busy = "";
      return;
    }
    assistant.busy = "";
    plan.conversation = conv.id;
    drafts.set(plan.id, plan);
    assistant.draftVersion += 1;
  }
  const errors = problems(plan.changes, plan.tree);
  const counts = planCounts(plan.changes, plan.base.kept.length, errors);
  if (counts.conflicts > 0 || counts.changes > PLAN_LIMIT) {
    await openPlanDrawer(cardId);
    say(t("存在路径冲突或数量较多，请先在详情面板中确认。"), "warning");
    return;
  }
  const changes = toChanges(plan.changes);
  if (!changes.length) {
    drafts.delete(plan.id);
    assistant.draftVersion += 1;
    await setCard(turnId, cardId, { state: "done", note: t("已确认保留，未改动云盘") });
    return;
  }
  const persistCardPatch = async (patch: Partial<PlanCard>) => {
    if (account === currentId.value && assistant.conversation?.id === conv.id) {
      await setCard(turnId, cardId, patch);
      return;
    }
    const targetTurn = conv.turns.find((t) => t.id === turnId);
    const at = targetTurn ? targetTurn.cards.findIndex((c) => c.id === cardId) : -1;
    if (targetTurn && at >= 0) {
      targetTurn.cards.splice(at, 1, { ...targetTurn.cards[at], ...patch } as Card);
      await saveConversation(conv, account, snap);
    }
  };
  assistant.running = true;
  assistant.runAccount = account;
  assistant.stopping = false;
  assistant.progress = { done: 0, total: changes.length };
  let record: OrganizeRecord | undefined;
  try {
    await setCard(turnId, cardId, { state: "running", note: "" });
    record = await run(t("整理"), () => DriveService.Organize(account, { folderId: plan!.scope.at(-1)?.id ?? "", task: plan!.task, tokens: plan!.tokens, changes }));
    if (!record) {
      await persistCardPatch({ state: "draft", note: t("执行未能完成") });
      return;
    }
    if (account === currentId.value) void reload(false);
    const completed = new Set((record.items ?? []).filter((item) => item.done && !item.error).map((item) => item.fileId));
    const updated = await run(t("更新新文件提醒"), () => updatePlanArrivals(account, plan!, completed, record!.id));
    if (plan.arrivals.length || updated) void loadInbox(account);
    const n = recordCounts(record);
    const note = n.skipped
      ? t("{done} 项已执行，{skipped} 项跳过", { done: n.done, skipped: n.skipped })
      : t("{done} 项已按方案执行", { done: n.done });
    if (account !== currentId.value || assistant.conversation?.id !== conv.id) {
      await persistCardPatch({ state: "done", recordId: record.id, note });
      notify(t("「{name}」的整理已完成：{done} 项完成", { name: accountName(account), done: n.done }), n.skipped ? "error" : "success");
      return;
    }
    drafts.delete(plan.id);
    assistant.draftVersion += 1;
    await setCard(turnId, cardId, { state: "done", recordId: record.id, note });
    void loadAssistantHistory();
  } finally {
    assistant.running = false;
    assistant.stopping = false;
  }
}

/** Rewinds (undoes) any completed OrganizeRecord directly from a conversation receipt row or home task list. */
export async function undoRecordById(recordId: string) {
  if (!recordId || !idle()) return;
  const account = assistant.account || currentId.value;
  if (!account || account !== currentId.value) return;
  const target = assistant.history.find((r) => r.id === recordId) ?? (assistant.receipt?.id === recordId ? assistant.receipt : null);
  assistant.running = true;
  assistant.undoing = true;
  assistant.runAccount = account;
  assistant.stopping = false;
  assistant.progress = { done: 0, total: target?.items?.length ?? 0 };
  try {
    const out = await run(t("撤销整理"), () => DriveService.UndoOrganize(account, recordId));
    if (!out) return;
    if (account === currentId.value) void reload(false);
    const arrivals = inbox.account === account ? inbox.arrivals.filter((a) => a.recordId === recordId) : [];
    for (const arrival of arrivals) {
      await DriveService.SetArrival(account, arrival.id, "new", "").catch(() => undefined);
    }
    if (arrivals.length) void loadInbox(account);
    if (account !== currentId.value || assistant.account !== account) {
      notify(t("「{name}」的撤销已完成", { name: accountName(account) }), "success");
      return;
    }
    await markRecordCard((c) => c.recordId === recordId, { state: "undone", note: t("已撤销") });
    if (assistant.receipt?.id === recordId) assistant.receipt = { ...out };
    void loadAssistantHistory();
    notify(t("已撤销本次整理"), "success");
  } finally {
    assistant.running = false;
    assistant.undoing = false;
    assistant.stopping = false;
  }
}

/** Saves a completed plan card as a reusable local organization rule. */
export function saveCardAsOrgRule(card: PlanCard): SavedOrgRule | null {
  let rule: SavedOrgRule;
  try {
    rule = saveOrgRule({
      name: card.title || t("常用整理规则"),
      sourcePath: card.scopePath,
      targetPath: card.sample?.to.split(" / ").slice(0, -1).join("/") ?? "",
      stripBoilerplate: true,
    });
  } catch {
    notify(t("无法更新本机的整理规则，请检查存储权限和可用空间。"), "error");
    return null;
  }
  notify(t("已保存为整理规则：{name}", { name: rule.name }), "success");
  return rule;
}

/* ---------- No Model Connected: the local fallback and Inline Configuration ---------- */

/**
 * Runs a local-only turn without touching any external AI provider (used when Autonomy === "local").
 */
async function localOnlyTurn(text: string, scope: AskScope) {
  const account = currentId.value;
  if (!account) return;
  const serial = taskSerial;
  if (!assistant.conversation || assistant.account !== account) {
    assistant.conversation = newConversationView();
    handles = new Handles();
    drafts.clear();
  }
  assistant.account = account;
  const conv = assistant.conversation;
  conv.scope = snapshotScope(scope);
  if (!conv.title) conv.title = conversationTitle(text);
  assistant.prompt = "";
  assistant.screen = "chat";
  assistant.busy = t("正在仅本机检索…");
  const cards: Card[] = [];
  const traces: Trace[] = [];
  let replyText = t("当前处于「仅本地」模式，未向外部模型发送任何内容。");
  try {
    const started = Date.now();
    if (scope.entries?.length) {
      const plan = await selectionPlan(account, scope.entries.map((e) => e.id), {});
      if (serial !== taskSerial || account !== currentId.value) return;
      plan.conversation = conv.id;
      drafts.set(plan.id, plan);
      conv.plans[plan.id] = {
        kind: "media",
        scope: plan.scope,
        ids: plan.ids ?? [],
        instructions: plan.instructions,
        identities: plan.modelIdentities,
      };
      assistant.draftVersion += 1;
      const counts = planCounts(plan.changes, plan.base.kept.length, problems(plan.changes, plan.tree));
      cards.push({
        kind: "plan",
        id: plan.id,
        title: plan.title,
        state: "draft",
        note: "",
        tool: "organize_media",
        planId: plan.id,
        scopeId: plan.scope.at(-1)?.id ?? "",
        scopePath: plan.scope.map((c) => c.name).join("/"),
        counts,
        sample: planSample(plan.changes),
        source: cardSource(plan.origin),
        recordId: "",
      });
      traces.push({ tool: "organize_media", label: t("已按本地规则生成整理方案"), state: "done", detail: t("{n} 项", { n: counts.changes }), durationMs: Math.max(1, Date.now() - started) });
      replyText = t("已在「仅本地」模式下按文件名规则生成方案，未请求任何 AI 模型。");
    } else if (indexReady.value) {
      const parsed = sentenceSearch(text, new Date());
      const local = await scopedQuery(account, { ...parsed.query, limit: ROW_LIMIT }, scope);
      const result = await DriveService.SearchIndex(account, local);
      const card: FilesCard = {
        kind: "files",
        id: `local-${++planSerial}`,
        title: t("本地索引结果"),
        state: "done",
        note: "",
        total: result.total,
        rows: cardRows(result.hits ?? []),
        aggregate: [],
        query: local,
      };
      cards.push(card);
      traces.push({ tool: "search_files", label: t("已查询本地索引"), state: "done", detail: t("{n} 项", { n: result.total }), durationMs: Math.max(1, Date.now() - started) });
      replyText = result.total
        ? t("已在「仅本地」模式下从本地索引找到 {n} 项匹配结果，未请求外部模型。", { n: result.total })
        : t("在本地索引中未找到匹配项（仅本地模式，未请求外部模型）。");
    } else {
      traces.push({ tool: "search_files", label: t("无法查询本地索引"), state: "failed", detail: t("本地索引还在建立，完成后才能查找") });
    }
  } catch (err) {
    traces.push({ tool: "search_files", label: t("本地检索失败"), state: "failed", detail: errorText(err) });
  } finally {
    if (serial === taskSerial) assistant.busy = "";
  }
  if (serial !== taskSerial) return;
  conv.turns.push({
    id: `t${Date.now().toString(36)}${(++planSerial).toString(36)}`,
    at: new Date().toISOString(),
    user: text,
    scope: snapshotScope(scope),
    text: replyText,
    traces,
    cards,
    usage: { input: 0, output: 0, calls: 0 },
    stop: "end",
    error: "",
    denied: false,
    notice: "",
    mode: "tools",
    modeNote: "",
  });
  await saveConversation(conv);
}

/**
 * localFallback answers a sentence without a model: the local index for
 * what the words name, an L0 plan when that holds media; then the connect
 * sheet offers both. Nothing goes to any model before the user connects
 * one and agrees.
 */
async function localFallback(text: string, scope: AskScope, selection: { skills: string[]; servers: string[] } | null) {
  const account = currentId.value;
  const serial = taskSerial;
  assistant.account = account;
  assistant.scope = snapshotScope(scope);
  assistant.prompt = "";
  assistant.busy = t("正在本机查找…");
  let found: number | null = null;
  let plan: AssistantPlan | null = null;
  let card: FilesCard | null = null;
  try {
    if (scope.entries) {
      found = scope.entries.length;
      if (scope.entries.length) plan = await selectionPlan(account, scope.entries.map((e) => e.id), {});
    } else if (scope.folder?.length) {
      plan = await localMediaPlan({ account, scope: scope.folder });
      found = plan.groups.reduce((n, g) => n + g.files.length, 0);
    } else if (indexReady.value) {
      const parsed = sentenceSearch(text, new Date());
      const result = await DriveService.SearchIndex(account, { ...parsed.query, limit: ROW_LIMIT });
      const hits = result.hits ?? [];
      found = result.total;
      card = { kind: "files", id: "", title: t("本地搜索结果"), state: "done", note: "", total: result.total, rows: cardRows(hits), aggregate: [], query: parsed.query };
      const media = hits.filter((h) => !h.folder && classify(h) !== "other").map((h) => h.id);
      if (media.length) plan = await selectionPlan(account, media, {});
    }
  } catch {
    // The sheet still offers to connect; the local part simply has nothing to show.
  }
  if (serial !== taskSerial) return;
  assistant.busy = "";
  held = { kind: "turn", text, scope, selection, plan, card };
  assistant.connect = {
    found,
    organizable: plan ? active(plan.changes).length : null,
    text,
    hasLocal: !!plan || !!card?.rows.length,
    error: "",
    testing: false,
  };
}

/** needModel holds a task behind the connect sheet. */
function needModel(task: Held, text: string) {
  held = task;
  assistant.connect = { found: null, organizable: null, text, hasLocal: false, error: "", testing: false };
}

/** closeConnect is Close on the connect sheet: the held task is dropped, nothing was sent. */
export function closeConnect() {
  assistant.connect = null;
  held = null;
}

/** connectLocal is View Local Plan First / View Local Results First: what the index and the rules found, nothing sent. */
export async function connectLocal() {
  const h = held;
  closeConnect();
  if (h?.kind !== "turn") return;
  if (h.plan) {
    assistant.plan = h.plan;
    assistant.planBack = assistant.screen === "chat" ? "chat" : "home";
    assistant.planDrawer = false;
    assistant.screen = "plan";
    ui.copilotOpen = false;
    if (ui.route !== "assistant") ui.route = "assistant";
    say("");
    return;
  }
  if (!h.card) return;
  if (!assistant.conversation || assistant.account !== currentId.value) {
    assistant.conversation = newConversationView();
    handles = new Handles();
    drafts.clear();
  }
  const conv = assistant.conversation;
  conv.scope = snapshotScope(h.scope ?? {});
  if (!conv.title) conv.title = conversationTitle(h.text);
  conv.turns.push({
    id: `t${Date.now().toString(36)}${(++planSerial).toString(36)}`,
    at: new Date().toISOString(),
    user: h.text,
    scope: snapshotScope(h.scope ?? {}),
    text: t("还没有连接模型。下面是本地索引直接找到的结果，没有发送任何内容。"),
    traces: [],
    cards: [{ ...h.card, id: `local-${planSerial}` }],
    usage: { input: 0, output: 0, calls: 0 },
    stop: "end",
    error: "",
    denied: false,
    notice: "",
    mode: "tools",
    modeNote: "",
  });
  assistant.screen = "chat";
  await saveConversation(conv);
}

/**
 * connectModel is Connect and Continue: the preset's connection and the key saved,
 * the connection tested, then the held task goes on — which still asks
 * before it sends anything.
 */
export async function connectModel(presetId: string, key: string, baseUrl?: string, model?: string): Promise<boolean> {
  const sheet = assistant.connect;
  const preset = AI_PRESETS.find((p) => p.id === presetId);
  if (!sheet || !preset || sheet.testing) return false;
  sheet.testing = true;
  sheet.error = "";
  try {
    const saved =
      (await saveAIConnection(preset.provider, (baseUrl ?? preset.baseUrl).trim(), (model ?? preset.model).trim())) &&
      (!key.trim() || (await saveAIKey(key.trim())));
    if (!saved) {
      sheet.error = t("无法保存连接设置，请检查地址和模型名称。");
      return false;
    }
    await testAIConnection();
    const result = aiSettings.test;
    if (!result?.ok) {
      sheet.error = result?.message || t("连接失败，请检查 API Key 和网络。");
      return false;
    }
  } finally {
    sheet.testing = false;
  }
  const h = held;
  closeConnect();
  if (h?.kind === "turn") await startTurn(h.text, h.scope, h.selection);
  else if (h?.kind === "refine") await refinePlan(h.text, h.review);
  else if (h?.kind === "identify") await identifyRemaining();
  return true;
}

/* ---------- L0: plans without a model ---------- */

/** The naming the plan renders with: Settings · AI's choice, an invalid custom template falling back per kind. */
function planNaming(): Naming {
  const s = aiSettings.value;
  return namingFor(s?.naming || "plex", { series: s?.seriesTemplate ?? "", movie: s?.movieTemplate ?? "" });
}

/** withEdits is the plan's changes with the user's ticks and names, with folders that will be empty after execution worked out afresh for media. */
function withEdits(p: AssistantPlan): Change[] {
  const edit = (c: Change): Change => {
    const pick = p.picks[c.item.id];
    const name = p.names[c.item.id];
    const next = pick === undefined && name === undefined ? c : { ...c, selected: pick ?? c.selected, name: name ?? c.name };
    return p.reviews.includes(planReviewKey(next, p)) ? { ...next, selected: false } : next;
  };
  if (p.kind === "changes") return p.base.changes.map(edit);
  const own = p.base.changes.filter((c) => c.op !== "trashIfEmpty").map(edit);
  return [...own, ...emptiedFolders(p.tree, own).map(edit)];
}

/** rebuilt is the plan built again (template, years, identities), keeping the user's ticks and names. */
function rebuilt(p: AssistantPlan, patch: Partial<AssistantPlan>): AssistantPlan {
  const next = { ...p, ...patch };
  if (next.kind === "media") {
    next.base = buildPlan(next.tree, next.groups, next.identities, {
      naming: planNaming(),
      resolutions: next.resolutions,
      years: new Set(next.years),
      missing: next.missing || undefined,
    });
    // A selected move is not consent to a newly proposed deletion.
    const previous = new Map(p.base.changes.map((c) => [c.item.id, c.op]));
    const newTrash = next.base.changes.filter((c) => c.op === "trash" && previous.get(c.item.id) !== "trash" && next.picks[c.item.id] === true);
    if (newTrash.length) {
      next.picks = { ...next.picks };
      for (const c of newTrash) next.picks[c.item.id] = false;
    }
    next.origin = originOf(next.identities);
    next.basis = basisOf(next.origin);
    next.lowGroups = next.low.length;
  }
  next.changes = withEdits(next);
  return markRaw(next);
}

/**
 * matchTitles asks TMDB for an exact match of every title the rules or the
 * model read (L0). TMDB unavailable is no failure: the names stay as the
 * files say, and the note says why.
 */
async function matchTitles(identities: Identity[]): Promise<{ identities: Identity[]; note: string }> {
  const queries = titleQueries(identities);
  if (!queries.length) return { identities, note: "" };
  try {
    const matches: TitleMatch[] = [];
    for (let i = 0; i < queries.length; i += 50) matches.push(...((await DriveService.MatchTitles(queries.slice(i, i + 50))) ?? []));
    return { identities: applyMatches(identities, matches), note: "" };
  } catch {
    return { identities, note: t("资料匹配不可用，名称按文件名生成。") };
  }
}

/**
 * finishPlan reads what the names depend on: the media info of versions
 * sharing an episode (Go reads at most 500), and — for a plan over some
 * items only — the destination folders, so problems() sees clashes there.
 */
async function finishPlan(account: string, plan: AssistantPlan): Promise<AssistantPlan> {
  let p = plan;
  const missing = p.base.resolutionIds.filter((id) => !p.resolutions.has(id));
  if (missing.length) {
    try {
      const found = (await DriveService.MediaResolutions(account, missing.slice(0, 500))) ?? {};
      const resolutions = new Map(p.resolutions);
      for (const [id, tier] of Object.entries(found)) if (tier) resolutions.set(id, tier);
      if (resolutions.size > p.resolutions.size) p = rebuilt(p, { resolutions });
    } catch {
      // Without media info the names keep what the file names say about the version.
    }
  }
  if (p.ids) {
    const seen = new Set<string>();
    const paths: string[][] = [];
    for (const c of active(p.changes)) {
      const key = c.toPath.join("/");
      if (c.op === "move" && c.toPath.length && !seen.has(key)) {
        seen.add(key);
        paths.push(c.toPath);
      }
    }
    if (paths.length) {
      const scopeId = p.scope.at(-1)?.id ?? "";
      const entries = (await DriveService.PlanTree(account, scopeId, p.ids, paths)) ?? [];
      p = rebuilt(p, { tree: markRaw(treeOf(entries, scopeId)) });
    }
  }
  return loadPlanReviews(account, p);
}

interface MediaSource {
  account: string;
  scope: Crumb[];
  /** A selection or an arrival; absent = the whole scope. */
  ids?: string[];
  instructions?: string;
  /** The model's identities of an earlier run of the same plan. */
  identities?: Identity[];
  arrivals?: Arrival[];
  id?: string;
}

/**
 * localMediaPlan is the L0 media organization plan: the index's tree, the code's
 * groups, the rules' identities, TMDB's exact matches, then buildPlan. No
 * model request anywhere: unresolved groups stay. Explicit identify or
 * whole-plan review actions may then ask the model.
 */
async function localMediaPlan(src: MediaSource): Promise<AssistantPlan> {
  const scopeId = src.scope.at(-1)?.id ?? "";
  // scopeName is data: the parser and the model read the folder's own name, All Files for the root.
  const scopeName = src.scope.at(-1)?.name ?? "全部文件"; // i18n-ignore
  const shownScope = src.scope.at(-1)?.name ?? t("全部文件");
  const entries = (src.ids ? await DriveService.PlanTree(src.account, scopeId, src.ids, []) : await DriveService.FolderTree(src.account, scopeId)) ?? [];
  const tree = markRaw(treeOf(entries, scopeId));
  const groups = groupMedia(tree, src.ids ? new Set(src.ids) : undefined);
  if (!groups.length && !src.arrivals?.length) throw new Error(t("「{name}」里没有找到视频、字幕或音频文件", { name: shownScope }));
  const parsed = parseGroups(groups, scopeName);
  const model = new Map((src.identities ?? []).map((i) => [i.id, i]));
  const known: Identity[] = [];
  const low: string[] = [];
  for (const p of parsed) {
    const fromModel = model.get(p.id);
    if (fromModel) known.push(fromModel);
    else if (p.confidence === "high" && p.identity) known.push(p.identity);
    else low.push(p.id);
  }
  const matched = await matchTitles(known);
  let plan = rebuilt(
    {
      id: src.id ?? `p${Date.now().toString(36)}${(++planSerial).toString(36)}`,
      kind: "media",
      origin: "rules",
      title: t("影视整理 · {scope}", { scope: shownScope }),
      basis: "",
      lowGroups: 0,
      arrivals: src.arrivals?.map((a) => ({ ...a })) ?? [],
      scope: src.scope.map((c) => ({ id: c.id, name: c.name })),
      scopeName,
      task: t("影视整理 · {scope}", { scope: shownScope }),
      instructions: src.instructions ?? "",
      tree,
      groups: markRaw(groups),
      identities: matched.identities,
      resolutions: new Map(),
      years: [],
      missing: t(LOW_REASON),
      base: { changes: [], kept: [], series: [], resolutionIds: [] },
      picks: {},
      names: {},
      reviews: [],
      changes: [],
      touched: false,
      ids: src.ids ?? null,
      low,
      modelIdentities: [...model.values()],
      tokens: 0,
      conversation: "",
    },
    {},
  );
  plan = await finishPlan(src.account, plan);
  if (matched.note) planNotes.set(plan.id, matched.note);
  return plan;
}

/** A plan's one-off remark (metadata matching unavailable) the page shows when it opens it. */
const planNotes = new Map<string, string>();

/** selectionPlan is localMediaPlan over some items, in the deepest folder that holds them all. */
async function selectionPlan(account: string, ids: string[], opts: Pick<MediaSource, "instructions" | "identities" | "arrivals" | "id">): Promise<AssistantPlan> {
  const all = (await DriveService.PlanTree(account, "", ids, [])) ?? [];
  const tree = treeOf(all, "");
  const trails = ids.map((id) =>
    tree
      .ancestorsOf(id)
      .reverse()
      .map((a) => ({ id: a, name: tree.byId.get(a)!.name })),
  );
  return localMediaPlan({ account, scope: commonTrail(trails), ids, ...opts });
}

/** changesPlan is a plan of the model's propose_changes items, over the root (toPath is absolute). */
async function changesPlan(account: string, title: string, items: ProposedItem[], id?: string): Promise<AssistantPlan> {
  const seen = new Set<string>();
  const paths: string[][] = [];
  for (const it of items) {
    const key = it.toPath?.join("/") ?? "";
    if (it.toPath?.length && !seen.has(key)) {
      seen.add(key);
      paths.push(it.toPath);
    }
  }
  const entries = (await DriveService.PlanTree(account, "", items.map((i) => i.id), paths)) ?? [];
  const tree = markRaw(treeOf(entries, ""));
  const { changes } = proposedChanges(tree, items);
  return rebuilt(
    {
      id: id ?? `p${Date.now().toString(36)}${(++planSerial).toString(36)}`,
      kind: "changes",
      origin: "agent",
      title: oneLine(title) || t("整理计划"),
      basis: basisOf("agent"),
      lowGroups: 0,
      arrivals: [],
      scope: [],
      scopeName: "全部文件", // i18n-ignore: data, as in localMediaPlan
      task: oneLine(title) || t("整理计划"),
      instructions: "",
      tree,
      groups: [],
      identities: [],
      resolutions: new Map(),
      years: [],
      missing: "",
      base: { changes, kept: [], series: [], resolutionIds: [] },
      picks: {},
      names: {},
      reviews: [],
      changes: [],
      touched: false,
      ids: items.map((i) => i.id),
      low: [],
      modelIdentities: [],
      tokens: 0,
      conversation: "",
    },
    {},
  );
}

/* ---------- entries to a plan ---------- */

/** The page a plan opened from, for Back. */
function backFrom(): typeof assistant.planBack {
  if (ui.route === "files") return "files";
  if (ui.route === "transfers") return "transfers";
  if (ui.route === "assistant" && assistant.screen === "plan") return assistant.planBack;
  if (ui.route === "assistant" && assistant.screen === "chat") return "chat";
  return "home";
}

/**
 * openPlan builds a plan for the account on screen and shows it on the
 * plan screen; a failure goes back where it came from with the reason.
 */
async function openPlan(busy: string, build: (account: string) => Promise<AssistantPlan>) {
  const account = currentId.value;
  if (!account || assistant.running || assistant.consent || assistant.live) return;
  const back = backFrom();
  dropTask();
  const serial = taskSerial;
  assistant.account = account;
  assistant.planBack = back;
  assistant.plan = null;
  assistant.receipt = null;
  assistant.confirming = false;
  assistant.screen = "plan";
  ui.route = "assistant";
  assistant.busy = busy;
  say("");
  let plan: AssistantPlan;
  try {
    plan = await loadPlanReviews(account, await build(account));
  } catch (err) {
    if (serial !== taskSerial) return;
    assistant.busy = "";
    assistant.screen = back === "chat" ? "chat" : "home";
    say(errorText(err), "error");
    return;
  }
  if (serial !== taskSerial) return;
  assistant.busy = "";
  assistant.plan = plan;
  const note = planNotes.get(plan.id);
  planNotes.delete(plan.id);
  if (note) say(note, "warning");
}

/** organizeEntries is the file page's Organize These: one folder is organized whole, else the items in their common folder. */
export async function organizeEntries(entries: Entry[]) {
  if (!entries.length) return;
  await openPlan(t("正在读取所选文件…"), async (account) =>
    entries.length === 1 && entries[0].folder
      ? localMediaPlan({ account, scope: await trailOf(entries[0].id) })
      : selectionPlan(account, entries.map((e) => e.id), {}),
  );
}

/** organizeFolder is Organize This Folder ([] = the root). */
export async function organizeFolder(trail: Crumb[]) {
  const name = trail.at(-1)?.name ?? t("全部文件");
  await openPlan(t("正在读取「{name}」及子文件夹…", { name }), (account) => localMediaPlan({ account, scope: trail }));
}

/** openRenamePlan is Rename by Rules → Generate Plan: a rename in place for every name the rules change. */
export async function openRenamePlan(entries: Entry[], rules: RenameRule[]) {
  if (!entries.length) return;
  await openPlan(t("正在生成改名计划…"), async (account) => {
    const ids = entries.map((e) => e.id);
    const all = treeOf((await DriveService.PlanTree(account, "", ids, [])) ?? [], "");
    const scope = commonTrail(ids.map((id) => all.ancestorsOf(id).reverse().map((a) => ({ id: a, name: all.byId.get(a)!.name }))));
    const scopeId = scope.at(-1)?.id ?? "";
    const tree = markRaw(treeOf((await DriveService.PlanTree(account, scopeId, ids, [])) ?? [], scopeId));
    const fresh = ids.map((id) => tree.byId.get(id)).filter((e): e is Entry => !!e);
    const changes = renameChanges(fresh, rules, (e) => tree.pathOf(e.id).slice(0, -1));
    if (!changes.length) throw new Error(t("这些规则不会改变所选项的名称"));
    const scopeName = scope.at(-1)?.name ?? "全部文件"; // i18n-ignore: data, as in localMediaPlan
    return rebuilt(
      {
        id: `p${Date.now().toString(36)}${(++planSerial).toString(36)}`,
        kind: "changes",
        origin: "rename",
        title: t("按规则改名 · {n} 项", { n: changes.length }),
        basis: basisOf("rename"),
        lowGroups: 0,
        arrivals: [],
        scope,
        scopeName,
        task: t("按规则改名 · {scope}", { scope: scope.at(-1)?.name ?? t("全部文件") }),
        instructions: "",
        tree,
        groups: [],
        identities: [],
        resolutions: new Map(),
        years: [],
        missing: "",
        base: { changes, kept: [], series: [], resolutionIds: [] },
        picks: {},
        names: {},
        reviews: [],
        changes: [],
        touched: false,
        ids,
        low: [],
        modelIdentities: [],
        tokens: 0,
        conversation: "",
      },
      {},
    );
  });
}

/* ---------- the model on a plan: identify what is left, follow-ups ---------- */

/** planRoom is what a plan's model requests may still spend: its conversation's, else the Settings · AI limit. */
function planRoom(p: AssistantPlan): { left: number; limit: number } {
  const conv = assistant.conversation;
  if (p.conversation && conv?.id === p.conversation) return { left: tokensLeft(conv.usage.limit, conv.usage.used), limit: conv.usage.limit };
  const limit = aiSettings.value?.tokenLimit ?? 50000;
  return { left: tokensLeft(limit, p.tokens), limit };
}

/** chargePlan counts what a plan's request cost, against its conversation when it has one. */
function chargePlan(p: AssistantPlan, n: number) {
  const conv = assistant.conversation;
  if (p.conversation && conv?.id === p.conversation) conv.usage.used += n;
}

/** Refused batches one identify run splits to find what a content check turns down; past it a refused batch stays whole. */
const REFUSAL_SPLITS = 15;

/**
 * identifyPlan asks the model about the plan's low groups only — the rest
 * are known without it, and a TMDB-matched group never goes out — batch by
 * batch while `room` allows, then matches the new titles on TMDB and builds
 * the plan again with the user's ticks and names. The caller has the
 * consent. A batch the service's content check turns down (MiniMax's
 * new_sensitive) is asked again in halves, down to the groups it refuses
 * one by one, so the rest is still identified; refused groups stay as
 * they are.
 */
async function identifyPlan(plan: AssistantPlan, serial: number, room: () => number, spend: (n: number) => void): Promise<AssistantPlan> {
  const asked = new Set(plan.low);
  const lowGroups = plan.groups.filter((g) => asked.has(g.id));
  const byId = new Map(lowGroups.map((g) => [g.id, g]));
  const batchesOf = (groups: readonly MediaGroup[]) => identify(groups, plan.instructions, plan.scopeName).batches;
  const queue = batchesOf(lowGroups);
  const fresh: Identity[] = [];
  const refused: string[] = [];
  let refusal: unknown = null;
  let splits = 0;
  let stopped = 0;
  let sent = 0;
  while (queue.length) {
    const b = queue[0];
    if (estimateTokens(b.request, b.expectedOutput).low > room()) {
      stopped = queue.reduce((n, x) => n + x.groups.length, 0);
      break;
    }
    queue.shift();
    const total = ++sent + queue.length;
    const step = total > 1 ? t("正在进行第 {sent}/{total} 批识别…", { sent, total }) : t("正在进行影视识别…");
    let reply: AIReply;
    try {
      reply = await complete(b.request, step);
    } catch (err) {
      if (serial !== taskSerial || !isContentRefused(err)) throw err;
      refusal ??= err;
      if (b.groups.length > 1 && splits < REFUSAL_SPLITS) {
        splits++;
        const groups = b.groups.map((id) => byId.get(id)!);
        const half = Math.ceil(groups.length / 2);
        queue.unshift(...batchesOf(groups.slice(0, half)), ...batchesOf(groups.slice(half)));
      } else refused.push(...b.groups);
      continue;
    }
    if (serial !== taskSerial) throw new Error(t("已取消"));
    spend(reply.input + reply.outputTokens);
    const inBatch = new Set(b.groups);
    fresh.push(...parseIdentities(reply.output, lowGroups.filter((g) => inBatch.has(g.id))));
  }
  const matched = await matchTitles(fresh);
  if (serial !== taskSerial) throw new Error(t("已取消"));
  const named = new Set(fresh.map((i) => i.id));
  const p = rebuilt(plan, {
    identities: [...plan.identities.filter((i) => !named.has(i.id)), ...matched.identities],
    modelIdentities: [...plan.modelIdentities.filter((i) => !named.has(i.id)), ...fresh],
    low: plan.low.filter((id) => !named.has(id)),
    missing: stopped ? t("已达到 token 上限，未识别") : refused.length ? t("模型服务的内容审核拒绝识别") : t(LOW_REASON),
  });
  const notes: string[] = [];
  if (refused.length) {
    const reason = errorText(refusal);
    const n = refused.length;
    notes.push(
      n < lowGroups.length
        ? t("{reason}。{n} 组未能识别（保持原样），其余已正常识别；可能是文件名或路径中包含受限词汇，可更换模型服务或重命名后重试。", { reason, n })
        : t("{reason}。{n} 组未能识别（保持原样）；可能是文件名或路径中包含受限词汇，可更换模型服务或重命名后重试。", { reason, n }),
    );
  }
  if (stopped) notes.push(t("已达到 token 上限，{n} 组没有识别，保持原样。", { n: stopped }));
  if (notes.length) planNotes.set(p.id, notes.join(""));
  return finishPlan(assistant.account, p);
}

/** identifyRemaining is Ask AI to Identify the Remaining N Groups: one consent for every batch; only those groups are sent. */
export async function identifyRemaining() {
  const p = assistant.plan;
  if (!p || p.kind !== "media" || !p.low.length || !idle() || assistant.account !== currentId.value) return;
  if (assistant.autonomy === "local") {
    say(t("当前处于「仅本地」模式，未向外部模型发送任何内容。"), "info");
    return;
  }
  if (!aiReady.value) {
    needModel({ kind: "identify" }, t("识别剩下的 {n} 组", { n: p.low.length }));
    return;
  }
  const serial = taskSerial;
  const asked = new Set(p.low);
  const task = identify(
    p.groups.filter((g) => asked.has(g.id)),
    p.instructions,
    p.scopeName,
  );
  const first = estimateTokens(task.batches[0].request, task.batches[0].expectedOutput);
  const { limit } = planRoom(p);
  let used = 0;
  const room = () => planRoom(p).left - used;
  if (first.low > room()) {
    say(t("已达到 token 上限（{limit}），没有发送；剩下的 {n} 组保持原样。", { limit: formatTokens(limit), n: p.low.length }), "warning");
    return;
  }
  if (!alwaysAllowed()) {
    const go = await askConsent({
      title: t("要把剩下的 {n} 组交给模型识别吗？", { n: p.low.length }),
      lede: t("只询问这一次：所有批次一起授权。已由规则或 TMDB 识别的组不会发送。"),
      sends: task.disclosure.sends,
      estimate: first,
      limit,
    });
    if (serial !== taskSerial) return;
    if (!go) {
      say(t("未发送：保留本地结果。"));
      return;
    }
  }
  let next: AssistantPlan;
  try {
    next = await identifyPlan(p, serial, room, (n) => (used += n));
  } catch (err) {
    if (serial !== taskSerial) return;
    assistant.busy = "";
    say(t("{error}，计划保持不变", { error: errorText(err) }), "error");
    return;
  } finally {
    chargePlan(p, used);
  }
  if (serial !== taskSerial) return;
  assistant.busy = "";
  next = rebuilt(next, { tokens: p.tokens + used });
  setPlan(next);
  const note = planNotes.get(next.id);
  planNotes.delete(next.id);
  if (note) say(note, "warning");
  else say(next.low.length ? t("已识别，仍有 {n} 组无法确定，保持原样。", { n: next.low.length }) : t("已识别剩下的组，尚未修改云盘。"), "success");
}

/** setPlan shows a rebuilt plan and keeps its conversation's draft in step. */
function setPlan(p: AssistantPlan) {
  assistant.plan = p;
  if (p.conversation && drafts.has(p.id)) drafts.set(p.id, p);
}

/** reviewPlan explicitly reviews every candidate, including rule-matched groups. */
export async function reviewPlan(): Promise<void> {
  await refinePlan("", true);
}

/** refinePlan shares consent, connection and request handling for sentences and whole-plan review. */
async function refinePlan(text: string, review = false) {
  const p = assistant.plan;
  if (!p || p.kind !== "media" || !idle() || assistant.account !== currentId.value) return;
  if (assistant.autonomy === "local") {
    say(t("当前处于「仅本地」模式，未向外部模型发送任何内容。"), "info");
    return;
  }
  if (!aiReady.value) {
    needModel({ kind: "refine", text, review }, review ? t("AI 复核整份计划") : text);
    return;
  }
  const serial = taskSerial;
  const instruction = review
    ? "Review every candidate filename pattern and its previous recognition, including rule-matched groups. Correct any mistaken identity, media type, episode mapping or destination folder. Return only groups needing changes; leave correct proposals unchanged."
    : text;
  const prepared = followUp(p.identities, p.groups, instruction);
  const estimate = prepared.disclosure.estimate;
  const { left, limit } = planRoom(p);
  if (estimate.low > left) {
    say(t("已达到 token 上限（{limit}），没有发送；计划保持不变。", { limit: formatTokens(limit) }), "warning");
    return;
  }
  if (!alwaysAllowed()) {
    const go = await askConsent({
      title: review ? t("用 AI 复核整份计划？") : t("按补充要求重新识别？"),
      lede: review ? t("将复核全部候选组，包括已命中规则的项目；只更新预览，不会执行文件操作。") : t("只询问这一次。"),
      sends: review
        ? t("{groups} 个候选组的文件名模式和规则或 AI 的识别结果。不发送路径、样本或 TMDB 返回的标题和年份。", { groups: p.groups.length })
        : prepared.disclosure.sends,
      estimate,
      limit,
    });
    if (serial !== taskSerial) return;
    if (!go) {
      say(t("未发送：保留本地结果。"));
      return;
    }
  }
  let next: AssistantPlan;
  let changed = false;
  let cost = 0;
  try {
    const reply = await complete(prepared.request, review ? t("正在复核计划…") : t("正在按补充要求重新识别…"));
    if (serial !== taskSerial) return;
    cost = reply.input + reply.outputTokens;
    const updates = parseIdentities(reply.output, p.groups);
    const now = assistant.plan;
    if (!now || now.id !== p.id) {
      assistant.busy = "";
      return;
    }
    next = await withFollowUp(now, updates, text, cost);
    changed = review ? JSON.stringify(next.changes) !== JSON.stringify(now.changes) : updates.length > 0;
  } catch (err) {
    if (serial !== taskSerial) return;
    assistant.busy = "";
    say(t("{error}，计划保持不变", { error: errorText(err) }), "error");
    return;
  } finally {
    chargePlan(p, cost);
  }
  if (serial !== taskSerial) return;
  assistant.busy = "";
  if (assistant.plan?.id !== p.id) return;
  setPlan(next);
  assistant.prompt = "";
  say(
    review
      ? changed ? t("AI 已更新建议，请检查计划后再执行。") : t("AI 未提出调整，当前计划保持不变。")
      : changed ? t("已按「{text}」重新生成计划，尚未修改云盘。", { text }) : t("模型没有改动识别结果，计划保持不变。"),
    changed ? "success" : "info",
  );
  const conv = assistant.conversation;
  if (next.conversation && conv?.id === next.conversation) {
    conv.plans[next.id] = { kind: "media", scope: next.scope, ids: next.ids ?? [], instructions: next.instructions, identities: next.modelIdentities };
    await saveConversation(conv);
  }
}

/**
 * withFollowUp is a plan with a follow-up's answers merged. Answers about
 * groups the model named are matched on TMDB again; a TMDB-named
 * group only takes the new top folder (mergeIdentities), so a title the
 * model never saw cannot be replaced by one it guessed.
 */
async function withFollowUp(plan: AssistantPlan, updates: Identity[], text: string, cost: number): Promise<AssistantPlan> {
  const account = assistant.account;
  const serial = taskSerial;
  const fromModel = updates.filter((u) => {
    const before = plan.identities.find((i) => i.id === u.id);
    return !before || before.source !== "tmdb";
  });
  const matched = await matchTitles(fromModel);
  if (serial !== taskSerial) throw new Error(t("已取消"));
  const changed = new Set(updates.map((u) => u.id));
  const byModel = new Map(fromModel.map((u) => [u.id, u]));
  // Persist only pre-TMDB inputs, carrying permitted folder edits into reopened plans.
  const seeds = new Map(parseGroups(plan.groups, plan.scopeName).flatMap((p) => p.identity ? [[p.id, p.identity] as const] : []));
  for (const i of plan.modelIdentities) seeds.set(i.id, i);
  const remembered = updates.flatMap((u) => {
    if (byModel.has(u.id)) return [u];
    const seed = seeds.get(u.id);
    return seed ? [{ ...seed, folder: u.folder }] : [];
  });
  const next = rebuilt(plan, {
    identities: mergeIdentities(plan.identities, [...matched.identities, ...updates.filter((u) => !byModel.has(u.id))]),
    modelIdentities: [...plan.modelIdentities.filter((i) => !changed.has(i.id)), ...remembered],
    low: plan.low.filter((id) => !changed.has(id)),
    instructions: [plan.instructions, text].filter(Boolean).join("；"),
    tokens: plan.tokens + cost,
  });
  return finishPlan(account, next);
}

/* ---------- editing the plan ---------- */

/** Why each ticked change may not be sent, by item id: problems() and the user's own names. */
export const planErrors = computed(() => {
  const p = assistant.plan;
  const errors = p ? problems(p.changes, p.tree) : new Map<string, string>();
  for (const c of p ? active(p.changes) : []) {
    const bad = edited(c) ? nameError(c.name) : "";
    if (bad) errors.set(c.item.id, bad);
  }
  return errors;
});

/** What the plan would do now, for the side summary, the footer and Final Confirmation. */
export const planSummary = computed(() => (assistant.plan ? summarize(assistant.plan.changes, assistant.plan.tree, planErrors.value) : null));

/** The decision key excludes model wording and includes the file and actual destination. */
export function planReviewKey(c: Change, p = assistant.plan): string {
  const e = c.item;
  return JSON.stringify([e.id, e.name, e.parentId, e.size, e.modifiedTime, c.locked ? "keep" : c.op,
    ...(c.locked ? [] : [[...(p?.scope.map((crumb) => crumb.name) ?? []), ...c.toPath], c.name])]);
}

function planItems(p: AssistantPlan): Change[] {
  return [...p.changes, ...p.base.kept];
}

/** Only explicit plan candidates, never ancestor folders inferred to become empty. */
export const planCleanupEntries = computed(() => assistant.plan
  ? planItems(assistant.plan).filter((c) => c.op !== "trashIfEmpty").map((c) => c.item)
  : []);

async function loadPlanReviews(account: string, p: AssistantPlan): Promise<AssistantPlan> {
  const reviews = ((await DriveService.SuggestionReviews(account)) ?? []).map((r) => r.key);
  const next = { ...p, reviews };
  next.changes = withEdits(next);
  return markRaw(next);
}

export function isPlanReviewed(c: Change): boolean {
  return !!assistant.plan?.reviews.includes(planReviewKey(c));
}

export const planReviewed = computed(() => assistant.plan ? planItems(assistant.plan).filter(isPlanReviewed) : []);
export const planUndecided = computed(() => assistant.plan
  ? planItems(assistant.plan).filter((c) => !isPlanReviewed(c) && (c.locked || !c.selected || !hasChange(c))) : []);

/** A keep is durable before its row or reminder can leave the pending list. */
export async function keepPlanItems(ids: readonly string[], keep = true): Promise<void> {
  const p = assistant.plan;
  if (!p || !idle()) return;
  const account = assistant.account;
  const wanted = new Set(ids);
  const reviews = planItems(p).filter((c) => wanted.has(c.item.id)).map((c) => ({ key: planReviewKey(c, p), fileId: c.item.id }));
  if (!reviews.length) return;
  assistant.busy = t("保存处理决定");
  reviewCheckSerial++;
  try {
    await DriveService.SetSuggestionReviews(account, reviews, keep);
    if (assistant.plan?.id !== p.id || assistant.account !== account) return;
    const keys = new Set(p.reviews);
    for (const r of reviews) keep ? keys.add(r.key) : keys.delete(r.key);
    const next = { ...p, reviews: [...keys], touched: true };
    next.changes = withEdits(next);
    setPlan(markRaw(next));
    await updatePlanArrivals(account, next);
    await loadInbox(account);
  } catch (err) {
    say(errorText(err), "error");
    throw err;
  } finally {
    if (assistant.account === account) assistant.busy = "";
  }
}

export async function keepAllPlanItems(): Promise<void> {
  const p = assistant.plan;
  if (p) await keepPlanItems(planItems(p).map((c) => c.item.id));
}

/** Only complete file coverage resolves an arrival; failure/skips never do. */
async function updatePlanArrivals(account: string, p: AssistantPlan, completed = new Set<string>(), recordId = ""): Promise<boolean> {
  const reviewed = new Set(planItems(p).filter((c) => p.reviews.includes(planReviewKey(c, p))).map((c) => c.item.id));
  const targets = new Map<string, Arrival>(p.arrivals.map((a) => [a.id, a]));
  if (completed.size > 0 && inbox.account === account) {
    for (const a of inbox.arrivals) {
      if (a.state !== "new" || !a.fileId || targets.has(a.id)) continue;
      const matches = [...completed].some((fid) => fid === a.fileId || p.tree.ancestorsOf(fid).includes(a.fileId));
      if (matches) targets.set(a.id, a);
    }
  }
  let changed = false;
  const sourceFiles: Pick<Entry, "id">[] = p.groups.length ? p.groups.flatMap((g) => g.files) : planItems(p).map((c) => c.item);
  for (const a of targets.values()) {
    const files = sourceFiles.filter((f) => f.id === a.fileId || p.tree.ancestorsOf(f.id).includes(a.fileId));
    const covered = files.length > 0 && files.every((f) => completed.has(f.id) || reviewed.has(f.id));
    const row = inbox.account === account ? inbox.arrivals.find((r) => r.id === a.id) : undefined;
    const state = covered ? (files.some((f) => completed.has(f.id)) ? "organized" : "reviewed") : "new";
    // A partial review must not reset a previously completed execution.
    if (!covered && row?.state === "organized") continue;
    if (row?.state !== state || (state === "organized" && row.recordId !== recordId)) {
      changed = true;
      invalidateInboxLoad(account);
      await DriveService.SetArrival(account, a.id, state, state === "organized" ? recordId : "");
      invalidateInboxLoad(account);
      const current = inbox.account === account ? inbox.arrivals.find((r) => r.id === a.id) : undefined;
      if (current) { current.state = state; current.recordId = state === "organized" ? recordId : ""; }
    }
    arrivalPlans.delete(`${account}/${a.id}`);
    delete inbox.summaries[a.id];
  }
  return changed;
}

function editPlan(picks: Record<string, boolean>, names: Record<string, string>) {
  const p = assistant.plan;
  if (!p || assistant.running) return;
  const next = { ...p, picks, names, touched: true };
  next.changes = withEdits(next);
  setPlan(markRaw(next));
}

/** pickPlanItems ticks or unticks items (a row, a series, a group). */
export function pickPlanItems(ids: readonly string[], on: boolean) {
  const p = assistant.plan;
  if (!p) return;
  const picks = { ...p.picks };
  for (const id of ids) picks[id] = on;
  editPlan(picks, p.names);
}

/** renamePlanItem is Rename; the plan's own name again drops the edit. */
export function renamePlanItem(id: string, name: string) {
  const p = assistant.plan;
  const change = p?.changes.find((c) => c.item.id === id);
  if (!p || !change) return;
  const names = { ...p.names };
  const wanted = name.trim();
  if (wanted === change.proposed) delete names[id];
  else names[id] = wanted;
  editPlan(p.picks, names);
}

/** togglePlanYear is Add Estimated Year for one series: every name of it follows. */
export function togglePlanYear(key: string) {
  const p = assistant.plan;
  if (!p || assistant.running) return;
  const years = p.years.includes(key) ? p.years.filter((k) => k !== key) : [...p.years, key];
  setPlan(rebuilt(p, { years }));
}

/** setPlanNaming is the plan's Naming Template: saved to Settings · AI, then the plan renders with it. */
export async function setPlanNaming(style: string) {
  const s = aiSettings.value;
  if (!s || assistant.running || !(await saveAINaming(style, s.seriesTemplate, s.movieTemplate))) return;
  if (assistant.plan) setPlan(rebuilt(assistant.plan, {}));
}

/** planBackTo is Back to Conversation / Back: where the plan was opened from; a card's draft stays with its card. */
export function planBackTo() {
  if (assistant.running) return;
  const back = assistant.planBack;
  dropTask();
  assistant.plan = null;
  assistant.planDrawer = false;
  assistant.confirming = false;
  say("");
  if (back === "chat" && assistant.conversation) {
    assistant.screen = "chat";
    return;
  }
  assistant.screen = "home";
  if (back === "files" || back === "transfers") ui.route = back;
}

/* ---------- Confirmation, Execution, Receipt, and Undo ---------- */

export function openPlanConfirm() {
  const s = planSummary.value;
  if (!s || s.conflicts || s.overLimit || assistant.running || assistant.busy) return;
  assistant.confirming = true;
}

export function closePlanConfirm() {
  assistant.confirming = false;
}

/** Counts of a record, for the receipt, the toast and Recent Tasks. */
export function recordCounts(r: OrganizeRecord) {
  const items = r.items ?? [];
  return {
    items: items.length,
    done: items.filter((i) => i.done && !i.error).length,
    skipped: items.filter((i) => !!i.error).length,
    created: (r.created ?? []).length,
  };
}

/** recordStatus is how Recent Tasks names a run's end. */
export function recordStatus(r: OrganizeRecord): string {
  if (r.undo) return t("已撤销");
  if (r.stopped) return t("已停止");
  if (!r.finished) return t("未完成");
  return recordCounts(r).skipped ? t("部分完成") : t("已完成");
}

/** markRecordCard puts a run's outcome on the plan card it came from, when that conversation is open. */
async function markRecordCard(match: (c: PlanCard) => boolean, patch: Partial<PlanCard>) {
  const conv = assistant.conversation;
  if (!conv) return;
  for (const t of conv.turns) {
    const card = t.cards.find((c): c is PlanCard => c.kind === "plan" && match(c));
    if (card) {
      await setCard(t.id, card.id, patch);
      return;
    }
  }
}

/**
 * runPlan is Confirm and Execute: the plan goes to its account. If another account came
 * on screen meanwhile, the run still finishes there and a toast says how.
 */
export async function runPlan(keepUndecided?: boolean) {
  let p = assistant.plan;
  const s = planSummary.value;
  if (!assistant.confirming || !p || !s || s.conflicts || s.overLimit || !idle()) return;
  if (planUndecided.value.length && keepUndecided === undefined) return;
  if (keepUndecided && planUndecided.value.length) {
    try { await keepPlanItems(planUndecided.value.map((c) => c.item.id)); } catch { return; }
    if (assistant.plan?.id !== p.id) return;
    p = assistant.plan;
  }
  const plan = p;
  const account = assistant.account;
  const changes = toChanges(p.changes);
  const kept = planReviewed.value.length;
  if (!changes.length) {
    assistant.busy = t("保存处理决定");
    try {
      await updatePlanArrivals(account, p);
      await loadInbox(account);
      if (p.conversation && !planUndecided.value.length) {
        drafts.delete(p.id);
        await markRecordCard((c) => c.planId === p!.id, { state: "done", note: t("已确认保留") });
      }
      planBackTo();
      notify(t("处理决定已保存，云盘文件未改动"), "success");
    } catch (err) {
      say(errorText(err), "error");
    } finally {
      assistant.busy = "";
    }
    return;
  }
  assistant.confirming = false;
  assistant.running = true;
  assistant.runAccount = account;
  assistant.stopping = false;
  assistant.progress = { done: 0, total: changes.length };
  say("");
  let record: OrganizeRecord | undefined;
  try {
    record = await run(t("整理"), () => DriveService.Organize(account, { folderId: plan.scope.at(-1)?.id ?? "", task: plan.task, tokens: plan.tokens, changes }));
  } finally {
    assistant.running = false;
    assistant.stopping = false;
  }
  if (!record) return;
  const done = record;
  if (account === currentId.value) void reload(false);
  const completed = new Set((done.items ?? []).filter((item) => item.done && !item.error).map((item) => item.fileId));
  const updated = await run(t("更新新文件提醒"), () => updatePlanArrivals(account, p!, completed, done.id));
  if (p.arrivals.length || updated) await loadInbox(account);
  if (account !== currentId.value || assistant.account !== account) {
    const n = recordCounts(done);
    const name = accountName(account);
    const text = done.stopped
      ? n.skipped
        ? t("「{name}」的整理已停止：{done} 项完成，{skipped} 项跳过", { name, done: n.done, skipped: n.skipped })
        : t("「{name}」的整理已停止：{done} 项完成", { name, done: n.done })
      : n.skipped
        ? t("「{name}」的整理已完成：{done} 项完成，{skipped} 项跳过", { name, done: n.done, skipped: n.skipped })
        : t("「{name}」的整理已完成：{done} 项完成", { name, done: n.done });
    notify(text, n.skipped ? "error" : "success");
    return;
  }
  if (p.conversation) {
    drafts.delete(p.id);
    await markRecordCard((c) => c.planId === plan.id, { state: "done", recordId: done.id, note: done.stopped ? t("已停止") : "" });
  }
  assistant.plan = null;
  assistant.planDrawer = false;
  assistant.receipt = done;
  assistant.receiptKept = kept;
  assistant.screen = "receipt";
  const pending = pendingArrivals.value.filter((a) => p!.arrivals.some((r) => r.id === a.id)).length;
  if (pending) say(t("仍有 {n} 条新文件提醒待处理：未决定或执行失败的项目将保留在列表中。", { n: pending }), "warning");
  void loadAssistantHistory();
}

/** stopPlanRun is Stop: the step in flight finishes, nothing after it starts. */
export async function stopPlanRun() {
  if (cardRun) { stopAssistantOperation(); return; }
  if (!assistant.running || assistant.stopping) return;
  assistant.stopping = true;
  await DriveService.StopOrganize(assistant.runAccount).catch(() => undefined);
}

/** undoAssistantRecord is Undo This Organization, checked item by item in Go. */
export async function undoAssistantRecord() {
  const r = assistant.receipt;
  if (!r || r.undo || assistant.running) return;
  const account = assistant.account || currentId.value;
  assistant.running = true;
  assistant.undoing = true;
  assistant.runAccount = account;
  assistant.stopping = false;
  assistant.progress = { done: 0, total: (r.items ?? []).length };
  let out: OrganizeRecord | undefined;
  try {
    out = await run(t("撤销整理"), () => DriveService.UndoOrganize(account, r.id));
  } finally {
    assistant.running = false;
    assistant.undoing = false;
    assistant.stopping = false;
  }
  if (!out) return;
  if (account === currentId.value) void reload(false);
  // Every arrival organized by this run waits for a decision again.
  const arrivals = inbox.account === account ? inbox.arrivals.filter((a) => a.recordId === r.id) : [];
  for (const arrival of arrivals) {
    await DriveService.SetArrival(account, arrival.id, "new", "").catch(() => undefined);
  }
  if (arrivals.length) void loadInbox(account);
  if (account !== currentId.value || assistant.receipt?.id !== r.id) {
    notify(t("「{name}」的撤销已完成", { name: accountName(account) }), "success");
    return;
  }
  await markRecordCard((c) => c.recordId === r.id, { state: "undone" });
  // A fresh object: the answer may be the very record shown, filled in.
  assistant.receipt = { ...out };
  void loadAssistantHistory();
}

/** loadAssistantHistory is Recent Tasks of the account on screen (local records, no network). */
export async function loadAssistantHistory() {
  const account = currentId.value;
  if (!account) return;
  try {
    const list = (await DriveService.OrganizeHistory(account)) ?? [];
    if (account !== currentId.value) return;
    assistant.history = list;
    assistant.historyError = "";
  } catch (err) {
    if (account === currentId.value) assistant.historyError = errorText(err);
  }
}

/** openAssistantRecord shows a Recent Tasks receipt, from where it can be undone. */
export function openAssistantRecord(record: OrganizeRecord) {
  if (assistant.busy || assistant.consent || assistant.running || assistant.live) return;
  dropTask();
  assistant.account = currentId.value;
  assistant.plan = null;
  assistant.receipt = record;
  assistant.receiptKept = 0;
  assistant.screen = "receipt";
  ui.copilotOpen = false;
  if (ui.route !== "assistant") ui.route = "assistant";
  say("");
}

/** assistantHome is Back to AI Assistant: what waits on the model is dropped; saved conversations and drafts stay. */
export function assistantHome() {
  if (assistant.running) return;
  dropTask();
  assistant.account = currentId.value;
  assistant.scope = {};
  assistant.extensionSelection = null;
  assistant.screen = "home";
  assistant.conversation = null;
  handles = new Handles();
  drafts.clear();
  assistant.plan = null;
  assistant.planDrawer = false;
  assistant.receipt = null;
  assistant.confirming = false;
  say("");
  void loadAssistantHistory();
  void loadConversations();
  void loadAssistantInsights();
}

/* ---------- Zero-Token Local Insights & Smart Arrival Actions ---------- */

export const assistantInsights = reactive({
  account: "",
  loading: false,
  dupGroups: 0,
  dupWaste: 0,
  unfinishedLarge: 0,
  failedCloudTasks: 0,
  usedBytes: 0,
  limitBytes: 0,
  topFolder: "",
  topFolderBytes: 0,
});

let insightsSerial = 0;

export async function loadAssistantInsights(account = currentId.value) {
  if (!account || removedAccounts.has(account)) return;
  const serial = ++insightsSerial;
  if (assistantInsights.account !== account) {
    assistantInsights.account = account;
    assistantInsights.dupGroups = 0;
    assistantInsights.dupWaste = 0;
    assistantInsights.unfinishedLarge = 0;
    assistantInsights.failedCloudTasks = 0;
    assistantInsights.usedBytes = 0;
    assistantInsights.limitBytes = 0;
    assistantInsights.topFolder = "";
    assistantInsights.topFolderBytes = 0;
  }
  assistantInsights.loading = true;
  try {
    const [statsRes, tasksRes, quotaRes] = await Promise.allSettled([
      DriveService.FolderStats(account, ""),
      loadIncompleteTasks(account),
      DriveService.Quota(),
    ]);
    if (serial !== insightsSerial || account !== currentId.value) return;
    assistantInsights.account = account;
    if (statsRes.status === "fulfilled" && statsRes.value) {
      assistantInsights.dupGroups = statsRes.value.dupGroups;
      assistantInsights.dupWaste = statsRes.value.dupWaste;
      assistantInsights.unfinishedLarge = statsRes.value.unfinished ?? 0;
      const top = statsRes.value.largest?.find((e) => e.folder);
      assistantInsights.topFolder = top?.name ?? "";
      assistantInsights.topFolderBytes = top?.size ?? 0;
    }
    if (tasksRes.status === "fulfilled") {
      assistantInsights.failedCloudTasks = cloudOf(account).incomplete.reduce((n, task) => n + Number(task.phase === "PHASE_TYPE_ERROR"), 0);
    }
    if (quotaRes.status === "fulfilled" && quotaRes.value) {
      assistantInsights.usedBytes = quotaRes.value.usage;
      assistantInsights.limitBytes = quotaRes.value.limit;
    }
  } finally {
    if (serial === insightsSerial && account === currentId.value) assistantInsights.loading = false;
  }
}

/** Deterministically strips social/Twitter clutter from selected arrivals without any model request. */
export async function cleanArrivalTitles(arrivals: Arrival[]) {
  const account = currentId.value;
  if (!account || !idle()) return;
  const chosen = arrivals.filter((a) => a.account === account && a.state === "new" && !!a.fileId);
  if (!chosen.length) return;
  const ids = [...new Set(chosen.map((a) => a.fileId))];
  const idSet = new Set(ids);
  const serial = taskSerial;
  assistant.account = account;
  assistant.busy = t("正在生成标题清洗预览…");
  say("");
  let entries: Entry[] = [];
  try {
    entries = (await DriveService.PlanTree(account, "", ids, [])) ?? [];
  } catch (err) {
    if (serial !== taskSerial) return;
    assistant.busy = "";
    say(errorText(err), "error");
    return;
  }
  if (serial !== taskSerial) return;
  assistant.busy = "";
  const tree = treeOf(entries, "");
  const items: ProposedItem[] = [];
  for (const e of entries) {
    if (e.folder) continue;
    if (!idSet.has(e.id) && !tree.ancestorsOf(e.id).some((aid) => idSet.has(aid))) continue;
    const cleaned = cleanFileName(e.name);
    if (cleaned && cleaned !== e.name) {
      items.push({ id: e.id, folder: false, toPath: null, name: cleaned, trash: false });
    }
  }
  if (!items.length) {
    say(t("所选文件名称已经较规范，无需清洗"), "info");
    return;
  }
  await openPlan(t("正在生成标题清洗预览…"), async (acc) => {
    const plan = await changesPlan(acc, t("清洗 {n} 项标题", { n: items.length }), items);
    plan.arrivals = chosen.map((a) => ({ ...a }));
    plan.origin = "rules";
    plan.basis = t("按本地清洗规则生成，未请求模型；确认后才会改名。");
    return plan;
  });
}

/** Limits the conversation to the selected arrivals. */
export async function askAboutArrivals(arrivals: Arrival[], prompt: string) {
  const chosen = arrivals.filter((a) => a.account === currentId.value && !!a.fileId);
  if (!chosen.length) return;
  const scope: AskScope = {
    entries: chosen.map((a) => ({ id: a.fileId, name: a.name, folder: false })),
  };
  await askAssistant(prompt, scope);
}

/* ---------- Phase 2: Right Copilot Drawer & Context Binding ---------- */

export function bindCopilotContext(): AskScope {
  if (ui.route === "viewer" && viewer.entry) {
    return { entries: [{ id: viewer.entry.id, name: viewer.entry.name, folder: viewer.entry.folder }] };
  }
  if (ui.route === "files" && pickedEntries.value.length) {
    return { entries: pickedEntries.value.map((e) => ({ id: e.id, name: e.name, folder: e.folder })) };
  }
  if (ui.route === "files" && drive.trail.length) {
    return { folder: drive.trail.map((c) => ({ id: c.id, name: c.name })) };
  }
  return {};
}

function ensureCopilotSession() {
  if (!idle()) return;
  assistant.scope = bindCopilotContext();
  if (!assistant.conversation || assistant.account !== currentId.value) {
    assistant.account = currentId.value;
    assistant.conversation = newConversationView();
    handles = new Handles();
    drafts.clear();
  }
  assistant.screen = "chat";
}

export async function askCopilotDrawer(text: string, scope?: AskScope) {
  if (!currentId.value || !idle()) return;
  ensureCopilotSession();
  const nextScope = snapshotScope(scope ?? bindCopilotContext());
  assistant.scope = nextScope;
  await startTurn(text, nextScope);
}

export function openAssistantPage() {
  ui.copilotOpen = false;
  openNav("assistant");
  assistant.screen = assistant.live ? "chat" : pendingArrivals.value.length || !assistant.conversation?.turns.length ? "home" : "chat";
  void nextTick(() => document.getElementById("ai-prompt")?.focus());
}

export function openCopilotDrawer() {
  if (ui.route === "assistant") {
    void nextTick(() => document.getElementById("ai-prompt")?.focus());
    return;
  }
  if (ui.route === "settings" || ui.route === "lan") {
    openNav("assistant");
    void nextTick(() => document.getElementById("ai-prompt")?.focus());
    return;
  }
  ensureCopilotSession();
  if (ui.route === "viewer" || (ui.route === "files" && !videoWorksShown.value)) {
    ui.panelTab = "assistant";
    setPanelOpen(true);
    ui.workspace = "info";
  } else {
    ui.copilotOpen = true;
  }
  void nextTick(() => document.getElementById("copilot-prompt")?.focus());
}

export function toggleCopilotDrawer() {
  if (ui.route === "assistant") {
    void nextTick(() => document.getElementById("ai-prompt")?.focus());
    return;
  }
  if (ui.route === "settings" || ui.route === "lan") {
    openCopilotDrawer();
    return;
  }
  if (ui.route === "viewer" || (ui.route === "files" && !videoWorksShown.value)) {
    const narrow = workspaceQuery.matches;
    const shown = narrow ? ui.workspace === "info" && ui.panelTab === "assistant" : ui.panelOpen && ui.panelTab === "assistant";
    if (shown) {
      if (narrow) ui.workspace = "files";
      else setPanelOpen(false);
    } else {
      ensureCopilotSession();
      ui.panelTab = "assistant";
      setPanelOpen(true);
      ui.workspace = "info";
      void nextTick(() => document.getElementById("copilot-prompt")?.focus());
    }
    return;
  }
  ui.copilotOpen = !ui.copilotOpen;
  if (ui.copilotOpen) {
    ensureCopilotSession();
    void nextTick(() => document.getElementById("copilot-prompt")?.focus());
  }
}

export function openCopilotFullPage() {
  if (!leaveSavedHistory(openCopilotFullPage)) return;
  ui.copilotOpen = false;
  assistant.screen = assistant.live || assistant.conversation?.turns.length ? "chat" : "home";
  ui.route = "assistant";
}

/* ---------- Phase 3: Explicit Single-File Document Copilot ---------- */

export const viewerCopilot = reactive({
  fileId: "",
  loading: false,
  error: "",
  answer: "",
  charCount: 0,
});
let viewerCopilotSerial = 0;
let viewerCopilotRequestId = "";

function resetViewerCopilot() {
  viewerCopilotSerial += 1;
  if (viewerCopilotRequestId) {
    const reqId = viewerCopilotRequestId;
    viewerCopilotRequestId = "";
    void DriveService.AICancel(reqId).catch(() => undefined);
  }
  viewerCopilot.fileId = "";
  viewerCopilot.loading = false;
  viewerCopilot.error = "";
  viewerCopilot.answer = "";
  viewerCopilot.charCount = 0;
}

/** Explicit single-file opt-in document summary / Q&A inside FileViewer's Copilot tab. */
export async function summarizeViewerDocument(question?: string) {
  const entry = viewer.entry;
  const account = currentId.value;
  if (!entry || !account || viewerCopilot.loading || !idle()) return;
  if (assistant.autonomy === "local") {
    viewerCopilot.fileId = entry.id;
    viewerCopilot.error = t("当前处于「仅本地」模式，未向外部模型发送任何内容。");
    return;
  }
  if (!aiReady.value) {
    viewerCopilot.fileId = entry.id;
    viewerCopilot.error = t("请先在「AI 设置」中配置模型");
    return;
  }
  const serial = ++viewerCopilotSerial;
  viewerCopilot.loading = true;
  viewerCopilot.error = "";
  viewerCopilot.answer = "";
  viewerCopilot.fileId = entry.id;
  let reqId = "";
  try {
    let text = viewer.text?.text ?? "";
    if (!text) {
      const preview = await DriveService.ReadTextAccount(account, entry.id);
      if (serial !== viewerCopilotSerial || viewer.entry?.id !== entry.id || currentId.value !== account) return;
      if (preview.encoding === "unknown" || !preview.text?.trim()) {
        viewerCopilot.error = t("当前文件格式不支持直接读取正文文本");
        return;
      }
      text = preview.text;
    }
    const bounded = text.slice(0, 20000);
    viewerCopilot.charCount = bounded.length;
    const prompt = question?.trim() || t("请用 3–5 条要点总结这份文档的核心内容");
    if (!accountById(account)?.aiContentConsent) {
      assistant.account = account;
      const chars = bounded.length + prompt.length;
      const estimate = { low: Math.max(50, Math.round(chars / 4)), high: Math.max(120, Math.round(chars / 2)) };
      const go = await askConsent({
        level: "content",
        title: t("要把这份文档的正文发给模型吗？"),
        lede: t("将读取并发送当前文档的文本内容用于总结或问答；不会发送账号凭据或其他文件。"),
        sends: t("文件名「{name}」与前 {n} 个字符的文档正文。", { name: entry.name, n: bounded.length }),
        notSends: t("不会发送账号凭据、本地路径、下载或分享链接，以及其他文件的内容。"),
        estimate,
        limit: 0,
        onRemember: async () => {
          await setAIConsent(account, "content", true);
        },
      });
      if (serial !== viewerCopilotSerial || viewer.entry?.id !== entry.id || currentId.value !== account) return;
      if (!go) {
        viewerCopilot.error = t("已取消：未向外部模型发送文档内容。");
        return;
      }
    }
    reqId = `doc-${++aiRequestSerial}`;
    viewerCopilotRequestId = reqId;
    const reply = await DriveService.AIChat(reqId, {
      system: "You are helping the user understand one explicitly authorized document. Be concise, accurate, and cite only the provided document content.", // i18n-ignore
      messages: [
        { role: "user", content: `File: ${entry.name}\n\nContent:\n${bounded}\n\nRequest: ${prompt}`, toolCalls: [], toolCallId: "" }, // i18n-ignore
      ],
      tools: [],
      stream: false,
    });
    if (serial !== viewerCopilotSerial || viewer.entry?.id !== entry.id || currentId.value !== account) return;
    viewerCopilot.answer = reply.text || t("未获得回答");
  } catch (err) {
    if (serial === viewerCopilotSerial && viewer.entry?.id === entry.id && currentId.value === account) {
      viewerCopilot.error = errorText(err);
    }
  } finally {
    if (reqId && viewerCopilotRequestId === reqId) viewerCopilotRequestId = "";
    if (serial === viewerCopilotSerial) viewerCopilot.loading = false;
  }
}

/* ---------- Organize on Ingestion ---------- */

/** The Pending Organization Suggestion of one arrival; waiting = the new files are not in the index yet. */
export interface ArrivalSummary {
  state: "loading" | "ready" | "waiting" | "error";
  files: number;
  organizable: number;
  keep: number;
  /** Where the moves go below the folder it was saved in, "Shanhai Travelogue (2025) / Season 01". */
  target: string;
  /** How it was named (the pill), and what else holds (the line). */
  basis: string;
  line: string;
  error: string;
}

export const inbox = reactive({
  account: "",
  arrivals: [] as Arrival[],
  loaded: false,
  summaries: {} as Record<string, ArrivalSummary>,
});

/** Only arrivals with actionable suggestions light the nav badge and the home card. */
export const pendingArrivals = computed(() => (inbox.account && inbox.account === currentId.value ? inbox.arrivals.filter((a) => a.state === "new" && inbox.summaries[a.id]?.state === "ready" && inbox.summaries[a.id].organizable > 0) : []));

/** Plans already built for summaries, reused when the arrival is opened. */
const arrivalPlans = new Map<string, AssistantPlan>();
const inboxLoadSerial = new Map<string, number>();
const arrivalSummaryLoads = new Map<string, { summaries: Record<string, ArrivalSummary>; promise: Promise<ArrivalSummary> }>();
const arrivalIndexSyncs = new Map<string, string>();

function invalidateInboxLoad(account: string): number {
  const serial = (inboxLoadSerial.get(account) ?? 0) + 1;
  inboxLoadSerial.set(account, serial);
  return serial;
}

/** Reads arrivals and checks their suggestions without asking a model or resolving them. */
export async function loadInbox(account = currentId.value) {
  if (!workspaceActive.value || !account || removedAccounts.has(account)) return;
  const serial = invalidateInboxLoad(account);
  let list: Arrival[];
  try {
    list = (await DriveService.Arrivals(account)) ?? [];
  } catch {
    return;
  }
  if (serial !== inboxLoadSerial.get(account) || removedAccounts.has(account)) return;
  if (account === currentId.value) {
    if (inbox.account !== account) {
      inbox.summaries = {};
      arrivalPlans.clear();
    }
    inbox.account = account;
    inbox.arrivals = list;
    inbox.loaded = true;
    await recheckReviewedArrivals(account);
  }
  const suggested: string[] = [];
  for (const a of list) {
    if (serial !== inboxLoadSerial.get(account) || removedAccounts.has(account)) return;
    if (a.state !== "new") continue;
    const summary = await ensureArrivalSummary(a);
    if (serial !== inboxLoadSerial.get(account) || removedAccounts.has(account)) return;
    a.hasSuggestions = summary.state === "ready" && summary.organizable > 0;
    if (a.hasSuggestions) suggested.push(a.id);
  }
  try {
    await DriveService.SetArrivalSuggestions(account, suggested);
  } catch (err) {
    if (!removedAccounts.has(account)) notify(t("{label}：{error}", { label: t("更新新文件提醒"), error: errorText(err) }), "error");
  }
}

let reviewCheckSerial = 0;
/** Re-open only when the file inputs changed; never send a model request in the watcher. */
async function recheckReviewedArrivals(account: string) {
  if (assistant.busy || assistant.running) return;
  const serial = ++reviewCheckSerial;
  const reviewed = inbox.arrivals.filter((a) => a.state === "reviewed");
  if (!reviewed.length) return;
  try {
    const saved = (await DriveService.SuggestionReviews(account)) ?? [];
    const snapshots = new Set(saved.flatMap((r) => {
      try {
        const key: unknown = JSON.parse(r.key);
        return Array.isArray(key) ? [JSON.stringify(key.slice(0, 5))] : [];
      }
      catch { return []; }
    }));
    for (const a of reviewed) {
      const p = await arrivalPlan(a);
      if (serial !== reviewCheckSerial || account !== currentId.value) return;
      const changed = p.groups.flatMap((g) => g.files).some((f) => {
        const e = p.tree.byId.get(f.id);
        return !!e && !snapshots.has(JSON.stringify([e.id, e.name, e.parentId, e.size, e.modifiedTime]));
      });
      if (!changed || inbox.arrivals.find((r) => r.id === a.id)?.state !== "reviewed") continue;
      await DriveService.SetArrival(account, a.id, "new", "");
      const row = inbox.arrivals.find((r) => r.id === a.id);
      if (row) row.state = "new";
      arrivalPlans.delete(`${account}/${a.id}`);
      delete inbox.summaries[a.id];
    }
  } catch {
    // An unavailable index cannot turn a previous decision into a new reminder.
  }
}

/** arrivalPlan is the L0 plan for what an arrival saved, in the folder it was saved into. */
async function arrivalPlan(a: Arrival): Promise<AssistantPlan> {
  if (!a.fileId) throw new Error(t("这个任务没有产出文件"));
  return selectionPlan(a.account, [a.fileId], { arrivals: [a] });
}

function waiting(err: unknown): boolean {
  const text = errorText(err);
  return text.includes(NOT_INDEXED) || text.includes(t(NOT_INDEXED));
}

async function analyzeArrival(a: Arrival): Promise<{ summary: ArrivalSummary; plan?: AssistantPlan }> {
  const empty: ArrivalSummary = { state: "loading", files: 0, organizable: 0, keep: 0, target: "", basis: "", line: "", error: "" };
  try {
    const plan = await arrivalPlan(a);
    const keep = plan.base.kept.length;
    return {
      plan,
      summary: {
        ...empty,
        state: "ready",
        files: plan.groups.reduce((n, g) => n + g.files.length, 0),
        organizable: active(plan.changes).filter((c) => c.op === "move").length,
        keep,
        target: planTarget(plan.changes) || plan.scopeName,
        basis: arrivalBasis(plan.origin),
        line: arrivalLine(keep, plan.base.resolutionIds.length > 0),
      },
    };
  } catch (err) {
    return { summary: { ...empty, state: waiting(err) ? "waiting" : "error", error: errorText(err) } };
  }
}

/** Shares an in-flight analysis; a result for another account never replaces the visible summary. */
export async function ensureArrivalSummary(a: Arrival): Promise<ArrivalSummary> {
  if (a.account !== inbox.account) return (await analyzeArrival(a)).summary;
  const summaries = inbox.summaries;
  const now = summaries[a.id];
  if (now?.state === "ready") return now;
  const key = `${a.account}/${a.id}`;
  const pending = arrivalSummaryLoads.get(key);
  if (pending?.summaries === summaries) return pending.promise;
  summaries[a.id] = { state: "loading", files: 0, organizable: 0, keep: 0, target: "", basis: "", line: "", error: "" };
  const promise = analyzeArrival(a).then(({ summary, plan }) => {
    if (inbox.account === a.account && inbox.summaries === summaries) {
      if (plan) arrivalPlans.set(key, plan);
      summaries[a.id] = summary;
    }
    return summary;
  }).finally(() => {
    if (arrivalSummaryLoads.get(key)?.promise === promise) arrivalSummaryLoads.delete(key);
  });
  arrivalSummaryLoads.set(key, { summaries, promise });
  return promise;
}

/** openArrival is View Organization Suggestion: the arrival's plan on the plan screen; Back goes back where it was opened. */
export async function openArrival(a: Arrival) {
  const key = `${a.account}/${a.id}`;
  const ready = arrivalPlans.get(key);
  arrivalPlans.delete(key);
  await openPlan(t("正在读取新保存的文件…"), () => (ready ? Promise.resolve(ready) : arrivalPlan(a)));
}

/** Builds one reviewable plan for the selected arrivals only. */
export async function openArrivals(arrivals: Arrival[]) {
  const chosen = arrivals.filter((a) => a.account === currentId.value && a.state === "new");
  if (!chosen.length) return;
  if (chosen.length === 1) return openArrival(chosen[0]);
  await openPlan(t("正在读取新保存的文件…"), async (account) => {
    if (chosen.some((a) => !a.fileId)) throw new Error(t("这个任务没有产出文件"));
    const ids = [...new Set(chosen.map((a) => a.fileId))];
    const plan = await selectionPlan(account, ids, { arrivals: chosen });
    if (ids.some((id) => !plan.tree.byId.has(id))) throw new Error(t("部分新文件尚未进入本地索引，请稍后再试"));
    return { ...plan, title: t("批量整理 · {n} 个新文件", { n: chosen.length }), task: t("批量整理 · {n} 个新文件", { n: chosen.length }) };
  });
}

/** openArrivalById is the menu bar's View Organization Suggestion: the arrival's account first, then its plan. */
async function openArrivalById(account: string, id: string, delivery: MenuBarOpen): Promise<boolean> {
  if (account !== currentId.value && !(await switchAccount(account, delivery))) return false;
  await loadInbox(account);
  if (!(await MenuBarService.OpenPending(delivery.id)) || currentId.value !== account || menuBlocked.value) return false;
  const a = inbox.arrivals.find((x) => x.id === id);
  if (!a) {
    ui.route = "assistant";
    notify(t("这条新文件提醒已经不在了"));
    return true;
  }
  await openArrival(a);
  return ui.route === "assistant";
}

/** dismissArrival is Ignore: the arrival leaves the inbox; nothing on the drive changes. False when it could not be saved. */
export async function dismissArrival(a: Arrival): Promise<boolean> {
  const ok = await run(t("忽略新文件提醒"), async () => {
    await DriveService.SetArrival(a.account, a.id, "dismissed", "");
    return true;
  });
  if (!ok) return false;
  const row = inbox.account === a.account ? inbox.arrivals.find((x) => x.id === a.id) : undefined;
  if (row) row.state = "dismissed";
  arrivalPlans.delete(`${a.account}/${a.id}`);
  return true;
}

/** Dismisses each selected reminder; failures stay pending and can be retried. */
export async function dismissArrivals(arrivals: Arrival[]): Promise<boolean> {
  let complete = true;
  for (const a of arrivals) if (!(await dismissArrival(a))) complete = false;
  return complete;
}


// The assistant's lists follow the page and the account on screen.
watch(
  () => [ui.route, workspaceActive.value ? currentId.value : ""] as const,
  ([route, id], before) => {
    if (inPlayerWindow || inMenuBarWindow || inEdgeDockWindow || !id) return;
    if (id !== before?.[1]) void loadInbox(id);
    if (route === "assistant") {
      void loadConversations();
      void loadAssistantHistory();
      void loadAssistantInsights();
    }
  },
);

// An index pass can turn a previously silent arrival into an actionable suggestion.
watch(
  () => drive.indexProgress?.syncedAt,
  () => {
    if (inPlayerWindow || inMenuBarWindow || inEdgeDockWindow || inbox.account !== currentId.value) return;
    arrivalPlans.clear();
    inbox.summaries = {};
    void loadInbox(currentId.value);
  },
);


export async function copyDownloadLink(entry: Entry) {
  const link = await run(t("获取直链"), () => DriveService.DownloadLink(entry.id));
  if (!link) return;
  await copyText(link, t("下载直链"));
}

/* ---------------- Cleanup ---------------- */

/*
 * Two tabs — Duplicate Files and Empty Folders — each with its own stage and result,
 * bound to the account they were scanned for (cleanup.account). A scan
 * reads the local index only; nothing reaches the drive before the user
 * confirms. A removal goes on in its own account whatever comes on screen,
 * and what it did is reported item by item.
 */

export type CleanupTab = "dup" | "empty";
export type CleanupStage = "idle" | "scanning" | "result" | "running" | "receipt";
export type DupSort = "waste" | "copies" | "modified";

export const DUP_MIN_SIZES: { value: number; label: string }[] = [
  { value: 0, get label() { return t("全部大小"); } },
  { value: 1 << 20, get label() { return t("1 MiB 以上"); } },
  { value: 10 << 20, get label() { return t("10 MiB 以上"); } },
  { value: 100 << 20, get label() { return t("100 MiB 以上"); } },
];
export const DUP_SORTS: { key: DupSort; label: string }[] = [
  { key: "waste", get label() { return t("可回收空间优先"); } },
  { key: "copies", get label() { return t("副本数优先"); } },
  { key: "modified", get label() { return t("最近修改优先"); } },
];
/** Groups per page. */
const DUP_PAGE = 50;
/** The most one removal takes (same cap as Organize). */
export const REMOVE_LIMIT = 5000;

function readDupMin(): number {
  const saved = preferences.getItem("pkp.dup.min");
  const value = Number(saved);
  return saved !== null && DUP_MIN_SIZES.some((c) => c.value === value) ? value : 1 << 20;
}

function readDupSort(): DupSort {
  const saved = preferences.getItem("pkp.dup.sort");
  return DUP_SORTS.some((s) => s.key === saved) ? (saved as DupSort) : "waste";
}

/** What a removal did, for the Receipt. */
export interface CleanupReceipt {
  permanent: boolean;
  removed: number;
  failed: RemoveResult[];
  /** Bytes: freed by a permanent delete, or moved to the trash (not freed yet). */
  bytes: number;
  stopped: boolean;
  remaining: { count: number; bytes: number } | null;
}

// Go's nil slices come over as null; the page takes them in once as empty
// lists, so nothing downstream checks again.
export type DupGroupView = Omit<DupGroup, "copies"> & { copies: DupCopy[] };
export type DupPageView = Omit<DupPage, "groups"> & { groups: DupGroupView[] };
export type EmptyPageView = Omit<EmptyFolderPage, "folders"> & { folders: EmptyFolder[] };

interface DupCleanupPlan {
  entries: { id: string; name: string; size: number }[];
  bytes: number;
  scope: string;
  permanent: boolean;
}

function newDupState() {
  return {
    stage: "idle" as CleanupStage,
    loading: false,
    error: "",
    preparing: false,
    plan: null as DupCleanupPlan | null,
    page: null as DupPageView | null,
    /** Copy id → to remove. Kept across pages and filters, so coming back finds the same ticks. */
    picked: {} as Record<string, boolean>,
    /** Group hash → the copy marked Keep This Copy. */
    keep: {} as Record<string, string>,
    /** Group hash → expanded. */
    open: {} as Record<string, boolean>,
    /** Difference from the scan's default selection, retained across pages and filters. */
    adjustments: {} as Record<string, { size: number; sameFolder: boolean; count: number }>,
    touched: false,
    receipt: null as CleanupReceipt | null,
  };
}

function newEmptyState() {
  return {
    stage: "idle" as CleanupStage,
    loading: false,
    error: "",
    page: null as EmptyPageView | null,
    picked: {} as Record<string, boolean>,
    touched: false,
    receipt: null as CleanupReceipt | null,
  };
}

export const cleanup = reactive({
  /** The account the scans and ticks belong to. */
  account: "",
  tab: "dup" as CleanupTab,
  /** The Scan Scope both tabs share: [] = the whole drive, else that folder and below. */
  scope: [] as Crumb[],
  minSize: readDupMin(),
  sort: readDupSort(),
  sameFolder: false,
  /** Handling Method of Duplicate Files; Empty Folders only ever go to the trash. */
  permanent: false,
  dup: newDupState(),
  empty: newEmptyState(),
  /** The confirmation on screen. */
  confirming: "" as "" | CleanupTab,
  /** The removal in flight: which tab, for which account. */
  running: "" as "" | CleanupTab,
  runAccount: "",
  taskId: "",
  stopping: false,
  progress: { done: 0, total: 0, phase: "" },
});

let dupSerial = 0;
let emptySerial = 0;

/** resetCleanup drops the scans and ticks; a removal in flight goes on and reports by toast. */
function resetCleanup() {
  dupSerial += 1;
  emptySerial += 1;
  cleanup.account = "";
  cleanup.scope = [];
  cleanup.permanent = false;
  cleanup.sameFolder = false;
  cleanup.dup = newDupState();
  cleanup.empty = newEmptyState();
  cleanup.confirming = "";
}

/** What Cleanup holds that a switch would drop, "" for nothing. */
function cleanupPending(): boolean {
  if (cleanup.account !== currentId.value) return false;
  const ticked = (tab: CleanupTab) => cleanup[tab].touched && cleanup[tab].stage === "result" && cleanup.running !== tab;
  return ticked("dup") || ticked("empty");
}

/** bindCleanup ties the page to the account on screen; another account's scans go. */
function bindCleanup() {
  if (cleanup.account === currentId.value) return;
  resetCleanup();
  cleanup.account = currentId.value;
}

/** openCleanup is the nav's Cleanup: the tab on screen is scanned the first time it is seen. */
export function openCleanup() {
  if (!leaveSavedHistory(openCleanup)) return;
  ui.route = "cleanup";
  bindCleanup();
  enterCleanupTab(cleanup.tab);
}

/** enterCleanupTab shows a tab; a tab never scanned is scanned now (Empty Folders only when opened). */
export function enterCleanupTab(tab: CleanupTab) {
  bindCleanup();
  if (cleanup.dup.preparing) return;
  cleanup.tab = tab;
  if (!indexReady.value || cleanup[tab].stage !== "idle" || cleanup[tab].error) return;
  void (tab === "dup" ? scanDuplicates() : scanEmptyFolders());
}

/** The Scan Scope in words. */
export const cleanupScopeLabel = computed(() => {
  const at = cleanup.scope.at(-1);
  return at ? t("「{name}」及子文件夹", { name: at.name }) : t("当前账号全盘");
});

/** openCleanupPicker opens the folder picker for the Scan Scope. */
export function openCleanupPicker() {
  if (cleanup.running || cleanup.dup.preparing) return;
  relocate.mode = "cleanup";
  relocate.account = currentId.value;
  relocate.items = [];
  relocate.working = false;
  void relocateTo(cleanup.scope.map((c) => ({ ...c })));
}

/** setCleanupScope changes the range both tabs scan, and scans again what was scanned. */
export function setCleanupScope(trail: Crumb[]) {
  if (cleanup.running || cleanup.dup.preparing) return;
  cleanup.scope = trail;
  rescanCleanup("both");
}

/** rescanCleanup is Rescan: the ticks go with the old result. */
export function rescanCleanup(which: CleanupTab | "both" = cleanup.tab) {
  if (cleanup.running || cleanup.dup.preparing) return;
  bindCleanup();
  if (which !== "empty") {
    const scanned = cleanup.dup.stage !== "idle" || which === "dup";
    cleanup.dup = newDupState();
    if (scanned) void scanDuplicates();
  }
  if (which !== "dup") {
    const scanned = cleanup.empty.stage !== "idle" || which === "empty";
    cleanup.empty = newEmptyState();
    if (scanned) void scanEmptyFolders();
  }
}

export function setDupMinSize(value: number) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming) return;
  cleanup.minSize = value;
  preferences.setItem("pkp.dup.min", String(value));
  void scanDuplicates();
}

export function setDupSort(sort: DupSort) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming) return;
  cleanup.sort = sort;
  preferences.setItem("pkp.dup.sort", sort);
  void scanDuplicates();
}

export function setDupSameFolder(on: boolean) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming) return;
  cleanup.sameFolder = on;
  void scanDuplicates();
}

/**
 * scanDuplicates reads one page of Duplicate Files from the index. Groups seen
 * before keep their ticks; a new group starts with Go's default keep and
 * every other copy ticked, a starred one never.
 */
export async function scanDuplicates(offset = 0, preserveStage = false): Promise<boolean> {
  bindCleanup();
  if ((cleanup.running && cleanup.runAccount === cleanup.account) || cleanup.dup.preparing) return false;
  const d = cleanup.dup;
  const account = cleanup.account;
  const serial = ++dupSerial;
  const prevSyncedAt = d.page?.syncedAt ?? "";
  if (!d.page) d.stage = "scanning";
  d.loading = true;
  d.error = "";
  d.plan = null;
  try {
    const page = await DriveService.ScanDuplicates(account, {
      folderId: cleanup.scope.at(-1)?.id ?? "",
      minSize: cleanup.minSize,
      sort: cleanup.sort,
      sameFolder: cleanup.sameFolder,
      offset,
      limit: DUP_PAGE,
    });
    if (serial !== dupSerial || account !== cleanup.account) return false;
    if (offset === 0 && prevSyncedAt && page.syncedAt !== prevSyncedAt) {
      d.adjustments = {};
    }
    const groups = (page.groups ?? []).map((g) => ({ ...g, copies: g.copies ?? [] }));
    for (const group of groups) {
      const keep = group.copies.find((c) => d.picked[c.id] === false) ?? group.copies.find((c) => c.keep) ?? group.copies[0];
      if (!group.copies.some((c) => c.id === d.keep[group.hash])) d.keep[group.hash] = keep?.id ?? "";
      for (const copy of group.copies) {
        if (!(copy.id in d.picked)) d.picked[copy.id] = copy !== keep && !copy.starred;
        if (copy.starred || copy === keep) d.picked[copy.id] = false;
      }
      updateDupAdjustment(group);
    }
    d.page = { ...page, groups };
    if (!preserveStage) d.stage = "result";
    return true;
  } catch (err) {
    if (serial !== dupSerial || account !== cleanup.account) return false;
    if (await sessionLost()) return false;
    d.error = errorText(err);
    if (!d.page) d.stage = "idle";
    return true;
  } finally {
    if (serial === dupSerial) d.loading = false;
  }
}

/** scanEmptyFolders reads the top-level empty folders; new and trash-holding ones start unticked. */
export async function scanEmptyFolders() {
  bindCleanup();
  const e = cleanup.empty;
  const account = cleanup.account;
  const serial = ++emptySerial;
  if (!e.page) e.stage = "scanning";
  e.loading = true;
  e.error = "";
  try {
    const page = await DriveService.ScanEmptyFolders(account, cleanup.scope.at(-1)?.id ?? "");
    if (serial !== emptySerial || account !== cleanup.account) return;
    const folders = page.folders ?? [];
    for (const f of folders) if (!(f.id in e.picked)) e.picked[f.id] = !f.recent && !f.hasTrashed;
    e.page = { ...page, folders };
    e.stage = "result";
  } catch (err) {
    if (serial !== emptySerial || account !== cleanup.account) return;
    if (await sessionLost()) return;
    e.error = errorText(err);
    if (!e.page) e.stage = "idle";
  } finally {
    if (serial === emptySerial) e.loading = false;
  }
}

/** Why a copy cannot be ticked, "" when it can. The last unticked copy of a group stays. */
export function dupLock(group: DupGroupView, id: string): string {
  const d = cleanup.dup;
  const copy = group.copies.find((c) => c.id === id);
  if (!copy) return "";
  if (copy.starred) return t("星标文件不能删除");
  if (!d.picked[id] && group.copies.filter((c) => !d.picked[c.id]).length <= 1) return t("每组至少保留一份");
  return "";
}

export function toggleDupCopy(group: DupGroupView, id: string, on: boolean) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming || (on && dupLock(group, id))) return;
  cleanup.dup.picked[id] = on;
  updateDupAdjustment(group);
  cleanup.dup.touched = true;
}

/** keepDupCopy is Keep This Copy: this copy stays, every other one goes — a starred one stays too. */
export function keepDupCopy(group: DupGroupView, id: string) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming) return;
  const d = cleanup.dup;
  d.keep[group.hash] = id;
  for (const copy of group.copies) d.picked[copy.id] = copy.id !== id && !copy.starred;
  updateDupAdjustment(group);
  d.touched = true;
}

function updateDupAdjustment(group: DupGroupView) {
  const starred = group.copies.filter((c) => c.starred).length;
  const defaultRemovable = Math.max(0, group.copies.length - Math.max(1, starred));
  const count = group.copies.reduce((n, c) => n + Number(!!cleanup.dup.picked[c.id]), 0) - defaultRemovable;
  if (count) cleanup.dup.adjustments[group.hash] = { size: group.size, sameFolder: group.sameFolder, count };
  else delete cleanup.dup.adjustments[group.hash];
}

/** All matching results, not just the page on screen; manual keeps reduce the default amount. */
export const dupSelection = computed(() => {
  const d = cleanup.dup;
  if (d.plan) return { count: d.plan.entries.length, bytes: d.plan.bytes };
  let count = d.page?.copies ?? 0;
  let bytes = d.page?.waste ?? 0;
  for (const change of Object.values(d.adjustments)) {
    if (change.size < cleanup.minSize || (cleanup.sameFolder && !change.sameFolder)) continue;
    count += change.count;
    bytes += change.count * change.size;
  }
  return { count: Math.max(0, count), bytes: Math.max(0, bytes) };
});

export const emptyPicked = computed(() => (cleanup.empty.page?.folders ?? []).filter((f) => cleanup.empty.picked[f.id]));

export function toggleEmptyFolder(id: string, on: boolean) {
  if (cleanup.running) return;
  cleanup.empty.picked[id] = on;
  cleanup.empty.touched = true;
}

/** pickAllEmpty is Select All / Deselect All. */
export function pickAllEmpty(on: boolean) {
  if (cleanup.running) return;
  for (const f of cleanup.empty.page?.folders ?? []) cleanup.empty.picked[f.id] = on;
  cleanup.empty.touched = true;
}

export function setCleanupPermanent(on: boolean) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming) return;
  cleanup.permanent = on;
}

export async function openCleanupConfirm(tab: CleanupTab) {
  if (cleanup.running || cleanup.dup.preparing || cleanup.confirming) return;
  if (tab === "empty") {
    if (emptyPicked.value.length && emptyPicked.value.length <= REMOVE_LIMIT) cleanup.confirming = tab;
    return;
  }
  const d = cleanup.dup;
  if (d.loading || !d.page || !dupSelection.value.count) return;
  const account = cleanup.account;
  const serial = ++dupSerial;
  const query = {
    folderId: cleanup.scope.at(-1)?.id ?? "",
    minSize: cleanup.minSize,
    sort: cleanup.sort,
    sameFolder: cleanup.sameFolder,
    limit: 500,
  };
  const scope = `${accountName(account)} · ${cleanupScopeLabel.value}`;
  const permanent = cleanup.permanent;
  d.preparing = true;
  d.error = "";
  try {
    const entries: DupCleanupPlan["entries"] = [];
    let bytes = 0;
    // Read every page before confirmation. Nothing is deleted while offsets are in use.
    for (let offset = 0; ; offset += query.limit) {
      const page = await DriveService.ScanDuplicates(account, { ...query, offset });
      if (serial !== dupSerial || cleanup.dup !== d || cleanup.account !== account) return;
      for (const group of page.groups ?? []) {
        const copies = group.copies ?? [];
        const keep = copies.find((c) => d.picked[c.id] === false) ?? copies.find((c) => c.keep) ?? copies[0];
        for (const copy of copies) {
          if (copy.starred || copy === keep || d.picked[copy.id] === false) continue;
          entries.push({ id: copy.id, name: copy.name, size: copy.size });
          bytes += copy.size;
        }
      }
      if (offset + query.limit >= page.total) break;
    }
    if (!entries.length) {
      d.error = t("没有可清理的副本");
      return;
    }
    d.plan = { entries, bytes, scope, permanent };
    cleanup.confirming = tab;
  } catch (error) {
    if (serial === dupSerial && cleanup.dup === d && cleanup.account === account) d.error = errorText(error);
  } finally {
    if (serial === dupSerial) d.preparing = false;
  }
}

export function closeCleanupConfirm() {
  if (cleanup.dup.preparing) {
    dupSerial += 1;
    cleanup.dup.preparing = false;
  }
  cleanup.dup.plan = null;
  cleanup.confirming = "";
}

/** stopCleanup ends a removal after the batch in flight; what was sent still finishes. */
export function stopCleanup() {
  if (!cleanup.running || cleanup.stopping) return;
  cleanup.stopping = true;
  const id = cleanup.taskId;
  void stopFileTask(id);
}

const cleanupTaskRuns = new Map<string, { id: string; offset: number; total: number }>();

function queueCleanupRemoval(account: string, tab: CleanupTab, entries: readonly { id: string; name: string }[], call: (ids: string[]) => Promise<RemoveReport>, phase: string) {
  const snapshot = entries.map((entry) => ({ ...entry }));
  let report: RemoveReport | null = null;
  const screen = fileScreenKey();
  const action = phase === "delete" ? "delete" : "trash";
  let stopRequested = false;
  const submission = enqueueFileTask({
    account, accountName: accountName(account), action, target: `cleanup:${tab}`,
    label: `${tab === "dup" ? t("filetask|重复文件清理") : t("filetask|空文件夹清理")} · ${t(FILE_ACTION_LABEL[action])}`,
    items: snapshot, errorText,
    stop: () => {
      stopRequested = true;
      return DriveService.StopRemove(account);
    },
    retry: (failed) => { queueCleanupRemoval(account, tab, snapshot.filter((entry) => failed.includes(entry.id)), call, phase); },
    run: async (task) => {
      const run = { id: task.id, offset: 0, total: snapshot.length };
      cleanupTaskRuns.set(account, run);
      task.phase = "processing";
      report = { removed: [], failed: [], freed: 0, stopped: false };
      try {
        for (let start = 0; start < snapshot.length; start += REMOVE_LIMIT) {
          if (stopRequested || task.stopping || (cleanup.taskId === task.id && cleanup.stopping)) {
            report.stopped = true;
            break;
          }
          run.offset = start;
          const batch = snapshot.slice(start, start + REMOVE_LIMIT);
          let part: RemoveReport;
          try {
            part = await call(batch.map((entry) => entry.id));
          } catch (error) {
            // A lost reply is ambiguous, not permission to retry or claim success.
            part = { removed: [], failed: batch.map((entry) => ({ ...entry, error: errorText(error), state: "unknown" })), freed: 0, stopped: false };
          }
          report.removed!.push(...(part.removed ?? []));
          report.failed!.push(...(part.failed ?? []));
          report.freed += part.freed;
          report.stopped ||= part.stopped;
          const removed = new Set(part.removed ?? []);
          const failed = new Map((part.failed ?? []).map((item) => [item.id, item]));
          settleFileTask(task, batch.map((entry) => {
            const failure = failed.get(entry.id);
            return { id: entry.id, state: removed.has(entry.id) ? "done" : failure ? fileResultState(failure.state ?? "unknown") : part.stopped ? "unprocessed" : "unknown", error: failure ? errorText(failure.error) : "" };
          }));
          if (part.stopped) break;
        }
        if (report.stopped) {
          settleFileTask(task, task.items.filter((item) => item.state === "pending").map((item) => ({ id: item.id, state: "unprocessed" })));
        }
        if (account === currentId.value) {
          if (screen === fileScreenKey()) removeEntries(report.removed ?? []);
          if (phase === "delete" && report.removed?.length) refreshQuotaSoon();
        }
      } finally {
        if (cleanupTaskRuns.get(account) === run) cleanupTaskRuns.delete(account);
      }
    },
  });
  if (submission.created) void submission.finished.then(fileTaskNotice);
  return {
    task: submission.task,
    // A coalesced submission never ran here, and a failed one may never have
    // reached its report: the shared task's settled items are the receipt.
    finished: submission.finished.then((task) => report ?? settledCleanupReport(task)),
  };
}

/** settledCleanupReport restates a task's settled items as the legacy report Cleanup reads. */
function settledCleanupReport(task: FileTask): RemoveReport {
  const removed: string[] = [];
  const failed: RemoveResult[] = [];
  for (const item of task.items) {
    if (item.state === "done") removed.push(item.id);
    else if (item.state === "failed" || item.state === "unknown") failed.push({ id: item.id, name: item.name, error: item.error, state: item.state });
  }
  return { removed, failed, freed: 0, stopped: task.phase === "stopped" };
}

/**
 * runRemoval carries out the confirmed removal of a tab for the account it
 * was scanned for and reports what happened; returns the report, or null
 * when nothing was done.
 */
async function runRemoval(tab: CleanupTab, entries: readonly { id: string; name: string }[], call: (ids: string[]) => Promise<RemoveReport>, phase: string) {
  const account = cleanup.account;
  const state = cleanup[tab];
  cleanup.confirming = "";
  cleanup.running = tab;
  cleanup.runAccount = account;
  cleanup.stopping = false;
  cleanup.progress = { done: 0, total: entries.length, phase };
  state.stage = "running";
  let report: RemoveReport | null = null;
  const submission = queueCleanupRemoval(account, tab, entries, call, phase);
  cleanup.taskId = submission.task.id;
  try {
    report = await submission.finished;
  } finally {
    cleanup.running = "";
    cleanup.stopping = false;
  }
  // Another account came on screen meanwhile: its page never shows this one's result.
  const here = cleanup.account === account && cleanup[tab] === state;
  if (here && !report) state.stage = "result";
  return { report, here, account };
}

/** Executes only the frozen, confirmed selection, including unvisited pages. */
export async function removeDuplicates() {
  const d = cleanup.dup;
  const plan = d.plan;
  if (cleanup.running || cleanup.confirming !== "dup" || !plan?.entries.length) return;
  const { entries, permanent } = plan;
  const size = new Map(entries.map((c) => [c.id, c.size]));
  const account = cleanup.account;
  d.plan = null;
  const { report, here } = await runRemoval(
    "dup",
    entries,
    (ids) => DriveService.RemoveDuplicates(account, ids, permanent),
    permanent ? "delete" : "trash",
  );
  if (!report || !here) return;
  const removed = report.removed ?? [];
  const bytes = removed.reduce((sum, id) => sum + (size.get(id) ?? 0), 0);
  for (const id of removed) delete d.picked[id];
  d.adjustments = {};
  d.keep = {};
  d.touched = false;
  const committed = await scanDuplicates(0, true);
  if (!committed || cleanup.dup !== d || cleanup.account !== account) return;
  d.receipt = {
    permanent, removed: removed.length, failed: report.failed ?? [],
    bytes: permanent ? report.freed || bytes : bytes, stopped: report.stopped,
    remaining: d.error ? null : { ...dupSelection.value },
  };
  d.stage = "receipt";
}

/** removeEmptyFolders moves the ticked top-level empty folders to the trash, each re-checked by Go first. */
export async function removeEmptyFolders() {
  const picked = emptyPicked.value;
  if (cleanup.running || !picked.length || picked.length > REMOVE_LIMIT) return;
  const nested = new Map(picked.map((f) => [f.id, f.nested]));
  const account = cleanup.account;
  const { report, here } = await runRemoval("empty", picked, (ids) => DriveService.RemoveEmptyFolders(account, ids), "check");
  if (!report) return;
  const removed = report.removed ?? [];
  if (!here) return;
  const e = cleanup.empty;
  const gone = new Set(removed);
  if (e.page) {
    const inside = removed.reduce((sum, id) => sum + 1 + (nested.get(id) ?? 0), 0);
    e.page = { ...e.page, folders: e.page.folders.filter((f) => !gone.has(f.id)), total: Math.max(0, e.page.total - inside) };
  }
  for (const id of removed) delete e.picked[id];
  e.touched = false;
  e.receipt = { permanent: false, removed: removed.length, failed: report.failed ?? [], bytes: 0, stopped: report.stopped, remaining: null };
  e.stage = "receipt";
}

/** backToCleanupResult leaves the Receipt for what is left of the result. */
export function backToCleanupResult(tab: CleanupTab) {
  const state = cleanup[tab];
  state.receipt = null;
  state.stage = state.page ? "result" : "idle";
}

/* ---------------- File Viewing ---------------- */

/**
 * One viewer for every file the page opens without the player: pictures,
 * PDFs, Markdown, text, and — saying so — the rest. It takes the canvas
 * while the file page keeps its state behind it: folder, filter, scroll and
 * selection all survive Back. The file being viewed is the selection, so the
 * context column describes it; playback carries on in the bar, untouched.
 */
export const viewer = reactive({
  windowId: 0,
  detaching: false,
  returning: false,
  entry: null as Entry | null,
  kind: "unsupported" as ViewerKind,
  identity: "",
  comic: false,
  // The opening folder's previewable files, independent of file-page filters.
  siblings: [] as Entry[],
  folderId: "",
  source: "",
  sort: "name" as SortKey,
  asc: true,
  folderLoading: false,
  folderError: "",
  navigation: preferences.getItem("pkp.viewerNavigation") === "1",
  // Pictures and PDFs, on the loopback proxy.
  url: "",
  // Keep loaded image nodes mounted; browser HTTP caching is not guaranteed.
  images: [] as { id: string; version: string; name: string; url: string; natural: { w: number; h: number } | null; bytes: number }[],
  // Markdown and text: the head of the file, decoded by Go.
  text: null as TextPreview | null,
  loading: false,
  error: "",
  // A picture's own pixels, once decoded; the column shows them when the
  // server gave none.
  natural: null as { w: number; h: number } | null,
  // Text: long lines wrap (kept across launches).
  wrap: preferences.getItem("pkp.textWrap") !== "0",
  // The route the viewer was opened from, restored by closeViewer, and the
  // entry it opened on (stepping away from it reveals the new one on return).
  returnRoute: "files" as Route,
  openedId: "",
});

// Both the controls and stepViewer use this position. Stepping through a
// folder normally only needs to check the adjacent item, not scan every file.
export const viewerIndex = computed<number>((previous) => {
  const id = viewer.entry?.id;
  if (!id) return -1;
  const rows = viewer.siblings;
  if (previous !== undefined && previous >= 0) {
    if (rows[previous]?.id === id) return previous;
    if (rows[previous + 1]?.id === id) return previous + 1;
    if (rows[previous - 1]?.id === id) return previous - 1;
  }
  return rows.findIndex(row => row.id === id);
});

let viewerSerial = 0;
let viewerFolderSerial = 0;
let viewerFolderDeferred = false;
let viewerFolderRead: Promise<void> | undefined;

function viewerImageVersion(entry: Entry) {
  return `${entry.modifiedTime}:${entry.size}`;
}

// Keep the current proxy alive even if its decoded image exceeds the budget.
function releaseViewerImages(keep: string) {
  const images = viewer.images;
  if (!images.length || (images.length === 1 && images[0].url === keep)) return;
  viewer.images = keep ? images.filter(image => image.url === keep) : [];
  for (const image of images) {
    if (image.url !== keep) void DriveService.ClosePreview(image.url).catch(() => undefined);
  }
}

/** Retain only successfully loaded images, within this viewer's account/session. */
export function rememberViewerImage(url: string, w: number, h: number) {
  const entry = viewer.entry;
  if (!entry || viewer.kind !== "image" || viewer.url !== url) return;
  const natural = w && h ? { w, h } : null;
  viewer.natural = natural;
  if (viewer.images.some((image) => image.url === url)) return;
  viewer.images.push({
    id: entry.id, version: viewerImageVersion(entry), name: entry.name, url, natural,
    bytes: Math.max(0, entry.size) + w * h * 4,
  });
  // Keep up to eight small images or ~64 MiB. Preserve instant back/forward
  // for two larger photos if the pair still fits the former 128 MiB limit.
  let bytes = viewer.images.reduce((sum, image) => sum + image.bytes, 0);
  while (viewer.images.length > 1) {
    const budget = viewer.images.length === 2 ? 128 : 64;
    if (viewer.images.length <= 8 && bytes <= budget * 1024 * 1024) break;
    const oldest = viewer.images.shift()!;
    bytes -= oldest.bytes;
    void DriveService.ClosePreview(oldest.url).catch(() => undefined);
  }
}

export async function openComic(entry: Entry) {
  if (entry.folder) {
    // Keep the real folder identity for windows and reading-state persistence.
    await openViewer({ ...entry, folder: false, parentId: entry.id, preview: "comic" });
  } else {
    const identity = await DriveService.ViewerIdentity();
    await openViewer(entry);
    if (viewer.entry?.id !== entry.id) return;
    viewer.identity = `${identity}:${entry.parentId}:comic`;
    viewer.comic = true;
  }
}

export async function openViewer(entry: Entry, siblings?: Entry[]): Promise<boolean> {
  if (entry.folder) return false;
  captureRecentOverlayPlace();
  const account = currentId.value;
  const newFolder = !viewer.entry || viewer.folderId !== entry.parentId;
  if (ui.route !== "viewer") {
    viewer.returnRoute = ui.route;
    viewer.openedId = entry.id;
  }
  if (newFolder) {
    viewer.folderId = entry.parentId;
    viewer.sort = ui.sortKey;
    viewer.asc = ui.sortAsc;
    viewer.source = entry.path || (drive.trail.at(-1)?.id === entry.parentId
      ? [t("全部文件"), ...drive.trail.map((c) => c.name)].join(" / ")
      : t("所在文件夹"));
    const files = (siblings ?? visibleFiles.value).filter((e) => e.preview && e.parentId === entry.parentId);
    if (!files.some((e) => e.id === entry.id)) files.push(entry);
    viewer.siblings = markRaw(files);
  }
  if (viewer.entry?.id !== entry.id) resetViewerCopilot();
  viewer.entry = entry;
  viewer.comic = false;
  viewer.kind = viewerKind(entry);
  ui.route = "viewer";
  ui.workspace = "files";
  if (!inViewerWindow) {
    select(entry);
    ui.panelTab = "details";
  }
  if (newFolder) void loadViewerFolder();
  await loadViewer(false);
  return currentId.value === account && !accounts.switching && ui.route === "viewer" && viewer.entry?.id === entry.id && !viewer.error;
}

/** Read every folder page, independently of file-page filters and selection. */
export function loadViewerFolder() {
  viewerFolderDeferred = false;
  return viewerFolderRead = readViewerFolder();
}

// MarkdownImage has already decoded and restricted the name to a sibling raster.
export async function resolveMarkdownImage(name: string) {
  const entry = viewer.entry;
  if (!entry || viewer.kind !== "markdown" || /[\\/\x00-\x1f]/.test(name) || /\.svg$/i.test(name)) return null;
  if (viewerFolderDeferred || viewer.folderError) await loadViewerFolder();
  else if (viewer.folderLoading) await viewerFolderRead;
  if (viewer.entry !== entry) return null;
  const image = viewer.siblings.find(file => file.preview === "image" && file.name === name && file.parentId === entry.parentId);
  return image ? DriveService.PreviewFile(image.id) : null;
}

async function readViewerFolder() {
  const serial = ++viewerFolderSerial;
  const parentId = viewer.folderId;
  const rows = new Map<string, Entry>();
  let offset = 0;
  let pageToken = "";
  const seen = new Set<string>();
  const lazy = !viewer.navigation && viewer.kind === "markdown";
  viewer.folderLoading = true;
  viewer.folderError = "";
  try {
    do {
      const page = await DriveService.ViewerList({
        view: "all", parentId, query: "", category: "all",
        sort: viewer.sort, asc: viewer.asc, offset, pageToken,
      });
      if (serial !== viewerFolderSerial) return;
      const entries = page.entries ?? [];
      for (const row of entries) if (!row.folder && row.preview) rows.set(row.id, row);
      if (viewer.entry && !rows.has(viewer.entry.id)) rows.set(viewer.entry.id, viewer.entry);
      offset = page.offset + entries.length;
      const next = page.nextPageToken;
      const done = page.live ? !next : offset >= page.total || entries.length === 0;
      // Folder pages replace the snapshot; proxying every thumbnail entry
      // would make even a single cursor lookup retain all the row proxies.
      if (done || !lazy || viewer.navigation) viewer.siblings = markRaw(sortEntries(rows.values(), viewer.sort, viewer.asc));
      if (done) break;
      if (page.live) {
        if (seen.has(next)) throw new Error(t("文件列表未能继续加载"));
        seen.add(next);
      }
      pageToken = next;
    } while (serial === viewerFolderSerial);
  } catch (err) {
    if (serial === viewerFolderSerial) viewer.folderError = viewerError(err);
  } finally {
    if (serial === viewerFolderSerial) viewer.folderLoading = false;
  }
}

export function toggleViewerNavigation() {
  viewer.navigation = !viewer.navigation;
  if (viewer.navigation && viewerFolderDeferred) void loadViewerFolder();
  preferences.setItem("pkp.viewerNavigation", viewer.navigation ? "1" : "0");
}

function viewerSnapshot(): ViewerWindowState {
  return {
    windowId: viewer.windowId, entry: viewer.entry!, siblings: [...viewer.siblings],
    source: viewer.source, sort: viewer.sort, asc: viewer.asc, comic: viewer.comic,
  };
}

export async function popOutViewer() {
  if (inViewerWindow || !viewer.entry || viewer.detaching) return;
  const serial = viewerSerial;
  const account = currentId.value;
  const state = viewerSnapshot();
  viewer.detaching = true;
  try {
    const opened = await run(t("在独立窗口查看"), async () => {
      await DriveService.OpenViewerWindow(account, state);
      return true;
    });
    // A delayed reply must not close a different file the user opened meanwhile.
    if (opened && serial === viewerSerial && currentId.value === account) closeViewer();
  } finally {
    viewer.detaching = false;
  }
}

export async function returnViewerToMain() {
  if (!inViewerWindow || !viewer.entry || viewer.returning) return;
  viewer.returning = true;
  try {
    await run(t("回到主窗口查看"), () => DriveService.ReturnViewerToMain(viewerSnapshot()));
  } finally {
    viewer.returning = false;
  }
}

function applyViewerSnapshot(state: ViewerWindowState) {
  viewer.windowId = inViewerWindow ? state.windowId : 0;
  viewer.entry = state.entry;
  viewer.comic = state.comic ?? false;
  viewer.kind = viewerKind(state.entry);
  // Standalone shortcuts have no browser snapshot. Fetch siblings only
  // if the user opens the list, not on every PDF or text preview.
  viewerFolderDeferred = state.siblings === null && !viewer.navigation;
  viewer.siblings = markRaw(state.siblings ?? [state.entry]);
  viewer.folderId = state.entry.parentId;
  viewer.source = state.source;
  viewer.sort = state.sort as SortKey;
  viewer.asc = state.asc;
  ui.route = "viewer";
  if (!viewerFolderDeferred) void loadViewerFolder();
  void loadViewer(false);
}

/** Receive a detached document on its owning account before closing its window. */
export async function restoreViewer(request: ViewerReturnRequest, delivery: number): Promise<void> {
  if (inViewerWindow || inPlayerWindow || inMenuBarWindow || inEdgeDockWindow) return;
  let restored = false;
  try {
    if (!(await MenuBarService.OpenPending(delivery)) || menuBlocked.value) return;
    if (currentId.value !== request.account) {
      if (!(await switchAccount(request.account, { id: delivery, viewer: request }))) return;
      if (!(await MenuBarService.OpenPending(delivery))) return;
    }
    if (currentId.value !== request.account || menuBlocked.value || !drive.status?.configured) return;
    if (player.presentation === "immersive") collapsePlayer();
    if (viewer.entry) closeViewer();
    captureRecentOverlayPlace();
    viewer.returnRoute = ui.route;
    viewer.openedId = request.state.entry.id;
    ui.workspace = "files";
    select(request.state.entry);
    ui.panelTab = "details";
    applyViewerSnapshot(request.state);
    await nextTick();
    restored = true;
  } finally {
    await MenuBarService.FinishOpen(delivery, restored);
  }
}

export async function bootstrapViewerWindow() {
  document.documentElement.dataset.theme = ui.theme;
  document.documentElement.dataset.skin = ui.skin;
  applyTransparency();
  const state = await DriveService.ViewerWindow();
  if (state.entry.folder) return state;
  applyViewerSnapshot(state);
  return null;
}

/** Navigation reuses loaded images; an explicit retry always reads a fresh URL. */
export async function loadViewer(fresh = true) {
  const serial = ++viewerSerial;
  const entry = viewer.entry;
  const previous = viewer.url;
  if (previous && !viewer.images.some((image) => image.url === previous)) {
    void DriveService.ClosePreview(previous).catch(() => undefined);
  }
  const at = viewer.images.findIndex(image => image.id === entry?.id);
  let cached = at < 0 ? undefined : viewer.images[at];
  if (cached && entry && (fresh || cached.version !== viewerImageVersion(entry))) {
    viewer.images.splice(at, 1);
    void DriveService.ClosePreview(cached.url).catch(() => undefined);
    cached = undefined;
  }
  viewer.url = "";
  viewer.text = null;
  viewer.natural = null;
  viewer.error = "";
  viewer.loading = false;
  if (!entry || viewer.kind === "unsupported") return;
  if (cached && viewer.kind === "image" && !viewer.comic) {
    if (at !== viewer.images.length - 1) viewer.images.push(...viewer.images.splice(at, 1));
    viewer.natural = cached.natural;
    viewer.url = cached.url;
    return;
  }
  viewer.loading = true;
  try {
    if (viewer.comic || (viewer.kind !== "image" && viewer.kind !== "text" && viewer.kind !== "markdown")) {
      const identity = await DriveService.ViewerIdentity();
      if (serial !== viewerSerial) return;
      viewer.identity = viewer.comic ? `${identity}:${entry.parentId}:comic` : `${identity}:${entry.id}:${entry.modifiedTime}:${entry.size}`;
    }
    if (viewer.comic || (viewer.kind === "comic" && entry.preview === "comic")) return;
    if (viewer.kind !== "markdown" && viewer.kind !== "text") {
      const url = await DriveService.PreviewFile(entry.id);
      if (serial === viewerSerial) viewer.url = url;
      else void DriveService.ClosePreview(url).catch(() => undefined);
    } else {
      const text = await DriveService.ReadText(entry.id);
      if (serial === viewerSerial) viewer.text = text;
    }
  } catch (err) {
    if (serial !== viewerSerial || (!inViewerWindow && await sessionLost())) return;
    viewer.error = viewerError(err);
  } finally {
    if (serial === viewerSerial) viewer.loading = false;
  }
}

export function closeViewer() {
  resetViewerCopilot();
  viewerFolderSerial += 1;
  viewer.folderLoading = false;
  viewer.folderError = "";
  const previous = viewer.url;
  viewerSerial += 1;
  const id = viewer.entry?.id ?? "";
  viewer.entry = null;
  viewer.siblings = [];
  viewer.url = "";
  viewer.text = null;
  viewer.natural = null;
  viewer.error = "";
  viewer.loading = false;
  const retained = viewer.images.some((image) => image.url === previous);
  releaseViewerImages("");
  if (previous && !retained) void DriveService.ClosePreview(previous).catch(() => undefined);
  if (inViewerWindow) {
    void Window.Close();
    return;
  }
  // The player opened over the viewer comes back to where the viewer would.
  if (player.returnRoute === "viewer") player.returnRoute = viewer.returnRoute;
  if (ui.route !== "viewer") return;
  ui.route = viewer.returnRoute;
  // Stepped to another file: the list shows where that one is, after it
  // has put its own scroll back.
  if (id && id !== viewer.openedId && ui.route === "files") requestAnimationFrame(() => filesPlace.reveal(id));
}

// Another page taking the canvas (the nav, Show in Folder, a transfer's
// View) puts the viewer away and revokes its proxy link; only the immersive
// player keeps it mounted beneath itself.
watch(
  () => ui.route,
  (route) => {
    if (route !== "viewer" && route !== "player" && viewer.entry) closeViewer();
  },
);

export function stepViewer(delta: number) {
  if (!viewer.entry) return;
  const i = viewerIndex.value;
  const next = i < 0 ? undefined : viewer.siblings[i + delta];
  if (next) void openViewer(next);
}

export function setTextWrap(wrap: boolean) {
  viewer.wrap = wrap;
  preferences.setPortable("pkp.textWrap", wrap ? "1" : "0");
}

/* ---------------- shares ---------------- */

export const shares = reactive({
  list: [] as ShareSummary[],
  nextPageToken: "",
  loading: false,
  loadingMore: false,
  selectedId: "",
  // The create-share sheet: the entries one link is for (empty = closed),
  // and the result once made.
  targets: [] as Entry[],
  created: null as CreatedShare | null,
  creating: false,
});

export const selectedShare = computed(() => shares.list.find((s) => s.id === shares.selectedId) ?? null);
export const hasMoreShares = computed(() => !!shares.nextPageToken);

// One status pill vocabulary for the table and the island. An expired or
// cancelled share is not reachable any more; the pill says so instead of
// hiding the row.
export function shareStatus(share: ShareSummary): { tone: "ok" | "warn" | "off"; text: string } {
  switch (share.status) {
    case "active":
      if (share.daysLeft < 0) return { tone: "ok", text: t("永久有效") };
      if (share.daysLeft === 0) return { tone: "warn", text: t("今天到期") };
      return { tone: "warn", text: t("剩余 {n} 天", { n: share.daysLeft }) };
    case "expired":
      return { tone: "off", text: t("已过期") };
    case "canceled":
      return { tone: "off", text: t("已取消") };
    default:
      return { tone: "off", text: share.statusText || t("不可访问") };
  }
}

export async function openShares() {
  if (!leaveSavedHistory(() => void openShares())) return;
  ui.route = "shares";
  if (!shares.list.length) await loadShares();
}

export async function loadShares() {
  const account = accountKey();
  shares.loading = true;
  try {
    const page = await run(t("分享列表"), () => DriveService.ListShares(""));
    if (!page || account !== accountKey()) return;
    shares.list = page.shares ?? [];
    shares.nextPageToken = page.nextPageToken;
    if (!shares.list.some((s) => s.id === shares.selectedId)) shares.selectedId = "";
  } finally {
    shares.loading = false;
  }
}

export async function loadMoreShares() {
  if (!shares.nextPageToken || shares.loadingMore) return;
  const account = accountKey();
  shares.loadingMore = true;
  try {
    const page = await run(t("分享列表"), () => DriveService.ListShares(shares.nextPageToken));
    if (!page || account !== accountKey()) return;
    shares.list = [...shares.list, ...(page.shares ?? [])];
    shares.nextPageToken = page.nextPageToken;
  } finally {
    shares.loadingMore = false;
  }
}

function shareLinkText(share: { url: string; passCode: string }): string {
  return share.passCode ? t("{url} 提取码：{code}", { url: share.url, code: share.passCode }) : share.url;
}

/** copyShareLink copies the link plus access code; a fresh CreatedShare has no status yet. */
export async function copyShareLink(share: { url: string; passCode: string; status?: string }) {
  const text = shareLinkText(share);
  const ok = await copyText(text, t("分享链接"));
  if (ok && share.status && share.status !== "active") notify(t("已复制，但这个分享已经失效"), "info");
}

export async function copyShareLinks(items: ShareSummary[]): Promise<void> {
  if (!items.length) return;
  const text = items.map((share) => `${share.title}\n${shareLinkText(share)}`).join("\n\n");
  const ok = await copyText(text, t("分享链接"));
  const inactive = items.filter((share) => share.status && share.status !== "active").length;
  if (ok && inactive) notify(t("已复制，但其中 {n} 个分享已不可访问", { n: inactive }), "info");
}

function removeCanceledShares(ids: ReadonlySet<string>) {
  shares.list = shares.list.filter((share) => !ids.has(share.id));
  if (ids.has(shares.selectedId)) shares.selectedId = "";
}

/** cancelShares stops the links for good; the caller has confirmed. */
export async function cancelShares(items: ShareSummary[]): Promise<void> {
  const ids = new Set(items.filter((share) => share.id && share.status !== "canceled").map((share) => share.id));
  if (!ids.size) {
    if (items.length) notify(t("所选分享均已取消"), "info");
    return;
  }
  const account = accountKey();
  const ok = await run(t("取消分享"), async () => {
    await DriveService.CancelShares([...ids]);
    return true;
  });
  if (!ok || account !== accountKey()) return;
  removeCanceledShares(ids);
  notify(t("已取消 {n} 个分享，链接已失效", { n: ids.size }), "success");
}

export function openCreateShare(entries: Entry[]) {
  if (!entries.length) return;
  shares.targets = [...entries];
  shares.created = null;
  shares.creating = false;
}

export function closeCreateShare() {
  shares.targets = [];
  shares.created = null;
  shares.creating = false;
}

export async function createShare(req: ShareRequest) {
  if (shares.creating) return;
  shares.creating = true;
  try {
    const created = await run(t("创建分享"), () => DriveService.CreateShare(req));
    if (!created) return;
    shares.created = created;
    // The list is stale now; the next visit fetches it afresh.
    shares.list = [];
  } finally {
    shares.creating = false;
  }
}

/* ---------------- connections (WebDAV, apps) ---------------- */

export const connections = reactive({
  webdav: null as WebDAVInfo | null,
  apps: [] as ConnectedApp[],
  // This month's transfer allowance, and what each connected client and
  // session drew from it. Stays null when the account service refuses.
  quota: null as TransferQuota | null,
  // The account's cloud-download preferences (Settings · Transfers).
  prefs: null as TransferPreferences | null,
  // This computer's settings the Go side acts on (Settings · Transfers · Local Uploads and Download to Computer).
  local: null as LocalSettings | null,
  loading: false,
  // The WebDAV client whose details the right island shows.
  selectedClient: "",
});

export async function loadConnections() {
  const account = accountKey();
  connections.loading = true;
  try {
    const [webdav, apps, quota] = await Promise.all([
      run("WebDAV", () => DriveService.WebDAV()),
      run(t("已连接应用"), async () => (await DriveService.ConnectedApps()) ?? []),
      run(t("传输配额"), () => DriveService.TransferQuota()),
    ]);
    if (account !== accountKey()) return;
    if (webdav) connections.webdav = webdav;
    if (apps) connections.apps = apps;
    if (quota) connections.quota = quota;
  } finally {
    connections.loading = false;
  }
}

async function reloadApps() {
  const account = accountKey();
  const apps = await run(t("已连接应用"), async () => (await DriveService.ConnectedApps()) ?? []);
  if (apps && account === accountKey()) connections.apps = apps;
}

export async function loadTransferSettings() {
  const account = accountKey();
  const [prefs, quota, local] = await Promise.all([
    run(t("传输偏好"), () => DriveService.TransferPreferences()),
    run(t("传输配额"), () => DriveService.TransferQuota()),
    run(t("本机设置"), () => DriveService.LocalSettings()),
  ]);
  if (local) {
    connections.local = local;
    accounts.keepPlaying = local.keepPlayingOnSwitch;
  }
  if (account !== accountKey()) return;
  if (prefs) connections.prefs = prefs;
  if (quota) connections.quota = quota;
}

/**
 * setResumableUploads switches Resumable Uploads on this computer. The list is read
 * again because whether a stopped upload can continue depends on it.
 */
export async function setResumableUploads(on: boolean) {
  const local = connections.local;
  if (!local || local.resumableUploads === on) return;
  local.resumableUploads = on;
  const ok = await run(t("保存断点续传设置"), async () => {
    await DriveService.SetResumableUploads(on);
    return true;
  });
  if (!ok) {
    local.resumableUploads = !on;
    return;
  }
  notify(on ? t("已开启断点续传（仅本机生效）") : t("已关闭断点续传（仅本机生效）"), "success");
  void loadUploads(uploadHistory);
}

/** The choices for Concurrent Uploads; the Go side enforces the same 1–5 range. */
export const PARALLEL_UPLOAD_CHOICES = [1, 2, 3, 4, 5];

/**
 * setParallelUploads sets how many files upload at once on this computer.
 * Uploads already moving keep going; queued ones follow the new count.
 */
export async function setParallelUploads(n: number) {
  const local = connections.local;
  if (!local || local.parallelUploads === n) return;
  const was = local.parallelUploads;
  local.parallelUploads = n;
  const ok = await run(t("保存同时上传数"), async () => {
    await DriveService.SetParallelUploads(n);
    return true;
  });
  if (!ok) {
    local.parallelUploads = was;
    return;
  }
  notify(t("同时上传 {n} 个文件（仅本机生效）", { n }), "success");
}

/** The choices for Concurrent Downloads; the Go side enforces the same 1–5 range. */
export const PARALLEL_DOWNLOAD_CHOICES = [1, 2, 3, 4, 5];
/** The choices for Threads per File: the CDN serves one link to at most 8 connections. */
export const DOWNLOAD_THREAD_CHOICES = [1, 2, 4, 8];

/**
 * setParallelDownloads sets how many files download at once on this
 * computer. Downloads under way keep going; queued ones follow the new count.
 */
export async function setParallelDownloads(n: number) {
  const local = connections.local;
  if (!local || local.parallelDownloads === n) return;
  const was = local.parallelDownloads;
  local.parallelDownloads = n;
  const ok = await run(t("保存同时下载数"), async () => {
    await DriveService.SetParallelDownloads(n);
    return true;
  });
  if (!ok) {
    local.parallelDownloads = was;
    return;
  }
  notify(t("同时下载 {n} 个文件（仅本机生效）", { n }), "success");
}

/** setDownloadThreads sets how many connections each file opens; files under way keep theirs. */
export async function setDownloadThreads(n: number) {
  const local = connections.local;
  if (!local || local.downloadThreads === n) return;
  const was = local.downloadThreads;
  local.downloadThreads = n;
  const ok = await run(t("保存下载线程数"), async () => {
    await DriveService.SetDownloadThreads(n);
    return true;
  });
  if (!ok) {
    local.downloadThreads = was;
    return;
  }
  notify(t("每个文件 {n} 个线程（仅本机生效）", { n }), "success");
}

/** pickDownloadDir asks for the folder Download to Computer saves into, on this computer. */
export async function pickDownloadDir() {
  const title = t("选择下载位置");
  const path = await run(title, () => pickLocalDirectory({ Title: title, Directory: connections.local?.downloadDir }));
  if (!path) return;
  const ok = await run(t("更改下载位置"), async () => {
    await DriveService.SetDownloadDir(path);
    return true;
  });
  if (!ok) return;
  if (connections.local) connections.local.downloadDir = path;
  notify(t("下载位置已改为 {path}", { path }), "success");
}

export async function revealDownloadDir() {
  await run(t("打开下载文件夹"), () => DriveService.RevealDownloadDir());
}

const preferenceNotices: Record<keyof TransferPreferences, (on: boolean) => string> = {
  separateAppFolders: (on) => (on ? t("已开启分文件夹保存 · 随账号同步到所有 PikPak 客户端") : t("已关闭分文件夹保存 · 随账号同步到所有 PikPak 客户端")),
  smartFilter: (on) => (on ? t("已开启智能过滤 · 随账号同步到所有 PikPak 客户端") : t("已关闭智能过滤 · 随账号同步到所有 PikPak 客户端")),
  autoParseTorrent: (on) => (on ? t("已开启自动解析 Torrent · 随账号同步到所有 PikPak 客户端") : t("已关闭自动解析 Torrent · 随账号同步到所有 PikPak 客户端")),
};

/**
 * setTransferPreference flips one account preference at once and says where
 * it applies; the switch moves back if the server did not take it.
 */
export async function setTransferPreference(name: keyof TransferPreferences, on: boolean) {
  const prefs = connections.prefs;
  if (!prefs || prefs[name] === on) return;
  prefs[name] = on;
  const ok = await run(t("保存传输偏好"), async () => {
    await DriveService.SetTransferPreference(name, on);
    return true;
  });
  if (!ok) {
    prefs[name] = !on;
    return;
  }
  notify(preferenceNotices[name](on), "success");
}

/**
 * revokeSessions removes connections from the account. The list is read
 * again whatever happened: a partly failed batch still removed some.
 */
export async function revokeSessions(ids: string[], what: string) {
  const ok = await run(t("移除连接"), async () => {
    await DriveService.RevokeSessions(ids);
    return true;
  });
  await reloadApps();
  if (ok) notify(t("已移除「{what}」，访问权限已立即撤销", { what }), "success");
  return !!ok;
}

/** createAccessToken issues a personal access token; null when it failed. */
export async function createAccessToken(opts: AccessTokenOptions): Promise<AccessToken | null> {
  const token = await run(t("创建令牌"), () => DriveService.CreateAccessToken(opts));
  if (!token) return null;
  await reloadApps();
  return token;
}

/** regenerateAccessToken replaces a token in place; the old one stops working. */
export async function regenerateAccessToken(sessionId: string): Promise<AccessToken | null> {
  const token = await run(t("重新生成令牌"), () => DriveService.RegenerateAccessToken(sessionId, 0));
  if (!token) return null;
  await reloadApps();
  return token;
}

export async function setWebDAVEnabled(enabled: boolean) {
  const ok = await run(enabled ? t("启用 WebDAV") : t("停用 WebDAV"), async () => {
    await DriveService.SetWebDAVEnabled(enabled);
    return true;
  });
  if (ok && connections.webdav) connections.webdav.enabled = enabled;
}

export async function addWebDAVClient(name: string) {
  const client = await run(t("添加客户端"), () => DriveService.AddWebDAVClient(name));
  if (!client) return null;
  await loadConnections();
  connections.selectedClient = client.username;
  notify(t("已添加客户端「{name}」", { name: client.name }), "success");
  return client;
}

export async function updateWebDAVClient(client: WebDAVClient, opts: WebDAVClientOptions) {
  const ok = await run(t("更新客户端"), async () => {
    await DriveService.UpdateWebDAVClient(client.username, client.password, opts);
    return true;
  });
  if (!ok) return false;
  Object.assign(client, { name: opts.name, readOnly: opts.readOnly, mediaOptimized: opts.mediaOptimized, maxEntries: opts.maxEntries });
  return true;
}

export async function renewWebDAVPassword(client: WebDAVClient) {
  const renewed = await run(t("更换密码"), () => DriveService.RenewWebDAVPassword(client.username, client.password));
  if (!renewed) return;
  client.password = renewed.password || client.password;
  notify(t("密码已更换，使用旧密码的客户端将无法连接"), "success");
}

export async function removeWebDAVClient(client: WebDAVClient) {
  const ok = await run(t("删除客户端"), async () => {
    await DriveService.RemoveWebDAVClient(client.username, client.password);
    return true;
  });
  if (!ok || !connections.webdav) return;
  connections.webdav.clients = (connections.webdav.clients ?? []).filter((c) => c.username !== client.username);
  if (connections.selectedClient === client.username) connections.selectedClient = "";
  notify(t("已删除客户端「{name}」", { name: client.name }), "success");
}

/* ---------------- transfers ---------------- */

/**
 * Where the transfer centre opens when another page sends the user there
 * for something in particular — the Overview's Needs Attention, say (`key`: the task
 * whose details open, TransferItem.key). The page
 * reads it once when it mounts and clears it.
 */
export const transferFocus = reactive({
  source: "" as "" | "cloud" | "upload" | "download",
  filter: "" as "" | TransferFilter,
  key: "",
  /** All Accounts when opened for every account's tasks (the menu bar's Open Transfer Center). */
  scope: "" as "" | "current" | "all",
});

export function openTransfers(
  source: "" | "cloud" | "upload" | "download" = "",
  filter: "" | TransferFilter = "",
  key = "",
  scope: "" | "current" | "all" = "",
) {
  if (!leaveSavedHistory(() => openTransfers(source, filter, key, scope))) return;
  transferFocus.source = source;
  transferFocus.filter = filter;
  transferFocus.key = key;
  transferFocus.scope = scope;
  ui.route = "transfers";
}

// Wakes can arrive before bootstrap or while another destination is being
// handled. A new document always pulls once, even if it missed every event.
const menuBlocked = computed(() => appLocked.value || !!accounts.switching || !!accounts.dialog || !!savedHistory.dialog);
let menuPageReady = false;
let menuPull: { again: boolean } | undefined;

function withdrawMenuOpen(id: number) {
  const question = accounts.dialog;
  if (question?.kind === "leave" && question.delivery === id) question.resolve(false);
  if (savedHistory.dialog?.delivery === id) closeSavedHistoryDialog();
}

async function drainMenuOpens() {
  if (!menuPageReady || !workspaceRendered.value || menuBlocked.value) return;
  if (menuPull) { menuPull.again = true; return; }
  const pull = { again: false };
  menuPull = pull;
  try {
    while (menuPageReady && !menuBlocked.value) {
      pull.again = false;
      const open = await MenuBarService.NextOpen(mainPage);
      if (!open) {
        if (pull.again) continue;
        break;
      }
      if (!menuPageReady || menuBlocked.value) break;
      if (open.viewer) {
        await restoreViewer(open.viewer, open.id);
      } else {
        const accepted = await openFromMenuBar(open);
        if (accepted === undefined) break;
        await nextTick();
        await MenuBarService.FinishOpen(open.id, accepted);
      }
    }
  } catch (err) {
    // A closing/reloading page cannot acknowledge a replacement delivery.
    console.warn("menubar: navigation", err);
  } finally {
    menuPull = undefined;
    if (pull.again) void drainMenuOpens();
  }
}

/**
 * openFromMenuBar does what the menu bar panel asked once Go has brought the
 * window back (Menu Bar Resident): Open File is the file page where it was
 * left, Open Transfer Center every account's tasks with the panel's one open, Cloud Add the
 * usual sheet into the folder on screen of the account on screen, View Organization Suggestions
 * the assistant's plan for the arrival. Every return of the window passes
 * here, the Dock's too ("app").
 */
async function openFromMenuBar(open: MenuBarOpen): Promise<boolean | undefined> {
  // A window closed in full screen left it on the way out; the layout follows.
  if (ui.fullscreen) {
    try {
      if (!(await Window.IsFullscreen())) ui.fullscreen = false;
    } catch {
      /* no native window */
    }
  }
  // Undefined defers to the next wake. False consumes only an explicit
  // rejection or an unavailable destination, never a prompt still on screen.
  if (!menuPageReady || menuBlocked.value) return;
  if (open.target === "app") return true;
  if (!drive.status?.accountId) return false;
  if (open.target !== "sync" && open.target !== "settings" && open.target !== "transfers" && !drive.status.configured) return false;
  if (open.target !== "cloudAdd" && !(await waitSavedHistoryLeave(open.id))) return false;
  if (!menuPageReady || menuBlocked.value) return;
  if (ui.route === "player" && open.target !== "player") collapsePlayer();
  switch (open.target) {
    case "sync":
      ui.route = "sync";
      break;
    case "files":
      ui.route = "files";
      break;
    case "cleanup":
      openNav("cleanup");
      break;
    case "player":
      if (player.presentation !== "off" && nowPlaying.value) {
        if (player.presentation === "window") {
          await returnToMain();
          return ui.route === "player";
        }
        expandPlayer();
      } else {
        openNav("history");
      }
      break;
    case "copilot":
      openCopilotDrawer();
      break;
    case "settings":
      openSettings();
      break;
    case "transfers": {
      const source = open.source === "cloud" || open.source === "upload" || open.source === "download" ? open.source : "";
      openTransfers(source, "", open.key, "all");
      break;
    }
    case "cloudAdd":
      ui.cloudAddOpen = true;
      break;
    case "assistant": {
      if (!open.key) {
        openAssistantPage();
        break;
      }
      // The event names only the arrival; the panel's state says whose it is
      // (it may be another account's: the panel counts every account's).
      const state = await MenuBarService.State().catch(() => null);
      if (!menuPageReady || menuBlocked.value) return;
      const item = state?.inboxItem;
      return openArrivalById(item && item.id === open.key ? item.account : currentId.value, open.key, open);
    }
    default:
      return false;
  }
  return true;
}

/** One account's cloud tasks, or an empty list never read. */
export function cloudOf(account: string): CloudTasks {
  return transfers.cloud[account] ?? { tasks: [], incomplete: [], historyLoaded: false, readers: 0, loading: false, loaded: 0, updatedAt: "" };
}

function cloudEntry(account: string): CloudTasks {
  transfers.cloud[account] ??= cloudOf(account);
  return transfers.cloud[account];
}

/** The cloud tasks of the account on screen. */
export const currentTasks = computed(() => cloudOf(currentId.value).tasks);
export const currentIncompleteTasks = computed(() => cloudOf(currentId.value).incomplete);
/** The local uploads of the account on screen. */
export const currentUploads = computed(() => drive.uploads.filter((t) => t.account === currentId.value));
/** The downloads to this computer of the account on screen. */
export const currentDownloads = computed(() => drive.downloads.filter((t) => t.account === currentId.value));

// Transfer Center and link cards need completed rows. Share their walk and
// refresh history on changes only for as long as somebody is reading it.
export function useTaskHistory(scope: () => "current" | "all" | "") {
  const held = new Map<string, CloudTasks>();
  watch([scope, currentId, () => accounts.list], ([target, current, owners]) => {
    // Keep unchanged subscriptions across account metadata and scope changes.
    for (const [id, list] of held) {
      if (target && (target === "all" || id === current) && transfers.cloud[id] === list && !accountById(id)?.needsPassword) continue;
      list.readers--;
      held.delete(id);
    }
    if (!target || !current) return;
    for (const { id, needsPassword } of owners) {
      if (needsPassword || (target === "current" && id !== current) || held.has(id) || removedAccounts.has(id)) continue;
      const list = cloudEntry(id);
      held.set(id, list);
      if (list.readers++ === 0 || !list.historyLoaded) void loadTasks(false, id);
    }
  }, { immediate: true });
  onBeforeUnmount(() => { for (const list of held.values()) list.readers--; });
}

// A full walk can overtake an overview request. Key the read by the actual
// list, not the account ID: removing and re-adding an account gets a new list.
interface TaskRead { history: boolean; stale: boolean; done: Promise<void> }
const taskReads = new WeakMap<CloudTasks, TaskRead>();
const polls = new Map<string, number>();

function stopCloudReads(account: string, remove: boolean) {
  window.clearTimeout(polls.get(account));
  polls.delete(account);
  const list = transfers.cloud[account];
  if (!list) return;
  taskReads.delete(list);
  if (remove) delete transfers.cloud[account];
  else list.loading = false;
}

export function loadIncompleteTasks(account = currentId.value): Promise<void> {
  return readTasks(account, false, false);
}

/** An explicit history read, including completed rows. */
export function loadTasks(changed = false, account = currentId.value): Promise<void> {
  return readTasks(account, true, changed);
}

function refreshChangedTasks(account: string) {
  return readTasks(account, !!transfers.cloud[account]?.readers, true);
}

function readTasks(account: string, history: boolean, changed: boolean): Promise<void> {
  if (!account || removedAccounts.has(account) || accountById(account)?.needsPassword) return Promise.resolve();
  const list = cloudEntry(account);
  const running = taskReads.get(list);
  if (running && (running.history || !history)) {
    // A mutation invalidates every page of the pass in progress.
    running.stale ||= changed;
    return running.done;
  }
  const read = { history, stale: false, done: Promise.resolve() };
  taskReads.set(list, read);
  window.clearTimeout(polls.get(account));
  polls.delete(account);
  read.done = (async () => {
    let expiresIn = 0;
    const before = list.incomplete;
    try {
      do {
        read.stale = false;
        if (history) {
          expiresIn = await walkTasks(account, list, read);
        } else {
          const page = await readCloudPage(account, list, read);
          if (taskReads.get(list) !== read || transfers.cloud[account] !== list) return;
          if (page && !read.stale) {
            const incomplete = page.tasks ?? [];
            // An overview refreshed while the history is visible must not hide
            // a just-completed row. Only the history can supply its final data.
            if (list.readers && list.incomplete.some(taskMoving)) {
              const ids = new Set(incomplete.map(task => task.id));
              if (list.incomplete.some(task => taskMoving(task) && !ids.has(task.id))) return loadTasks(false, account);
            }
            publishIncomplete(list, incomplete);
            expiresIn = page.expiresIn;
          }
        }
      } while (read.stale && taskReads.get(list) === read && transfers.cloud[account] === list);
    } finally {
      if (taskReads.get(list) === read && transfers.cloud[account] === list) {
        taskReads.delete(list);
        // A foreground read can replace a pending poll just as a task finishes.
        if (!changed && before !== list.incomplete && before.some(taskMoving)) {
          const moving = new Set<string>();
          for (const task of list.incomplete) if (taskMoving(task)) moving.add(task.id);
          if (before.some(task => taskMoving(task) && !moving.has(task.id))) void DriveService.RequestSync(account).catch(() => undefined);
        }
        schedulePoll(account, expiresIn);
      }
    }
  })();
  return read.done;
}

function readCloudPage(account: string, list: CloudTasks, read: TaskRead, token?: string) {
  const request = token === undefined ? DriveService.IncompleteTasks(account) : DriveService.Tasks(account, token);
  if (account !== currentId.value) return request.catch(() => undefined);
  const screen = accountKey();
  return run(t("传输列表"), () => request.catch((error: unknown) => {
    // A superseded request must not put its error on a different screen.
    if (screen === accountKey() && taskReads.get(list) === read && !read.stale) throw error;
    return undefined;
  }));
}

// Keep cached completed rows on account reactivation, except any the server
// now reports as incomplete (e.g. a saved file was deleted).
function publishIncomplete(list: CloudTasks, incomplete: TaskSummary[]) {
  let rows = incomplete;
  if (list.tasks.length > list.incomplete.length) {
    const ids = new Set(incomplete.map((task) => task.id));
    rows = incomplete.slice();
    for (const task of list.tasks) if (task.phase === "PHASE_TYPE_COMPLETE" && !ids.has(task.id)) rows.push(task);
  }
  list.incomplete = markRaw(incomplete);
  list.tasks = markRaw(rows);
  list.updatedAt = new Date().toISOString();
}

function publishTasks(list: CloudTasks, rows: TaskSummary[]) {
  list.tasks = markRaw(rows);
  list.incomplete = markRaw(rows.filter((task) => task.phase !== "PHASE_TYPE_COMPLETE"));
}

/** First history walk shows pages progressively; refreshes swap in a whole list. */
async function walkTasks(account: string, list: CloudTasks, read: TaskRead): Promise<number> {
  const progressive = !list.historyLoaded;
  // Changes on the server can shift an item across a page boundary.
  const all = new Map<string, TaskSummary>();
  const previous = list.incomplete;
  let published = 0;
  // Preserve overview rows, including a selected failure from a later page.
  function publishPartial() {
    const rows = [...all.values()];
    for (const task of previous) if (!all.has(task.id)) rows.push(task);
    publishTasks(list, rows);
    published = all.size;
  }
  list.loading = true;
  list.loaded = 0;
  try {
    let token = "";
    let expiresIn = 0;
    do {
      const page = await readCloudPage(account, list, read, token);
      if (read.stale || taskReads.get(list) !== read || transfers.cloud[account] !== list) return 0;
      if (!page) {
        if (progressive && all.size > published) publishPartial();
        return 0;
      }
      const rows = page.tasks ?? [];
      expiresIn = page.expiresIn;
      if (!token && !page.nextPageToken) {
        list.loaded = rows.length;
        publishTasks(list, rows);
        break;
      }
      for (const task of rows) all.set(task.id, task);
      list.loaded = all.size;
      token = page.nextPageToken === token ? "" : page.nextPageToken;
      // Doubling bounds total copies and list redraw work to O(n).
      if (progressive && token && all.size >= Math.max(1, published * 2)) publishPartial();
      if (!token) publishTasks(list, [...all.values()]);
    } while (token);
    list.historyLoaded = true;
    list.updatedAt = new Date().toISOString();
    return expiresIn;
  } finally {
    if (taskReads.get(list) === read) list.loading = false;
  }
}

function schedulePoll(account: string, expiresIn: number) {
  window.clearTimeout(polls.get(account));
  polls.delete(account);
  const a = accountById(account);
  if (!a || a.needsPassword || !transfers.cloud[account]?.incomplete.some(taskMoving)) return;
  polls.set(account, window.setTimeout(() => void pollTasks(account), pollDelay(expiresIn)));
}

/** Only poll moving rows. A changed set needs a new snapshot and file sync. */
async function pollTasks(account: string) {
  polls.delete(account);
  const list = transfers.cloud[account];
  const owner = accountById(account);
  if (!list || !owner || owner.needsPassword || taskReads.has(list)) return;
  const before = list.tasks;
  const page = await DriveService.ActiveTasks(account).catch(() => undefined);
  if (transfers.cloud[account] !== list || taskReads.has(list) || list.tasks !== before || polls.has(account) || accountById(account)?.needsPassword) return;
  if (!page) {
    schedulePoll(account, 0);
    return;
  }
  const merged = mergeMoving(before, page.tasks ?? []);
  if (!merged) {
    void refreshChangedTasks(account);
    void DriveService.RequestSync(account).catch(() => undefined);
    return;
  }
  if (before === list.incomplete) list.tasks = list.incomplete = markRaw(merged);
  else publishTasks(list, merged);
  list.updatedAt = new Date().toISOString();
  schedulePoll(account, page.expiresIn);
}

function forgetCloudTasks(account: string, ids: string[]) {
  const list = transfers.cloud[account];
  if (!list) return;
  const gone = new Set(ids);
  publishTasks(list, list.tasks.filter((task) => !gone.has(task.id)));
  const read = taskReads.get(list);
  if (read) read.stale = true;
  else schedulePoll(account, 0);
}

/** loadAllTasks reads the cloud tasks of every signed-in account, for All Accounts. */
export function loadAllTasks(changed = false): Promise<void> {
  return Promise.all(accounts.list.filter((a) => !a.needsPassword).map((a) => loadTasks(changed, a.id))).then(() => undefined);
}

const OFFLINE_LINK_TASKS_KEY = "pkp.offlineLinkTasks";
const OFFLINE_LINK_TASKS_LIMIT = 200;

function loadOfflineLinkTasks(): Record<string, OfflineLinkRecord> {
  try {
    const raw = localStorage.getItem(OFFLINE_LINK_TASKS_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out: Record<string, OfflineLinkRecord> = {};
    for (const [k, v] of Object.entries(parsed)) {
      if (!v || typeof v !== "object") continue;
      const rec = v as Partial<OfflineLinkRecord>;
      if (typeof rec.account !== "string" || typeof rec.key !== "string" || typeof rec.at !== "number") continue;
      out[k] = {
        account: rec.account,
        key: rec.key,
        taskId: typeof rec.taskId === "string" ? rec.taskId : "",
        ok: !!rec.ok,
        error: typeof rec.error === "string" ? rec.error : "",
        at: rec.at,
      };
    }
    return out;
  } catch {
    return {};
  }
}

const offlineLinkTasks = reactive<Record<string, OfflineLinkRecord>>(loadOfflineLinkTasks());

function saveOfflineLinkTasks(): boolean {
  const entries = Object.entries(offlineLinkTasks);
  if (entries.length > OFFLINE_LINK_TASKS_LIMIT) {
    entries.sort((a, b) => b[1].at - a[1].at);
    for (let i = OFFLINE_LINK_TASKS_LIMIT; i < entries.length; i++) delete offlineLinkTasks[entries[i][0]];
  }
  return entries.length
    ? preferences.setItem(OFFLINE_LINK_TASKS_KEY, JSON.stringify(offlineLinkTasks))
    : preferences.removeItem(OFFLINE_LINK_TASKS_KEY);
}

function recordOfflineLinkResults(account: string, results: readonly OfflineResult[]) {
  if (!account || removedAccounts.has(account) || !results.length) return;
  const now = Date.now();
  let changed = false;
  for (const r of results) {
    if (!r.url) continue;
    const key = linkCanonicalKey(r.url);
    offlineLinkTasks[`${account}\n${key}`] = {
      account,
      key,
      taskId: r.taskId || "",
      ok: !!r.ok,
      error: r.error || "",
      at: now,
    };
    changed = true;
  }
  if (changed) saveOfflineLinkTasks();
}

export function linkCloudStatus(url: string): LinkCloudStatus | null {
  const account = currentId.value;
  if (!account) return null;
  const record = offlineLinkTasks[`${account}\n${linkCanonicalKey(url)}`] ?? null;
  return resolveLinkCloudStatus(url, account, currentTasks.value, record);
}

/** addOffline submits a cloud-add batch to the account on screen. */
export async function addOffline(urls: string[], parentId: string) {
  const account = currentId.value;
  const screen = accountKey();
  const results = await run(t("云添加"), () => DriveService.AddOfflineTasks(account, urls, parentId));
  if (!results || removedAccounts.has(account)) return [];
  recordOfflineLinkResults(account, results);
  void refreshChangedTasks(account);
  if (screen !== accountKey()) return [];
  drive.lastBatch = results;
  const ok = drive.lastBatch.filter((r) => r.ok).length;
  const failed = drive.lastBatch.length - ok;
  notify(
    failed === 0 ? t("已提交 {n} 项", { n: ok }) : t("提交 {n} 项，{failed} 项失败", { n: ok, failed }),
    failed === 0 ? "success" : "error",
  );
  return drive.lastBatch;
}

/**
 * pickTorrent opens a .torrent from this computer and lists what is inside
 * it. The file is read here, not uploaded: Go turns it into the magnet link
 * the drive API takes and hands back the files it names, all of them picked
 * to start with.
 */
export async function pickTorrent(): Promise<void> {
  if (cloudAdd.reading || cloudAdd.submitting) return;
  const stamp = accountKey();
  cloudAdd.reading = true;
  try {
    const path = await Dialogs.OpenFile({
      Title: t("选择种子文件"),
      Message: t("选择一个 .torrent 文件"),
      ButtonText: t("打开"),
      CanChooseFiles: true,
      CanChooseDirectories: false,
      Filters: [{ DisplayName: t("种子文件"), Pattern: "*.torrent" }],
    });
    if (!path || stamp !== accountKey() || !canOpenExternal()) return;
    await loadCloudTorrent(path);
  } finally {
    cloudAdd.reading = false;
  }
}

// false means the page changed while reading: keep an OS request queued.
async function loadCloudTorrent(path: string): Promise<boolean> {
  const stamp = accountKey();
  const meta = await run(t("读取种子"), () => DriveService.ReadTorrent(path));
  if (stamp !== accountKey() || !canOpenExternal()) return false;
  if (meta) {
    cloudAdd.torrent = meta;
    cloudAdd.picked = new Set((meta.files ?? []).map((f) => f.index));
  }
  return true;
}

/** clearTorrent drops the picked torrent and its selection. */
export function clearTorrent(): void {
  cloudAdd.torrent = null;
  cloudAdd.picked.clear();
}

/** pickCloudAddFolder is the Cloud Add sheet's Change: the folder picker, opened at the folder chosen now. */
export function pickCloudAddFolder(): void {
  if (!ui.cloudAddOpen) return;
  relocate.mode = "cloudAdd";
  relocate.account = currentId.value;
  relocate.items = [];
  relocate.working = false;
  void relocateTo(cloudAdd.dest.map((c) => ({ ...c })));
}

/**
 * addTorrent creates one cloud-add task for the picked files of the torrent
 * on screen, in the account on screen. It reports whether the server took
 * it, so the sheet can stay open with its selection on a failure.
 */
export async function addTorrent(parentId: string): Promise<boolean> {
  const torrent = cloudAdd.torrent;
  if (!torrent || !cloudAdd.picked.size) return false;
  const account = currentId.value;
  const screen = accountKey();
  const files = [...cloudAdd.picked].sort((a, b) => a - b);
  const result = await run(t("云添加"), () => DriveService.AddTorrent(account, torrent.path, files, parentId));
  if (!result || removedAccounts.has(account)) return false;
  if (result.ok) void refreshChangedTasks(account);
  if (screen !== accountKey()) return false;
  if (!result.ok) {
    notify(t("云添加：{error}", { error: result.error }), "error");
    return false;
  }
  drive.lastBatch = [result];
  notify(t("已提交「{name}」", { name: result.name || torrent.name }), "success");
  return true;
}

/** removeTask drops a cloud task from its account's list; deleteFiles also discards what it saved. */
export async function removeTask(item: TransferItem, deleteFiles: boolean) {
  const ok = await run(t("删除任务"), async () => {
    await DriveService.RemoveTasks(item.account, [item.id], deleteFiles);
    return true;
  });
  if (!ok) return;
  forgetCloudTasks(item.account, [item.id]);
}

export function uploadActive(t: UploadTask): boolean {
  return t.state === "queued" || t.state === "uploading";
}

export function downloadActive(t: DownloadTask): boolean {
  return t.state === "queued" || t.state === "downloading";
}

const activeCloudCount = computed(() => currentIncompleteTasks.value.reduce((n, task) => n + Number(task.phase !== "PHASE_TYPE_ERROR"), 0));

/** Cloud tasks still running plus local uploads and downloads still in the queue, of the account on screen. */
export const activeTaskCount = computed(
  () =>
    activeCloudCount.value +
    currentUploads.value.reduce((n, task) => n + Number(uploadActive(task)), 0) +
    currentDownloads.value.reduce((n, task) => n + Number(downloadActive(task)), 0),
);

// A visit keeps history while switching tabs. Leaving the page releases
// completed records, including those from an RPC still in flight.
let uploadHistory = false;
let downloadHistory = false;

export function useLocalHistory(source: () => "upload" | "download" | "cloud") {
  const loading = reactive({ upload: false, download: false });
  watch(source, async kind => {
    if (kind === "cloud" || (kind === "upload" ? uploadHistory : downloadHistory)) return;
    loading[kind] = true;
    try {
      if (kind === "upload") await loadUploads();
      else await loadDownloads();
    } finally {
      loading[kind] = false;
    }
  }, { immediate: true });
  onBeforeUnmount(() => {
    if (uploadHistory) drive.uploads = drive.uploads.filter(row => row.state !== "done");
    if (downloadHistory) drive.downloads = drive.downloads.filter(row => row.state !== "done");
    uploadHistory = downloadHistory = false;
  });
  return computed(() => {
    const kind = source();
    return kind !== "cloud" && loading[kind];
  });
}

function refreshLocalQueues() {
  void loadUploads(uploadHistory);
  void loadDownloads(downloadHistory);
}

// The snapshots span accounts. Retain only concurrent changes and merge by
// revision, never by timestamps (two transitions can share a second).
function mergeLocalRows<T extends UploadTask | DownloadTask>(rows: T[], changes: Map<string, T | null>, floor: number, discardDone: boolean) {
  if (!changes.size && !removedAccounts.size && !discardDone) return rows;
  let n = 0;
  for (const row of rows) {
    if (removedAccounts.has(row.account)) continue;
    const key = transferKey(row);
    const event = changes.get(key);
    changes.delete(key);
    if (event === null) {
      // A removed upload can reappear if its remote cleanup failed.
      if (!("cleanupPending" in row && row.cleanupPending) || (row.revision ?? 0) <= removedUploads.get(key)!) continue;
      removedUploads.delete(key);
    }
    const latest = event && (event.revision ?? 0) > (row.revision ?? 0) ? event : row;
    if (!discardDone || latest.state !== "done") rows[n++] = latest;
  }
  rows.length = n;
  for (const event of changes.values()) {
    if (event && !removedAccounts.has(event.account) && (event.revision ?? 0) > floor && (!discardDone || event.state !== "done")) rows.push(event);
  }
  return rows;
}

/* ---------------- uploads ---------------- */

let uploadRead: Map<string, UploadTask | null> | undefined;
let uploadFloor = 0;
const removedUploads = new Map<string, number>();

export async function loadUploads(history = true) {
  uploadHistory = history;
  const changes = new Map<string, UploadTask | null>();
  uploadRead = changes;
  const snapshot = await run(t("上传列表"), () => history ? DriveService.UploadSnapshot() : DriveService.IncompleteUploads());
  if (uploadRead !== changes) return;
  uploadRead = undefined;
  if (!snapshot) {
    uploadHistory = false;
    return;
  }
  uploadFloor = snapshot.revision;
  for (const [key, revision] of removedUploads) {
    if (revision <= uploadFloor && changes.get(key) !== null) removedUploads.delete(key);
  }
  drive.uploads = mergeLocalRows(snapshot.tasks ?? [], changes, uploadFloor, history && !uploadHistory);
}

// A worker can report failed cleanup before the remove RPC resolves. Compare
// against the row the user removed, never against a newer failure.
type UploadRemoval = { key: string; revision: number };
function uploadRemoval(item: TransferRef): UploadRemoval {
  const key = transferKey(item);
  const index = positionsFor(drive.uploads).get(key);
  return { key, revision: index === undefined ? uploadFloor : drive.uploads[index].revision ?? uploadFloor };
}

function forgetUploads(items: UploadRemoval[]) {
  if (!items.length) return;
  const rows = drive.uploads;
  const positions = positionsFor(rows);
  for (const { key, revision } of items) {
    const index = positions.get(key);
    const row = index === undefined ? null : rows[index];
    if (row?.cleanupPending && (row.revision ?? 0) > revision) continue;
    removedUploads.set(key, revision);
    uploadRead?.set(key, null);
  }
  drive.uploads = rows.filter((row) => !removedUploads.has(transferKey(row)));
}

// Finder drops are queued by the backend and only show up here through
// events, so the toast lives on arrival: one per burst, not one per file.
let newUploads = 0;
let newUploadsTimer = 0;
// Accounts removed in this run: an upload event of theirs still in flight
// must not bring a row back.
const removedAccounts = new Set<string>();

// Bulk cancellation sends one event per row. Index the list once, rebuilding
// only on replacement (refresh, account removal or record removal).
const transferPositions = new WeakMap<TransferRef[], Map<string, number>>();
function positionsFor(rows: TransferRef[]) {
  const saved = transferPositions.get(rows);
  if (saved) return saved;
  const index = new Map<string, number>();
  rows.forEach((row, i) => index.set(transferKey(row), i));
  transferPositions.set(rows, index);
  return index;
}

// Keep the row's identity on progress ticks. Account filters and badge
// counts only depend on membership/state, not bytes, speed or revision.
function updateTransfer<T extends UploadTask | DownloadTask>(rows: T[], i: number, task: T) {
  const row = rows[i];
  if (row.state !== task.state || ("cleanupPending" in row && !("cleanupPending" in task))) rows[i] = task;
  else Object.assign(row, task);
}

function applyUpload(task: UploadTask, initial = false) {
  if (removedAccounts.has(task.account)) return;
  const rows = drive.uploads;
  const positions = positionsFor(rows);
  const key = transferKey(task);
  const i = positions.get(key);
  // A removal may later report failed cleanup, but never an old progress tick.
  if (task.revision && task.revision <= Math.max(uploadFloor, i === undefined ? 0 : rows[i].revision ?? 0)) return;
  if (initial && i !== undefined) return;
  if (removedUploads.has(key)) {
    if (!task.cleanupPending || (task.revision && task.revision <= removedUploads.get(key)!)) return;
    removedUploads.delete(key);
  }
  uploadRead?.set(key, task);
  if (task.state === "done" && (i === undefined || rows[i].state !== "done") && task.account === currentId.value) {
    refreshQuotaSoon();
    // publishUpload already requests sync; read indexed rows only after it lands.
    if (indexReady.value) refreshPending = true;
    else void reload(false);
  }
  if (i !== undefined) {
    updateTransfer(rows, i, task);
    return;
  }
  positions.set(key, rows.length);
  rows.push(task);
  if (task.cleanupPending) return;
  newUploads += 1;
  window.clearTimeout(newUploadsTimer);
  newUploadsTimer = window.setTimeout(() => {
    notify(t("已加入 {n} 个上传", { n: newUploads }), "success");
    newUploads = 0;
  }, 300);
}

const uploadPickers = {
  files: { get Title() { return t("选择要上传的文件"); }, CanChooseFiles: true, CanChooseDirectories: false },
  folders: { get Title() { return t("选择要上传的文件夹"); }, CanChooseFiles: false, CanChooseDirectories: true },
  either: { get Title() { return t("选择要上传的文件或文件夹"); }, CanChooseFiles: true, CanChooseDirectories: true },
};

/**
 * pickAndUpload asks for files, folders or either and queues them for the
 * folder on screen when the picker opened, in the account it belongs to.
 */
export async function pickAndUpload(what: keyof typeof uploadPickers) {
  const account = currentId.value;
  const parentId = currentFolderId.value;
  const paths = await Dialogs.OpenFile({
    ...uploadPickers[what],
    Message: t("上传到「{name}」", { name: currentFolderName.value }),
    ButtonText: t("上传"),
    AllowsMultipleSelection: true,
  });
  if (!paths?.length) return;
  const batch = await run(t("上传"), () => DriveService.UploadFiles(account, paths, parentId));
  if (!batch) return;
  const added = batch.tasks ?? [];
  for (const task of added) applyUpload(task, true);
  if (added.length && account === currentId.value) ui.route = "transfers";
  if (batch.failed?.length) notify(failedText(t("已提交 {n} 项", { n: added.length }), batch.failed.map((failure) => t("{name}（{reason}）", { name: failure.name, reason: reasonOf(failure.error) }))), "error");
}

/**
 * createFolder makes a folder in the current folder and shows it there,
 * selected. The sheet that asked for the name closes once the server took
 * it; on a failure it stays open with the name, under the error notice.
 */
export async function createFolder(name: string) {
  const parentId = currentFolderId.value;
  const entry = await run(t("新建文件夹"), () => DriveService.CreateFolder(currentId.value, parentId, name));
  if (!entry) return;
  ui.newFolderOpen = false;
  notify(t("已新建文件夹「{name}」", { name: entry.name }), "success");
  // Already looking at the folder: refresh in place. Anywhere else (another
  // page, Starred, a search) go to where it was made. Neither is awaited: the
  // sheet's work ends when the server has the folder.
  if (ui.route === "files" && ui.view === "all" && !ui.query.trim() && currentFolderId.value === parentId) {
    void reload(false).then(() => {
      const row = drive.entries.find((e) => e.id === entry.id);
      if (row) select(row);
    });
  } else {
    void openFolderAt(parentId, entry.id);
  }
}

/** The (account, id) pair that names one upload or download. */
type TransferRef = Pick<TransferItem, "account" | "id">;

export async function cancelUpload(item: TransferRef) {
  await run(t("取消上传"), () => DriveService.CancelUpload(item.account, item.id));
}

export async function retryUpload(item: TransferRef) {
  await run(t("重试上传"), () => DriveService.RetryUpload(item.account, item.id));
}

export async function removeUpload(item: TransferRef) {
  const removal = uploadRemoval(item);
  const ok = await run(t("移除上传"), async () => {
    await DriveService.RemoveUpload(item.account, item.id);
    return true;
  });
  if (ok) forgetUploads([removal]);
}

/* ---------------- downloads ---------------- */

let downloadRead: Map<string, DownloadTask | null> | undefined;
let downloadFloor = 0;
const removedDownloads = new Set<string>();

export async function loadDownloads(history = true) {
  downloadHistory = history;
  const changes = new Map<string, DownloadTask | null>();
  downloadRead = changes;
  const snapshot = await run(t("下载列表"), () => history ? DriveService.DownloadSnapshot() : DriveService.IncompleteDownloads());
  if (downloadRead !== changes) return;
  downloadRead = undefined;
  if (!snapshot) {
    downloadHistory = false;
    return;
  }
  downloadFloor = snapshot.revision;
  for (const key of removedDownloads) if (changes.get(key) !== null) removedDownloads.delete(key);
  drive.downloads = mergeLocalRows(snapshot.tasks ?? [], changes, downloadFloor, history && !downloadHistory);
}

function forgetDownloads(items: TransferRef[]) {
  if (!items.length) return;
  for (const item of items) {
    const key = transferKey(item);
    removedDownloads.add(key);
    downloadRead?.set(key, null);
  }
  drive.downloads = drive.downloads.filter(row => !removedDownloads.has(transferKey(row)));
}

// Downloads arrive through events as well as DownloadFiles' answer, so the
// toast lives on arrival: one per burst, not one per file.
let newDownloads = 0;
let newDownloadsTimer = 0;

function applyDownload(task: DownloadTask, announce = true) {
  if (removedAccounts.has(task.account)) return;
  const rows = drive.downloads;
  const positions = positionsFor(rows);
  const key = transferKey(task);
  const i = positions.get(key);
  if (removedDownloads.has(key) || (task.revision && task.revision <= Math.max(downloadFloor, i === undefined ? 0 : rows[i].revision ?? 0))) return;
  downloadRead?.set(key, task);
  if (i !== undefined) {
    updateTransfer(rows, i, task);
    return;
  }
  positions.set(key, rows.length);
  rows.push(task);
  if (!announce) return;
  newDownloads += 1;
  window.clearTimeout(newDownloadsTimer);
  newDownloadsTimer = window.setTimeout(() => {
    notify(t("已加入 {n} 个下载", { n: newDownloads }), "success");
    newDownloads = 0;
  }, 300);
}

/**
 * downloadEntries saves entries of the account on screen into the download
 * folder; a folder comes whole, read on the Go side first. The page stays
 * where it is: the toast and the nav badge say what happened.
 */
export async function downloadEntries(entries: Entry[], account = currentId.value): Promise<FileTask | undefined> {
  if (!entries.length || !account) return;
  const snapshot = entries.map((entry) => ({ ...entry }));
  const submission = enqueueFileTask({
    account, accountName: accountName(account), action: "download", label: t("加入下载队列"), lane: "downloads",
    items: snapshot, errorText,
    retry: (failed) => { void downloadEntries(snapshot.filter((entry) => failed.includes(entry.id)), account); },
    run: async (task) => {
      for (const entry of snapshot) {
        if (task.stopping) break;
        task.phase = "submitting";
        const report = await DriveService.QueueDownloads(account, [downloadItem(entry)]);
        for (const added of report.tasks ?? []) applyDownload(added, false);
        settleFileTask(task, (report.items ?? []).map((item) => ({ id: item.id, state: fileResultState(item.state), error: item.error ? errorText(item.error) : "" })));
      }
    },
  });
  if (submission.created) void submission.finished.then(fileTaskNotice);
  return submission.finished;
}

const downloadItem = (e: PlayerTrack) => ({ id: e.id, name: e.name, size: e.size, folder: e.folder, parentId: e.parentId });

/**
 * downloadPlaying saves the video playing into the download folder, queued
 * under the account it plays from, which need not be the one on screen.
 * Failures throw: the player says so on its stage, as neither the immersive
 * player nor the separate window shows StatusPill.
 */
export async function downloadPlaying(): Promise<string> {
  const entry = nowPlaying.value;
  if (!entry) return "";
  const owner = entry.account || playingOwner.value?.id;
  if (!owner) throw new Error(t("需要重新登录"));
  const added = await DriveService.DownloadFiles(owner, [downloadItem(entry)]);
  for (const task of added ?? []) applyDownload(task);
  return entry.name;
}

export async function pauseDownload(item: TransferRef) {
  await run(t("暂停下载"), () => DriveService.PauseDownload(item.account, item.id));
}

export async function resumeDownload(item: TransferRef) {
  await run(t("继续下载"), () => DriveService.ResumeDownload(item.account, item.id));
}

export async function restartDownload(item: TransferRef) {
  await run(t("重新下载"), () => DriveService.RestartDownload(item.account, item.id));
}

export async function cancelDownload(item: TransferRef) {
  await run(t("取消下载"), () => DriveService.CancelDownload(item.account, item.id));
}

export async function openDownload(item: TransferRef) {
  await run(t("打开文件"), () => DriveService.OpenDownload(item.account, item.id));
}

export async function revealDownload(item: TransferRef) {
  await run(t("打开所在文件夹"), () => DriveService.RevealDownload(item.account, item.id));
}

export async function removeDownload(item: TransferRef) {
  const ok = await run(t("移除下载"), async () => {
    await DriveService.RemoveDownload(item.account, item.id);
    return true;
  });
  if (!ok) return;
  forgetDownloads([item]);
}

/** pauseDownloads stops picked downloads; what they have on disk stays for Resume. */
export async function pauseDownloads(items: TransferItem[]) {
  await eachTransfer(items, (n) => t("已暂停 {n} 个下载", { n }), (item) => DriveService.PauseDownload(item.account, item.id));
}

/** resumeDownloads continues picked downloads that kept bytes on disk and restarts the rest. */
export async function resumeDownloads(items: TransferItem[]) {
  const label = retryLabel(items);
  // retryLabel's words are data (transfers.ts). i18n-ignore
  const kept = label === "继续" ? "all" : label === "重试" ? "none" : "some";
  await eachTransfer(
    items,
    (n) => (kept === "all" ? t("已继续 {n} 个下载", { n }) : kept === "none" ? t("已重试 {n} 个下载", { n }) : t("已继续或重试 {n} 个下载", { n })),
    (item) => DriveService.ResumeDownload(item.account, item.id),
  );
}

/** cancelDownloads stops picked downloads for good and deletes what they had on disk. */
export async function cancelDownloads(items: TransferItem[]) {
  await eachTransfer(items, (n) => t("已取消 {n} 个下载", { n }), (item) => DriveService.CancelDownload(item.account, item.id));
}

/** removeDownloads drops picked records; finished files stay where they are. */
export async function removeDownloads(items: TransferItem[]) {
  const gone = await eachTransfer(items, (n) => t("已移除 {n} 条记录", { n }), (item) => DriveService.RemoveDownload(item.account, item.id));
  forgetDownloads(gone);
}

/* ---------------- batch actions on the transfer list ---------------- */

/**
 * reasonOf shortens a backend error to what fits in a list of failures. Go
 * wraps errors as "op path: cause"; the item is already named, so the cause
 * is the part worth showing.
 */
function reasonOf(err: unknown): string {
  const text = err instanceof Error ? err.message : String(err);
  const cause = text.slice(text.lastIndexOf(": ") + 1).trim() || text;
  return cause.length > 48 ? `${cause.slice(0, 47)}…` : cause;
}

/** failedText adds which items of a batch did not go through, and why, to what did. */
function failedText(done: string, failed: string[]): string {
  const shown = failed.slice(0, 2).join(t("、"));
  const names = failed.length > 2 ? t("{names} 等 {n} 项", { names: shown, n: failed.length }) : shown;
  return t("{done}，{n} 项没有成功：{names}", { done, n: failed.length, names });
}

/**
 * eachTransfer makes one queue call per picked upload or download, each
 * through its own account, and reports item by item: how many went through,
 * and which did not and why — a batch never claims a success it did not
 * have. It returns the items that went through.
 */
async function eachTransfer(items: TransferItem[], said: (n: number) => string, call: (item: TransferItem) => Promise<unknown>) {
  const results = await Promise.allSettled(items.map((item) => call(item)));
  const done: TransferItem[] = [];
  const failed: string[] = [];
  results.forEach((result, i) => {
    if (result.status === "fulfilled") done.push(items[i]);
    else failed.push(t("{name}（{reason}）", { name: items[i].name, reason: reasonOf(result.reason) }));
  });
  reportTransfers(said(done.length), failed);
  return done;
}

function reportTransfers(done: string, failed: string[]) {
  if (failed.length) notify(failedText(done, failed), "error");
  else notify(done, "success");
}

// One durable stop per account. Don't start another account's cleanups until
// this queue has released its workers, even for an All Accounts selection.
async function stopUploads(items: TransferItem[], remove: boolean) {
  const groups = new Map<string, TransferItem[]>();
  for (const item of items) {
    const group = groups.get(item.account);
    if (group) group.push(item);
    else groups.set(item.account, [item]);
  }
  const failed: string[] = [];
  const gone: UploadRemoval[] = [];
  for (const [account, group] of groups) {
    const removals = remove ? group.map(uploadRemoval) : null;
    let messages: string[] | null = null;
    let failure: string | undefined;
    try {
      messages = await DriveService.StopUploads(account, group.map((item) => item.id), remove);
    } catch (err) {
      failure = errorText(err);
    }
    group.forEach((item, i) => {
      const error = failure ?? messages?.[i] ?? t("服务未返回操作结果，请重新查询实际状态");
      if (error) failed.push(t("{name}（{reason}）", { name: item.name, reason: reasonOf(error) }));
      else if (removals) gone.push(removals[i]);
    });
  }
  forgetUploads(gone);
  const n = items.length - failed.length;
  reportTransfers(remove ? t("已移除 {n} 条记录", { n }) : t("已取消 {n} 个上传", { n }), failed);
}

/** cancelUploads stops picked uploads without discarding completed files. */
export function cancelUploads(items: TransferItem[]) {
  return stopUploads(items, false);
}

/** retryUploads continues picked uploads that kept their progress and restarts the rest. */
export async function retryUploads(items: TransferItem[]) {
  const label = retryLabel(items);
  // retryLabel's words are data (transfers.ts). i18n-ignore
  const kept = label === "继续" ? "all" : label === "重试" ? "none" : "some";
  await eachTransfer(
    items,
    (n) => (kept === "all" ? t("已继续 {n} 个上传", { n }) : kept === "none" ? t("已重试 {n} 个上传", { n }) : t("已继续或重试 {n} 个上传", { n })),
    (item) => DriveService.RetryUpload(item.account, item.id),
  );
}

/** Leave records with unconfirmed cleanup in the list. */
export function removeUploads(items: TransferItem[]) {
  return stopUploads(items, true);
}

/**
 * removeTasks drops picked cloud tasks; deleteFiles also discards what they
 * saved. A long selection goes in chunks of 100, and one that fails leaves
 * the earlier chunks done, so the list is read again rather than guessed.
 */
export async function removeTasks(items: TransferItem[], deleteFiles: boolean) {
  // One call per account: a task is removed through the account it belongs to.
  const byAccount = new Map<string, string[]>();
  for (const { account, id } of items) {
    const group = byAccount.get(account);
    if (group) group.push(id);
    else byAccount.set(account, [id]);
  }
  let removed = 0;
  for (const [account, ids] of byAccount) {
    const ok = await run(deleteFiles ? t("删除任务和文件") : t("移除记录"), async () => {
      await DriveService.RemoveTasks(account, ids, deleteFiles);
      return true;
    });
    if (!ok) {
      void refreshChangedTasks(account);
      return;
    }
    forgetCloudTasks(account, ids);
    removed += ids.length;
  }
  notify(deleteFiles ? t("已删除 {n} 个任务及本地文件", { n: removed }) : t("已移除 {n} 条记录 · 云盘文件不受影响", { n: removed }), "success");
}

// Opens folderId on the file page with a full breadcrumb, then selects
// selectId and scrolls to it, reading on through the folder's pages until
// it turns up (a few thousand rows at most); past that, the folder alone
// shows.
async function openFolderAt(folderId: string, selectId: string): Promise<boolean> {
  if (!leaveSavedHistory(() => void openFolderAt(folderId, selectId))) return false;
  const account = currentId.value;
  const switchVersion = switchSerial;
  const trail = await run(t("打开所在文件夹"), () => DriveService.FolderTrail(folderId));
  if (!trail || account !== currentId.value || switchVersion !== switchSerial || accounts.switching) return false;
  if (ui.scope !== "folder" && ui.route === "files" && ui.view === "all") scopeAnchors[ui.scope] = filesPlace.save();
  restoring = true;
  clearTimeout(queryTimer);
  ui.view = "all";
  ui.scope = "folder";
  ui.route = "files";
  ui.workspace = "files";
  ui.query = "";
  drive.trail = trail.map((c) => ({ id: c.id, name: c.name }));
  clearSelection();
  void nextTick(() => (restoring = false));
  if (!(await reload(true))) return false;
  const serial = listSerial;
  const find = () => (selectId ? drive.entries.find((e) => e.id === selectId) : undefined);
  let entry = find();
  for (let pages = 0; selectId && !entry && hasMore.value && pages < 25 && serial === listSerial; pages++) {
    await loadMore();
    entry = find();
  }
  if (serial !== listSerial || account !== currentId.value || accounts.switching) return false;
  if (entry) {
    select(entry);
    filesPlace.reveal(entry.id);
  }
  if (entry || (!selectId && drive.entries.length) || drive.live || !indexReady.value) return true;
  // The index catches up with the drive one pass at a time (every 2 min):
  // what a cloud task has just saved is on the server and not in the index
  // yet, so its folder reads empty. Pull the changes in now, as Refresh does.
  pendingPick = { folder: folderId, id: selectId };
  refreshPending = true;
  let synced = true;
  await DriveService.RequestSync("").catch(() => {
    refreshPending = false;
    synced = false;
  });
  // A failed sync means the pick was never made: say so instead of
  // reporting the file opened.
  return synced && account === currentId.value && switchVersion === switchSerial && !accounts.switching;
}

/**
 * showAccount puts a transfer's account on screen before the drive is
 * opened for it: View in Cloud Drive of another account's task switches explicitly;
 * merely reading its details never does.
 */
async function showAccount(account: string): Promise<boolean> {
  return !account || account === currentId.value || (await switchAccount(account));
}

/** Opens a cloud directory only after its owning account is on screen. */
export async function openCloudFolder(account: string, folderId: string) {
  if (!(await showAccount(account)) || currentId.value !== account || !drive.status?.configured || accounts.switching) return;
  await openFolderAt(folderId, "");
}

/**
 * revealFile opens the folder a transferred file is in now and selects it.
 * The folder is read from the file rather than remembered from the
 * transfer, so a file moved since still opens in the right place.
 */
export async function revealFile(item: Pick<TransferItem, "account" | "fileId">) {
  if (!(await showAccount(item.account)) || currentId.value !== item.account || accounts.switching) return;
  const detail = await run(t("打开所在文件夹"), () => DriveService.FileDetail(item.fileId));
  if (!detail || currentId.value !== item.account || accounts.switching) return;
  await openFolderAt(detail.parentId, item.fileId);
}

/**
 * locateEntry is Locate in Containing Folder of a whole-drive or search row:
 * the page goes to Current Directory at the entry's direct parent, with it picked.
 */
export async function locateEntry(entry: Entry) {
  await openFolderAt(entry.parentId, entry.id);
}

/** How an entry was routed: opened, declined by the user, or nothing opened. */
export type OpenOutcome = "opened" | "cancelled" | "failed";

/** Route a checked entry without another account-relative metadata lookup. */
async function viewEntry(detail: Entry): Promise<OpenOutcome> {
  if (detail.folder) return (await openFolderAt(detail.id, "")) ? "opened" : "failed";
  if (detail.playable) return play(detail, [detail]);
  if (detail.preview) return (await openViewer(detail, [detail])) ? "opened" : "failed";
  return (await openFolderAt(detail.parentId, detail.id)) ? "opened" : "failed";
}

/** viewFile plays, previews or opens what a transfer produced; anything else is shown in its folder. */
export async function viewFile(item: Pick<TransferItem, "account" | "fileId">) {
  if (!(await showAccount(item.account))) return;
  const detail = await run(t("查看"), () => DriveService.FileDetail(item.fileId));
  if (!detail) return;
  await viewEntry(detail);
}

/* ---------------- playback ---------------- */

// eofHandled stops the auto-advance from firing repeatedly: mpv keeps
// reporting eof until the next file is loaded. It is cleared only by a state
// that says eof=false. Clearing it when a play starts looked harmless, but
// the link lookup takes a moment, any state tick in that window still says
// eof=true, and the advance fired a second time — skipping a file.
let eofHandled = false;

// Events and State() replies can overtake one another during a window handoff.
// A progress sample is complete for the clock, never for the track or its owner.
function listenForPlayback() {
  let pending: PlayerProgress | undefined;
  let reading: Promise<void> | undefined;

  function progress(sample: PlayerProgress) {
    const state = player.state;
    if (sample.sequence <= state.sequence) return;
    if (sample.base > state.sequence) {
      if (!pending || pending.sequence < sample.sequence) pending = sample;
      void snapshot().catch(err => console.warn("player: state sync", err));
      return;
    }
    // Do not invalidate all the views that read paused, quality or subtitles.
    state.position = sample.position;
    state.cacheSeconds = sample.cacheSeconds;
    state.cacheSpeed = sample.cacheSpeed;
    state.bufferPercent = sample.bufferPercent;
    state.sequence = sample.sequence;
  }

  function accept(state: PlayerState) {
    const notice = player.resumeNotice;
    if (state.sequence < player.state.sequence || state.playId < player.state.playId || (notice && state.playId < notice.id)) return;
    if (notice && (state.error || state.playId > notice.id)) player.resumeNotice = null;
    player.state = state;
    if (pending && pending.base <= state.sequence) {
      const sample = pending;
      pending = undefined;
      progress(sample);
    }
    if (!inPlayerWindow) {
      const ended = state.eof && !eofHandled;
      eofHandled = state.eof;
      if (ended) {
        refreshLibraryHistory(player.owner);
        void advanceAfterEnd();
      }
    }
  }

  function snapshot() {
    if (reading) return reading;
    const initial = player.state;
    return reading = PlayerService.State().then(state => {
      // A live state can beat the initial RPC even within the same play.
      if (player.state === initial || state.sequence > player.state.sequence || state.playId > player.state.playId) accept(state);
    }).finally(() => { reading = undefined; });
  }

  Events.On(PlayerStateEvent, ({ data }) => accept(data));
  Events.On(PlayerProgressEvent, ({ data }) => progress(data));
  return snapshot;
}

type ResumeAnswer = "resume" | "start" | "retry" | "cancel";
type ResumePrompt = { id: number; name: string; position: number; error: boolean };
export const resumePromptInPlayer = ref(false);
export const resumePrompt = ref<ResumePrompt | null>(null);
let playRequest = 0;
let promptID = 0;
let promptAnswer: ((answer: ResumeAnswer) => void) | null = null;
type PendingHistory = { record?: RecentPlay | null; cutoff?: string; changed?: boolean };
let playbackTarget: { account: string; id: string; queue: boolean; history?: PendingHistory } | undefined;
let nativePlayback: Promise<void> | null = null;
// Until PLAY commits, a newer request inherits both the popout and its rollback.
let temporaryWindow: { before: "bar" | "off" | "immersive"; external?: number } | undefined;

// Serialize native opens and stops; a dispatched load can still change mpv when superseded.
function trackNativePlayback<T>(operation: Promise<T>): Promise<T> {
  const pending = operation.then(() => undefined, () => undefined);
  nativePlayback = pending;
  void pending.then(() => { if (nativePlayback === pending) nativePlayback = null; });
  return operation;
}

export function answerResumePrompt(answer: ResumeAnswer) {
  const prompt = resumePrompt.value;
  if (!prompt) return;
  if ((prompt.error && answer === "resume" && prompt.position <= 0) || (!prompt.error && answer === "retry")) return;
  if (inPlayerWindow) {
    sendPlayerCommand({ name: `resume:${answer}`, index: 0, promptId: prompt.id });
    return;
  }
  promptAnswer?.(answer);
}

function askResume(entry: Track, position: number, error = false): Promise<ResumeAnswer> {
  promptAnswer?.("cancel");
  // Promise.withResolvers is unavailable on the project's supported WebKit versions.
  return new Promise((resolve) => {
    promptAnswer = (answer) => {
      promptAnswer = null;
      resumePrompt.value = null;
      resolve(answer);
    };
    resumePrompt.value = { id: ++promptID, name: entry.name, position, error };
  });
}

function invalidateHistoryPlayback(fileId?: string) {
  if (playbackTarget?.account === currentId.value && (fileId === undefined || fileId === playbackTarget.id)) beginPlaybackRequest();
}

function beginPlaybackRequest(target?: typeof playbackTarget) {
  player.resumeNotice = null;
  promptAnswer?.("cancel");
  playbackTarget = target;
  const request = ++playRequest;
  if ((!target || target.queue) && temporaryWindow) {
    if (!nativePlayback) void rollbackWindow();
    else void nativePlayback.then(() => {
      if (request === playRequest && temporaryWindow) void rollbackWindow();
    });
  }
  return request;
}

// History work belongs to the file owner, not the foreground profile. Only
// the profile callbacks come and go when switching the browsing account.
type PlaybackRoaming = {
  active?: Promise<boolean>; checked: number;
  sync?: () => Promise<boolean> | undefined;
  flush?: () => Promise<boolean> | undefined;
  historyFailed?: (err: unknown) => Promise<void>;
  timer?: number; due?: number;
};
export const playbackRoaming = new Map<string, PlaybackRoaming>();
export const playbackSyncInterval = 5 * 60_000;

export function takeScheduledHistory(state: PlaybackRoaming) {
  window.clearTimeout(state.timer);
  state.timer = state.due = undefined;
}

function syncOwnerHistory(id: string, state: PlaybackRoaming) {
  if (state.active) return state.active;
  const profile = state.sync?.();
  if (profile) return profile;
  takeScheduledHistory(state);
  const screen = accountKey(), failed = state.historyFailed;
  state.active = DriveService.SyncPlaybackHistory(id).then((result) => {
    if (playbackRoaming.get(id) !== state || appLocked.value) return false;
    refreshRoamedPlays(id, result);
    return screen === accountKey();
  }, async err => {
    if (failed && failed === state.historyFailed && screen === accountKey() && playbackRoaming.get(id) === state) await failed(err);
    return false;
  }).then(ok => {
    if (!ok && playbackRoaming.get(id) === state) scheduleOwnerHistory(id, 60_000);
    return ok;
  }).finally(() => { state.active = undefined; });
  return state.active;
}

export function scheduleOwnerHistory(id: string, delay: number) {
  const existing = playbackRoaming.get(id);
  if (!existing?.sync && !accountById(id)?.roaming) {
    if (existing) takeScheduledHistory(existing);
    return;
  }
  const state: PlaybackRoaming = existing ?? { checked: 0 };
  if (!existing) playbackRoaming.set(id, state);
  const due = Date.now() + delay;
  if (state.timer && !appLocked.value && state.due && state.due <= due) return;
  takeScheduledHistory(state);
  state.due = due;
  // A locked account keeps its pending work without a polling timer.
  state.timer = appLocked.value ? 0 : window.setTimeout(() => {
    if (playbackRoaming.get(id) !== state) return;
    takeScheduledHistory(state);
    if (!state.sync && !accountById(id)?.roaming) return;
    if (appLocked.value || accounts.switching || state.active) scheduleOwnerHistory(id, 2000);
    else void syncOwnerHistory(id, state);
  }, delay);
}

watch([() => player.owner, () => player.state.paused], ([owner, paused], [previous]) => {
  if (inPlayerWindow || inMenuBarWindow || inEdgeDockWindow || inViewerWindow) return;
  if (previous && previous !== owner) scheduleOwnerHistory(previous, 500);
  if (owner && paused) {
    refreshLibraryPosition(owner, nowPlaying.value?.id);
    scheduleOwnerHistory(owner, 500);
  }
});

const playbackSyncBudget = 2500;
function checkPlaybackSync(id: string, request: number, profileOnly = false) {
  const existing = playbackRoaming.get(id);
  if (profileOnly) {
    if (existing?.active) return existing.active;
    const age = Date.now() - (existing?.checked ?? 0);
    if (existing?.checked && age >= 0 && age <= 30_000) return;
    return existing?.sync?.();
  }
  if (!existing?.sync && !accountById(id)?.roaming) return;
  const state: PlaybackRoaming = existing ?? { checked: 0 };
  if (!existing) playbackRoaming.set(id, state);
  if (!state.active) return syncOwnerHistory(id, state);
  // An older exchange may already have listed the cloud files. Wait for its
  // slot, then check once more within the same playback deadline.
  const deadline = performance.now() + playbackSyncBudget;
  return state.active.then(ok => {
    if (!ok || performance.now() >= deadline || request !== playRequest || appLocked.value || playbackRoaming.get(id) !== state ||
        (!state.sync && !accountById(id)?.roaming)) return false;
    return syncOwnerHistory(id, state);
  });
}

type PlaybackStart = { position: number; fallback?: boolean };
const fromStart: PlaybackStart = { position: 0 };

type PlayIntent = "resume" | "start" | "repeat";
async function resolvePlaybackStart(account: string, entry: Track, request: number, intent?: PlayIntent, automatic = false): Promise<PlaybackStart | null> {
  if (intent === "start" || intent === "repeat") return fromStart;
  const resume = intent === "resume";
  let confirmedResume = false;
  for (;;) {
    // A cold shortcut may belong to another drive. Both calls share one wait
    // budget, but only the owner's history can make the position provisional.
    const history = checkPlaybackSync(account, request);
    const profile = entry.shortcut && !workspaceActive.value && currentId.value !== account
      ? checkPlaybackSync(currentId.value, request, true) : undefined;
    let fallback = false;
    if (history || profile) {
      let timer = 0;
      const limit = new Promise<boolean>(resolve => { timer = window.setTimeout(() => resolve(false), playbackSyncBudget); });
      const [confirmed] = await Promise.all([
        history ? Promise.race([history, limit]) : true,
        profile && Promise.race([profile, limit]),
      ]);
      window.clearTimeout(timer);
      if (request !== playRequest) return null;
      fallback = !confirmed;
    }
    const zero = fallback ? { position: 0, fallback } : fromStart;
    if (!confirmedResume && !resume && resumePolicy.value === "start") return zero;
    // A clear arriving during the lookup must be compared with its result,
    // not the time the network request happened to start.
    const lookup: PendingHistory = {};
    if (playbackTarget) playbackTarget.history = lookup;
    let record: RecentPlay | null;
    let failed = false;
    try {
      record = await DriveService.PlaybackPosition(account, entry.id);
    } catch {
      if (request !== playRequest) return null;
      failed = true;
      record = await DriveService.LocalPlaybackPosition(account, entry.id).catch(() => null);
    }
    if (request !== playRequest) return null;
    lookup.record = record;
    if (lookup.cutoff && (!record || clearedPlay(record, lookup.cutoff))) return null;
    if (!confirmedResume && !resume && resumePolicy.value === "start") return zero;
    const position = record?.available && Number.isFinite(record.position) && record.position >= 5 && !playFinished(record.position, record.duration) ? record.position : 0;
    if (failed) {
      if (entry.shortcut) return { position, fallback: true };
      const answer = await askResume(entry, position, true);
      if (answer === "retry") continue;
      if (answer !== "resume" || !position) return answer === "start" ? fromStart : null;
      if (!lookup.changed) return { position, fallback: true };
      const local = await DriveService.LocalPlaybackPosition(account, entry.id).catch(() => null);
      if (request !== playRequest || !local?.available || local.position < 5 || playFinished(local.position, local.duration)) return null;
      return { position: local.position, fallback: true };
    }
    // A fresh device can publish its first progress during link resolution.
    // Unlike a requested restart, inferred zero must not replace that write.
    if (!position) return history ? { position: 0, fallback: true } : zero;
    if (entry.shortcut || resume || confirmedResume || automatic || resumePolicy.value === "auto") return { position, fallback };
    const answer = await askResume(entry, position);
    if (request !== playRequest) return null;
    if (answer !== "resume") return answer === "start" ? fromStart : null;
    if (!lookup.changed && !history && !accountById(account)?.roaming) return { position, fallback };
    // The prompt may have been open for minutes. Re-read without asking a
    // second time; an explicit restart never follows this path.
    confirmedResume = true;
  }
}

/**
 * play starts or reuses the playback session with `entry`. A resume request
 * fetches the latest position, never a cached row's offset. The picture opens on the immersive
 * page unless it is already up there or in the separate window; the page
 * underneath is left exactly as it is — route, folder, filter, scroll,
 * selection — for Collapse and Continue Playing to return to. Only an explicit play changes
 * the queue; previewing or selecting other files never does. Each item keeps
 * its own account; replacing another account's video asks first.
 */
export function play(entry: OwnedEntry, queue?: Entry[], intent?: PlayIntent): Promise<OpenOutcome> {
  return requestPlay(entryAccount(entry), entry.id, (request) => openTrack(entry, request, queue, intent));
}

// Claim the target before any lookup, including FileDetail for a history row.
async function requestPlay<T>(account: string, id: string, open: (request: number) => Promise<T>): Promise<T> {
  resumePromptInPlayer.value = false;
  const request = beginPlaybackRequest({ account, id, queue: false });
  try {
    return await open(request);
  } finally {
    if (request === playRequest && temporaryWindow) await rollbackWindow();
  }
}

async function openTrack(entry: OwnedEntry, request: number, queue?: Entry[], intent?: PlayIntent, external?: number): Promise<OpenOutcome> {
  const account = entryAccount(entry);
  const { shortcut } = entry;
  const screen = currentId.value;
  function unavailable() {
    const owner = accountById(account);
    return request !== playRequest || currentId.value !== screen || accounts.switching || appLocked.value || !owner || owner.needsPassword || (external && externalRetired);
  }
  while (nativePlayback) {
    await nativePlayback;
    if (request !== playRequest) return "cancelled";
  }
  if (player.presentation !== "off" && player.owner && player.owner !== account) {
    const owner = player.owner;
    if (shortcut) raiseMain();
    if (accounts.dialog || !(await ask({ kind: "replace", owner, target: account })) || unavailable()) return "cancelled";
    const saved = await DriveService.SavePlayback().catch(() => null);
    if (saved === null) notify(t("无法保存「{name}」的播放进度", { name: accountName(owner) }), "error");
  }
  if (unavailable()) return "cancelled";
  const audio = entry.category === "audio";
  const detached = !!external || player.presentation === "window" || (shortcut && player.presentation !== "immersive");
  const windowAudio = nowPlaying.value ? nowPlaying.value.category === "audio" : audio;
  if (detached) {
    if (player.presentation !== "window") {
      if (player.presentation === "off") player.returnRoute = ui.route;
      temporaryWindow = { before: player.presentation, external };
      player.presentation = "window";
    }
    // Restore a minimised player before looking up progress.
    const opened = await trackNativePlayback(showPlayerWindow(windowAudio, external));
    if (request !== playRequest) return "cancelled";
    if (!opened) return opened === false ? "cancelled" : "failed";
    if (unavailable() || player.presentation !== "window") return "cancelled";
  }
  const start = await resolvePlaybackStart(account, entry, request, intent);
  if (!start || unavailable() || (detached && player.presentation !== "window")) return "cancelled";
  const list = shortcut ? [entry] : (queue ?? visibleFiles.value)
    .filter(e => e.playable && (e.category === "audio") === audio)
    .map(e => ({ ...e, account: entryAccount(e) }));
  const playlist = markRaw(list.length ? list : [{ ...entry, account }]);
  const source = playSource(entry);
  const index = Math.max(0, playlist.findIndex(e => e.id === entry.id && entryAccount(e) === account));
  let rollback: (() => void) | undefined;
  if (!shortcut && !detached) {
    // Only the embedded stage needs a provisional playlist before mpv starts.
    const previous = { playlist: player.playlist, index: player.index, source: player.source, presentation: player.presentation, returnRoute: player.returnRoute };
    const route = ui.route;
    rollback = () => {
      if (player.playlist !== playlist) return;
      Object.assign(player, previous);
      if (ui.route === "player") ui.route = route;
    };
    Object.assign(player, { playlist, index, source });
    if (player.presentation !== "immersive") showImmersive();
    await nextTick();
    if (unavailable()) {
      rollback();
      return "cancelled";
    }
  }
  // An already-dispatched load changes mpv even if superseded. Finish the
  // commit or its compensating stop before the next request touches mpv.
  const result = await trackNativePlayback(commit(start));
  if (request !== playRequest) return "cancelled";
  if (result !== "opened") return result;
  if (shortcut) void loadShortcutPlaylist(account, entry, playlist);
  await applyRememberedVolume();
  return request === playRequest ? "opened" : "cancelled";

  async function commit(at: PlaybackStart): Promise<OpenOutcome> {
    const notice = await startTrack(account, entry, at, external);
    if (notice === false || (external && externalRetired)) return "cancelled";
    if (notice === undefined) {
      rollback?.();
      return "failed";
    }
    if (currentId.value !== screen || accounts.switching || appLocked.value || (detached && player.presentation === "off")) {
      rollback?.();
      if (external && appLocked.value) return "cancelled";
      await run(t("停止"), () => external ? ExternalOpenService.CancelPlayer(mainPage, external, playerWindowID, true) : PlayerService.StopPlayback());
      return "cancelled";
    }
    // Native delivery handles its own close, guarded by the accepted play ID.
    if (detached && shortcut && player.presentation === "bar") {
      if (!external) await stopSession();
      return "cancelled";
    }
    if (temporaryWindow?.before === "immersive" && ui.route === "player") {
      ui.route = player.returnRoute;
      if (ui.fullscreen) void setFullscreen(false);
    }
    temporaryWindow = undefined;
    cancelShortcutRead();
    Object.assign(player, { owner: account, playlist, index, source });
    player.stopOnClose = !!shortcut && (player.presentation === "window" || (!detached && request === playRequest));
    if (!external && player.presentation === "window" && playerWindowID && audio !== windowAudio) {
      const opened = await showPlayerWindow(audio);
      if (!opened) return opened === false ? "cancelled" : "failed";
    } else if (shortcut && !detached && request === playRequest) {
      await popOut();
      if (player.presentation !== "window") return "failed";
    }
    if (request === playRequest) player.resumeNotice = notice;
    return "opened";
  }
}

async function rollbackWindow() {
  const rollback = temporaryWindow;
  temporaryWindow = undefined;
  if (!rollback || player.presentation !== "window") return;
  player.presentation = rollback.before;
  const window = playerWindowID;
  if (!window) return;
  playerWindowID = 0;
  await trackNativePlayback(run(t("回到主窗口"), () => rollback.external
    ? ExternalOpenService.CancelPlayer(mainPage, rollback.external, window, false) : PlayerService.CloseWindow()));
}

let shortcutRead: ReturnType<typeof DriveService.ShortcutPlaylist> | undefined;

function cancelShortcutRead() {
  void shortcutRead?.cancel();
  shortcutRead = undefined;
}

// Load only IDs, names and sizes; never clone the opening file's thumbnail,
// media properties or preview URLs onto another item. Publish once, not per page.
async function loadShortcutPlaylist(account: string, entry: Entry, initial: Track[]) {
  const read = DriveService.ShortcutPlaylist(account, entry.parentId, entry.category);
  shortcutRead = read;
  try {
    const rows = await read;
    if (!rows?.length || read !== shortcutRead || player.playlist !== initial || player.owner !== account || appLocked.value) return;
    const seen = new Set([entry.id]);
    const list: Track[] = [entry];
    for (const { id, name, size } of rows) {
      if (seen.has(id)) continue;
      seen.add(id);
      list.push({ id, name, size, account, shortcut: true, category: entry.category, parentId: entry.parentId, folder: false, duration: 0 });
    }
    if (list.length === 1) return;
    const natural = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });
    list.sort((a, b) => natural.compare(a.name, b.name) || a.id.localeCompare(b.id));
    player.index = list.indexOf(entry);
    player.playlist = markRaw(list);
  } catch {
    // Listing is optional: keep the successfully opened track on network errors.
    if (read === shortcutRead && player.playlist === initial) notify(t("文件列表未能继续加载"), "info");
  } finally {
    if (shortcutRead === read) shortcutRead = undefined;
  }
}

function startTrack(account: string, entry: Track, { position, fallback = false }: PlaybackStart, external?: number) {
  if (playbackTarget) playbackTarget.history = undefined;
  return run<PlayerSession["resumeNotice"] | false>(t("播放"), async () => {
    const speed = rememberSpeed.value ? savedSpeed.value : 1;
    if (entry.shortcut) {
      const id = external ? await ExternalOpenService.PlayOpen(mainPage, external, position, speed, fallback)
        : await DriveService.PlayShortcut(account, entry.id, entry.parentId, entry.category, position, speed, fallback);
      if (external && !id) return false;
      return position > 0 ? { id, position, expiresAt: 0 } : null;
    }
    if (position > 0 || fallback) await DriveService.ResumeFileAtSpeed(account, entry.id, position, speed, fallback);
    else await DriveService.PlayFileAtSpeed(account, entry.id, speed);
    return null;
  });
}

/** playSource names where a play starts from, for Playback Source: a search hit's own path, the folder on screen, or "". */
function playSource(entry: Entry): string {
  if (entry.path) return entry.path;
  if (ui.route !== "files" || ui.query.trim()) return "";
  if (ui.view === "starred") return t("星标");
  if (ui.view === "all" && ui.scope === "folder") return [t("全部文件"), ...drive.trail.map((c) => c.name)].join(" / ");
  return "";
}

function showImmersive() {
  captureRecentOverlayPlace();
  if (ui.route !== "player") player.returnRoute = ui.route;
  player.stopOnClose = false;
  player.presentation = "immersive";
  ui.route = "player";
}

/** expandPlayer is Restore Video / Expand Player: the immersive page over the same session. */
export function expandPlayer() {
  if (player.presentation === "off") return;
  showImmersive();
}

/** collapsePlayer is Collapse and Continue Playing: back to the page it came from, the bar carrying on. */
export function collapsePlayer() {
  refreshLibraryPosition(player.owner, nowPlaying.value?.id);
  player.presentation = "bar";
  ui.route = player.returnRoute;
  if (ui.fullscreen) void setFullscreen(false);
  void loadPlays();
}

export async function stopPlayback() {
  if (inPlayerWindow) return sendPlayerCommand({ name: "stop", index: 0 });
  temporaryWindow = undefined;
  beginPlaybackRequest();
  // Finish any dispatched load, then stop before a new open can read the saved position.
  const pending = nativePlayback;
  await trackNativePlayback(pending ? pending.then(stopSession) : stopSession());
}

async function stopSession() {
  if (player.presentation === "off") return;
  // StopPlayback records the owning account's last position and revokes the stream.
  const ok = await run(t("停止"), async () => {
    await PlayerService.StopPlayback();
    if (player.presentation === "window" && playerWindowID) {
      playerWindowID = 0;
      await PlayerService.CloseWindow().catch(() => undefined);
    }
    return true;
  });
  if (!ok) {
    // Keep controls available if the OS already closed the window but mpv didn't stop.
    if (player.presentation === "window" && !playerWindowID) {
      player.stopOnClose = false;
      player.presentation = "bar";
    }
    return;
  }
  cancelShortcutRead();
  skipAdvanceOnce = false;
  refreshLibraryHistory(player.owner);
  player.stopOnClose = false;
  player.presentation = "off";
  player.playlist = [];
  player.index = -1;
  player.owner = "";
  player.source = "";
  if (ui.route === "player") ui.route = player.returnRoute;
  if (ui.fullscreen) void setFullscreen(false);
  // Where it stopped is now the newest Continue Playing.
  void loadPlays();
}

// Wails delivers close events asynchronously, sometimes after the next open.
let playerWindowID = 0;
let lastClosedWindow = 0;
function showPlayerWindow(audio: boolean, external?: number) {
  return run(t("独立窗口播放"), async () => {
    const id = external ? await ExternalOpenService.OpenPlayer(mainPage, external, audio) : await PlayerService.OpenWindow(audio);
    if (id <= lastClosedWindow) return false;
    playerWindowID = id;
    return true;
  });
}

/**
 * popOut moves the audio or video controls into the separate player window.
 * The file, position and buffer carry on; this window owns the session and
 * shows the bar. An already open window is brought forward.
 */
export async function popOut() {
  if (inPlayerWindow || player.presentation === "off") return;
  const before = player.presentation;
  if (before !== "window") {
    if (ui.route === "player") ui.route = player.returnRoute;
    if (ui.fullscreen) void setFullscreen(false);
    player.presentation = "window";
    await nextTick();
  }
  const opened = await showPlayerWindow(nowPlaying.value?.category === "audio");
  if (opened) return;
  if (opened === false && before !== "window") {
    if (player.stopOnClose) void stopPlayback();
    else player.presentation = "bar";
    return;
  }
  if (before === "immersive") showImmersive();
  else if (before === "bar") player.presentation = "bar";
}

// An explicit return always takes precedence over the window's close action.
let restoreOnClose = false;

/**
 * returnToMain closes the separate window and puts the picture back on the
 * immersive page here. From the separate window's own page it tells the
 * main window first: the closing alone does not say why it closed.
 */
export async function returnToMain() {
  if (inPlayerWindow) {
    await run(t("回到主窗口"), () => MenuBarService.Open("player", "", ""));
    return;
  }
  const id = playerWindowID;
  restoreOnClose = true;
  const ok = await trackNativePlayback(run(t("回到主窗口"), async () => {
    await PlayerService.CloseWindow();
    return true;
  }));
  if (ok) playerWindowClosed(id);
  else restoreOnClose = false;
}

function playerWindowClosed(id: number) {
  if (externalRetired) return;
  lastClosedWindow = Math.max(id, lastClosedWindow);
  if (id !== playerWindowID) return;
  playerWindowID = 0;
  if (!restoreOnClose) player.resumeNotice = null;
  if (player.presentation !== "window") return;
  const immersive = temporaryWindow?.before === "immersive";
  temporaryWindow = undefined;
  if (restoreOnClose || immersive) {
    if (immersive) beginPlaybackRequest();
    showImmersive();
  } else if (player.stopOnClose) void stopPlayback();
  else {
    // Don't start a pending shortcut after its window was closed.
    if (!playbackTarget?.queue || !nowPlaying.value) beginPlaybackRequest();
    else if (resumePromptInPlayer.value) promptAnswer?.("cancel");
    player.presentation = nowPlaying.value ? "bar" : "off";
  }
  resumePromptInPlayer.value = false;
  restoreOnClose = false;
}

// A mode, position or resume decision doesn't change thousands of queue rows.
// Every newly mounted player explicitly requests one full snapshot.
let sentPlaylist: Track[] | undefined;
function publishSession(sync = false) {
  if (externalRetired || player.presentation !== "window") {
    sentPlaylist = undefined;
    return;
  }
  const owner = accountById(player.owner) ?? { id: "", login: "", label: "", nickname: "", avatar: "", current: false, needsPassword: false, usedAt: "", aiConsent: false, aiContentConsent: false };
  const playlist = sync || sentPlaylist !== player.playlist ? player.playlist : null;
  sentPlaylist = player.playlist;
  const session: PlayerSession = {
    playlist, index: player.index, mode: player.mode, owner, source: player.source, stopOnClose: player.stopOnClose,
    resumePrompt: resumePrompt.value, resumePromptInPlayer: resumePromptInPlayer.value, resumeNotice: resumeToast.value,
  };
  void Events.Emit(PlayerSessionEvent, session).catch(() => { sentPlaylist = undefined; });
}

function sendPlayerCommand(command: PlayerCommand) {
  void Events.Emit(PlayerCommandEvent, command);
}

// Only the coordinator confirms the initial landing. Further buffering and
// seeks neither interrupt the offer nor give it a fresh lifetime.
watchEffect(() => {
  const notice = player.resumeNotice;
  if (!notice) return;
  const state = player.state;
  // Either the native result or the detached session may beat the state stream.
  if (state.playId < notice.id) return;
  if (state.playId > notice.id || state.error || (notice.expiresAt && (state.eof || !state.running))) {
    player.resumeNotice = null;
    return;
  }
  if (inPlayerWindow || notice.expiresAt || !state.running || state.loading || state.buffering || state.seeking || state.eof) return;
  if (notice.position > 0 && Math.abs(state.position - notice.position) <= 3) {
    player.resumeNotice = { ...notice, expiresAt: Date.now() + 6000 };
  }
});

// A late session snapshot gets only the remaining time, even if the main
// window's timers are suspended in the background.
watch(() => player.resumeNotice?.expiresAt, (deadline, _, onCleanup) => {
  if (!deadline) return;
  const remaining = deadline - Date.now();
  if (remaining <= 0) {
    player.resumeNotice = null;
    return;
  }
  const timer = window.setTimeout(() => { player.resumeNotice = null; }, remaining);
  onCleanup(() => window.clearTimeout(timer));
});

export const resumeToast = computed(() => {
  const notice = player.resumeNotice;
  if (!notice || notice.expiresAt <= Date.now() || appLocked.value) return null;
  const state = player.state;
  if (state.playId < notice.id) return inPlayerWindow ? notice : null;
  return state.playId === notice.id && !state.error && !state.eof ? notice : null;
});

// The coordinator rejects a delayed click from a previous track, even on replay of the same file.
export function restartResumedTrack(id: number) {
  const notice = resumeToast.value;
  if (!notice || notice.id !== id || notice.expiresAt <= Date.now()) return;
  player.resumeNotice = null;
  if (inPlayerWindow) sendPlayerCommand({ name: "restart", index: 0, promptId: id });
  else void trackNativePlayback(playerCommands.seekTo(0));
}

/** onPlayerCommand carries out, here, what the separate window asked for. */
function onPlayerCommand(command: PlayerCommand) {
  switch (command.name) {
    case "sync":
      publishSession(true);
      break;
    case "playAt":
      void playAt(command.index, false, true);
      break;
    case "next":
      playNextTrack(true);
      break;
    case "previous":
      playPreviousTrack(true);
      break;
    case "stop":
      void stopPlayback();
      break;
    case "cancelNext":
      cancelNextOnce();
      break;
    case "mode":
      if (command.mode) setPlayMode(command.mode as PlayMode);
      break;
    case "restart":
      if (command.promptId) restartResumedTrack(command.promptId);
      break;
    case "resume:resume":
    case "resume:start":
    case "resume:retry":
    case "resume:cancel":
      if (command.promptId === resumePrompt.value?.id) answerResumePrompt(command.name.slice(7) as ResumeAnswer);
      break;
  }
}

// The volume belongs to this machine, not to mpv's process lifetime: a fresh
// core starts at 100 and would blast whoever turned it down last time.
let volumeApplied = false;
async function applyRememberedVolume() {
  if (volumeApplied) return;
  volumeApplied = true;
  const saved = Number(preferences.getItem("pkp.volume"));
  if (Number.isFinite(saved) && saved > 0) {
    // Earlier builds allowed up to 130; anything above 100 is now 100.
    await PlayerService.SetVolume(Math.min(100, saved)).catch(() => undefined);
  }
}

export const nowPlaying = computed<Track | null>(() => player.playlist[player.index] ?? null);

export async function playAt(index: number, automatic = false, fromPlayerWindow = false) {
  if (inPlayerWindow) return sendPlayerCommand({ name: "playAt", index });
  const entry = player.playlist[index];
  if (!entry) return;
  const owner = entry.account || player.owner;
  if (!owner || !accountById(owner) || accountById(owner)?.needsPassword) {
    notify(t("需要重新登录"), "error");
    return;
  }
  const request = beginPlaybackRequest({ account: owner, id: entry.id, queue: true });
  resumePromptInPlayer.value = (fromPlayerWindow || automatic) && player.presentation === "window";
  while (nativePlayback) {
    await nativePlayback;
    if (request !== playRequest) return;
  }
  if (player.playlist[index] !== entry) return;
  const startAt = await resolvePlaybackStart(owner, entry, request, automatic && index === player.index ? "repeat" : undefined, automatic);
  if (startAt === null || request !== playRequest || player.playlist[index] !== entry || (accounts.switching && !accounts.keepPlaying) || !accountById(owner) || accountById(owner)?.needsPassword) return;
  const notice = await trackNativePlayback(startTrack(owner, entry, startAt));
  if (notice === undefined || notice === false || player.playlist[index] !== entry) return;
  temporaryWindow = undefined;
  player.index = index;
  player.owner = owner;
  if (request === playRequest) player.resumeNotice = notice;
  await applyRememberedVolume();
}

function playNext(automatic = false) {
  if (player.index + 1 < player.playlist.length) void playAt(player.index + 1, automatic);
}

/** canPlayNextTrack is whether ⏭ leads anywhere: a later entry, or any other one in Shuffle. */
export const canPlayNextTrack = computed(
  () => player.index + 1 < player.playlist.length || (player.mode === "shuffle" && player.playlist.length > 1),
);

/** playNextTrack is ⏭ on the music page: the next entry, a random other one in Shuffle. */
export function playNextTrack(fromPlayerWindow = false) {
  if (inPlayerWindow) return sendPlayerCommand({ name: "next", index: 0 });
  if (player.mode === "shuffle" && player.playlist.length > 1) void playAt(pickShuffle(player.playlist.length, player.index), false, fromPlayerWindow);
  else if (player.index + 1 < player.playlist.length) void playAt(player.index + 1, false, fromPlayerWindow);
}

/**
 * playPreviousTrack is ⏮ on the music page, as music players do it: back to
 * the start of this one when it has played a few seconds or is the first,
 * else the entry before.
 */
export function playPreviousTrack(fromPlayerWindow = false) {
  if (inPlayerWindow) return sendPlayerCommand({ name: "previous", index: 0 });
  if (player.state.position > 3 || player.index === 0) void playerCommands.seekTo(0);
  else void playAt(player.index - 1, false, fromPlayerWindow);
}

/** audioDetails reads the playing music file's own tags and cover (null when it cannot be read). */
export async function audioDetails(fileId: string): Promise<AudioDetails | null> {
  return PlayerService.AudioDetails(fileId).catch(() => null);
}

/** pickShuffle chooses any of `n` positions except `current`. */
export function pickShuffle(n: number, current: number, random = Math.random): number {
  let pick = Math.floor(random() * (n - 1));
  if (pick >= current) pick += 1;
  return pick;
}

// What the end of the current file leads to, for the "up next" notice.
export const nextUp = computed<Track | null>(() => {
  switch (player.mode) {
    case "sequential":
      return player.playlist[player.index + 1] ?? null;
    case "one":
      return player.playlist[player.index] ?? null;
    default:
      return null;
  }
});

async function advanceAfterEnd() {
  if (skipAdvanceOnce) {
    skipAdvanceOnce = false;
    return;
  }
  // A short track can end before its siblings arrive. Don't advance after a
  // later open, a seek, a lock or a stop overtakes this EOF.
  if (shortcutRead && (player.mode === "sequential" || player.mode === "shuffle")) {
    const request = playRequest;
    await shortcutRead.catch(() => undefined);
    if (request !== playRequest || !player.state.eof || appLocked.value) return;
  }
  switch (player.mode) {
    case "sequential":
      playNext(true);
      break;
    case "one":
      void playAt(player.index, true);
      break;
    case "shuffle":
      if (player.playlist.length > 1) void playAt(pickShuffle(player.playlist.length, player.index), true);
      break;
    case "stop":
      break;
  }
}

watch([currentId, () => accounts.switching], () => {
  ui.shortcutExport?.discard();
  if (!inPlayerWindow && (!playbackTarget?.queue || !accounts.keepPlaying)) beginPlaybackRequest();
}, { flush: "sync" });

watch(appLocked, (locked) => {
  for (const [id, state] of playbackRoaming) if (state.timer !== undefined) scheduleOwnerHistory(id, 0);
  if (locked && !inPlayerWindow) {
    beginPlaybackRequest();
    cancelShortcutRead();
    shortcutReview.value?.resolve(false);
    // Go stops submitted work on lock; keep its receipt for this account.
    if (ui.shortcutExport?.id) ui.shortcutExport.stopping = true;
    else ui.shortcutExport?.discard();
  }
}, { flush: "sync" });

export function setPlayMode(mode: PlayMode) {
  if (inPlayerWindow) return sendPlayerCommand({ name: "mode", index: 0, mode });
  player.mode = mode;
  preferences.setPortable("pkp.playMode", mode);
}

// cancelNextOnce dismisses the "up next" notice for this file only, without
// flipping the remembered play mode.
let skipAdvanceOnce = false;
export function cancelNextOnce() {
  if (inPlayerWindow) return sendPlayerCommand({ name: "cancelNext", index: 0 });
  skipAdvanceOnce = true;
}

export async function setFullscreen(on: boolean) {
  ui.fullscreen = on;
  // The OS-level part is best effort: the browser-served build has no native
  // window, and the layout alone already hides the chrome.
  try {
    if (on) await Window.Fullscreen();
    else await Window.UnFullscreen();
  } catch {
    /* no native window */
  }
}

export const playerCommands = {
  toggle: () => run(t("播放/暂停"), () => PlayerService.TogglePause()),
  seek: (delta: number) => run(delta < 0 ? t("后退") : t("快进"), () => PlayerService.Seek(delta)),
  seekTo: (pos: number) => run(t("跳转"), () => PlayerService.SeekTo(pos)),
  volume: (v: number) => {
    preferences.setItem("pkp.volume", String(v));
    return run(t("音量"), () => PlayerService.SetVolume(v));
  },
  mute: (on: boolean) => run(t("静音"), () => PlayerService.SetMuted(on)),
  speed: (v: number) => run(t("倍速"), async () => {
    await PlayerService.SetSpeed(v);
    recordSpeed(v);
  }),
  /** quality saves the rendition preference and applies it from the same position. */
  quality: (choice: string) => run(t("切换清晰度"), () => DriveService.SetPlaybackQuality(choice)),
  /** AI subtitles use an empty language for the original speech. Return success for track switching. */
  aiSubtitles: (on: boolean, language: string, playId: number, loadId: number) =>
    run(t("AI 字幕"), async () => {
      await DriveService.SetAISubtitles(on, language, playId, loadId);
      return true;
    }),
  /** subtitleStyle saves Subtitle Style (size, height, colour) and applies it to every video. */
  subtitleStyle: (style: SubtitleStyle) => run(t("字幕样式"), () => DriveService.SetSubtitleStyle(style)),
  /** subtitleDelay and audioDelay shift the subtitles or the sound for this video; positive is later. */
  subtitleDelay: (seconds: number) => run(t("字幕延迟"), () => PlayerService.SetSubtitleDelay(seconds)),
  audioDelay: (seconds: number) => run(t("音频延迟"), () => PlayerService.SetAudioDelay(seconds)),
};

// The immersive/separate player shows errors on its stage; browsing has no
// PlayerView mounted, so its playback bar needs the always-live notice.
watch(
  [() => player.state.aiSubtitles.errorRevision, () => player.state.aiSubtitles.error],
  ([, error]) => {
    if (error && !inPlayerWindow && !inMenuBarWindow && !inEdgeDockWindow && !inViewerWindow && player.presentation === "bar") {
      notify(`${t("AI 字幕已关闭")}：${error}`, "error");
    }
  },
  { flush: "sync" },
);

// A quality switch is answered through the state, after the menu has closed:
// a failure or auto's own step down would otherwise pass unnoticed.
watch(
  () => player.state.quality?.failed,
  (failed) => {
    if (!failed) return;
    const label = playingLabel(player.state.quality);
    notify(label ? t("清晰度切换失败，继续播放 {quality}", { quality: label }) : t("清晰度切换失败，继续播放"), "error");
  },
);
watch(
  () => player.state.quality?.lowered,
  (lowered) => {
    if (lowered) notify(t("网络较慢，已自动切换到 {quality}", { quality: playingLabel(player.state.quality) }), "info");
  },
);

/* ---------------- TMDB (Film and TV Organization) ---------------- */

/*
 * The assistant's Film and TV Organization matches titles against TMDB with the user's own
 * credential; without one it names by rules and the model only. Settings · AI
 * holds the credential, its test and the attribution TMDB's terms ask for.
 */
export const tmdb = reactive({
  settings: null as TMDBSettings | null,
  error: "",
  saving: false,
  testing: false,
  test: null as TMDBTestResult | null,
});

watch(
  [() => aiSettings.value?.naming, () => aiSettings.value?.seriesTemplate, () => aiSettings.value?.movieTemplate, () => tmdb.settings?.tmdbKeyHint],
  () => {
    if (inPlayerWindow || inMenuBarWindow || inEdgeDockWindow) return;
    arrivalPlans.clear();
    inbox.summaries = {};
    for (const a of accounts.list) void loadInbox(a.id);
  },
);

export async function loadTMDBSettings(): Promise<void> {
  try {
    tmdb.settings = await DriveService.TMDBSettings();
    tmdb.error = "";
  } catch (err) {
    tmdb.error = errorText(err);
  }
}

/** saveTMDBKey stores the TMDB credential in the keychain; "" deletes it. */
export async function saveTMDBKey(key: string): Promise<boolean> {
  tmdb.saving = true;
  let settings: TMDBSettings | undefined;
  try {
    settings = await run(key ? t("保存 TMDB 凭据") : t("清除 TMDB 凭据"), () => DriveService.SetTMDBKey(key));
  } finally {
    tmdb.saving = false;
  }
  if (!settings) return false;
  tmdb.settings = settings;
  tmdb.test = null;
  notify(key ? t("TMDB 凭据已保存到{place}", { place: keychainName }) : t("TMDB 凭据已清除"), "success");
  return true;
}

/** testTMDB asks TMDB once with the stored credential. */
export async function testTMDB(): Promise<void> {
  tmdb.testing = true;
  tmdb.test = null;
  try {
    tmdb.test = await DriveService.TestTMDB();
  } catch (err) {
    tmdb.test = { ok: false, kind: "unreachable", message: errorText(err) };
  } finally {
    tmdb.testing = false;
  }
}

/** openTMDBSite opens themoviedb.org from the attribution's explicit link; nothing else opens it. */
export function openTMDBSite(): void {
  void Browser.OpenURL("https://www.themoviedb.org/").catch((err: unknown) => notify(t("无法打开网页：{error}", { error: errorText(err) }), "error"));
}

// One reclaim pass per extended hide, never on mere loss of focus. A
// suspended WebView may not run its timer until the window is shown again.
export function useBackgroundCleanup() {
  const grace = 60_000;
  let due = 0;
  let timer: number | undefined;
  function trim() {
    due = 0;
    releaseViewerImages(viewer.url);
    if (inViewerWindow) return;
    for (const id of spareCovers) forgetSpareCover(id);
    clearLinkPreviewCache();
    // A works view under the player or viewer still owns its selection.
    const below = ui.route === "player" ? player.returnRoute : ui.route;
    if (currentId.value && (!videoWorksShown.value || (below !== "files" && below !== "viewer"))) dropAccountMediaLibrary(currentId.value);
    for (const { id, needsPassword } of accounts.list) {
      const list = transfers.cloud[id];
      // A signed-out account cannot fetch its history again. Preserve that
      // snapshot, visible lists, page walks and in-flight progress polls.
      if (!list || needsPassword || list.readers || taskReads.has(list) || list.tasks.length === list.incomplete.length || list.incomplete.some(taskMoving)) continue;
      list.tasks = list.incomplete;
      list.historyLoaded = false;
      list.loaded = 0;
    }
  }
  function visibility() {
    if (document.visibilityState === "hidden") {
      if (!due) {
        due = Date.now() + grace;
        timer = window.setTimeout(trim, grace);
      }
      return;
    }
    window.clearTimeout(timer);
    if (due && Date.now() >= due) trim();
    due = 0;
  }
  onMounted(() => {
    document.addEventListener("visibilitychange", visibility);
    visibility();
  });
  onBeforeUnmount(() => {
    document.removeEventListener("visibilitychange", visibility);
    window.clearTimeout(timer);
  });
}

/* ---------------- bootstrap ---------------- */

let listening = false;
let workspaceStarted = false;

// The main renderer owns account and playback coordination even when hidden.
// Subscribe before reading snapshots, once, on the first actual workspace open.
async function startWorkspace() {
  workspaceActive.value = true;
  if (!menuPageReady || workspaceStarted) return;
  workspaceStarted = true;
  Events.On(IndexProgressEvent, (event: { data: IndexProgress }) => applyIndexProgress(event.data));
  Events.On(UploadStateEvent, (event: { data: UploadTask }) => applyUpload(event.data));
  Events.On(DownloadStateEvent, (event: { data: DownloadTask }) => applyDownload(event.data));
  Events.On(InboxChangedEvent, (event: { data: InboxChanged }) => void loadInbox(event.data.account));
  refreshLocalQueues();
  if (drive.status?.configured) {
    void loadIncompleteTasks();
    await Promise.all([reload(), loadQuota(), loadIndexProgress(), loadPlays()]);
  }
}

export async function bootstrap(lockReady?: Promise<void>) {
  document.documentElement.dataset.theme = ui.theme;
  document.documentElement.dataset.skin = ui.skin;
  syncWindowTheme();
  applyTransparency();
  void loadTelemetry();
  void watchExternalOpen();

  // bootstrap is re-entered from the splash's retry button; the event
  // subscription must not be.
  if (!listening) {
    listening = true;
    listenForPlayback();
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible" && recentOnScreen.value && indexReady.value) void refreshRecentPage();
    });
    // The separate player window: requests from its page, its closing, and
    // keeping it told what the session is while it shows the picture.
    Events.On(PlayerCommandEvent, (event: { data: PlayerCommand }) => onPlayerCommand(event.data));
    Events.On(PlayerWindowClosedEvent, ({ data }) => playerWindowClosed(data));
    // An account signed in, switched, renamed, removed or its session ended.
    Events.On(AccountsEvent, () => {
      accountVersion++;
      if (!ownActions) void loadAccounts();
    });
    Events.On("drive:signin-closed", ({ data }) => {
      accounts.signInEpoch = Math.max(accounts.signInEpoch, data);
    });
    Events.On("personal:plays", ({ data }: { data: string }) => {
      const current = player.owner === data;
      if (current && (player.state.paused || (ui.route === "files" && videoWorksShown.value))) {
        refreshLibraryPosition(data, nowPlaying.value?.id);
      }
      scheduleOwnerHistory(data, current && !player.state.paused ? playbackSyncInterval : 500);
    });
    // A Film and TV Organization run or its Undo as its changes finish, for the run's account only.
    Events.On(OrganizeProgressEvent, (event: { data: OrganizeProgress }) => {
      const p = event.data;
      if (assistant.running && p.account === assistant.runAccount) assistant.progress = { done: p.done, total: p.total };
    });
    // Match progress to an active call, never to whichever account is on screen.
    Events.On(RemoveProgressEvent, (event: { data: RemoveProgress }) => {
      const p = event.data;
      const run = cleanupTaskRuns.get(p.account);
      const task = fileTasks.items.find((item) => item.id === run?.id);
      if (task && !taskFinished(task)) {
        // The checking phase counts re-confirmations, not settled entries, and
        // that count is cleared when trashing starts: it must not move the
        // receipt's processed figure backwards.
        if (p.phase === "delete" && p.done === p.total) task.phase = "verifying";
        else if (p.phase !== "check") {
          task.phase = "processing";
          task.processed = Math.max(task.processed, Math.min((run?.offset ?? 0) + p.done, task.items.length));
        }
      }
      if (cleanup.running && p.account === cleanup.runAccount) cleanup.progress = { done: (run?.offset ?? 0) + p.done, total: run?.total ?? p.total, phase: p.phase };
    });
    Events.On("drive:batch", (event: { data: FileBatchProgress }) => {
      const p = event.data;
      const task = fileTasks.items.find((item) => item.id === p.id && item.account === p.account);
      if (!task || taskFinished(task) || task.phase === "queued") return;
      if (p.phase === "submitting" || p.phase === "processing" || p.phase === "verifying") task.phase = p.phase;
      task.processed = Math.max(task.processed, Math.min(p.done, task.items.length));
    });
    watch(
      [() => player.playlist, () => player.index, () => player.mode, () => player.presentation, () => playingOwner.value, () => player.source, () => player.stopOnClose, () => player.resumeNotice, resumePrompt, resumePromptInPlayer],
      () => publishSession(),
    );
    // The window came back from the menu bar, desktop edge dock (or the Dock), maybe with something to show.
    const wake = () => {
      if (!ownActions && appliedAccountVersion !== accountVersion) void loadAccounts();
      void startWorkspace();
      void drainMenuOpens();
    };
    Events.On(MenuBarOpenEvent, ({ data }) => {
      accounts.signInEpoch = Math.max(accounts.signInEpoch, data);
      wake();
    });
    Events.On(MenuBarWithdrawEvent, ({ data }) => withdrawMenuOpen(data));
    window.addEventListener("pagehide", () => { menuPageReady = false; });
    window.addEventListener("focus", wake);
    watch([menuBlocked, workspaceRendered], () => void drainMenuOpens());
    // Sync desktop edge dock preference toggled or dragged from the floating window.
    const applyEdgeDockPref = (
      state: Pick<EdgeDockState, "enabled" | "collapsed" | "side" | "yRatio" | "lockedPosition"> | null | undefined,
    ) => {
      if (!state) return;
      const side = normalizeEdgeDockSide(state.side);
      const yRatio = clampEdgeDockYRatio(state.yRatio);
      const lockedPosition = !!state.lockedPosition;
      if (
        ui.edgeDock === state.enabled &&
        ui.edgeDockCollapsed === state.collapsed &&
        ui.edgeDockSide === side &&
        ui.edgeDockYRatio === yRatio &&
        ui.edgeDockLockedPosition === lockedPosition
      ) {
        return;
      }
      ui.edgeDock = state.enabled;
      ui.edgeDockCollapsed = state.collapsed;
      ui.edgeDockSide = side;
      ui.edgeDockYRatio = yRatio;
      ui.edgeDockLockedPosition = lockedPosition;
      persistEdgeDockUiPref();
    };
    Events.On(EdgeDockStateEvent, (event: { data: EdgeDockState }) => applyEdgeDockPref(event.data));
    void EdgeDockService.State().then((state) => applyEdgeDockPref(state)).catch(() => {});
    // Keep Ring 3's AI context budget live on the desktop dock.
    watch(
      () => [assistant.conversation?.usage.used ?? 0, assistant.conversation?.usage.limit ?? 0] as const,
      ([used, limit]) => void EdgeDockService.SetAIUsage(used, limit).catch(() => {}),
      { immediate: true },
    );
    // A turn's streamed text, matched to the request in flight by its id.
    Events.On(AIDeltaEvent, (event: { data: AIDelta }) => applyAIDelta(event.data));
    // Quitting asks before what is typed and not submitted is lost; Go asks, so it is told.
    watch(
      () => unsubmitted() || (externalOpen.pending.length ? t("待处理的外部打开请求") : ""),
      (what) => void MenuBarService.SetUnsaved(mainPage, what).catch(() => undefined),
      { immediate: true },
    );
  }

  // Subscribe before the host acknowledges mount, but don't dispatch a
  // cold shortcut before its unlocked profile coordinator can be installed.
  if (lockReady) await lockReady;
  if (window.pkpStartup && !appLock.state) {
    window.pkpStartup.report("bridge", new Error());
    return;
  }
  ui.bootError = "";
  let status: DriveStatus;
  try {
    status = await refreshStatus();
  } catch (err) {
    ui.bootError = (err instanceof Error ? err.message : String(err)).trim() || t("发生了意外错误");
    if (externalOpen.pending.length) raiseMain();
    return;
  }

  const [list, local] = await Promise.all([
    DriveService.Accounts().catch(() => null),
    DriveService.LocalSettings().catch(() => null),
  ]);
  accounts.list = list ?? [];
  if (!list && externalOpen.pending.length) raiseMain();
  if (local) accounts.keepPlaying = local.keepPlayingOnSwitch;
  menuPageReady = true;
  void drainMenuOpens();
  if (status.needsPassword) {
    notify(t("「{name}」的登录已失效，请重新登录", { name: accountName(status.accountId) }), "error");
  }
  try {
    if (sessionStorage.getItem("pkp.cleanupFailed")) {
      sessionStorage.removeItem("pkp.cleanupFailed");
      notify(t("部分本机记录未能清除，请检查本机存储权限。"), "error");
    }
  } catch { /* storage unavailable */ }
  if (workspaceActive.value) await startWorkspace();
}

/**
 * bootstrapPlayerWindow starts the separate player window's page: mpv's
 * state and the main window's session flow in, then the video surface is
 * claimed for this window. Only after that may the page report where the
 * picture goes, so the player is mounted once this resolves.
 */
export async function bootstrapPlayerWindow() {
  document.documentElement.dataset.theme = ui.theme;
  document.documentElement.dataset.skin = ui.skin;
  applyTransparency();
  player.presentation = "window";
  const snapshot = listenForPlayback();
  let received: (() => void) | undefined;
  const sessionReady = new Promise<void>((resolve, reject) => {
    const timeout = window.setTimeout(() => reject(new Error(t("播放会话同步超时"))), 5000);
    received = () => { window.clearTimeout(timeout); resolve(); };
  });
  Events.On(PlayerSessionEvent, (event: { data: PlayerSession }) => {
    if (!event.data.playlist && received) return;
    if (event.data.playlist) player.playlist = markRaw(event.data.playlist);
    player.index = event.data.index;
    player.mode = event.data.mode as PlayMode;
    player.source = event.data.source;
    player.stopOnClose = event.data.stopOnClose;
    player.resumeNotice = event.data.resumeNotice;
    resumePrompt.value = event.data.resumePrompt;
    resumePromptInPlayer.value = event.data.resumePromptInPlayer;
    player.ownerInfo = event.data.owner?.id ? event.data.owner : null;
    received?.();
    received = undefined;
  });
  sendPlayerCommand({ name: "sync", index: 0 });
  await Promise.all([snapshot(), sessionReady]);
  // A first video shortcut has no published track yet. Confirm the native
  // host before acknowledging it, not after the main window is put away.
  const audio = nowPlaying.value ? nowPlaying.value.category === "audio" : new URLSearchParams(location.search).has("audio");
  if (!audio) await PlayerService.HostVideo();
}
