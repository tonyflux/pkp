import { afterEach, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const api = vi.hoisted(() => ({ begin: vi.fn(), submit: vi.fn(), cancel: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => {
  const services = await original<typeof Services>();
  return { ...services, DriveService: {
    ...services.DriveService, BeginQRSignIn: api.begin, SignIn: api.submit, CancelSignIn: api.cancel,
    SavedSignIn: async () => ({ supported: true, account: "saved@example.com", hasPassword: true, remember: true, autoSignIn: true }),
  } };
});
import { accounts, drive } from "./store";
import AccountDialogs from "./components/AccountDialogs.vue";
import SignInForm from "./components/SignInForm.vue";

let app: App;
const host = document.createElement("div");
afterEach(() => {
  app.unmount();
  host.remove();
  accounts.dialog = null;
  accounts.list = [];
  drive.status = null;
  vi.resetAllMocks();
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

it("cancels an owner re-login on Escape and ignores a late refusal", async () => {
  const closed = vi.fn();
  let resolve!: (result: Services.SignInResult) => void;
  const promise = new Promise<Services.SignInResult>(done => { resolve = done; });
  api.begin.mockResolvedValue({ state: "error", id: "" });
  api.submit.mockReturnValue(promise);
  api.cancel.mockResolvedValue(undefined);
  accounts.dialog = { kind: "signin", account: "owner", shortcut: closed };
  app = createApp(AccountDialogs);
  document.body.append(host);
  app.mount(host);
  await nextTick();
  document.querySelector<HTMLButtonElement>("#account-password-tab")!.click();
  await nextTick();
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
