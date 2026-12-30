import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, reactive, ref } from "vue";
import fixture from "../../internal/drive/testdata/device-authorization.json";
import type { QRSignInRequest, QRSignInState, SignInResult } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({
  begin: vi.fn<(request: QRSignInRequest) => Promise<QRSignInState>>(),
  poll: vi.fn<(id: string) => Promise<QRSignInState>>(),
  cancel: vi.fn<(seq: number) => Promise<void>>(),
  open: vi.fn<(id: string) => Promise<string>>(),
  sequence: 0,
  finish: vi.fn<(id: string, seq: number) => Promise<SignInResult>>(),
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  DriveService: { BeginQRSignIn: backend.begin, PollQRSignIn: backend.poll, OpenQRSignIn: backend.open },
}));
vi.mock("./store", () => ({
  accounts: reactive({ needsBrowserTabConfirmation: false, signInEpoch: 0 }),
  finishDeviceSignIn: backend.finish, nextSignIn: () => ++backend.sequence, cancelSignIn: backend.cancel,
}));
import { accounts } from "./store";
import DeviceSignIn from "./components/DeviceSignIn.vue";

const signedIn = {
  failure: "", message: "", existed: true,
  status: { accountId: "current", configured: true },
  account: { id: "current", current: true },
} as SignInResult;
const unmounts = new Set<() => void>();

function response(overrides: Partial<QRSignInState> = {}): QRSignInState {
  return {
    id: "qr-current", url: fixture.verification_uri_complete, expiresAt: new Date(Date.now() + 4000).toISOString(),
    interval: 1, state: "waiting", message: "", ...overrides,
  };
}
function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void };
  }).withResolvers<T>();
}
async function settle() { await Promise.resolve(); await nextTick(); await nextTick(); }
async function mountSignIn(browser = false) {
  const account = ref("current");
  const visible = ref(true);
  const complete = backend.finish;
  const host = document.createElement("div");
  document.body.append(host);
  const app = createApp({
    setup: () => () => visible.value
      ? h(DeviceSignIn, { key: account.value, account: account.value, browser, networkLink: true })
      : h("div", "password sign-in"),
  });
  app.mount(host);
  const unmount = () => { app.unmount(); host.remove(); unmounts.delete(unmount); };
  unmounts.add(unmount);
  await settle();
  return { host, account, visible, complete, unmount };
}
function button(host: HTMLElement, label: string) {
  const found = Array.from(host.querySelectorAll("button")).find((element) => element.textContent?.trim() === label);
  expect(found, `button: ${label}`).toBeDefined();
  return found!;
}
function expectExpired(host: HTMLElement) {
  expect(host.querySelector(".status-label")?.textContent).toBe("二维码已失效");
  expect(button(host, "刷新二维码").disabled).toBe(false);
  expect(host.querySelector(".network-actions")).toBeNull();
  expect(host.querySelector(".orbit")).toBeNull();
  expect(host.querySelector(".qr-square")?.getAttribute("aria-busy")).toBe("false");
  expect(vi.getTimerCount()).toBe(0);
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-11-04T12:00:00Z"));
  vi.resetAllMocks();
  backend.begin.mockImplementation(async ({ account }) => response({ id: `qr-${account}` }));
  backend.cancel.mockResolvedValue(undefined);
  backend.sequence = 0;
  backend.open.mockResolvedValue("opened");
  accounts.needsBrowserTabConfirmation = false;
  accounts.signInEpoch = 0;
  backend.finish.mockResolvedValue(signedIn);
});
afterEach(() => {
  for (const unmount of unmounts) unmount();
  vi.clearAllTimers();
  vi.useRealTimers();
});

const open = backend.open;

