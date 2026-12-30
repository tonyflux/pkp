import { invoke } from "./startup-runtime";
import { createApp } from "vue";
import { Events } from "@wailsio/runtime";
import { mountMain } from "./startup";
import { DriveService } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { applyLanguageState, prepareLanguage } from "./i18n";
import type * as store from "./store";
import { mainPage, windowRole as role } from "./windowRole";
import "./style.css";

declare global {
  interface Window {
    // Dev only: lets a browser session drive the store (simulate a playback
    // session, select files) without a native player behind it.
    pkp?: typeof store;
  }
}

const startup = window.pkpStartup;
startup?.progress("entry");

// The host can be locked. Never wait for its Language RPC before mounting
// the lock screen, and never let a late reply undo a more recent event.
const languageReady = prepareLanguage();
let languageChanged = false;
Events.On("language:state", ({ data }) => {
  languageChanged = true;
  void applyLanguageState(data);
});
void DriveService.Language().then(state => {
  if (!languageChanged) return applyLanguageState(state);
}).catch(err => console.warn("language: unread", err));

// Keep imports in separate functions: Vite can merge ternary imports into
// one preload list, loading the workspace CSS instead of the window's own.
const roots = {
  viewer: () => import("./ViewerWindow.vue"),
  player: () => import("./PlayerWindow.vue"),
  menubar: () => import("./MenuBarWindow.vue"),
  edgedock: () => import("./EdgeDockWindow.vue"),
  main: () => import("./MainWindow.vue"),
};
async function loadRoot() {
  const [root] = await Promise.all([roots[role](), languageReady]);
  // The dev harness must not pull the workspace into either utility window.
  if (import.meta.env.DEV && role !== "menubar" && role !== "edgedock") window.pkp = await import("./store");
  return root;
}

if (mainPage) {
  void mountMain(loadRoot, mainPage, invoke, startup);
} else {
  void loadRoot().then(({ default: component }) => {
    createApp(component).mount("#app");
  }).catch(error => {
    if (role !== "viewer" && role !== "player") throw error;
    // A missing entry chunk fails before the component can report its mount.
    console.error(error);
    return DriveService.ContentReady(false);
  });
}
