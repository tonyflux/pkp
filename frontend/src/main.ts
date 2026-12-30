import { invoke } from "./startup-runtime";
import { createApp } from "vue";
import { mountMain } from "./startup";
import { DriveService } from "../bindings/github.com/tonyflux/pkp/internal/services";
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

const startup = window.pkpStartup;
startup?.progress("entry");

// UI language, in every window; the last choice draws the first frame.
void store.watchLanguage();

// Keep imports in separate functions: Vite can merge ternary imports into
// one preload list, loading the workspace CSS instead of the window's own.
const roots = {
  viewer: () => import("./ViewerWindow.vue"),
  player: () => import("./PlayerWindow.vue"),
  menubar: () => import("./MenuBarWindow.vue"),
  edgedock: () => import("./EdgeDockWindow.vue"),
  main: () => import("./MainWindow.vue"),
};
const role = store.inViewerWindow ? "viewer" : store.inEdgeDockWindow ? "edgedock"
  : store.inMenuBarWindow ? "menubar" : store.inPlayerWindow ? "player" : "main";
if (role === "main" && store.mainPage) {
  void mountMain(roots.main, store.mainPage, invoke, startup);
} else {
  void roots[role]().then(({ default: component }) => {
    createApp(component).mount("#app");
  }).catch(error => {
    if (role !== "viewer" && role !== "player") throw error;
    // A missing entry chunk fails before the component can report its mount.
    console.error(error);
    return DriveService.ContentReady(false);
  });
}
