import { createApp, type Component } from "vue";

export type MainSurface = "visible" | "locked" | "dormant";

// The inline bootstrap runs even if this module or a dependency fails to load.
declare global {
  interface Window {
    pkpStartup?: {
      readonly failed: boolean;
      readonly bridge: boolean;
      probe: (event: string) => Promise<boolean>;
      progress: (stage: string) => void;
      runtime: (invoke: (message: string) => void) => void;
      report: (stage: string, error: unknown) => void;
      finish: () => void;
    };
  }
}

export async function mountMain(
  load: () => Promise<{ default: Component }>, page: number,
  invoke: (message: string) => void, startup: Window["pkpStartup"],
) {
  if (startup?.failed) return;
  // Each newer surface also proves the shell mounted. Only a native message
  // can establish readiness; the HTTP response just stops redundant retries.
  let revision = 0;
  const announce = (phase: MainSurface | "shell") => {
    const ticket = ++revision;
    const delays = [200, 500, 1000];
    let attempted = false;
    const send = (attempt: number) => {
      if (ticket !== revision || startup?.failed) return;
      if (startup && !startup.bridge) return;
      try {
        invoke(`pkp:startup:${page}:${phase}`);
        attempted = true;
      } catch (error) {
        if (!attempted && attempt === delays.length) startup?.report("bridge", error);
      }
      if (!startup) return;
      if (attempted) void startup.probe(`probe:${phase}`).then(ok => {
        if (ok && ticket === revision) revision++;
      });
      if (attempt < delays.length) window.setTimeout(() => send(attempt + 1), delays[attempt]);
    };
    send(0);
  };

  let stage = "import";
  try {
    const { default: component } = await load();
    if (startup?.failed) return;
    startup?.progress("component");
    stage = "mount";
    let failed = false, visible = false;
    const app = createApp(component, {
      onSurface(phase: MainSurface) {
        if (visible || failed || startup?.failed) return;
        announce(phase);
        if (phase === "visible") {
          visible = true;
          app.config.errorHandler = undefined;
          if (startup) window.setTimeout(startup.finish, 0);
        }
      },
    });
    // A production Vue setup/render failure may only be logged. Cover the
    // actual async workspace and lock, not just their empty parent component.
    app.config.errorHandler = (error, _, info) => {
      // A locked page may stay up indefinitely. An unrelated click or
      // watcher rejection is not proof the root failed to render.
      if (info === "native event handler" || info === "component event handler" || info === "watcher callback" || /#runtime-(3|5|6)$/.test(info)) {
        startup?.report("error", error);
        return;
      }
      failed = true;
      startup?.report("mount", error);
    };
    const root = document.getElementById("app");
    if (!root) throw new Error("Missing application root");
    app.mount(root);
    if (failed || startup?.failed) return;
    startup?.progress("mount");
    if (!revision) announce("shell");
  } catch (error) {
    startup?.report(stage, error);
  }
}
