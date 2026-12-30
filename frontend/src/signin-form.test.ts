import { afterEach, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import { Events } from "@wailsio/runtime";
import fixture from "../../internal/drive/testdata/device-authorization.json";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const api = vi.hoisted(() => ({
  begin: vi.fn(), poll: vi.fn(), finish: vi.fn(), submit: vi.fn(), recover: vi.fn(),
  cancel: vi.fn(async (_seq: number) => "cancelled"), open: vi.fn(async () => "opened"),
  saved: vi.fn(async () => ({ supported: true, account: "saved@example.com", hasPassword: true, remember: true, autoSignIn: true })),
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => {
  const services = await original<typeof Services>();
  return { ...services, DriveService: {
    ...services.DriveService, BeginQRSignIn: api.begin, PollQRSignIn: api.poll, FinishQRSignIn: api.finish, OpenQRSignIn: api.open, SignIn: api.submit, RecoverSignIn: api.recover, CancelSignIn: api.cancel,
    SavedSignIn: api.saved,
  } };
});
import { accounts, drive } from "./store";
import AccountDialogs from "./components/AccountDialogs.vue";
import SignInForm from "./components/SignInForm.vue";

function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason: unknown) => void };
  }).withResolvers<T>();
}

let app: App;
const host = document.createElement("div");
afterEach(() => {
  app.unmount();
  host.remove();
  accounts.dialog = null;
  accounts.list = [];
  accounts.needsBrowserTabConfirmation = false;
  drive.status = null;
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.resetAllMocks();
});

it.each([undefined, "", "owner"])("cancels QR before web authorization for %s and never opens a stale result", async account => {
  const url = fixture.verification_uri_complete;
  const grant = { id: "qr", state: "waiting", url, interval: 2, expiresAt: new Date(Date.now() + 60000).toISOString() };
  const { promise, resolve } = deferred<typeof grant>();
  api.begin.mockResolvedValueOnce(grant).mockReturnValueOnce(promise);
  const keepCurrent = !!account;
  if (account !== undefined) accounts.dialog = { kind: "signin", account, shortcut: keepCurrent ? vi.fn() : undefined };
  app = account === undefined ? createApp(SignInForm) : createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  const tab = (mode: string) => document.querySelector<HTMLButtonElement>(`[id$="-${mode}-tab"]`)!;
  tab("qr").dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
  await nextTick(); await nextTick();
  expect(document.activeElement).toBe(tab("social"));
  const first = api.begin.mock.calls[0][0].seq;
  expect(api.cancel).toHaveBeenCalledWith(first);
  const panel = document.querySelector('[role="tabpanel"]')!;
  expect(panel.querySelector("img,input")).toBeNull();
  const provider = account === undefined ? "Google" : account ? "Apple" : "Facebook";
  const signIn = Array.from(panel.querySelectorAll("button")).find(button => button.textContent?.trim() === `使用 ${provider} 登录`);
  expect(signIn?.disabled).toBe(false);
  signIn!.click();
  expect(api.begin).toHaveBeenLastCalledWith(expect.objectContaining({ account: account ?? "", keepCurrent }));
  tab("password").click();
  await nextTick();
  const second = api.begin.mock.calls[1][0].seq;
  expect(second).toBeGreaterThan(first);
  expect(api.cancel).toHaveBeenLastCalledWith(second);
  resolve({ ...grant, id: "browser" });
  await nextTick();
  expect(api.open).not.toHaveBeenCalled();
  expect(api.cancel).toHaveBeenCalledTimes(2);
  expect(document.querySelector('[autocomplete="current-password"]')).not.toBeNull();
});

it("keeps the device receipt authoritative over Escape and tab changes during commit", async () => {
  vi.useFakeTimers();
  const grant = { id: "browser", state: "waiting", url: fixture.verification_uri_complete, interval: 1, expiresAt: new Date(Date.now() + 60000).toISOString() };
  api.begin.mockResolvedValueOnce({ ...grant, id: "qr" }).mockResolvedValueOnce(grant);
  api.poll.mockResolvedValue({ state: "authorized" });
  const { promise, resolve: finish } = deferred<Services.SignInResult>();
  api.finish.mockReturnValue(promise);
  const shortcut = vi.fn();
  accounts.dialog = { kind: "signin", account: "owner", shortcut };
  app = createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  document.querySelector<HTMLButtonElement>("#account-social-tab")!.click();
  await nextTick();
  document.querySelector<HTMLButtonElement>(".provider")!.click();
  await vi.advanceTimersByTimeAsync(1000);
  expect(api.finish).toHaveBeenCalledExactlyOnceWith("browser");
  document.querySelector<HTMLButtonElement>("#account-password-tab")!.click();
  window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  await nextTick();
  expect(document.body.textContent).toContain("正在完成登录");
  expect(shortcut).not.toHaveBeenCalled();
  finish({ failure: "", account: { id: "owner" }, status: { accountId: "main" }, existed: true } as Services.SignInResult);
  await vi.advanceTimersByTimeAsync(0);
  expect(shortcut).toHaveBeenCalledExactlyOnceWith(true);
  expect(accounts.dialog).toBeNull();
  expect(api.cancel).not.toHaveBeenCalledWith(api.begin.mock.calls[1][0].seq);
});

