import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, type App } from "vue";
import type { Dialogs } from "@wailsio/runtime";

const backend = vi.hoisted(() => ({ search: vi.fn(), source: vi.fn(), preview: vi.fn(), readFile: vi.fn(), install: vi.fn(), cancel: vi.fn(), open: vi.fn(), settings: vi.fn(), setPath: vi.fn(), setDefaultPath: vi.fn(), setEnabled: vi.fn(), readSkill: vi.fn(), prepareRemoval: vi.fn(), trashSkill: vi.fn(), checkUpdates: vi.fn(), prepareUpgrade: vi.fn(), upgradeReadFile: vi.fn(), applyUpgrade: vi.fn(), notify: vi.fn() }));
const pickFolder = vi.hoisted(() => vi.fn<(options: Dialogs.OpenFileDialogOptions) => Promise<string>>());
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  DriveService: { AISkillCatalogSearch: backend.search, AISkillCatalogSource: backend.source, AISkillCatalogPreview: backend.preview, AISkillCatalogReadFile: backend.readFile, AISkillCatalogInstall: backend.install, AICancel: backend.cancel, AIInspectSkills: backend.settings, AISkillsSettings: backend.settings, SetAISkillsPath: backend.setPath, SetAISkillsDefaultPath: backend.setDefaultPath, SetAISkillEnabled: backend.setEnabled, AIReadSkill: backend.readSkill, AIPrepareSkillRemoval: backend.prepareRemoval, AITrashSkill: backend.trashSkill, AICheckSkillUpdates: backend.checkUpdates, AIPrepareSkillUpgrade: backend.prepareUpgrade, AISkillUpgradeReadFile: backend.upgradeReadFile, AIApplySkillUpgrade: backend.applyUpgrade },
}));
vi.mock("@wailsio/runtime", () => ({ Browser: { OpenURL: backend.open }, Dialogs: { OpenFile: pickFolder }, System: { IsDesktop: () => true } }));
vi.mock("./store", () => ({ notify: backend.notify }));
import AISkillCatalog from "./components/AISkillCatalog.vue";
import AISkillsSettings from "./components/AISkillsSettings.vue";
import AIExtensionsSettings from "./components/AIExtensionsSettings.vue";

const entry = { source: "vercel-labs/agent-skills", name: "example", origin: "github", installs: 10 };
const preview = { token: "preview-token", source: entry.source, name: entry.name, description: "example", instructions: "---\nname: example\n---\n<script>alert(1)</script>", files: ["SKILL.md", "references/guide.md"], license: "MIT", sourceURL: "https://github.com/vercel-labs/agent-skills", revision: "abcdef", targetPath: "/skills", targetStatus: "available" };
let app: App | undefined;
let host: HTMLDivElement;
function deferred<T>() {
  return (Promise as PromiseConstructor & { withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void } }).withResolvers<T>();
}
const settle = async () => { for (let i = 0; i < 8; i++) { await Promise.resolve(); await nextTick(); } };
function button(text: string): HTMLButtonElement {
  const item = Array.from(host.querySelectorAll("button")).find((el) => el.textContent?.includes(text));
  if (!item) throw new Error(`missing button ${text}`);
  return item;
}
function search(term: string) {
  const input = host.querySelector<HTMLInputElement>('input[type="search"]')!;
  input.value = term; input.dispatchEvent(new Event("input", { bubbles: true }));
  input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
}
function source(inputValue: string) {
  const input = host.querySelector<HTMLInputElement>('input[type="text"]')!;
  input.value = inputValue; input.dispatchEvent(new Event("input", { bubbles: true }));
  input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
}
afterEach(() => { app?.unmount(); app = undefined; document.body.replaceChildren(); vi.resetAllMocks(); });

