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

  it("updates another window and falls back to 15 seconds for invalid or removed values", () => {
    window.dispatchEvent(new StorageEvent("storage", { key, newValue: "5", storageArea: localStorage }));
    expect(seekInterval.value).toBe(5);
    for (const value of ["", "0", "-5", "1.5", "1000", "NaN", null]) {
      window.dispatchEvent(new StorageEvent("storage", { key, newValue: value, storageArea: localStorage }));
      expect(seekInterval.value).toBe(15);
    }
    window.dispatchEvent(new StorageEvent("storage", { key, newValue: "999", storageArea: localStorage }));
    expect(seekInterval.value).toBe(999);
    window.dispatchEvent(new StorageEvent("storage", { key: null, storageArea: localStorage }));
    expect(seekInterval.value).toBe(15);
  });
});
