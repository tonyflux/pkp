import { Events } from "@wailsio/runtime";
import { onBeforeUnmount, reactive, watch, type Ref } from "vue";
import { preferences, roamingEditKey } from "./preferences";
import { DriveService, type PersonalStatus } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { t } from "./i18n";
import { rememberSpeed, resumePolicy, savedSpeed, setRememberSpeed, setResumePolicy, type ResumePolicy } from "./playbackprefs";
import { seekInterval, setSeekInterval } from "./seek";
import {
  accountKey, currentAccount, playbackRoaming, playbackSyncInterval, player, refreshRoamedPlays, scheduleOwnerHistory, takeScheduledHistory, setContentOpacity, setLayout, setNavCompact, setPanelOpen, setPlayMode,
  setReduceTransparency, setSkin, setTextWrap, setThemeMode, skins, sorts, ui, viewer, workspaceActive, type ThemeMode, type Skin, type SortKey, type PlayMode,
} from "./store";

// Only portable defaults. Never ship per-device paths, volume, secrets, or
// authorization decisions. Go owns the language, quality and track settings.
type Snapshot = {
  theme: ThemeMode; layout: "grid" | "list"; skin: Skin; sort: SortKey; asc: string;
  opacity: string; reduceTransparency: string; compact: string; panel: string; wrap: string;
  resume: ResumePolicy; speed: string; seek: string; mode: PlayMode;
};
function snapshot(): Snapshot {
  return {
    theme: ui.themeMode, layout: ui.layout, skin: ui.skin, sort: ui.sortKey, asc: String(ui.sortAsc),
    opacity: String(ui.contentOpacity), reduceTransparency: String(ui.reduceTransparency),
    compact: String(ui.navCompact), panel: String(ui.panelOpen), wrap: String(viewer.wrap),
    resume: resumePolicy.value, speed: rememberSpeed.value ? String(savedSpeed.value) : "off",
    seek: String(seekInterval.value), mode: player.mode,
  };
}
type Key = keyof Snapshot;
const apply: { [K in Key]: (v: Snapshot[K]) => void } = {
  theme: setThemeMode, layout: setLayout, skin: setSkin, sort: v => { ui.sortKey = v; },
  asc: v => { ui.sortAsc = v === "true"; },
  opacity: v => setContentOpacity(Number(v)), reduceTransparency: v => setReduceTransparency(v === "true"),
  compact: v => setNavCompact(v === "true"), panel: v => setPanelOpen(v === "true"), wrap: v => setTextWrap(v === "true"),
  resume: setResumePolicy, speed: v => setRememberSpeed(v !== "off", Number(v)), seek: v => setSeekInterval(Number(v)), mode: setPlayMode,
};
const keys = Object.keys(apply) as Key[];

type Edits = Record<string, string>;
type Versions = Record<string, number>;
type Journal = { epoch: string; version: string; changes: Edits; versions: Versions };
// Microseconds keep rapid edits ordered without sending JS-rounded nanoseconds.
// Retain the clock even after the last receipt is removed and the WebView reloads.
const clockKey = "pkp.roamingClock";
let lastVersion = 0;
function validVersion(version: number | undefined): version is number {
  return !!version && Number.isSafeInteger(version) && version > 0 && version <= (Date.now() + 86_400_000) * 1000;
}

// The device-wide settings can already belong to a different account. Validate
// the journal independently; Go checks the same allowlist before committing.
function validEdit(key: Key, value: string) {
  switch (key) {
    case "theme": return ["light", "dark", "system"].includes(value);
    case "layout": return value === "list" || value === "grid";
    case "skin": return skins.some(s => s.key === value);
    case "sort": return sorts.some(s => s.key === value);
    case "resume": return ["ask", "auto", "start"].includes(value);
    case "speed": return ["off", "0.5", "0.75", "1", "1.25", "1.5", "2"].includes(value);
    case "mode": return ["sequential", "shuffle", "one", "stop"].includes(value);
    case "opacity": return /^(?:0|[1-9]\d?|100)$/.test(value);
    case "seek": return /^[1-9]\d{0,2}$/.test(value);
    default: return value === "true" || value === "false";
  }
}