describe("In-app skill catalog", () => {
  it("searches and previews without crypto.randomUUID", async () => {
    vi.stubGlobal("crypto", undefined);
    try {
      backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview);
      host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
      search("design"); await settle();
      button("example").click(); await settle();
      expect(host.textContent).toContain("references/guide.md");
      const searchId = backend.search.mock.calls[0][0];
      const previewId = backend.preview.mock.calls[0][0];
      expect(searchId).toBeTruthy(); expect(previewId).not.toBe(searchId);
    } finally { vi.unstubAllGlobals(); }
  });
  it("searches only on request and installs the inspected preview", async () => {
    backend.search.mockResolvedValue([{ ...entry, installs: 0 }]); backend.preview.mockResolvedValue(preview); backend.install.mockResolvedValue({ path: "/skills", skills: [{ name: "example", enabled: false }] });
    const onInstalled = vi.fn(); host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillCatalog, { onInstalled }) }); app.mount(host); await nextTick();
    expect(backend.search).not.toHaveBeenCalled();
    expect(host.querySelector('.preview-panel')?.hasAttribute('tabindex')).toBe(false);
    search("design"); await settle();
    expect(backend.search).toHaveBeenCalledWith(expect.any(String), "design");
    expect(button("example").textContent).toContain("安装次数：0");
    expect(backend.install).not.toHaveBeenCalled();
    button("example").click(); await settle();
    expect(host.querySelector('.preview-panel')?.getAttribute('tabindex')).toBe('0');
    expect(host.querySelector('.preview-panel')?.getAttribute('role')).toBe('region');
    expect(host.querySelector('.preview-panel')?.getAttribute('aria-label')).toBe(preview.name);
    expect(backend.preview).toHaveBeenCalledWith(expect.any(String), entry.source, entry.name, entry.origin);
    expect(host.textContent).toContain("<script>alert(1)</script>");
    expect(host.querySelector("script")).toBeNull();
    expect(host.textContent).toContain("references/guide.md");
    expect(host.textContent).toContain("MIT");
    const header = host.querySelector(".detail header")!;
    expect(header.querySelector("h4")?.textContent).toBe(preview.name);
    expect(header.querySelector(".warning")?.textContent).toContain("安装前请先审查");
    expect(header.querySelector(".warning")!.compareDocumentPosition(button("安装技能")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const license = host.querySelector<HTMLDetailsElement>(".detail details")!;
    expect(license.open).toBe(false);
    expect(license.querySelector("summary")).not.toBeNull();
    expect(license.textContent).toContain(preview.license);
    button("安装技能").click(); await settle();
    expect(backend.install).toHaveBeenCalledWith("preview-token");
    expect(onInstalled).toHaveBeenCalledOnce();
    expect(host.textContent).toContain("技能已安装。");
    expect(host.textContent).toContain("未启用");
    expect(host.textContent).toContain("可在下方审查文件");
    const installButton = host.querySelector<HTMLButtonElement>(".detail .primary")!;
    expect(installButton.textContent).toContain("已安装");
    expect(installButton.classList.contains("installed")).toBe(true);
    expect(installButton.disabled).toBe(true);
    expect(button("查看已安装技能")).toBeDefined();
    expect(backend.notify).toHaveBeenCalledWith("技能已安装。", "success");
  });
  it("expands the original catalog description and keeps full installation details available", async () => {
    const description = "A description of the catalog skill ".repeat(10) + "distinct ending";
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue({ ...preview, description });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await settle();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    expect(host.querySelector(".detail .description")?.textContent).not.toContain("distinct ending");
    const expand = host.querySelector<HTMLButtonElement>(".description-toggle")!;
    expand.click(); await settle();
    expect(expand.getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector(".detail .description")?.textContent).toBe(description);
    const metadata = host.querySelector<HTMLDetailsElement>(".metadata")!;
    expect(metadata.open).toBe(false);
    expect(metadata.textContent).toContain(preview.sourceURL);
    expect(metadata.textContent).toContain(preview.revision);
    expect(metadata.textContent).toContain(preview.targetPath);
  });

  it("reloads the selected file from the installed skill and ignores stale preview reads", async () => {
    const staged = deferred<string>();
    const installed = deferred<string>();
    backend.source.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview);
    backend.readFile.mockReturnValue(staged.promise); backend.readSkill.mockReturnValueOnce(installed.promise).mockResolvedValueOnce("installed skill instructions");
    backend.install.mockResolvedValue({});
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host);
    source("owner/repo@example"); await settle();
    button("references/guide.md").click(); await nextTick();
    button("安装技能").click(); await settle();
    expect(backend.readSkill).toHaveBeenCalledWith("example", "references/guide.md");
    staged.reject(new Error("preview expired")); await settle();
    expect(host.textContent).not.toContain("preview expired");
    button("SKILL.md").click(); await settle();
    expect(backend.readSkill).toHaveBeenLastCalledWith("example", "SKILL.md");
    expect(host.textContent).toContain("installed skill instructions");
    installed.resolve("stale installed reference"); await settle();
    expect(host.textContent).not.toContain("stale installed reference");
    expect(backend.readFile).toHaveBeenCalledTimes(1);
    expect(backend.notify).toHaveBeenCalledWith("技能已安装。", "success");
  });

  it("ignores an installed-file reply after selecting a different skill", async () => {
    const pending = deferred<string>();
    const other = { ...entry, name: "second" };
    backend.source.mockResolvedValue([entry, other]);
    backend.preview.mockResolvedValueOnce(preview).mockResolvedValueOnce({ ...preview, token: "other-token", name: other.name });
    backend.install.mockResolvedValue({}); backend.readSkill.mockReturnValue(pending.promise);
    backend.readFile.mockResolvedValue("new preview reference");
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host);
    source("owner/repo"); await settle();
    button("example").click(); await settle();
    button("安装技能").click(); await settle();
    button("references/guide.md").click(); await nextTick();
    button("second").click(); await settle();
    button("references/guide.md").click(); await settle();
    expect(backend.readFile).toHaveBeenCalledWith("other-token", "references/guide.md");
    pending.resolve("stale installed reference"); await settle();
    expect(host.textContent).toContain("new preview reference");
    expect(host.textContent).not.toContain("stale installed reference");
  });

  it("notifies of an installation that succeeds after unmounting", async () => {
    const pending = deferred<unknown>();
    backend.source.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockReturnValue(pending.promise);
    const onInstalled = vi.fn();
    host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillCatalog, { onInstalled }) }); app.mount(host);
    source("owner/repo@example"); await settle();
    button("安装技能").click(); await nextTick();
    app.unmount(); app = undefined;
    pending.resolve({}); await settle();
    expect(backend.notify).toHaveBeenCalledOnce();
    expect(backend.notify).toHaveBeenCalledWith("技能已安装。", "success");
    expect(onInstalled).not.toHaveBeenCalled();
  });

  it.each([
    "disk full",
    "skill was installed, but settings could not be saved; check the target directory",
  ])("notifies of an installation failure after unmounting: %s", async (failure) => {
    const pending = deferred<unknown>();
    backend.source.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockReturnValue(pending.promise);
    const onInstalled = vi.fn();
    host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillCatalog, { onInstalled }) }); app.mount(host);
    source("owner/repo@example"); await settle();
    button("安装技能").click(); await nextTick();
    app.unmount(); app = undefined;
    pending.reject(new Error(failure)); await settle();
    expect(backend.notify).toHaveBeenCalledOnce();
    expect(backend.notify).toHaveBeenCalledWith(`安装未完成，请重新选择技能后重试：Error: ${failure}`, "error");
    expect(onInstalled).not.toHaveBeenCalled();
  });

  it("shows a partial-install failure in place and refreshes while mounted", async () => {
    backend.source.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview);
    backend.install.mockRejectedValue(new Error("skill was installed, but settings could not be saved; check the target directory"));
    const onInstalled = vi.fn();
    host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillCatalog, { onInstalled }) }); app.mount(host);
    source("owner/repo@example"); await settle();
    button("安装技能").click(); await settle();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("安装未完成，请重新选择技能后重试：Error: skill was installed, but settings could not be saved; check the target directory");
    expect(onInstalled).toHaveBeenCalledOnce();
    expect(backend.notify).not.toHaveBeenCalled();
  });

  it("ignores a cancelled search reply after the query changes", async () => {
    const { promise, resolve } = deferred<typeof entry[]>();
    backend.search.mockReturnValue(promise); backend.cancel.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    search("design"); await nextTick();
    const id = backend.search.mock.calls[0][0];
    const input = host.querySelector<HTMLInputElement>('input[type="search"]')!;
    input.value = "other"; input.dispatchEvent(new Event("input", { bubbles: true })); await nextTick();
    expect(backend.cancel).toHaveBeenCalledWith(id);
    resolve([entry]); await settle();
    expect(host.textContent).not.toContain(entry.source);
    expect(backend.install).not.toHaveBeenCalled();
  });

  it("cancels a search from its loading status and ignores a late result", async () => {
    const { promise, resolve } = deferred<typeof entry[]>();
    backend.search.mockReturnValue(promise); backend.cancel.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    search("design"); await nextTick();
    const id = backend.search.mock.calls[0][0];
    expect(host.querySelector('.results-panel [role="status"] svg')?.getAttribute("aria-hidden")).toBe("true");
    expect(host.querySelector(".results-panel [role=status]")?.textContent).toContain("正在查找技能");
    host.querySelector<HTMLButtonElement>(".results-panel button.quiet")!.click(); await settle();
    expect(backend.cancel).toHaveBeenCalledWith(id);
    expect(host.querySelector(".results-panel [role=status]")).toBeNull();
    expect(button("搜索").disabled).toBe(false);
    resolve([entry]); await settle();
    expect(host.textContent).not.toContain(entry.source);
  });

  it("cancels a preview from its loading status while keeping search results", async () => {
    const { promise, resolve } = deferred<typeof preview>();
    backend.search.mockResolvedValue([entry]); backend.preview.mockReturnValue(promise); backend.cancel.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await settle();
    search("design"); await settle(); button("example").click(); await nextTick();
    const id = backend.preview.mock.calls[0][0];
    expect(host.querySelector('.preview-panel [role="status"] svg')?.getAttribute("aria-hidden")).toBe("true");
    expect(host.querySelector(".preview-panel [role=status]")?.textContent).toContain("正在加载技能详情");
    host.querySelector<HTMLButtonElement>(".preview-panel button.quiet")!.click(); await settle();
    expect(backend.cancel).toHaveBeenCalledWith(id);
    expect(host.querySelector(".preview-panel [role=status]")).toBeNull();
    expect(button("example")).toBeDefined();
    resolve(preview); await settle();
    expect(host.textContent).not.toContain("references/guide.md");
  });

  it.each([
    "owner/repo", "owner/repo@skill", "https://github.com/owner/repo.git",
    "https://skills.sh/owner/repo/skill", "https://skills.sh/site/example.com/skill",
  ])("loads and installs a single source result for %s", async (input) => {
    backend.source.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockResolvedValue({});
    const onInstalled = vi.fn(); host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillCatalog, { onInstalled }) }); app.mount(host); await nextTick();
    source(input); await settle();
    expect(backend.source).toHaveBeenCalledWith(expect.any(String), input);
    expect(backend.preview).toHaveBeenCalledWith(expect.any(String), entry.source, entry.name, entry.origin);
    expect(host.textContent).toContain("references/guide.md");
    button("安装技能").click(); await settle();
    expect(backend.install).toHaveBeenCalledWith("preview-token");
    expect(onInstalled).toHaveBeenCalledOnce();
  });

  it("lets the user choose among source results and opens the catalog", async () => {
    const other = { ...entry, name: "second", installs: 0 };
    backend.source.mockResolvedValue([{ ...entry, installs: 0 }, other]); backend.preview.mockResolvedValue(preview); backend.open.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    button("在浏览器中打开 skills.sh").click(); await settle();
    expect(backend.open).toHaveBeenCalledWith("https://skills.sh/");
    source("owner/repo"); await settle();
    expect(button("second").textContent).toContain(other.source);
    expect(button("second").textContent).not.toContain("安装次数");
    expect(backend.preview).not.toHaveBeenCalled();
    button("second").click(); await settle();
    expect(backend.preview).toHaveBeenCalledWith(expect.any(String), other.source, other.name, other.origin);
    host.querySelector<HTMLButtonElement>(".source-link")!.click(); await settle();
    expect(backend.open).toHaveBeenLastCalledWith(preview.sourceURL);
  });

  it("cancels a source request and ignores its late reply", async () => {
    const { promise, resolve } = deferred<typeof entry[]>();
    backend.source.mockReturnValue(promise); backend.cancel.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    source("owner/repo"); await nextTick();
    const id = backend.source.mock.calls[0][0];
    button("取消").click(); await nextTick();
    expect(backend.cancel).toHaveBeenCalledWith(id);
    resolve([entry]); await settle();
    expect(backend.preview).not.toHaveBeenCalled();
    expect(host.textContent).not.toContain(entry.source);
  });

  it("ignores a stale automatic preview after changing the source", async () => {
    const { promise, resolve } = deferred<typeof preview>();
    backend.source.mockResolvedValue([entry]); backend.preview.mockReturnValue(promise); backend.cancel.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    source("owner/repo@skill"); await settle();
    const id = backend.preview.mock.calls[0][0];
    const input = host.querySelector<HTMLInputElement>('input[type="text"]')!;
    input.value = "other/repo"; input.dispatchEvent(new Event("input", { bubbles: true })); await nextTick();
    expect(backend.cancel).toHaveBeenCalledWith(id);
    resolve(preview); await settle();
    expect(host.textContent).not.toContain("references/guide.md");
    expect(backend.install).not.toHaveBeenCalled();
  });

  it("shows source lookup errors without previewing or installing", async () => {
    backend.source.mockRejectedValue(new Error("source unavailable"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    source("owner/repo"); await settle();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("source unavailable");
    expect(backend.preview).not.toHaveBeenCalled();
    expect(backend.install).not.toHaveBeenCalled();
  });
  it("shows a loading status while reading a catalog reference file", async () => {
    const { promise, resolve } = deferred<string>();
    backend.source.mockResolvedValue([entry]);
    backend.preview.mockResolvedValue(preview);
    backend.readFile.mockReturnValue(promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    source("owner/repo@skill"); await settle();
    button("references/guide.md").click(); await nextTick();
    expect(host.querySelector('[role="status"]')?.textContent).toContain("正在读取…");
    resolve("# Guide"); await settle();
    expect(host.textContent).toContain("# Guide");
    expect(host.querySelector(".loading-inline")).toBeNull();
  });

  it("shows staged reference contents and readable errors", async () => {
    backend.source.mockResolvedValue([entry]);
    backend.preview.mockResolvedValue(preview);
    backend.readFile.mockResolvedValueOnce("reference text <script>").mockRejectedValueOnce(new Error("expired"));
    host = document.createElement("div"); document.body.append(host);
    app = createApp(AISkillCatalog); app.mount(host);
    source("vercel-labs/agent-skills@example"); await settle();
    button("references/guide.md").click(); await settle();
    expect(backend.readFile).toHaveBeenCalledWith("preview-token", "references/guide.md");
    expect(host.textContent).toContain("reference text <script>");
    expect(host.querySelector("script")).toBeNull();
    button("SKILL.md").click(); await settle();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("expired");
  });

  it("shows truncation warning for long instructions", async () => {
    backend.source.mockResolvedValue([entry]);
    backend.preview.mockResolvedValue({ ...preview, instructions: "x".repeat(12001) });
    host = document.createElement("div"); document.body.append(host);
    app = createApp(AISkillCatalog); app.mount(host);
    source("vercel-labs/agent-skills@example"); await settle();
    expect(host.textContent).toContain("12000");
  });

  it("triggers catalog search from recommended search chips only on click", async () => {
    backend.search.mockResolvedValue([entry]);
    host = document.createElement("div"); document.body.append(host);
    app = createApp(AISkillCatalog); app.mount(host); await nextTick();
    expect(backend.search).not.toHaveBeenCalled();
    const chip = button("影视搜索");
    chip.click(); await settle();
    expect(host.querySelector<HTMLInputElement>('input[type="search"]')!.value).toBe("video-search");
    expect(backend.search).toHaveBeenCalledWith(expect.any(String), "video-search");
    expect(chip.getAttribute("aria-pressed")).toBe("true");
  });

  it("shows installing spinner, installed state, and jumps to the installed skill", async () => {
    const pending = deferred<unknown>();
    backend.source.mockResolvedValue([entry]);
    backend.preview.mockResolvedValue(preview);
    backend.install.mockReturnValue(pending.promise);
    const onInspectLocal = vi.fn();
    host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillCatalog, { onInspectLocal }) }); app.mount(host);
    source("owner/repo@example"); await settle();

    const installBtn = host.querySelector<HTMLButtonElement>(".detail .primary")!;
    installBtn.click(); await nextTick();
    expect(installBtn.classList.contains("working")).toBe(true);
    expect(installBtn.textContent).toContain("正在安装…");
    expect(installBtn.querySelector("svg")).not.toBeNull();
    expect(installBtn.disabled).toBe(true);

    pending.resolve({ path: "/skills", skills: [{ name: "example", enabled: true }] });
    await settle();
    expect(installBtn.classList.contains("working")).toBe(false);
    expect(installBtn.classList.contains("installed")).toBe(true);
    expect(installBtn.textContent).toContain("已安装");
    expect(host.querySelector(".installed-status")?.textContent).toContain("技能已安装。");
    expect(backend.notify).toHaveBeenCalledWith("技能已安装。", "success");

    button("查看已安装技能").click();
    expect(onInspectLocal).toHaveBeenCalledWith("example");
  });

});