it.each(["opted out", "read failed"])("blocks early password submits and respects %s", async mode => {
  const saved = deferred<Services.SavedSignIn>();
  api.saved.mockReturnValueOnce(saved.promise);
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockResolvedValue({ failure: "credentials", message: "refused" });
  app = createApp(SignInForm);
  document.body.append(host);
  app.mount(host);
  host.querySelector<HTMLButtonElement>("#login-password-tab")!.click();
  await nextTick();
  for (const input of Array.from(host.querySelectorAll("input"))) {
    input.value = input.type === "password" ? "typed" : "owner@example.com";
    input.dispatchEvent(new Event("input"));
  }
  await nextTick();
  const button = host.querySelector<HTMLButtonElement>('button[type="submit"]')!;
  expect(button.disabled).toBe(true);
  host.querySelector("form")!.dispatchEvent(new Event("submit", { cancelable: true }));
  expect(api.submit).not.toHaveBeenCalled();
  if (mode === "read failed") saved.reject(new Error("unavailable"));
  else saved.resolve({ supported: true, account: "", hasPassword: false, remember: false, autoSignIn: false });
  await vi.waitFor(() => expect(button.disabled).toBe(false));
  button.click();
  await vi.waitFor(() => expect(api.submit).toHaveBeenCalledWith(expect.objectContaining({ remember: false, autoSignIn: false, password: "typed" })));
});

it("requires a typed password after opting out when keychain cleanup fails", async () => {
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockResolvedValue({ failure: "other", message: "vault refused deletion" });
  app = createApp(SignInForm);
  document.body.append(host);
  app.mount(host);
  host.querySelector<HTMLButtonElement>("#login-password-tab")!.click();
  await vi.waitFor(() => expect(host.querySelector('[role="checkbox"]')).not.toBeNull());
  host.querySelector<HTMLButtonElement>('[role="checkbox"]')!.click();
  const submit = host.querySelector<HTMLButtonElement>('button[type="submit"]')!;
  submit.click();
  await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent).toContain("vault refused deletion"));
  expect(host.querySelector<HTMLInputElement>('input[type="password"]')?.placeholder).toBe("");
  expect(submit.disabled).toBe(true);
});

it.each([undefined, "", "owner"])("keeps sign-in identity and password choices for %s", async account => {
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockResolvedValue({ failure: "credentials", message: "refused" });
  const keepCurrent = !!account;
  if (account !== undefined) accounts.dialog = { kind: "signin", account, shortcut: keepCurrent ? vi.fn() : undefined };
  app = account === undefined ? createApp(SignInForm) : createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  const root = document.body;
  expect(api.begin).toHaveBeenCalledWith(expect.objectContaining({ account: account ?? "", keepCurrent }));
  root.querySelectorAll<HTMLButtonElement>('[role="tab"]')[1].click();
  await vi.waitFor(() => expect(root.querySelector('input[autocomplete="username"]')).not.toBeNull());
  const input = root.querySelector<HTMLInputElement>('input[autocomplete="username"]')!;
  expect(input.value).toBe(account === "" ? "" : "saved@example.com");
  if (account === "") {
    input.value = "new@example.com";
    input.dispatchEvent(new Event("input"));
    await nextTick();
    expect(root.querySelector('input[autocomplete="current-password"]')?.getAttribute("placeholder")).toBe("");
    const password = root.querySelector<HTMLInputElement>('input[type="password"]')!;
    password.value = "typed";
    password.dispatchEvent(new Event("input"));
  }
  const [remember, auto] = Array.from(root.querySelectorAll<HTMLButtonElement>('[role="checkbox"]'));
  remember.click(); await nextTick();
  expect(auto.getAttribute("aria-checked")).toBe("false");
  auto.click(); await nextTick();
  expect(remember.getAttribute("aria-checked")).toBe("true");
  root.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
  await vi.waitFor(() => expect(root.querySelector('[role="alert"]')?.textContent).toContain("refused"));
  expect(api.submit).toHaveBeenCalledWith(expect.objectContaining({ account: account ?? "", keepCurrent, login: input.value, password: account === "" ? "typed" : "" }));
});

