import { Events } from "@wailsio/runtime";
import { shallowRef, type Ref } from "vue";

// Retry only portable settings, never arbitrary localStorage writes. A newer
// choice replaces an older failure even if the in-memory value is unchanged.
const unsaved = new Map<string, string>();

// Account-specific outbox. A synchronous write here survives an exit before
// the main WebView gets a response from RecordPersonalChanges.
export function roamingEditKey(account: string) { return `pkp.roamingEdits.${account}`; }

// Only for preferences that still work in memory. Explicit saves must report failures.
// Access the getter inside each try: a restricted webview can throw before getItem.
export const preferences = {
  getItem(key: string): string | null {
    try { return window.localStorage.getItem(key); } catch { return null; }
  },
  setItem(key: string, value: string): boolean {
    try { window.localStorage.setItem(key, value); return true; } catch { return false; }
  },
  setPortable(key: string, value: string): boolean {
    const saved = preferences.setItem(key, value);
    if (saved) unsaved.delete(key);
    else unsaved.set(key, value);
    return saved;
  },
  retryPortable() {
    for (const [key, value] of unsaved) preferences.setPortable(key, value);
  },
  get portableSaved() { return unsaved.size === 0; },
  removeItem(key: string): boolean {
    try { window.localStorage.removeItem(key); return true; } catch { return false; }
  },
};

// Both pages can reload independently. Ask once for all three settings; a reply
// carries the original writers, not the window that happened to keep them alive.
const event = "player:preferences";
const role = new URLSearchParams(location.search).get("window") ?? "main";
const peer = role === "main" ? "player" : role === "player" ? "main" : null;
type Choice = { revision: number; writer: string; value: unknown; unsaved?: boolean };
const choices: Record<string, Choice> = {};
const receivers = new Map<string, (choice: Choice, snapshot?: boolean) => void>();
const page = Number(document.documentElement.dataset.pkpPage || 0);
let peerPage: number | undefined;
let paired = false;

function send(message: object) {
  void Events.Emit(event, { from: role, page, to: peerPage, ...message }).catch((err) => console.warn("player: preference sync", err));
}

function connect() {
  // The host numbers documents independently per role. Compare only with
  // the last sender of that role, never another webview's clock.
  Events.On(event, ({ data }) => {
    if (data?.from !== peer || !Number.isSafeInteger(data.page) || data.page <= 0) return;
    if (data.request === true) {
      if (peerPage !== undefined && data.page <= peerPage) return;
      peerPage = data.page;
      paired = true;
      return send({ choices });
    }
    // A live edit can overtake its snapshot, but never cross a page reload.
    if (data.to !== page || (peerPage !== undefined && data.page < peerPage)) return;
    if (data.choices === undefined) {
      if (data.writer === peer) receivers.get(data.key)?.(data);
      return;
    }
    if (!data.choices || typeof data.choices !== "object") return;
    // Crossed startup snapshots are concurrent edits, not a reason to echo.
    peerPage = data.page;
    for (const [key, receive] of receivers) {
      const choice = data.choices[key];
      if (choice) receive(choice, !paired);
    }
    paired = true;
  });
  send({ request: true });
}

export function sharePlaybackPreference<T>(
  key: string, parse: (raw: string | null) => T, valid: (value: T) => boolean, encode: (value: T) => string = String,
) {
  const raw = preferences.getItem(key);
  const state: Ref<T> = shallowRef(parse(raw));
  // An explicit edit beats a saved value, which beats a storage-less default.
  choices[key] = { revision: raw === null ? -1 : 0, writer: role, value: state.value };
  let lastSave: string | null = null;

  function persist(encoded: string) {
    lastSave = preferences.setPortable(key, encoded) ? encoded : null;
  }

  function publish() {
    send({ key, ...choices[key] });
  }

  if (peer && page) {
    receivers.set(key, (incoming, snapshot) => {
      const { revision, writer } = incoming;
      const value = incoming.value as T;
      if (!Number.isSafeInteger(revision) || revision < -1 || revision >= Number.MAX_SAFE_INTEGER) return;
      if ((writer !== role && writer !== peer) || !valid(value)) return;
      const current = choices[key];
      // An edit before pairing belongs after the startup snapshot, including
      // updates that overtook the reply. Publish it just once on pairing.
      if (!paired && current.writer === role && current.revision > 0) {
        current.revision = Math.max(current.revision, revision + 1);
        if (snapshot) publish();
        return;
      }
      // Per-setting logical clocks: main wins concurrent edits at the same count.
      const newer = revision > current.revision || (revision === current.revision && writer === "main" && current.writer !== writer);
      if (!newer) {
        // The requester alone may have access to a stored preference.
        if (snapshot && current.writer === role && current.revision === 0 && encode(value) !== encode(state.value)) publish();
        return;
      }
      if (role === "main" && writer === "player" && revision > 0 && incoming.unsaved) {
        // The player can write to a restricted store or disappear before it
        // can retry. The coordinator owns the durable copy of the winner.
        const encoded = encode(value);
        if (preferences.getItem(key) !== encoded) persist(encoded);
        else {
          lastSave = encoded;
          unsaved.delete(key);
        }
      } else if (unsaved.has(key)) {
        const encoded = encode(value);
        if (preferences.getItem(key) === encoded) unsaved.delete(key);
        else unsaved.set(key, encoded);
      } else if (lastSave !== null) {
        // Repair a concurrent loser's write, not a newer choice already saved by the peer.
        if (preferences.getItem(key) !== lastSave) lastSave = null;
        else {
          const encoded = encode(value);
          if (lastSave !== encoded) persist(encoded);
        }
      }
      choices[key] = { revision, writer, value };
      state.value = value;
    });
    if (receivers.size === 1) connect();
  }

  function save(value: T) {
    if (state.value === value) return;
    state.value = value;
    persist(encode(value));
    const revision = Math.max(0, choices[key].revision) + 1;
    choices[key] = { revision, writer: role, value, unsaved: lastSave === null };
    if (paired) publish();
  }
  return [state, save] as const;
}
