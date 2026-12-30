import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { restartRipple } from "./restartRipple";

let button: HTMLButtonElement;
let animation: { onfinish: (() => void) | null; oncancel: (() => void) | null; cancel: () => void };
let animate: () => Animation;

beforeEach(() => {
  vi.useFakeTimers();
  button = document.createElement("button");
  document.body.append(button);
  animation = { onfinish: null, oncancel: null, cancel: vi.fn() };
  animate = vi.fn(() => animation as unknown as Animation);
  Object.defineProperty(HTMLElement.prototype, "animate", { configurable: true, value: animate });
});

afterEach(() => {
  Reflect.deleteProperty(HTMLElement.prototype, "animate");
  document.body.replaceChildren();
  delete document.documentElement.dataset.locked;
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("restart ripple", () => {
  it("cleans up its overlay before allowing installation", async () => {
    const pending = restartRipple(button, new AbortController().signal);
    expect(document.body.querySelector('[aria-hidden="true"]')).not.toBeNull();
    animation.onfinish?.();
    expect(await pending).toBe(true);
    expect(document.body.querySelector('[aria-hidden="true"]')).toBeNull();
    expect(animation.cancel).toHaveBeenCalledOnce();
  });

  it("continues without an animation when reduced motion is enabled", async () => {
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    expect(await restartRipple(button, new AbortController().signal)).toBe(true);
    expect(animate).not.toHaveBeenCalled();
  });

  it("does not leave a page image on screen or start another ripple while locked", async () => {
    const signal = new AbortController().signal;
    const pending = restartRipple(button, signal);
    document.documentElement.dataset.locked = "";
    expect(await pending).toBe(false);
    expect(document.body.querySelector('[aria-hidden="true"]')).toBeNull();
    expect(await restartRipple(button, signal)).toBe(false);
    expect(animate).toHaveBeenCalledOnce();
  });

  it("releases the installer when a suspended animation never sends a finish event", async () => {
    const pending = restartRipple(button, new AbortController().signal);
    await vi.advanceTimersByTimeAsync(2500);
    expect(await pending).toBe(true);
    expect(document.body.querySelector('[aria-hidden="true"]')).toBeNull();
    expect(animation.cancel).toHaveBeenCalledOnce();
  });

  it("allows installation when the renderer rejects the fallback animation", async () => {
    vi.mocked(animate).mockImplementationOnce(() => { throw new Error("unsupported keyframes"); });
    expect(await restartRipple(button, new AbortController().signal)).toBe(true);
    expect(document.body.querySelector('[aria-hidden="true"]')).toBeNull();
  });

  it("distinguishes animation cancellation from completion", async () => {
    const pending = restartRipple(button, new AbortController().signal);
    animation.oncancel?.();
    expect(await pending).toBe(false);
    expect(document.body.querySelector('[aria-hidden="true"]')).toBeNull();
  });

  it("cleans up when the initiating view disappears", async () => {
    const controller = new AbortController();
    const pending = restartRipple(button, controller.signal);
    controller.abort();
    expect(await pending).toBe(false);
    expect(await restartRipple(button, controller.signal)).toBe(false);
    expect(document.body.querySelector('[aria-hidden="true"]')).toBeNull();
  });
});
