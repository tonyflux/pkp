import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { Account, DriveStatus, Entry } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { DriveService } from "../bindings/github.com/tonyflux/pkp/internal/services";
import AssistantComposer from "./components/AssistantComposer.vue";
import RelocateSheet from "./components/RelocateSheet.vue";
import { applyLanguage } from "./i18n";
import { accounts, assistant, closeRelocate, drive, relocate, ui } from "./store";

let app: App | undefined;
const originalScrollIntoView = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollIntoView");
let host: HTMLElement;
let picker: App | undefined;
let pickerHost: HTMLElement | undefined;

beforeEach(() => {
  drive.status = { configured: true, accountId: "a" } as DriveStatus;
  accounts.list = [{ id: "a", label: "Tony", login: "a@example.test" }] as Account[];
  ui.route = "assistant";
  ui.view = "all";
  ui.scope = "folder";
  drive.trail = [];
  drive.entries = [];
  drive.picked = [];
  assistant.scope = {};
  assistant.prompt = "";
});

afterEach(() => {
  app?.unmount();
  picker?.unmount();
  picker = undefined;
  pickerHost?.remove();
  pickerHost = undefined;
  closeRelocate();
  app = undefined;
  host?.remove();
  document.querySelectorAll('.scope-menu').forEach((menu) => menu.remove());
  assistant.prompt = "";
  void applyLanguage("zh-Hans", "zh-Hans");
  assistant.scope = {};
  drive.status = null;
  drive.trail = [];
  drive.entries = [];
  drive.picked = [];
  accounts.list = [];
  vi.restoreAllMocks();
  if (originalScrollIntoView) Object.defineProperty(HTMLElement.prototype, "scrollIntoView", originalScrollIntoView);
  else delete (HTMLElement.prototype as Partial<HTMLElement>).scrollIntoView;
});

function mount(compact = false) {
  assistant.prompt = "";
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(AssistantComposer, { compact });
  app.mount(host);
  const input = host.querySelector<HTMLTextAreaElement>("textarea")!;
  vi.spyOn(host.querySelector<HTMLFormElement>("form")!, "getBoundingClientRect").mockReturnValue({ x: 50, y: 500, left: 50, right: 700, top: 500, bottom: 600, width: 650, height: 100, toJSON() {} });
  input.focus();
  return input;
}

async function type(input: HTMLTextAreaElement, text: string) {
  input.value = text;
  input.dispatchEvent(new Event("input", { bubbles: true }));
  await nextTick();
}

function key(input: HTMLTextAreaElement, value: string, options: KeyboardEventInit = {}) {
  const event = new KeyboardEvent("keydown", { key: value, bubbles: true, cancelable: true, ...options });
  input.dispatchEvent(event);
  return event;
}

function commands() {
  return Array.from(host.querySelectorAll<HTMLElement>('[aria-label="快捷指令"] [role="option"]')).map((el) => el.textContent?.trim());
}

describe("Assistant slash commands", () => {
  it.each([false, true])("filters labels and descriptions in both composer layouts (compact=%s)", async (compact) => {
    const input = mount(compact);
    await type(input, "/");
    expect(commands()).not.toContainEqual(expect.stringContaining("/subtitles"));
    await type(input, "/清洗");
    expect(commands()).toHaveLength(1);
    expect(commands()[0]).toContain("清洗冗余文件名");
    await type(input, "/emoji");
    expect(commands()).toHaveLength(1);
    expect(commands()[0]).toContain("清洗冗余文件名");
    await type(input, "/字幕");
    expect(commands()).toHaveLength(0);
    expect(host.textContent).toContain("没有匹配的快捷指令");
    expect(key(input, "Enter").defaultPrevented).toBe(true);
    expect(input.value).toBe("/字幕");
    await type(input, "/清");
    expect(commands()).toHaveLength(1);
  });

  it("matches translated text and unified English commands without case sensitivity", async () => {
    const input = mount();
    await applyLanguage("en", "en");
    await type(input, "/EMOJI");
    let rows = host.querySelectorAll('[aria-label="Slash commands"] [role="option"]');
    expect(rows).toHaveLength(1);
    expect(rows[0].querySelector(".cmd-tag")?.textContent).toBe("/clean");
    expect(rows[0].textContent).toContain("Clean noisy filenames");

    await type(input, "/OFF");
    rows = host.querySelectorAll('[aria-label="Slash commands"] [role="option"]');
    expect(rows).toHaveLength(1);
    expect(rows[0].querySelector(".cmd-tag")?.textContent).toBe("/offline");
    expect(rows[0].textContent).toContain("Cloud Add & retry");
  });

  it("navigates and selects a command without submitting, including after composition", async () => {
    const input = mount();
    const scroll = vi.fn();
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: scroll });
    await type(input, "/");
    expect(key(input, "Enter", { isComposing: true }).defaultPrevented).toBe(false);
    expect(input.value).toBe("/");
    expect(key(input, "ArrowDown").defaultPrevented).toBe(true);
    await nextTick();
    expect(scroll).toHaveBeenCalled();
    const active = host.querySelector('[role="option"][aria-selected="true"]')!;
    expect(active.textContent).toContain("清洗冗余文件名");
    expect(input.getAttribute("aria-activedescendant")).toBe(active.id);
    expect(key(input, "Enter").defaultPrevented).toBe(true);
    await nextTick();
    expect(input.value).toBe("清洗当前目录下带有推广后缀或表情符号的视频文件名，按主题归类");
    expect(host.querySelector('[aria-label="快捷指令"]')).toBeNull();
  });

  it("keeps free text, Escape and the toolbar button usable", async () => {
    const input = mount();
    await type(input, "/未匹配");
    expect(key(input, "Escape").defaultPrevented).toBe(true);
    await nextTick();
    expect(host.querySelector('[aria-label="快捷指令"]')).toBeNull();
    expect(input.value).toBe("/未匹配");
    await type(input, "普通问题");
    host.querySelector<HTMLButtonElement>('button[title="快捷指令"]')!.click();
    await nextTick();
    expect(document.activeElement).toBe(input);
    expect(commands()).toContainEqual(expect.stringContaining("/organize"));
    await type(input, "/整理\n附加说明");
    expect(host.querySelector('[aria-label="快捷指令"]')).toBeNull();
    expect(input.value).toBe("/整理\n附加说明");
  });
});

