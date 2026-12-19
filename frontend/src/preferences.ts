import { Events } from "@wailsio/runtime";
import type { Ref } from "vue";

// Only for preferences that still work in memory. Explicit saves must report failures.
// Access the getter inside each try: a restricted webview can throw before getItem.
export const preferences = {
  getItem(key: string): string | null {
    try { return window.localStorage.getItem(key); } catch { return null; }
  },
  setItem(key: string, value: string): boolean {
    try { window.localStorage.setItem(key, value); return true; } catch { return false; }
  },
  removeItem(key: string): boolean {
    try { window.localStorage.removeItem(key); return true; } catch { return false; }
  },
};

// A popout may open after a failed write, or have no storage access even when
// the main window can save. Only explicit changes publish; receivers never write back.
export function sharePlaybackPreference<T>(key: string, state: Ref<T>, valid: (value: T) => boolean, encode: (value: T) => string = String) {
  const role = new URLSearchParams(location.search).get("window") ?? "main";
  const event = `player:preference:${key}`;
  let revision = 0;
  let lastWriter = "player";

  function send(request = false) {
    const data = request ? "sync" : { from: role, revision, value: state.value };
    void Events.Emit(event, data).catch((err) => console.warn("player: preference sync", err));
  }

  if (role === "main" || role === "player") {
    const peer = role === "main" ? "player" : "main";
    Events.On(event, ({ data }) => {
      if (role === "main" && data === "sync") return send();
      if (data?.from !== peer || !Number.isSafeInteger(data.revision) || !valid(data.value)) return;
      // Ignore delayed updates; main wins ties, including the initial snapshot.
      if (data.revision < revision || (data.revision === revision && (lastWriter === "main" || peer === "player"))) return;
      revision = data.revision;
      lastWriter = peer;
      state.value = data.value;
    });
    if (role === "player") send(true);
  }

  return (value: T) => {
    state.value = value;
    preferences.setItem(key, encode(value));
    // Compare across newly opened windows, even before the initial reply arrives.
    revision = Math.max(Date.now(), revision + 1);
    lastWriter = role;
    send();
  };
}