function recoverEdits(account: string, epoch: string): Journal {
  const journal: Journal = { epoch, version: "", changes: {}, versions: {} };
  const clock = Number(preferences.getItem(clockKey));
  if (validVersion(clock)) lastVersion = Math.max(lastVersion, clock);
  const raw = preferences.getItem(roamingEditKey(account));
  if (!raw) return journal;
  let stored: unknown;
  try { stored = JSON.parse(raw); } catch { return journal; }
  if (!stored || typeof stored !== "object") return journal;
  const data = stored as Partial<Journal>;
  // A pre-epoch journal is eligible only under its original, uninterrupted grant.
  if ((data.epoch ?? "") !== epoch) return journal;
  let changes: unknown = stored;
  if ("epoch" in data) {
    if (typeof data.version !== "string" || !data.version) return journal;
    journal.version = data.version;
    changes = data.changes;
  }
  if (changes && typeof changes === "object") for (const key of keys) {
    const value = (changes as Record<string, unknown>)[key];
    if (typeof value !== "string" || !validEdit(key, value)) continue;
    // Unversioned drafts predate this protocol. They may fill a missing
    // preference but must not acquire a new wall time on every restart.
    const version = data.versions === undefined ? 1 : data.versions?.[key];
    if (!validVersion(version)) continue;
    journal.changes[key] = value;
    journal.versions[key] = version;
    lastVersion = Math.max(lastVersion, version);
  }
  return journal;
}

export const roaming = reactive({ busy: false, manual: false, error: "", syncedAt: "" });
let syncNow: (() => void) | undefined;
let cancelRecovery: (() => void) | undefined;
export function syncPersonalNow() { syncNow?.(); }
export function cancelPersonalRecovery() { cancelRecovery?.(); }

