import { afterEach, describe, expect, it, vi } from "vitest";
import { seekInterval, setSeekInterval } from "./seek";

const key = "pkp.seekInterval";

afterEach(() => {
  setSeekInterval(15);
  localStorage.removeItem(key);
  vi.restoreAllMocks();
});

describe("seek interval", () => {
  it("restores the stored interval on restart", async () => {
    setSeekInterval(5);
    expect(localStorage.getItem(key)).toBe("5");
    vi.resetModules();
    // A fresh module represents the next application launch and reads localStorage again.
    const restarted = await import("./seek");
    expect(restarted.seekInterval.value).toBe(5);
  });

  it.each(["", "0", "-5", "1.5", "1000", "NaN", null])("falls back to 15 seconds for invalid or removed values (%s)", async (value) => {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
    // Storage is read only at module initialization, not through browser events.
    vi.resetModules();
    const restarted = await import("./seek");
    expect(restarted.seekInterval.value).toBe(15);
  });

  it("accepts the maximum and leaves it unchanged on invalid input", () => {
    expect(setSeekInterval(999)).toBe(true);
    for (const value of [0, -5, 1.5, 1000, NaN]) expect(setSeekInterval(value)).toBe(false);
    expect(seekInterval.value).toBe(999);
    expect(localStorage.getItem(key)).toBe("999");
  });
});
