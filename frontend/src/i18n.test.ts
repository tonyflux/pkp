import { describe, expect, it, vi } from "vitest";
import { watch } from "vue";
import { check } from "../scripts/i18n-check.mjs";
import { applyLanguage, i18n, resolveLocale, t } from "./i18n";

describe("i18n", () => {
  it("has no untranslated text, missing or unused entries", async () => {
    const { problems } = (await check()) as { problems: string[] };
    expect(problems).toEqual([]);
  }, 60_000);

  it("resolves system language lists", () => {
    expect(resolveLocale(["zh-Hans-CN"])).toBe("zh-Hans");
    expect(resolveLocale(["zh-SG"])).toBe("zh-Hans");
    expect(resolveLocale(["zh-HK"])).toBe("zh-Hant");
    expect(resolveLocale(["zh-Hant-TW"])).toBe("zh-Hant");
    expect(resolveLocale(["zh-Hans-HK"])).toBe("zh-Hans");
    expect(resolveLocale(["fr-FR", "ko-KR"])).toBe("ko");
    expect(resolveLocale(["en-GB", "ja-JP"])).toBe("en");
    expect(resolveLocale(["fr-FR"])).toBe("en");
    expect(resolveLocale([])).toBe("en");
  });

  it("keeps a newer language choice while translations are loading", async () => {
    const pending = applyLanguage("en", "en");
    await applyLanguage("zh-Hans", "zh-Hans");
    await pending;
    expect(document.documentElement.lang).toBe("zh-CN");
    expect(t("跟随系统")).toBe("跟随系统");
  });

  it("never publishes a late catalog over a newer selection", async () => {
    const { promise: waiting, resolve: finish } = (Promise as PromiseConstructor & {
      withResolvers(): { promise: Promise<void>; resolve: () => void };
    }).withResolvers();
    vi.doMock("./locales/index.ts?lang=ja", async () => {
      await waiting;
      return { default: { 跟随系统: "システムに合わせる" } };
    });
    const seen: string[] = [];
    const stop = watch(() => i18n.locale, () => seen.push(t("跟随系统")), { flush: "sync" });
    try {
      const pending = applyLanguage("ja", "ja");
      await applyLanguage("system", "zh-Hant");
      finish();
      await pending;
      expect(seen).toEqual(["跟隨系統"]);
      expect(t("跟随系统")).toBe("跟隨系統");
      expect(localStorage.getItem("pkp.language")).toBe("system");
      expect(localStorage.getItem("pkp.locale")).toBe("zh-Hant");
    } finally {
      finish();
      stop();
      vi.doUnmock("./locales/index.ts?lang=ja");
      await applyLanguage("zh-Hans", "zh-Hans");
    }
  });

  it("keeps the active catalog and preference if the newest import fails", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    vi.doMock("./locales/index.ts?lang=ko", () => { throw new Error("unavailable"); });
    try {
      await applyLanguage("system", "en");
      await Promise.all([applyLanguage("ja", "ja"), applyLanguage("ko", "ko")]);
      expect(i18n).toMatchObject({ pref: "system", locale: "en" });
      expect(document.documentElement.lang).toBe("en-US");
      expect(t("{n} 项需处理", { n: 1 })).toBe("1 needs attention");
      expect(t("{n} 项需处理", { n: 2 })).toBe("2 need attention");
      expect(localStorage.getItem("pkp.language")).toBe("system");
      expect(localStorage.getItem("pkp.locale")).toBe("en");
    } finally {
      vi.doUnmock("./locales/index.ts?lang=ko");
      error.mockRestore();
      await applyLanguage("zh-Hans", "zh-Hans");
    }
  });

  it("translates with params and falls back to the source", async () => {
    try {
      await applyLanguage("en", "en");
      expect(t("跟随系统当前语言（{name}）", { name: "English" })).toBe("Follows your system language (English)");
      expect(t("没有这条文字 {n}", { n: 12345 })).toBe("没有这条文字 12,345");
      expect(t("ctx|没有这条文字")).toBe("没有这条文字");
      expect(t("constructor")).toBe("constructor");
    } finally {
      await applyLanguage("zh-Hans", "zh-Hans");
    }
  });
});