describe("Installed skills settings", () => {
  it("previews the actual folder and removes only after confirmation", async () => {
    const initial = { path: "/skills", skills: [{ name: "example", description: "rules", enabled: true }], problems: [] };
    backend.settings.mockResolvedValue(initial);
    backend.prepareRemoval.mockResolvedValue({ token: "once", name: "actual-name", path: "/real/actual-name", link: false });
    backend.trashSkill.mockResolvedValue({ ...initial, skills: [] });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("移除").click(); await settle();
    expect(backend.prepareRemoval).toHaveBeenCalledWith("example", "/skills");
    expect(host.querySelector(".confirm")?.textContent).toContain("actual-name");
    expect(host.querySelector(".confirm")?.textContent).toContain("/real/actual-name");
    expect(host.querySelector(".confirm")?.textContent).toContain("其中修改会一并移入");
    expect(host.querySelector(".confirm")?.textContent).toContain("共享该目录的其他工具");
    expect(backend.trashSkill).not.toHaveBeenCalled();
    button("移入系统回收站").click(); await settle();
    expect(backend.trashSkill).toHaveBeenCalledExactlyOnceWith("once");
    expect(host.querySelector('[data-skill-name="example"]')).toBeNull();
  });
  it("explains link removal and cancels without moving anything", async () => {
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "link", description: "rules", enabled: true }], problems: [] });
    backend.prepareRemoval.mockResolvedValue({ token: "link-token", name: "link", path: "/skills/link", link: true });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("移除").click(); await settle();
    expect(host.querySelector(".confirm")?.textContent).toContain("/skills/link");
    expect(host.querySelector(".confirm")?.textContent).toContain("仅链接会移入系统回收站，目标不受影响");
    button("取消").click(); await settle();
    expect(backend.trashSkill).not.toHaveBeenCalled();
    expect(host.querySelector('[data-skill-name="link"]')).not.toBeNull();
    expect(host.querySelector(".confirm")).toBeNull();
  });
  it("keeps the skill and reports preparation and trash failures", async () => {
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "example", description: "rules", enabled: true }], problems: [] });
    backend.prepareRemoval.mockRejectedValueOnce(new Error("prepare failed")).mockResolvedValueOnce({ token: "once", name: "example", path: "/skills/example", link: false });
    backend.trashSkill.mockRejectedValue(new Error("trash unavailable"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("移除").click(); await settle();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("prepare failed");
    expect(backend.trashSkill).not.toHaveBeenCalled();
    button("移除").click(); await settle(); button("移入系统回收站").click(); await settle();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("trash unavailable");
    expect(host.querySelector('[data-skill-name="example"]')).not.toBeNull();
    expect(host.querySelector(".confirm")).toBeNull();
  });
  it("refreshes after a partial removal reports a settings error", async () => {
    const initial = { path: "/skills", skills: [{ name: "example", description: "rules", enabled: true }], problems: [] };
    backend.settings.mockResolvedValueOnce(initial).mockResolvedValueOnce({ ...initial, skills: [] });
    backend.prepareRemoval.mockResolvedValue({ token: "once", name: "example", path: "/skills/example", link: false });
    backend.trashSkill.mockRejectedValue(new Error("skill was moved to the system trash, but its settings could not be saved"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("移除").click(); await settle(); button("移入系统回收站").click(); await settle();
    expect(backend.settings).toHaveBeenCalledTimes(2);
    expect(host.querySelector('[data-skill-name="example"]')).toBeNull();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("was moved to the system trash");
  });
  it("locks conflicting actions during preparation and ignores a late preview after unmount", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "example", description: "rules", enabled: true }], problems: [] });
    backend.prepareRemoval.mockReturnValue(pending.promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("移除").click(); await settle();
    expect(button("移除").disabled).toBe(true);
    expect(button("发现技能").disabled).toBe(true);
    expect(host.querySelector<HTMLInputElement>("#skills-root")!.disabled).toBe(true);
    expect(host.querySelector<HTMLButtonElement>('[role="switch"]')!.disabled).toBe(true);
    button("移除").click();
    expect(backend.prepareRemoval).toHaveBeenCalledTimes(1);
    app.unmount(); app = undefined;
    pending.resolve({ token: "late", name: "example", path: "/skills/example", link: false }); await settle();
    expect(backend.trashSkill).not.toHaveBeenCalled();
    expect(host.querySelector(".confirm")).toBeNull();
  });
  it("prevents duplicate confirmation while trash is pending", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "example", description: "rules", enabled: true }], problems: [] });
    backend.prepareRemoval.mockResolvedValue({ token: "once", name: "example", path: "/skills/example", link: false });
    backend.trashSkill.mockReturnValue(pending.promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("移除").click(); await settle();
    const confirm = button("移入系统回收站"); confirm.click(); confirm.click(); await settle();
    expect(backend.trashSkill).toHaveBeenCalledTimes(1);
    expect(button("发现技能").disabled).toBe(true);
    expect(host.querySelector<HTMLInputElement>("#skills-root")!.disabled).toBe(true);
    pending.resolve({ path: "/skills", skills: [], problems: [] }); await settle();
    expect(host.querySelector('[data-skill-name="example"]')).toBeNull();
  });
  it("shows provenance and unverifiable content for installed skills", async () => {
    backend.settings.mockResolvedValue({ path: "/skills", skills: [
      { name: "known", description: "known", enabled: true, source: "owner/repo", revision: "abc", change: "changed" },
      { name: "external", description: "external", enabled: false, change: "no_record" },
      { name: "unreadable", description: "unreadable", enabled: true, source: "owner/other", change: "unknown" },
    ], problems: [] });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("owner/repo");
    expect(host.textContent).toContain("abc");
    expect(host.textContent).toContain("本地内容已变更");
    expect(host.querySelector('[data-skill-name="external"]')?.textContent).toContain("手动添加（无安装记录）");
    expect(host.querySelector('[data-skill-name="external"]')?.textContent).not.toContain("请自行检查");
    expect(host.textContent).toContain("无法校验内容是否变更");
  });
  it("reveals complete descriptions without modifying them", async () => {
    const description = "A long description ".repeat(15) + "important ending";
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "long", description, enabled: true, change: "no_record" }, { name: "short", description: "short description", enabled: true, change: "no_record" }], problems: [] });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const long = host.querySelector<HTMLElement>('[data-skill-name="long"]')!;
    const short = host.querySelector<HTMLElement>('[data-skill-name="short"]')!;
    const expand = long.querySelector<HTMLButtonElement>('.description [aria-expanded]')!;
    expect(long.textContent).not.toContain("important ending");
    expect(short.querySelector('.description [aria-expanded]')).toBeNull();
    expand.click(); await settle();
    expect(expand.getAttribute("aria-expanded")).toBe("true");
    expect(long.querySelector(".description p")?.textContent).toBe(description);
    expand.click(); await settle();
    expect(expand.getAttribute("aria-expanded")).toBe("false");
    expect(long.textContent).not.toContain("important ending");
  });
  it("keeps discovery disabled without showing an unconfigured root error when no path is available", async () => {
    backend.settings.mockResolvedValue({ path: "", skills: [], problems: [] });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    expect(button("发现技能").disabled).toBe(true);
    expect(host.textContent).not.toContain("技能根目录未设置");
  });
  it("restores the default root from path settings", async () => {
    backend.settings.mockResolvedValue({ path: "/custom/skills", skills: [], problems: [] });
    backend.setDefaultPath.mockResolvedValue({ path: "/config/pkp/skills", skills: [], problems: [] });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    host.querySelector("summary")!.click();
    button("使用默认目录").click(); await settle();
    expect(backend.setDefaultPath).toHaveBeenCalledOnce();
    expect(host.querySelector<HTMLInputElement>("#skills-root")!.value).toBe("/config/pkp/skills");
    expect(host.querySelector("summary")!.textContent).toContain("/config/pkp/skills");
    expect(button("发现技能").disabled).toBe(false);
  });
  it("preserves a path edited while restoring the default", async () => {
    const pending = deferred<unknown>();
    const refresh = deferred<unknown>();
    backend.settings.mockResolvedValueOnce({ path: "/custom/skills", skills: [], problems: [] }).mockReturnValueOnce(refresh.promise);
    backend.setDefaultPath.mockReturnValue(pending.promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    host.querySelector("summary")!.click();
    button("使用默认目录").click(); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/draft"; input.dispatchEvent(new Event("input", { bubbles: true }));
    pending.resolve({ path: "/config/pkp/skills", skills: [], problems: [] }); await settle();
    expect(input.value).toBe("/draft");
    expect(host.querySelector("summary")!.textContent).toContain("/config/pkp/skills");
    button("发现技能").click(); await settle();
    button("返回已安装技能").click(); await settle();
    refresh.resolve({ path: "/config/pkp/skills", skills: [], problems: [] }); await settle();
    expect(host.querySelector<HTMLInputElement>("#skills-root")!.value).toBe("/draft");
  });
  it("navigates to discovery and refreshes installed skills after installation", async () => {
    backend.settings.mockResolvedValueOnce({ path: "/skills", skills: [], problems: [] }).mockResolvedValueOnce({ path: "/skills", skills: [{ name: "example", description: "description", enabled: true }], problems: [] });
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockResolvedValue({});
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("已安装技能");
    button("发现技能").click(); await nextTick();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    host.querySelector<HTMLButtonElement>(".detail .primary")!.click(); await settle();
    expect(backend.settings).toHaveBeenCalledTimes(2);
    button("返回已安装技能").click(); await settle();
    expect(host.textContent).toContain("example");
    expect(host.querySelector('[role="switch"]')).not.toBeNull();
  });
  it("blocks a same-name catalog install and opens the local skill without treating the source as verified", async () => {
    const local = { path: "/skills", skills: [{ name: "example", description: "local rules", enabled: true, change: "no_record" }], problems: [] };
    backend.settings.mockResolvedValue(local); backend.search.mockResolvedValue([entry]);
    backend.preview.mockResolvedValue({ ...preview, targetStatus: "exists", targetSkillName: "example" }); backend.readSkill.mockResolvedValue("local SKILL.md");
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("发现技能").click(); await nextTick(); search("example"); await settle();
    host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    expect(host.textContent).toContain("已存在同名本地项目");
    expect(host.querySelector<HTMLButtonElement>(".detail .primary")!.disabled).toBe(true);
    button("查看同名本地技能").click(); await settle();
    expect(backend.install).not.toHaveBeenCalled();
    expect(backend.readSkill).toHaveBeenCalledWith("example", "");
    expect(host.textContent).toContain("local SKILL.md");
    expect(host.textContent).toContain("手动添加（无安装记录）");
  });
  it("does not offer to open a conflicting item that is not a local skill", async () => {
    backend.settings.mockResolvedValue({ path: "/skills", skills: [], problems: [] }); backend.search.mockResolvedValue([entry]);
    backend.preview.mockResolvedValue({ ...preview, targetStatus: "exists", targetSkillName: "" });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("发现技能").click(); await nextTick(); search("example"); await settle();
    host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    expect(host.textContent).toContain("已存在同名本地项目");
    expect(host.querySelector<HTMLButtonElement>(".detail .primary")!.disabled).toBe(true);
    expect(host.textContent).not.toContain("查看同名本地技能");
    expect(backend.readSkill).not.toHaveBeenCalled();
  });
  it("reports a conflicting skill that disappeared before opening it", async () => {
    backend.settings.mockResolvedValueOnce({ path: "/skills", skills: [{ name: "example", description: "local", enabled: true }], problems: [] }).mockResolvedValueOnce({ path: "/skills", skills: [], problems: [] });
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue({ ...preview, targetStatus: "exists", targetSkillName: "example" });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("发现技能").click(); await nextTick(); search("example"); await settle();
    host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    button("查看同名本地技能").click(); await settle();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("无法找到或刷新本地技能 example");
    expect(backend.readSkill).not.toHaveBeenCalled();
  });
  it("prevents installation when the target location cannot be checked", async () => {
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue({ ...preview, targetStatus: "unknown" });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillCatalog); app.mount(host); await settle();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    expect(host.textContent).toContain("无法检查安装位置");
    expect(button("安装技能").disabled).toBe(true);
    expect(backend.install).not.toHaveBeenCalled();
  });
  it("keeps the extension tab in place while a skill is installing", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockResolvedValue({ path: "/skills", skills: [], problems: [] });
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockReturnValue(pending.promise);
    const change = vi.fn();
    host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AIExtensionsSettings, { modelValue: "skills", "onUpdate:modelValue": change }) }); app.mount(host); await settle();
    button("发现技能").click(); await nextTick();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    host.querySelector<HTMLButtonElement>(".detail .primary")!.click(); await nextTick();
    expect(button("返回已安装技能").disabled).toBe(true);
    const mcp = host.querySelector<HTMLButtonElement>("#extensions-tab-mcp")!;
    expect(mcp.disabled).toBe(true);
    host.querySelector("#extensions-tab-skills")!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    expect(change).not.toHaveBeenCalled();
    pending.resolve({}); await settle();
    expect(mcp.disabled).toBe(false);
    expect(host.textContent).toContain("技能已安装。");
  });
  it("collapses an installed skill and ignores a late read after reopening", async () => {
    const pending = deferred<string>();
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "example", description: "description", enabled: true }], problems: [] });
    backend.readSkill.mockReturnValueOnce(pending.promise).mockResolvedValueOnce("fresh instructions");
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const control = button("查看技能内容");
    expect(control.getAttribute("aria-expanded")).toBe("false");
    control.click(); await settle();
    expect(control.getAttribute("aria-expanded")).toBe("true");
    expect(control.textContent).toContain("收起技能内容");
    control.click(); await settle();
    expect(control.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector(".inspection")).toBeNull();
    control.click(); await settle();
    expect(backend.readSkill).toHaveBeenCalledTimes(2);
    expect(host.querySelector(".inspection pre")?.textContent).toBe("fresh instructions");
    pending.resolve("stale instructions"); await settle();
    expect(host.querySelector(".inspection pre")?.textContent).toBe("fresh instructions");
  });
  it("toggles an installed skill and reads a reference", async () => {
    const initial = { path: "/skills", skills: [{ name: "example", description: "description", enabled: true }], problems: [] };
    backend.settings.mockResolvedValue(initial);
    backend.setEnabled.mockResolvedValue({ ...initial, skills: [{ ...initial.skills[0], enabled: false }] });
    backend.readSkill.mockResolvedValueOnce("instructions").mockResolvedValueOnce("reference body");
    host = document.createElement("div"); document.body.append(host);
    app = createApp(AISkillsSettings); app.mount(host); await settle();
    const toggle = host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    toggle.click(); await settle();
    expect(backend.setEnabled).toHaveBeenCalledWith("example", false);
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    button("查看技能内容").click(); await settle();
    expect(backend.readSkill).toHaveBeenCalledWith("example", "");
    host.querySelector<HTMLElement>('.reference-lookup summary')!.click(); await settle();
    const input = host.querySelector<HTMLInputElement>('input[placeholder]')!;
    input.value = "references/guide.md"; input.dispatchEvent(new Event("input", { bubbles: true }));
    input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.readSkill).toHaveBeenCalledWith("example", "references/guide.md");
    expect(host.textContent).toContain("reference body");
  });
  it("keeps the displayed filename tied to the requested content", async () => {
    const pending = deferred<string>();
    backend.settings.mockResolvedValue({ path: "/skills", skills: [{ name: "example", description: "description", enabled: true }], problems: [] });
    backend.readSkill.mockResolvedValueOnce("instructions").mockReturnValueOnce(pending.promise).mockResolvedValueOnce("instructions again");
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("查看技能内容").click(); await settle();
    host.querySelector<HTMLElement>('.reference-lookup summary')!.click(); await settle();
    const input = host.querySelector<HTMLInputElement>('.reference-lookup input')!;
    input.value = "references/guide.md"; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    expect(host.querySelector(".file-name")?.textContent).toContain("SKILL.md");
    expect(host.querySelector(".inspection pre")?.textContent).toBe("instructions");
    input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(host.querySelector(".file-name")?.textContent).toContain("references/guide.md");
    expect(host.querySelector(".file-content [role=status]")?.textContent).toContain("正在读取");
    expect(host.querySelector(".inspection pre")).toBeNull();
    pending.resolve("reference body"); await settle();
    expect(host.querySelector(".inspection pre")?.textContent).toBe("reference body");
    button("返回 SKILL.md").click(); await settle();
    expect(backend.readSkill).toHaveBeenLastCalledWith("example", "");
    expect(host.querySelector(".file-name")?.textContent).toContain("SKILL.md");
    expect(host.querySelector(".inspection pre")?.textContent).toBe("instructions again");
  });
  it("keeps a chosen folder as a draft through cancellation and a late refresh until saved", async () => {
    const initial = deferred<unknown>();
    backend.settings.mockReturnValue(initial.promise);
    const chosen = "/my skills/.agents/skills";
    backend.setPath.mockResolvedValue({ path: chosen, skills: [], problems: [] });
    pickFolder.mockResolvedValueOnce(chosen).mockResolvedValueOnce("");
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host);
    const summary = host.querySelector("summary")!;
    summary.click();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    button("选择文件夹").click(); await settle();
    expect(pickFolder).toHaveBeenCalledWith(expect.objectContaining({ CanChooseDirectories: true, CanChooseFiles: false }));
    expect(input.value).toBe(chosen);
    initial.resolve({ path: "/old", skills: [], problems: [] }); await settle();
    button("选择文件夹").click(); await settle();
    expect(input.value).toBe(chosen);
    expect(summary.textContent).toContain("/old");
    expect(host.querySelector('[role="alert"]')).toBeNull();
    expect(backend.setPath).not.toHaveBeenCalled();
    button("保存目录").click(); await settle();
    expect(backend.setPath).toHaveBeenCalledWith(chosen);
    expect(summary.textContent).toContain(chosen);
  });
  it("preserves a manually entered path when the folder dialog fails", async () => {
    backend.settings.mockResolvedValue({ path: "/skills", skills: [], problems: [] });
    pickFolder.mockRejectedValue(new Error("folder dialog unavailable"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    host.querySelector("summary")!.click();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/draft"; input.dispatchEvent(new Event("input", { bubbles: true }));
    button("选择文件夹").click(); await settle();
    expect(input.value).toBe("/draft");
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("folder dialog unavailable");
    expect(backend.setPath).not.toHaveBeenCalled();
  });
  it("preserves an edited path when the initial refresh succeeds", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockReturnValue(pending.promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/draft"; input.dispatchEvent(new Event("input", { bubbles: true }));
    pending.resolve({ path: "/old", skills: [], problems: [] }); await settle();
    expect(input.value).toBe("/draft");
    expect(host.textContent).toContain("尚未安装技能");
  });
  it("reloads skills after a failed save invalidates the initial read", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockReturnValueOnce(pending.promise).mockResolvedValueOnce({ path: "/old", skills: [{ name: "kept", description: "rules", enabled: true }], problems: [] });
    backend.setPath.mockRejectedValue(new Error("path save failed"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "invalid"; input.dispatchEvent(new Event("input", { bubbles: true }));
    input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    pending.resolve({ path: "/old", skills: [], problems: [] }); await settle();
    expect(backend.settings).toHaveBeenCalledTimes(2);
    expect(input.value).toBe("invalid"); expect(host.textContent).toContain("path save failed");
    expect(host.textContent).toContain("kept"); expect(host.querySelector('[role="switch"]')).not.toBeNull();
  });
  it("does not apply an initial refresh after saving the path", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockReturnValue(pending.promise);
    backend.setPath.mockResolvedValue({ path: "/new", skills: [], problems: [] });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/new"; input.dispatchEvent(new Event("input", { bubbles: true }));
    input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    pending.resolve({ path: "/old", skills: [{ name: "stale", enabled: true }], problems: [] }); await settle();
    expect(input.value).toBe("/new");
    expect(host.textContent).not.toContain("stale");
  });
  it("keeps edited paths and later toggles when a post-install refresh arrives late", async () => {
    const pending = deferred<unknown>();
    const initial = { path: "/skills", skills: [{ name: "example", description: "description", enabled: true }], problems: [] };
    backend.settings.mockResolvedValueOnce(initial).mockReturnValueOnce(pending.promise);
    backend.setEnabled.mockResolvedValue({ ...initial, skills: [{ ...initial.skills[0], enabled: false }] });
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockResolvedValue({});
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("发现技能").click(); await nextTick();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    host.querySelector<HTMLButtonElement>(".detail .primary")!.click(); await settle();
    button("返回已安装技能").click(); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/draft"; input.dispatchEvent(new Event("input", { bubbles: true }));
    const toggle = host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    toggle.click(); await settle();
    pending.resolve(initial); await settle();
    expect(input.value).toBe("/draft");
    expect(toggle.getAttribute("aria-checked")).toBe("false");
  });
  it("preserves an edited path when a post-install refresh succeeds", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockResolvedValueOnce({ path: "/skills", skills: [], problems: [] }).mockReturnValueOnce(pending.promise);
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockResolvedValue({});
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("发现技能").click(); await nextTick();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    host.querySelector<HTMLButtonElement>(".detail .primary")!.click(); await settle();
    button("返回已安装技能").click(); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/draft"; input.dispatchEvent(new Event("input", { bubbles: true }));
    pending.resolve({ path: "/skills", skills: [{ name: "installed", description: "new", enabled: true }], problems: [] }); await settle();
    expect(input.value).toBe("/draft");
    expect(host.textContent).toContain("installed");
  });
  it("waits for an in-flight path write before refreshing after installation", async () => {
    const write = deferred<unknown>();
    backend.settings.mockResolvedValueOnce({ path: "/skills", skills: [], problems: [] }).mockResolvedValueOnce({ path: "/skills", skills: [{ name: "installed", description: "new", enabled: true }], problems: [] });
    backend.setPath.mockReturnValue(write.promise);
    backend.search.mockResolvedValue([entry]); backend.preview.mockResolvedValue(preview); backend.install.mockResolvedValue({});
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const input = host.querySelector<HTMLInputElement>("#skills-root")!;
    input.value = "/draft"; input.dispatchEvent(new Event("input", { bubbles: true }));
    input.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    button("发现技能").click(); await nextTick();
    search("example"); await settle(); host.querySelector<HTMLButtonElement>(".results button")!.click(); await settle();
    host.querySelector<HTMLButtonElement>(".detail .primary")!.click(); await settle();
    expect(backend.settings).toHaveBeenCalledTimes(1);
    button("返回已安装技能").click(); await settle();
    write.reject(new Error("path save failed")); await settle();
    expect(backend.settings).toHaveBeenCalledTimes(2);
    expect(host.querySelector<HTMLInputElement>("#skills-root")!.value).toBe("/draft");
    expect(host.textContent).toContain("path save failed");
    expect(host.textContent).toContain("installed");
  });
  it("checks updates across catalog skills and supports cancellation", async () => {
    const pending = deferred<unknown>();
    backend.settings.mockResolvedValue({
      path: "/skills",
      skills: [
        { name: "alpha", description: "a", enabled: true, source: "owner/repo", revision: "111111111111", change: "unchanged" },
        { name: "beta", description: "b", enabled: true, source: "owner/repo2", revision: "222222222222", change: "unchanged" },
        { name: "broken", description: "x", enabled: true, source: "owner/fail", revision: "333333333333", change: "unchanged" },
        { name: "manual", description: "m", enabled: true, source: "", revision: "", change: "no_record" },
      ],
      problems: [],
    });
    backend.checkUpdates.mockReturnValueOnce(pending.promise).mockResolvedValueOnce([
      { name: "alpha", source: "owner/repo", currentRevision: "111111111111", latestRevision: "aaaaaaaaaaaa", status: "update_available" },
      { name: "beta", source: "owner/repo2", currentRevision: "222222222222", latestRevision: "222222222222", status: "up_to_date" },
      { name: "broken", source: "owner/fail", currentRevision: "333333333333", latestRevision: "", status: "error", error: "upstream 500" },
    ]);
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    button("检查更新").click(); await nextTick();
    expect(backend.checkUpdates).toHaveBeenCalledWith(expect.any(String), "/skills");
    button("取消").click(); await nextTick();
    expect(backend.cancel).toHaveBeenCalledTimes(1);
    pending.resolve([]); await settle();

    button("检查更新").click(); await settle();
    expect(host.textContent).toContain("发现 1 个技能有更新。");
    expect(host.textContent).toContain("发现新版本 · aaaaaaaaaaaa");
    expect(host.textContent).toContain("已是最新版本");
    expect(host.textContent).toContain("检查更新失败：upstream 500");
    expect(button("查看更新").classList.contains("primary")).toBe(true);
  });
  it("previews file diffs, reads staged files safely, warns on local changes, and applies upgrade", async () => {
    const applyPending = deferred<unknown>();
    backend.settings.mockResolvedValue({
      path: "/skills",
      skills: [{ name: "example", description: "v1", enabled: false, source: "owner/repo", revision: "111111111111", change: "changed" }],
      problems: [],
    });
    backend.prepareUpgrade.mockResolvedValue({
      token: "upgrade-token",
      name: "example",
      source: "owner/repo",
      sourceURL: "https://github.com/owner/repo",
      currentRevision: "111111111111",
      revision: "222222222222",
      description: "v2",
      instructions: "---\nname: example\n---\nnew body",
      license: "MIT",
      files: ["SKILL.md", "references/new.md"],
      addedFiles: ["references/new.md"],
      changedFiles: ["SKILL.md"],
      removedFiles: ["references/old.md"],
      localChange: "changed",
      upToDate: false,
      filesUnchanged: false,
      targetPath: "/skills/example",
    });
    backend.upgradeReadFile.mockResolvedValue("<script>alert(1)</script>");
    backend.applyUpgrade.mockReturnValue(applyPending.promise);

    const onInstalling = vi.fn();
    host = document.createElement("div"); document.body.append(host);
    app = createApp({ render: () => h(AISkillsSettings, { onInstalling }) }); app.mount(host); await settle();
    const row = host.querySelector('[data-skill-name="example"]')!;
    const checkBtn = Array.from(row.querySelectorAll("button")).find((el) => el.textContent?.includes("检查更新"))!;
    checkBtn.click(); await settle();
    expect(backend.prepareUpgrade).toHaveBeenCalledWith(expect.any(String), "example", "/skills");
    expect(host.textContent).toContain("本地内容曾有修改");
    expect(host.textContent).toContain("升级前请先审查");
    expect(host.textContent).toContain("references/new.md");
    expect(host.textContent).toContain("references/old.md");

    button("references/new.md").click(); await settle();
    expect(backend.upgradeReadFile).toHaveBeenCalledWith("upgrade-token", "references/new.md");
    expect(host.textContent).toContain("<script>alert(1)</script>");
    expect(host.querySelector("script")).toBeNull();

    button("确认升级").click(); await nextTick();
    expect(onInstalling).toHaveBeenCalledWith(true);
    expect(backend.applyUpgrade).toHaveBeenCalledWith("upgrade-token");
    applyPending.resolve({
      path: "/skills",
      skills: [{ name: "example", description: "v2", enabled: false, source: "owner/repo", revision: "222222222222", change: "unchanged" }],
      problems: [],
    });
    await settle();
    expect(onInstalling).toHaveBeenLastCalledWith(false);
    expect(backend.notify).toHaveBeenCalledWith("技能已升级。", "success");
    expect(host.textContent).toContain("222222222222");
    expect(host.textContent).not.toContain("确认升级");
  });
  it("shows monorepo files-unchanged notice when commit bumped without skill file changes", async () => {
    backend.settings.mockResolvedValue({
      path: "/skills",
      skills: [{ name: "example", description: "v1", enabled: true, source: "owner/mono", revision: "111111111111", change: "unchanged" }],
      problems: [],
    });
    backend.prepareUpgrade.mockResolvedValue({
      token: "",
      name: "example",
      source: "owner/mono",
      sourceURL: "https://github.com/owner/mono",
      currentRevision: "111111111111",
      revision: "333333333333",
      description: "v1",
      instructions: "",
      license: "",
      files: ["SKILL.md"],
      addedFiles: [],
      changedFiles: [],
      removedFiles: [],
      localChange: "unchanged",
      upToDate: true,
      filesUnchanged: true,
      targetPath: "/skills/example",
    });
    host = document.createElement("div"); document.body.append(host); app = createApp(AISkillsSettings); app.mount(host); await settle();
    const row = host.querySelector('[data-skill-name="example"]')!;
    Array.from(row.querySelectorAll("button")).find((el) => el.textContent?.includes("检查更新"))!.click();
    await settle();
    expect(host.textContent).toContain("远端仓库有新提交，但该技能文件内容未变化，无需升级。");
    expect(host.textContent).toContain("333333333333");
  });
});
