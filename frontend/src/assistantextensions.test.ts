import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, reactive, type App } from "vue";

const backend = vi.hoisted(() => ({
  skills: vi.fn(),
  servers: vi.fn(),
  settings: vi.fn(),
  state: null as unknown as { extensionSelection: null | { skills: string[]; servers: string[] } },
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({ DriveService: { AISkillsSettings: backend.skills, AIMCPServers: backend.servers } }));
vi.mock("./store", () => {
  backend.state = reactive({ extensionSelection: null as null | { skills: string[]; servers: string[] } });
  return { assistant: backend.state, openSettings: backend.settings };
});
import AssistantExtensions from "./components/AssistantExtensions.vue";

let app: App | undefined;
const settle = async () => { for (let i = 0; i < 8; i++) { await Promise.resolve(); await nextTick(); } };
function deferred<T>() {
  return (Promise as PromiseConstructor & { withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void } }).withResolvers<T>();
}
function button(text: string) {
  const found = Array.from(document.querySelectorAll("button")).find((el) => el.textContent?.includes(text));
  if (!found) throw new Error(`missing button ${text}`);
  return found;
}
afterEach(() => { app?.unmount(); app = undefined; document.body.replaceChildren(); backend.state.extensionSelection = null; vi.resetAllMocks(); });

describe("Assistant conversation extensions", () => {
  it("shows enabled count immediately without clicking, saves custom subsets, and resets cleanly", async () => {
    backend.skills.mockResolvedValue({
      path: "/skills",
      skills: [
        { name: "media", description: "rules", enabled: true },
        { name: "off", description: "off", enabled: false },
        { name: "broken", description: "", enabled: true },
      ],
      problems: ["broken"],
    });
    backend.servers.mockResolvedValue([{ name: "search", enabled: true }, { name: "offline", enabled: false }]);
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(AssistantExtensions, { disabled: false });
    app.mount(host);
    await settle();

    const trigger = button("扩展");
    expect(trigger.textContent).toContain("· 3");
    expect(trigger.classList.contains("active")).toBe(true);

    trigger.click();
    await settle();
    expect(document.body.textContent).toContain("broken");
    expect(document.body.textContent).not.toContain("offline");
    const media = Array.from(document.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) => input.value === "media")!;
    media.click();
    button("完成").click();
    await settle();
    expect(backend.state.extensionSelection).toEqual({ skills: ["broken"], servers: ["search"] });
    expect(trigger.textContent).toContain("· 2/3");

    // Re-checking all enabled items restores automatic default (null).
    trigger.click();
    await settle();
    Array.from(document.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) => input.value === "media")!.click();
    button("完成").click();
    await settle();
    expect(backend.state.extensionSelection).toBeNull();
    expect(trigger.textContent).toContain("· 3");

    // Custom selection can also be reset via "恢复全部启用".
    trigger.click();
    await settle();
    Array.from(document.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) => input.value === "media")!.click();
    button("完成").click();
    await settle();
    expect(backend.state.extensionSelection).toEqual({ skills: ["broken"], servers: ["search"] });
    trigger.click();
    await settle();
    button("恢复全部启用").click();
    await settle();
    expect(backend.state.extensionSelection).toBeNull();
  });

  it("opens extension settings from the extension selector", async () => {
    backend.skills.mockResolvedValue({ path: "", skills: [], problems: [] });
    backend.servers.mockResolvedValue([]);
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(AssistantExtensions, { disabled: false });
    app.mount(host);
    await settle();
    button("扩展").click();
    await settle();
    button("管理扩展").click();
    await settle();
    expect(backend.settings).toHaveBeenCalledWith("ai-extensions");
  });

  it("ignores an earlier opening after reopening and changing choices", async () => {
    const older = deferred<unknown>();
    const config = { path: "/skills", skills: [{ name: "media", description: "rules", enabled: true }], problems: [] };
    backend.skills.mockResolvedValueOnce(config).mockReturnValueOnce(older.promise).mockResolvedValueOnce(config);
    backend.servers.mockResolvedValue([{ name: "search", enabled: true }]);
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(AssistantExtensions, { disabled: false });
    app.mount(host);
    await settle();

    button("扩展").click();
    await settle();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await settle();
    button("扩展").click();
    await settle();
    document.querySelector<HTMLInputElement>('input[value="media"]')!.click();
    older.resolve(config);
    await settle();
    expect(document.querySelector<HTMLInputElement>('input[value="media"]')!.checked).toBe(false);
    button("完成").click();
    await settle();
    expect(backend.state.extensionSelection).toEqual({ skills: [], servers: ["search"] });
  });

  it("does not let an old failure finish a newer opening", async () => {
    const older = deferred<unknown>();
    const newer = deferred<unknown>();
    backend.skills
      .mockResolvedValueOnce({ path: "/skills", skills: [], problems: [] })
      .mockReturnValueOnce(older.promise)
      .mockReturnValueOnce(newer.promise);
    backend.servers.mockResolvedValue([]);
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(AssistantExtensions, { disabled: false });
    app.mount(host);
    await settle();

    button("扩展").click();
    await settle();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await settle();
    button("扩展").click();
    await settle();
    older.reject(new Error("old failure"));
    await settle();
    expect(document.querySelector('[role="status"]')).not.toBeNull();
    expect(document.body.textContent).not.toContain("old failure");
    expect(button("完成").disabled).toBe(true);
    newer.resolve({ path: "/skills", skills: [], problems: [] });
    await settle();
    expect(button("完成").disabled).toBe(false);
  });

  it("hides the empty-skills hint when broken enabled skills are present", async () => {
    backend.skills.mockResolvedValue({ path: "/skills", skills: [], problems: ["broken"] });
    backend.servers.mockResolvedValue([]);
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(AssistantExtensions, { disabled: false });
    app.mount(host);
    await settle();
    button("扩展").click();
    await settle();
    expect(document.body.textContent).toContain("broken");
    expect(document.body.textContent).not.toContain("没有启用的技能。");
  });
});