describe("PikPak browser sign-in", () => {
  afterEach(() => { vi.restoreAllMocks(); });

  it.each(["Google", "Apple", "Facebook"])("opens %s on request and completes the same grant after web consent", async provider => {
    backend.begin.mockResolvedValue(response({ url: undefined }));
    backend.poll.mockResolvedValueOnce(response({ state: "scanned" })).mockResolvedValueOnce(response({ state: "authorized" }));
    const { host, complete } = await mountSignIn(true);
    expect(open).not.toHaveBeenCalled();
    expect(backend.begin).not.toHaveBeenCalled();
    button(host, `使用 ${provider} 登录`).click();
    await settle();
    expect(backend.begin).toHaveBeenCalledWith(expect.objectContaining({ provider }));
    expect(open).toHaveBeenCalledExactlyOnceWith("qr-current");
    expect(host.innerHTML).not.toContain("public-code");
    await vi.advanceTimersByTimeAsync(1000);
    expect(host.textContent).toContain("请在浏览器中确认登录");
    expect(host.textContent).not.toContain("手机");
    button(host, `重新打开 ${provider} 登录`).click();
    await settle();
    expect(open).toHaveBeenCalledOnce();
    button(host, `已关闭，继续使用 ${provider}`).click();
    await vi.advanceTimersByTimeAsync(1000);
    expect(open).toHaveBeenCalledTimes(2);
    expect(open).toHaveBeenLastCalledWith("qr-current");
    expect(backend.begin).toHaveBeenCalledOnce();
    expect(complete).toHaveBeenCalledExactlyOnceWith("qr-current", 1);
    expect(host.textContent).toContain("登录成功");
    expect(vi.getTimerCount()).toBe(0);
  });

  it("does not open a rejected grant", async () => {
    backend.begin.mockResolvedValueOnce(response({ state: "error", url: undefined }));
    const { host } = await mountSignIn(true);
    button(host, "使用 Facebook 登录").click();
    await settle();
    expect(open).not.toHaveBeenCalled();
    expect(host.textContent).toContain("登录失败");
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(["exit", "portal", "transport"])("retries a failed launch without polling first: %s", async failure => {
    if (failure === "transport") open.mockRejectedValueOnce(new Error(fixture.verification_uri_complete));
    else open.mockResolvedValueOnce(failure === "exit" ? "failed" : "unknown");
    backend.begin.mockResolvedValueOnce(response({ url: undefined }));
    backend.poll.mockResolvedValue(response());
    const { host } = await mountSignIn(true);
    button(host, "使用 Apple 登录").click();
    await settle(); await settle();
    expect(host.textContent).toContain(failure === "exit" ? "无法打开系统浏览器" : "无法确认浏览器是否已打开");
    expect(host.innerHTML).not.toContain("public-code");
    await vi.advanceTimersByTimeAsync(1500);
    expect(backend.poll).not.toHaveBeenCalled();
    button(host, "重新打开 Apple 登录").click();
    await settle();
    if (failure !== "exit") {
      expect(open).toHaveBeenCalledOnce();
      button(host, "已关闭，继续使用 Apple").click();
      await settle();
    }
    expect(host.textContent).toContain("等待 Apple 登录");
    await vi.advanceTimersByTimeAsync(1000);
    expect(backend.poll).toHaveBeenCalledExactlyOnceWith("qr-current");
    await vi.advanceTimersByTimeAsync(1500);
    expect(host.textContent).toContain("登录链接已过期");
    expect(backend.cancel).toHaveBeenCalledWith(1);
    backend.begin.mockResolvedValueOnce(response({ id: "new", url: undefined }));
    button(host, "使用 Apple 登录").click();
    await settle();
    button(host, "已关闭，继续使用 Apple").click();
    await settle();
    expect(open).toHaveBeenLastCalledWith("new");
  });

  it("keeps the original poll after a failed reopen and shows a refused account", async () => {
    backend.begin.mockResolvedValueOnce(response({ url: undefined }));
    backend.poll.mockResolvedValueOnce(response({ state: "authorized" }));
    backend.finish.mockResolvedValueOnce({ ...signedIn, failure: "mismatch", message: "原账号保持不变" });
    const { host } = await mountSignIn(true);
    button(host, "使用 Apple 登录").click();
    await vi.advanceTimersByTimeAsync(900);
    open.mockResolvedValueOnce("failed");
    button(host, "重新打开 Apple 登录").click();
    await settle();
    button(host, "已关闭，继续使用 Apple").click();
    await settle();
    expect(host.textContent).toContain("无法打开系统浏览器");
    await vi.advanceTimersByTimeAsync(100);
    expect(host.textContent).toContain("原账号保持不变");
    expect(button(host, "使用 Google 登录").disabled).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(["portal", "transport"])("requires tab closure before changing provider on ambiguous %s dispatch", async reason => {
    if (reason === "portal") open.mockResolvedValueOnce("unknown");
    else open.mockRejectedValueOnce(new Error("no receipt"));
    const { host } = await mountSignIn(true);
    button(host, "使用 Google 登录").click();
    await settle(); await settle();
    button(host, "使用 Apple 登录").click();
    await settle();
    expect(open).toHaveBeenCalledOnce();
    expect(backend.begin).toHaveBeenCalledOnce();
    button(host, "已关闭，继续使用 Apple").click();
    await settle();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    expect(backend.begin).toHaveBeenLastCalledWith(expect.objectContaining({ provider: "Apple", seq: 2 }));
    expect(open).toHaveBeenCalledTimes(2);
  });

  it("never launches a stale browser page after a close while dispatch was pending", async () => {
    const opening = deferred<string>();
    open.mockReturnValueOnce(opening.promise);
    const { host } = await mountSignIn(true);
    button(host, "使用 Apple 登录").click();
    await settle();
    accounts.signInEpoch++;
    opening.resolve("opened");
    await vi.advanceTimersByTimeAsync(1500);
    expect(backend.poll).not.toHaveBeenCalled();
    expect(host.textContent).toContain("已取消授权");
    button(host, "使用 Google 登录").click();
    await settle();
    expect(host.textContent).toContain("请先关闭之前的登录标签页");
  });

  it("drops a grant issued to the previous window even if creation returns after reopening", async () => {
    const first = deferred<QRSignInState>();
    backend.begin.mockReturnValueOnce(first.promise);
    const { host } = await mountSignIn(true);
    button(host, "使用 Apple 登录").click();
    accounts.signInEpoch++;
    first.resolve(response());
    await settle();
    expect(open).not.toHaveBeenCalled();
    expect(host.textContent).toContain("已取消授权");
    button(host, "使用 Facebook 登录").click();
    await settle();
    expect(backend.begin).toHaveBeenLastCalledWith(expect.objectContaining({ epoch: 1 }));
    expect(open).toHaveBeenCalledOnce();
  });

  it("clears a hidden window's grant without cancelling a successor", async () => {
    backend.begin.mockResolvedValueOnce(response({ url: undefined })).mockResolvedValueOnce(response({ id: "next", url: undefined }));
    const { host } = await mountSignIn(true);
    button(host, "使用 Google 登录").click();
    await settle();
    accounts.signInEpoch = 1;
    await settle();
    expect(host.textContent).toContain("已取消授权");
    expect(vi.getTimerCount()).toBe(0);
    button(host, "使用 Apple 登录").click();
    await settle();
    button(host, "已关闭，继续使用 Apple").click();
    await settle();
    accounts.signInEpoch = 1;
    backend.poll.mockResolvedValueOnce(response({ id: "next", state: "authorized" }));
    await vi.advanceTimersByTimeAsync(1000);
    expect(backend.finish).toHaveBeenCalledExactlyOnceWith("next", 2);
    expect(backend.cancel).not.toHaveBeenCalled();
  });

  it("cancels the preceding provider and ignores late consent when switching", async () => {
    const old = deferred<QRSignInState>();
    backend.begin.mockResolvedValueOnce(response({ url: undefined })).mockResolvedValueOnce(response({ id: "next", url: undefined }));
    backend.poll.mockReturnValueOnce(old.promise).mockResolvedValueOnce(response({ id: "next", state: "authorized" }));
    const { host, complete } = await mountSignIn(true);
    button(host, "使用 Google 登录").click();
    await vi.advanceTimersByTimeAsync(1000);
    expect(button(host, "使用 Facebook 登录").disabled).toBe(true);
    button(host, "取消").click();
    await settle();
    button(host, "使用 Facebook 登录").click();
    await settle();
    expect(open).toHaveBeenCalledOnce();
    expect(backend.begin).toHaveBeenCalledOnce();
    button(host, "返回").click();
    await settle();
    button(host, "使用 Facebook 登录").click();
    await settle();
    button(host, "已关闭，继续使用 Facebook").click();
    await settle();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    expect(backend.begin).toHaveBeenLastCalledWith(expect.objectContaining({ provider: "Facebook", seq: 2 }));
    expect(open).toHaveBeenLastCalledWith("next");
    old.resolve(response({ state: "authorized" }));
    await settle();
    expect(complete).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1000);
    expect(backend.poll).toHaveBeenLastCalledWith("next");
    expect(complete).toHaveBeenCalledExactlyOnceWith("next", 2);
  });

  it("ignores a cancelled grant's late success after a replacement was declined", async () => {
    const old = deferred<QRSignInState>();
    backend.begin.mockResolvedValueOnce(response({ url: undefined })).mockResolvedValueOnce(response({ id: "next", url: undefined }));
    backend.poll.mockReturnValueOnce(old.promise).mockResolvedValueOnce(response({ state: "denied" }));
    const { host, complete } = await mountSignIn(true);
    button(host, "使用 Google 登录").click();
    await vi.advanceTimersByTimeAsync(1000);
    button(host, "取消").click();
    await settle();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    button(host, "使用 Apple 登录").click();
    await settle();
    button(host, "已关闭，继续使用 Apple").click();
    await vi.advanceTimersByTimeAsync(1000);
    old.resolve(response({ state: "authorized" }));
    await settle();
    expect(complete).not.toHaveBeenCalled();
    expect(host.textContent).toContain("已取消授权");
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("QR sign-in expiration", () => {
  it("emits an in-flight success once even after the local deadline", async () => {
    const poll = deferred<QRSignInState>();
    backend.poll.mockReturnValue(poll.promise);
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(1000);
    expect(backend.poll).toHaveBeenCalledExactlyOnceWith("qr-current");

    await vi.advanceTimersByTimeAsync(5000);
    expect(backend.cancel).not.toHaveBeenCalled();
    expect(view.host.textContent).not.toContain("二维码已失效");
    expect(view.host.querySelector(".qr-status small")?.textContent).toBe("00:00");
    expect(vi.getTimerCount()).toBe(0);
    poll.resolve(response({ state: "authorized" }));
    await settle();

    expect(view.complete).toHaveBeenCalledExactlyOnceWith("qr-current", 1);
    expect(view.host.querySelector(".status-label")?.textContent).toBe("登录成功");
    expect(view.host.querySelector(".qr-status small")).toBeNull();
    await vi.advanceTimersByTimeAsync(60000);
    expect(view.complete).toHaveBeenCalledTimes(1);
    expect(backend.poll).toHaveBeenCalledTimes(1);
    expect(backend.cancel).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(["waiting", "scanned", "network"])("expires a late %s response without polling again", async (state) => {
    const poll = deferred<QRSignInState>();
    backend.poll.mockReturnValue(poll.promise);
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(1000);
    await vi.advanceTimersByTimeAsync(5000);
    expect(backend.cancel).not.toHaveBeenCalled();
    poll.resolve(response({ state }));
    await settle();

    expectExpired(view.host);
    expect(view.complete).not.toHaveBeenCalled();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    await vi.advanceTimersByTimeAsync(60000);
    expect(backend.poll).toHaveBeenCalledTimes(1);
    expect(backend.begin).toHaveBeenCalledTimes(1);
  });

  it("expires a rejected in-flight request and permits an explicit fresh QR code", async () => {
    const poll = deferred<QRSignInState>();
    backend.poll.mockReturnValueOnce(poll.promise);
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(1000);
    await vi.advanceTimersByTimeAsync(5000);
    poll.reject(new Error("connection lost"));
    await settle();

    expectExpired(view.host);
    expect(view.complete).not.toHaveBeenCalled();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    await vi.advanceTimersByTimeAsync(60000);
    expect(backend.poll).toHaveBeenCalledTimes(1);
    expect(backend.begin).toHaveBeenCalledTimes(1);

    backend.poll.mockResolvedValueOnce(response({ state: "authorized" }));
    button(view.host, "刷新二维码").click();
    await settle();
    expect(backend.begin).toHaveBeenCalledTimes(2);
    expect(view.host.querySelector(".status-label")?.textContent).toBe("等待扫码");
    await vi.advanceTimersByTimeAsync(1000);
    expect(view.complete).toHaveBeenCalledExactlyOnceWith("qr-current", 2);
    expect(backend.poll).toHaveBeenCalledTimes(2);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("expires without polling when the deadline precedes the first poll", async () => {
    backend.begin.mockResolvedValueOnce(response({ interval: 5 }));
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(6000);

    expectExpired(view.host);
    expect(backend.poll).not.toHaveBeenCalled();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    expect(view.complete).not.toHaveBeenCalled();
  });

  it("does not refresh or schedule another retry while a network retry is unsettled", async () => {
    const poll = deferred<QRSignInState>();
    backend.poll.mockRejectedValueOnce(new Error("connection lost")).mockReturnValueOnce(poll.promise);
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(1000);
    expect(view.host.querySelector(".status-label")?.textContent).toBe("网络连接中断，正在重试");
    await vi.advanceTimersByTimeAsync(1000);
    expect(backend.poll).toHaveBeenCalledTimes(2);

    button(view.host, "重试连接").click();
    await vi.advanceTimersByTimeAsync(4000);
    button(view.host, "重试连接").click();
    await settle();
    expect(backend.begin).toHaveBeenCalledTimes(1);
    expect(backend.poll).toHaveBeenCalledTimes(2);
    expect(backend.cancel).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);

    poll.resolve(response({ state: "authorized" }));
    await settle();
    expect(view.complete).toHaveBeenCalledExactlyOnceWith("qr-current", 1);
    expect(view.host.querySelector(".network-actions")).toBeNull();
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(["unmount", "mode switch"])("ignores a stale success after deliberate %s", async (action) => {
    const poll = deferred<QRSignInState>();
    backend.poll.mockReturnValue(poll.promise);
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(1000);
    if (action === "unmount") view.unmount();
    else { view.visible.value = false; await nextTick(); }
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);

    await vi.advanceTimersByTimeAsync(5000);
    poll.resolve(response({ state: "authorized" }));
    await settle();
    expect(view.complete).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(60000);
    expect(backend.poll).toHaveBeenCalledTimes(1);
    expect(backend.begin).toHaveBeenCalledTimes(1);
  });

  it("keeps a deliberate successor authoritative over an old success", async () => {
    const oldPoll = deferred<QRSignInState>();
    const newPoll = deferred<QRSignInState>();
    backend.poll.mockReturnValueOnce(oldPoll.promise).mockReturnValueOnce(newPoll.promise);
    const view = await mountSignIn();
    await vi.advanceTimersByTimeAsync(1000);
    view.account.value = "successor";
    await settle();
    expect(backend.cancel).toHaveBeenCalledExactlyOnceWith(1);
    expect(backend.begin).toHaveBeenLastCalledWith(expect.objectContaining({ account: "successor", label: "" }));
    await vi.advanceTimersByTimeAsync(1000);
    expect(backend.poll).toHaveBeenLastCalledWith("qr-successor");

    oldPoll.resolve(response({ state: "authorized" }));
    await settle();
    expect(view.complete).not.toHaveBeenCalled();
    expect(view.host.querySelector(".status-label")?.textContent).toBe("等待扫码");
    await vi.advanceTimersByTimeAsync(6000);
    expect(backend.cancel).toHaveBeenCalledTimes(1);
    newPoll.resolve(response({ id: "qr-successor", state: "authorized" }));
    await settle();

    expect(view.complete).toHaveBeenCalledExactlyOnceWith("qr-successor", 2);
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(60000);
    expect(backend.poll).toHaveBeenCalledTimes(2);
    expect(view.complete).toHaveBeenCalledTimes(1);
  });
});
