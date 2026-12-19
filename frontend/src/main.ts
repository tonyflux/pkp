import { createApp } from "vue";
import { Events } from "@wailsio/runtime";
import App from "./App.vue";
import MenuBarWindow from "./MenuBarWindow.vue";
import EdgeDockWindow from "./EdgeDockWindow.vue";
import PlayerWindow from "./PlayerWindow.vue";
import ViewerWindow from "./ViewerWindow.vue";
import * as store from "./store";
import "./style.css";

declare global {
  interface Window {
    // Dev only: lets a browser session drive the store (simulate a playback
    // session, select files) without a native player behind it.
    pkp?: typeof store;
  }
}

if (import.meta.env.DEV) window.pkp = store;

// UI language, in every window; the last choice draws the first frame.
void store.watchLanguage();

// Secondary windows share the entry point, not the main browsing state.
createApp(
  store.inEdgeDockWindow
    ? EdgeDockWindow
    : store.inMenuBarWindow
      ? MenuBarWindow
      : store.inPlayerWindow
        ? PlayerWindow
        : store.inViewerWindow
          ? ViewerWindow
          : App,
).mount("#app");

if (!store.inEdgeDockWindow && !store.inMenuBarWindow && !store.inPlayerWindow && !store.inViewerWindow) {
  void Events.Emit("main:mounted", null).catch((err) => console.warn("main: mount notification", err));
}