// Only the main renderer schedules exchanges. Keep the account's local edit
// journal separate from network I/O: an offline quit must not lose a change.
export function useRoaming(account: Ref<string>, generation: Ref<number>, busy: Ref<boolean>, visible: Ref<boolean>,
  personal: { status: PersonalStatus | null; dialog: string; error: string }) {
  let applying = false;
  let editedDuringSync: Set<Key> | undefined;
  let timer = 0;
  let next = 0;
  let retry = 0;
  let revision = 0;
  let journalTimer = 0;
  let owner = "";
  let writing: Promise<boolean> | undefined;
  let pending: Edits | undefined;
  // Batch identity distinguishes A→B→A in memory; version does so across page lifetimes.
  let outbox: Journal;
  const writer = crypto.getRandomValues(new Uint32Array(4)).join("-");
  let editNumber = 0;
  let latest: Record<string, Edits> = {};
  const grant = () => (personal.status ?? currentAccount.value)?.roamingEpoch ?? "";
  const enabled = () => !!account.value && (personal.status
    ? personal.status.roaming && personal.status.choice === "on" && personal.status.accountId === account.value
    : currentAccount.value?.roaming);
  const canRun = () => !!account.value && enabled() && !personal.dialog && !busy.value && !roaming.busy;
  function schedule(delay: number) {
    if (!enabled()) return;
    const due = Date.now() + delay;
    if (next && next <= due) return;
    window.clearTimeout(timer);
    next = due;
    timer = window.setTimeout(() => {
      next = 0;
      if (canRun()) void sync();
      else if (enabled()) schedule(2000);
    }, delay);
  }
  // Serialize writes per account. A failed write stays pending; never let a
  // cloud snapshot replace an edit that hasn't reached the local journal.
  function flush() {
    window.clearTimeout(journalTimer);
    if (!pending) return writing;
    const changes = pending, id = owner, run = revision;
    const outstanding = outbox, batches = latest;
    const versions: Versions = {};
    for (const key in changes) versions[key] = outstanding.versions[key];
    pending = undefined;
    const save = async () => {
      // A previously queued operation can wake after opt-out or even re-consent.
      if (run !== revision || id !== account.value || !enabled() || grant() !== outstanding.epoch) return false;
      try {
        await DriveService.RecordPersonalChanges(id, changes, outstanding.epoch, versions);
      } catch (err) {
        if (run === revision) {
          for (const key in changes) {
            if (batches[key] === changes) {
              (pending ??= {})[key] = changes[key];
              batches[key] = pending;
            }
          }
          roaming.error = err instanceof Error ? err.message : String(err);
        }
        return false;
      }
      preferences.setItem(clockKey, String(lastVersion));
      const key = roamingEditKey(id);
      if (run !== revision && (id === owner || preferences.getItem(key) !== JSON.stringify(outstanding))) return true;
      for (const k in changes) {
        if (batches[k] !== changes) continue;
        delete outstanding.changes[k];
        delete outstanding.versions[k];
        delete batches[k];
      }
      // Lost cleanup receipts are idempotent on the native side. Replace
      // a stale outbox with an empty one if deletion alone was denied.
      if (Object.keys(outstanding.changes).length || !preferences.removeItem(key)) {
        preferences.setItem(key, JSON.stringify(outstanding));
      }
      return true;
    };
    const task: Promise<boolean> = (writing ? writing.then(save) : save()).finally(() => { if (writing === task) writing = undefined; });
    writing = task;
    return task;
  }
  function reset(leaving = false) {
    if (owner) {
      const state = playbackRoaming.get(owner);
      if (state?.sync === sync) {
        state.sync = state.flush = state.historyFailed = undefined;
        // Leave the owner's history timer in place, but never carry
        // workspace preferences to a different account or a new grant.
        if (leaving || (owner === account.value && (!enabled() || grant() !== outbox.epoch))) {
          takeScheduledHistory(state);
          playbackRoaming.delete(owner);
        } else if (state.active || retry || player.owner === owner) {
          scheduleOwnerHistory(owner, 500);
        }
      }
    }
    revision++;
    cancelRecovery?.();
    cancelRecovery = undefined;
    owner = "";
    window.clearTimeout(journalTimer);
    pending = undefined;
    latest = {};
    writing = undefined;
    editedDuringSync = undefined;
    window.clearTimeout(timer);
    next = retry = 0;
    Object.assign(roaming, { busy: false, manual: false, error: "", syncedAt: "" });
  }
  function sync(manual = false) {
    if (!canRun()) return;
    const state = playbackRoaming.get(owner);
    if (!state) return;
    if (state.active) {
      if (!manual) schedule(1500);
      else {
        const run = revision;
        void state.active.then(() => { if (run === revision && canRun()) void sync(true); });
      }
      return state.active;
    }
    state.checked = 0;
    window.clearTimeout(timer);
    next = 0;
    roaming.busy = true;
    state.active = exchange(owner, manual).finally(() => { state.active = undefined; });
    return state.active;
  }
  // A failed renewal can invalidate the login. Read locally without starting
  // a login action, resetting the retry timer or masking the original error.
  async function syncFailed(err: unknown) {
    const message = err instanceof Error ? err.message : String(err);
    roaming.error = message;
    const previous = personal.status;
    if (!previous || busy.value) return;
    const id = owner, run = revision, screen = accountKey();
    const state = await DriveService.PersonalState(id).catch(() => null);
    if (run !== revision || screen !== accountKey() || id !== account.value || busy.value || previous !== personal.status) return;
    if (state?.accountId !== id || (state.roaming && (state.roamingEpoch ?? "") !== grant())) return;
    personal.status = state;
    if (!state.signedIn && personal.dialog === "restore") personal.dialog = "";
    if (!state.roaming) personal.error = message;
  }
  async function exchange(id: string, manual: boolean) {
    const screen = accountKey(), run = revision;
    const current = () => run === revision && screen === accountKey() && id === account.value && enabled();
    let cancelled = false, exchanging = false;
    try {
      const journal = flush();
      if (journal && !await journal) throw new Error(roaming.error);
      if (!current()) return false;
      if (pending || writing) { schedule(1800); return false; }
      preferences.retryPortable();
      const before = snapshot();
      const edited = editedDuringSync = new Set<Key>();
      const state = playbackRoaming.get(id)!;
      takeScheduledHistory(state);
      exchanging = true;
      const call = manual ? DriveService.RecoverPersonal(id, before) : DriveService.SyncPersonal(id, before);
      if (manual) {
        roaming.manual = true;
        cancelRecovery = () => {
          if (cancelled) return;
          cancelled = true;
          void call.cancel();
        };
      }
      const result = await call;
      exchanging = false;
      if (!current() || cancelled) return false;
      if (result.status.accountId !== id || !result.status.roaming || (result.status.roamingEpoch ?? "") !== grant() || !result.preferences) {
        throw new Error(t("发生了意外错误"));
      }
      personal.status = result.status;
      personal.error = "";
      refreshRoamedPlays(id, result);
      const live = snapshot();
      // The Go side verifies the full schema before returning. Do not echo
      // incoming choices or overwrite a newer edit made during this request.
      applying = true;
      try {
        const remote = result.preferences as Snapshot;
        keys.forEach(<K extends Key>(key: K) => {
          if (!edited.has(key) && live[key] !== remote[key]) apply[key](remote[key]);
        });
      } finally { applying = false; }
      if (!preferences.portableSaved) throw new Error(t("已应用偏好，但无法完整保存到本机，重启后可能丢失。"));
      roaming.syncedAt = new Date().toISOString();
      state.checked = Date.now();
      if (!pending) roaming.error = "";
      retry = 0;
      return true;
    } catch (err) {
      if (!current()) return false;
      if (cancelled) {
        roaming.error = t("已取消");
        retry = 120_000;
        return false;
      }
      retry = Math.min(300_000, retry ? retry * 2 : 15_000);
      if (exchanging) {
        cancelRecovery = undefined;
        roaming.manual = false;
        await syncFailed(err);
      } else roaming.error = err instanceof Error ? err.message : String(err);
      return false;
    } finally {
      if (current()) {
        editedDuringSync = undefined;
        cancelRecovery = undefined;
        roaming.busy = roaming.manual = false;
        if (retry) schedule(retry);
        else if (player.owner === id && !player.state.paused) scheduleOwnerHistory(id, playbackSyncInterval);
        else if (workspaceActive.value && visible.value) schedule(120_000);
      }
    }
  }
  watch([generation, () => enabled() ? account.value : "", grant], ([, id, epoch]) => {
    reset();
    if (!id) return;
    owner = id;
    outbox = recoverEdits(id, epoch);
    if (Object.keys(outbox.changes).length) {
      pending = { ...outbox.changes };
      for (const key in pending) latest[key] = pending;
    }
    const state = playbackRoaming.get(id) ?? { checked: 0 };
    // A new callback fences history requests across a quick A → B → A switch.
    playbackRoaming.set(id, Object.assign(state, { sync, flush, historyFailed: (err: unknown) => syncFailed(err) }));
    if (workspaceActive.value || player.owner === id) schedule(0);
    else if (pending) void flush();
  }, { immediate: true, flush: "sync" });
  watch(snapshot, (values, previous) => {
    if (!enabled() || applying) return;
    let continuous = true;
    for (const k of keys) {
      if (values[k] === previous[k]) continue;
      editedDuringSync?.add(k);
      (pending ??= {})[k] = values[k];
      outbox.changes[k] = values[k];
      outbox.versions[k] = lastVersion = Math.max(Date.now() * 1000, lastVersion + 1);
      latest[k] = pending;
      if (k !== "opacity" && k !== "seek") continuous = false;
    }
    if (!pending) return;
    window.clearTimeout(journalTimer);
    outbox.version = `${writer}-${++editNumber}`;
    const staged = preferences.setItem(roamingEditKey(owner), JSON.stringify(outbox));
    if (continuous && staged) journalTimer = window.setTimeout(flush, 180);
    else void flush();
    schedule(1800);
  }, { flush: "sync" });
  watch([visible, workspaceActive], ([shown, open]) => {
    if (shown && open) schedule(0);
    else void flush();
  });
  window.addEventListener("pagehide", flush);
  window.addEventListener("blur", flush);
  const focus = () => {
    const age = Date.now() - (playbackRoaming.get(account.value)?.checked ?? 0);
    if (workspaceActive.value && (age < 0 || age > 30_000)) schedule(0);
  };
  window.addEventListener("focus", focus);
  watch(() => player.presentation, (value, previous) => {
    if (value === "off" && previous !== "off") void flush();
  });
  const stopSettings = Events.On("personal:settings", ({ data }) => { if (data === account.value) schedule(1800); });
  const online = () => { if (workspaceActive.value || player.owner === owner || retry) schedule(0); };
  window.addEventListener("online", online);
  syncNow = () => void sync(true);
  onBeforeUnmount(() => {
    void flush();
    reset(true);
    syncNow = undefined;
    stopSettings();
    window.removeEventListener("online", online);
    window.removeEventListener("pagehide", flush);
    window.removeEventListener("blur", flush);
    window.removeEventListener("focus", focus);
  });
}