it.each(["event", "cancel reply", "lost reply"])("waits for a claimed password login: %s", async phase => {
  const listen = vi.spyOn(Events, "On");
  const shortcut = vi.fn();
  const result = deferred<Services.SignInResult>();
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockReturnValue(result.promise);
  api.cancel.mockResolvedValue("committing");
  accounts.dialog = { kind: "signin", account: "owner", shortcut };
  app = createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  document.querySelector<HTMLButtonElement>("#account-password-tab")!.click();
  await vi.waitFor(() => expect(document.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(false));
  document.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
  const seq = api.submit.mock.calls[0][0].seq;
  if (phase === "event") {
    const onCommit = listen.mock.calls.find(([name]) => name === "drive:password-committing")![1];
    onCommit({ name: "drive:password-committing", data: seq });
  }
  if (phase === "lost reply") api.cancel.mockRejectedValueOnce(new Error("disconnected"));
  window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  await vi.waitFor(() => expect(document.body.textContent).toContain("正在完成登录"));
  expect(document.querySelectorAll("#account-password-panel :enabled")).toHaveLength(0);
  document.querySelector<HTMLButtonElement>("#account-social-tab")!.click();
  expect(document.querySelector("#account-password-panel")).not.toBeNull();
  expect(shortcut).not.toHaveBeenCalled();
  result.resolve({ failure: "", account: { id: "owner" }, status: { accountId: "main" }, existed: true } as Services.SignInResult);
  await vi.waitFor(() => expect(shortcut).toHaveBeenCalledExactlyOnceWith(true));
  expect(accounts.dialog).toBeNull();
});

it("recovers a lost password receipt without submitting the password twice", async () => {
  const shortcut = vi.fn();
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockRejectedValue(new Error("reply lost"));
  api.recover.mockResolvedValue({ failure: "", account: { id: "owner" }, status: { accountId: "main" }, existed: true });
  accounts.dialog = { kind: "signin", account: "owner", shortcut };
  app = createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  document.querySelector<HTMLButtonElement>("#account-password-tab")!.click();
  await vi.waitFor(() => expect(document.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(false));
  document.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
  await vi.waitFor(() => expect(shortcut).toHaveBeenCalledExactlyOnceWith(true));
  expect(api.submit).toHaveBeenCalledOnce();
  expect(api.recover).toHaveBeenCalledExactlyOnceWith(api.submit.mock.calls[0][0].seq);
});

it("changes tabs when the password cancellation result precedes the cancel acknowledgement", async () => {
  const reply = deferred<Services.SignInResult>();
  const ack = deferred<string>();
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockReturnValue(reply.promise);
  app = createApp(SignInForm);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  document.querySelector<HTMLButtonElement>("#login-password-tab")!.click();
  await vi.waitFor(() => expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(false));
  host.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
  await vi.waitFor(() => expect(api.submit).toHaveBeenCalledOnce());
  api.cancel.mockReturnValueOnce(ack.promise);
  document.querySelector<HTMLButtonElement>("#login-social-tab")!.click();
  reply.resolve({ failure: "cancelled" } as Services.SignInResult);
  await vi.waitFor(() => expect(document.querySelector<HTMLInputElement>('input[autocomplete="username"]')!.disabled).toBe(false));
  ack.resolve("cancelled");
  await vi.waitFor(() => expect(document.querySelector("#login-social-panel")).not.toBeNull());
});

it("cancels an owner re-login on Escape and ignores a late refusal", async () => {
  const closed = vi.fn();
  const { promise, resolve } = deferred<Services.SignInResult>();
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockReturnValue(promise);
  accounts.dialog = { kind: "signin", account: "owner", shortcut: closed };
  app = createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  document.querySelector<HTMLButtonElement>("#account-password-tab")!.click();
  await vi.waitFor(() => expect(document.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(false));
  document.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
  expect(api.submit).toHaveBeenCalledOnce();
  window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  await vi.waitFor(() => expect(closed).toHaveBeenCalledWith(false));
  expect(api.cancel).toHaveBeenCalledOnce();
  resolve({ failure: "credentials", message: "old" } as Services.SignInResult);
  await promise;
  expect(accounts.dialog).toBeNull();
  expect(document.body.textContent).not.toContain("old");
});
