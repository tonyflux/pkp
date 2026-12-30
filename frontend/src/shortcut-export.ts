import { Events, type CancellablePromise } from "@wailsio/runtime";
import { DriveService, type Entry, type ShortcutProgress, type ShortcutReport } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { onWindows } from "./dom";
import { pickLocalDirectory } from "./folderdialog";
import { t } from "./i18n";
import { accountKey, accounts, appLocked, entryAccount, notify, ui } from "./store";
import { mainPage } from "./windowRole";

let serial = 0;

function reason(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error ?? "");
  return message.trim() || t("发生了意外错误");
}

// Keep awaiting the original RPC: cancelling its promise would lose the receipt.
export async function cancelShortcutExport() {
  const task = ui.shortcutExport;
  if (!task?.id || task.stopping || appLocked.value) return;
  task.stopping = true;
  try {
    await DriveService.CancelShortcutExport(task.id);
  } catch (error) {
    if (ui.shortcutExport !== task || appLocked.value) return;
    task.stopping = false;
    notify(t("无法取消快捷方式创建：{error}", { error: reason(error) }), "error", accountKey());
  }
}

// The native picker can outlive the selection or even the foreground account.
export async function exportShortcuts(entries: Entry[]) {
  if (!entries.length || ui.shortcutExport || accounts.switching || appLocked.value) return;
  const screen = accountKey();
  const names = new Array<string>(entries.length);
  const items = entries.map((entry, i) => {
    names[i] = entry.name;
    return { account: entryAccount(entry), id: entry.id };
  });
  let directory = "";
  let unsubscribe: (() => void) | undefined;
  let request: CancellablePromise<ShortcutReport> | undefined;
  ui.shortcutExport = {
    id: 0, done: 0, total: items.length, stopping: false,
    discard() {
      finish();
      if (!request) return;
      // A transport cancellation can race registration of the batch in Go.
      if (!appLocked.value) void DriveService.CancelShortcutExport(task.id).catch(() => undefined);
      void request.cancel();
    },
  };
  const task = ui.shortcutExport;
  window.addEventListener("pagehide", task.discard);
  function finish() {
    if (ui.shortcutExport !== task) return;
    ui.shortcutExport = null;
    window.removeEventListener("pagehide", task.discard);
    unsubscribe?.();
  }

  try {
    directory = await pickLocalDirectory({ Title: t("选择快捷方式保存目录") });
    if (!directory || ui.shortcutExport !== task) return;
    // Each main document owns a disjoint range, including after a reload.
    task.id = mainPage * 2 ** 32 + ++serial;
    if (items.length > 1) {
      unsubscribe = Events.On("shortcut:progress", ({ data }: { data: ShortcutProgress }) => {
        if (data.id === task.id && data.done > task.done) task.done = data.done;
      });
    }
    request = DriveService.ExportShortcuts(task.id, items, directory);
    const { created, processed, stopped, cancelled, filename, failedIndex, error } = await request;
    if (ui.shortcutExport !== task) return;
    if (created && !filename.trim()) {
      notify(t("未返回快捷方式文件名"), "error", screen);
      return;
    }
    if (stopped || created !== items.length) {
      let message = t("已创建 {created} 个快捷方式，失败 {failed} 个，未处理 {remaining} 个", {
        created, failed: processed - created, remaining: items.length - processed,
      });
      if (stopped) message += ` · ${stopped}`;
      if (created === 1) message += ` · ${filename}`;
      if (created && !stopped) message += ` · ${directory}`;
      if (failedIndex >= 0) message += ` · ${t("首个失败项：{name}：{error}", { name: names[failedIndex], error: reason(error) })}`;
      notify(message, cancelled && failedIndex < 0 ? "info" : "error", screen);
    } else {
      const message = created === 1 ? t("已创建快捷方式：{name}", { name: filename }) : t("已创建 {n} 个快捷方式", { n: created });
      notify(onWindows ? `${message} · ${directory}` : message, "success", screen);
    }
  } catch (error) {
    if (ui.shortcutExport !== task) return;
    const message = directory ? t("无法确认快捷方式创建结果：{error}", { error: reason(error) }) : t("无法选择保存目录：{error}", { error: reason(error) });
    notify(message, "error", screen);
  } finally {
    finish();
  }
}
