import { afterEach, describe, expect, it, vi } from "vitest";

const backend = vi.hoisted(() => ({ clear: vi.fn(), set: vi.fn(), pick: vi.fn() }));
vi.mock("@wailsio/runtime", async (original) => ({
  ...await original<object>(), Dialogs: { OpenFile: backend.pick },
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  AppearanceService: { ClearWallpaper: backend.clear, SetWallpaper: backend.set },
  DriveService: { Status: vi.fn().mockResolvedValue(null) }, PlayerService: {}, AppLockService: {}, ExternalOpenService: {},
  MenuBarService: {}, NotifyService: {}, TelemetryService: {},
}));

import { clearWallpaper, forgetWallpaper, pickWallpaper, setContentOpacity, setReduceTransparency, ui, wallpaperSrc } from "./store";

afterEach(() => {
  backend.clear.mockReset();
  backend.set.mockReset();
  backend.pick.mockReset();
  vi.restoreAllMocks();
  forgetWallpaper();
  setReduceTransparency(false);
  setContentOpacity(80);
  localStorage.removeItem("pkp.contentOpacity");
  localStorage.removeItem("pkp.reduceTransparency");
  ui.message = "";
});

describe("restore default appearance", () => {
  it("clears the custom image and restores 80% even when reduced transparency is enabled", async () => {
    backend.clear.mockResolvedValue(undefined);
    ui.wallpaper = "custom";
    localStorage.setItem("pkp.wallpaper", "custom");
    setContentOpacity(17);
    setReduceTransparency(true);

    await clearWallpaper();

    expect(backend.clear).toHaveBeenCalledOnce();
    expect(ui.wallpaper).toBe("");
    expect(localStorage.getItem("pkp.wallpaper")).toBeNull();
    expect(ui.contentOpacity).toBe(80);
    expect(localStorage.getItem("pkp.contentOpacity")).toBe("80");
    expect(ui.reduceTransparency).toBe(true);
  });

  it("keeps the chosen wallpaper in memory and reports a full store without repeating the notice", async () => {
    backend.pick.mockResolvedValue("picture.jpg");
    backend.set.mockResolvedValueOnce("v1").mockResolvedValueOnce("v2");
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("Full", "QuotaExceededError"); });

    await pickWallpaper();
    expect(backend.set).toHaveBeenCalledWith("picture.jpg");
    expect(wallpaperSrc.value).toBe("/appearance/wallpaper?v=v1");
    expect(localStorage.getItem("pkp.wallpaper")).toBeNull();
    expect(ui.messageTone).toBe("error");
    expect(ui.message).toContain("无法保存");
    const serial = ui.messageSerial;
    await pickWallpaper();
    expect(wallpaperSrc.value).toBe("/appearance/wallpaper?v=v2");
    expect(ui.messageSerial).toBe(serial);
  });

  it("applies the reset despite a denied marker removal, without notifying on passive image cleanup", async () => {
    backend.clear.mockResolvedValue(undefined);
    ui.wallpaper = "custom";
    localStorage.setItem("pkp.wallpaper", "custom");
    setContentOpacity(17);
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new DOMException("Blocked", "SecurityError"); });
    await clearWallpaper();
    expect(backend.clear).toHaveBeenCalledOnce();
    expect(wallpaperSrc.value).toBe("");
    expect(ui.contentOpacity).toBe(80);
    expect(localStorage.getItem("pkp.wallpaper")).toBe("custom");
    expect(ui.messageTone).toBe("error");
    expect(ui.message).toContain("无法保存");
    ui.message = "";
    forgetWallpaper();
    expect(ui.message).toBe("");
  });

  it("keeps the image and opacity when clearing the wallpaper fails", async () => {
    backend.clear.mockRejectedValue(new Error("disk error"));
    ui.wallpaper = "custom";
    localStorage.setItem("pkp.wallpaper", "custom");
    setContentOpacity(17);

    await clearWallpaper();

    expect(ui.wallpaper).toBe("custom");
    expect(localStorage.getItem("pkp.wallpaper")).toBe("custom");
    expect(ui.contentOpacity).toBe(17);
    expect(localStorage.getItem("pkp.contentOpacity")).toBe("17");
    expect(ui.messageTone).toBe("error");
  });
});

describe("workspace transparency settings", () => {
  it("keeps the chosen opacity while reduced transparency is toggled", () => {
    setContentOpacity(35);
    setReduceTransparency(true);

    expect(document.documentElement.dataset.transparency).toBe("reduced");
    expect(document.documentElement.style.getPropertyValue("--content-opacity")).toBe("35%");

    setReduceTransparency(false);

    expect(document.documentElement.dataset.transparency).toBeUndefined();
    expect(document.documentElement.style.getPropertyValue("--content-opacity")).toBe("35%");
    expect(document.documentElement.style.getPropertyValue("--content-blur")).toBe("blur(16px)");
    setContentOpacity(100);
    expect(document.documentElement.style.getPropertyValue("--content-blur")).toBe("none");
  });
});