describe("Assistant scope menu", () => {
  it.each([false, true])("skips unavailable options and opens a folder picker without changing the draft (compact=%s)", async (compact) => {
    const input = mount(compact);
    await type(input, "整理@");
    await nextTick();
    const menu = document.querySelector<HTMLElement>('[aria-label="引用范围"]')!;
    const options = menu.querySelectorAll<HTMLButtonElement>('[role="option"]');
    expect(options).toHaveLength(4);
    expect(options[1].getAttribute("aria-disabled")).toBe("true");
    expect(options[1].textContent).toContain("当前没有可用的文件夹");
    expect(options[2].textContent).toContain("请先在文件页选择项目");
    expect(key(input, "Enter", { isComposing: true }).defaultPrevented).toBe(false);
    expect(key(input, "ArrowDown").defaultPrevented).toBe(true);
    await nextTick();
    expect(input.getAttribute("aria-activedescendant")).toBe(options[3].id);
    expect(key(input, "Enter").defaultPrevented).toBe(true);
    await nextTick();
    expect(relocate.mode).toBe("assistant");
    expect(assistant.prompt).toBe("整理@");
    closeRelocate();
    expect(assistant.scope).toEqual({});
    expect(assistant.prompt).toBe("整理@");
  });

  it("uses one menu from both buttons and snapshots the current folder", async () => {
    drive.trail = [{ id: "folder", name: "影视" }];
    const input = mount();
    const scope = host.querySelector<HTMLButtonElement>('[aria-label="助手范围"]')!;
    scope.click(); await nextTick(); await nextTick();
    const menu = document.querySelector<HTMLElement>('[aria-label="引用范围"]')!;
    expect(menu.textContent).toContain("影视");
    (menu.querySelectorAll<HTMLButtonElement>('[role="option"]')[1]).click(); await nextTick();
    expect(assistant.scope).toEqual({ folder: [{ id: "folder", name: "影视" }] });
    drive.trail[0].name = "改名";
    expect(assistant.scope.folder?.[0].name).toBe("影视");
    expect(scope.textContent).toContain("影视");
    host.querySelector<HTMLButtonElement>('button[title="选择范围"]')!.click(); await nextTick(); await nextTick();
    expect(document.querySelector('[aria-label="引用范围"]')).not.toBeNull();
    expect(document.activeElement).toBe(input);
    expect(key(input, "Escape").defaultPrevented).toBe(true);
    await nextTick();
    expect(document.querySelector('[aria-label="引用范围"]')).toBeNull();
  });

  it("snapshots picked entries and does not silently widen to the drive", async () => {
    drive.entries = [{ id: "v", name: "影片", folder: false, category: "video" } as Entry];
    drive.picked = ["v"];
    const input = mount();
    await type(input, "查找@"); await nextTick();
    const selected = document.querySelectorAll<HTMLButtonElement>('[aria-label="引用范围"] [role="option"]')[2];
    selected.click(); await nextTick();
    expect(input.value).toBe("查找");
    expect(assistant.scope).toEqual({ entries: [{ id: "v", name: "影片", folder: false }] });
    drive.entries[0].name = "改名";
    drive.picked = [];
    expect(assistant.scope.entries?.[0].name).toBe("影片");
    expect(host.querySelector('[aria-label="助手范围"]')?.textContent).toContain("已选 1 项");
  });

  it("retains a typed mention on cancel and removes it only after folder confirmation", async () => {
    vi.spyOn(DriveService, "SyncFolders").mockResolvedValue([]);
    const input = mount();
    pickerHost = document.createElement("div"); document.body.append(pickerHost);
    picker = createApp(RelocateSheet); picker.mount(pickerHost); await nextTick();
    await type(input, "整理@"); await nextTick();
    document.querySelectorAll<HTMLButtonElement>('[aria-label="引用范围"] [role="option"]')[3].click();
    await nextTick(); await nextTick();
    const dialog = document.querySelector<HTMLElement>('[aria-label="选择处理范围"]')!;
    const cancel = Array.from(dialog.querySelectorAll<HTMLButtonElement>("button")).find((button) => button.textContent?.trim() === "取消")!;
    cancel.click(); await nextTick();
    expect(input.value).toBe("整理@");
    expect(assistant.scope).toEqual({});
    host.querySelector<HTMLButtonElement>('[aria-label="助手范围"]')!.click(); await nextTick(); await nextTick();
    document.querySelectorAll<HTMLButtonElement>('[aria-label="引用范围"] [role="option"]')[3].click();
    await nextTick(); await nextTick();
    await vi.waitFor(() => expect(relocate.loading).toBe(false));
    const confirm = Array.from(document.querySelectorAll<HTMLButtonElement>('[aria-label="选择处理范围"] button')).find((button) => button.textContent?.trim() === "选择这个文件夹")!;
    confirm.click(); await nextTick();
    expect(input.value).toBe("整理");
    expect(assistant.scope).toEqual({});
  });
});
