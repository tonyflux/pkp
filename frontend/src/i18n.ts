// UI language: Simplified Chinese, Traditional Chinese, English, Japanese, Korean.
//
// Messages are keyed by their Simplified Chinese source text (gettext style): t(key)
// reads as the source and falls back to it, and src/locales/<area>.ts holds
// the four other languages per key. `{name}` takes a param; numbers are
// formatted for the locale. A key may carry a context prefix for two
// meanings of one word: a lowercase ASCII context followed by "|", dropped
// from the Simplified Chinese text.
//
// t() reads i18n.locale, so templates and computeds follow a switch. Text
// built once and kept (a toast already shown, an error from Go) stays in the
// language it was made in.
//
// Go owns the choice (settings.json `language`, DriveService.SetLanguage) so
// its notifications and errors match; every window follows `language:state`
// (main.ts). localStorage keeps the last one for first paint.
import { reactive } from "vue";
import { preferences } from "./preferences";
import type { Entry, Params, Text } from "./locales/types";
import type { LanguageState } from "../bindings/github.com/tonyflux/pkp/internal/services";

export type { Params } from "./locales/types";

export type Locale = "zh-Hans" | "zh-Hant" | "en" | "ja" | "ko";
export type LanguagePref = "system" | Locale;

/** The languages, each named in itself. */
export const LOCALES: readonly { value: Locale; label: string }[] = [
  { value: "zh-Hans", label: "简体中文" },
  { value: "zh-Hant", label: "繁體中文" },
  { value: "en", label: "English" },
  { value: "ja", label: "日本語" },
  { value: "ko", label: "한국어" },
];

const FIELD: Record<Exclude<Locale, "zh-Hans">, keyof Entry> = { "zh-Hant": "tw", en: "en", ja: "ja", ko: "ko" };
// Static imports would preload every translation in every window, including zh-Hans.
const catalogs = {
  tw: () => import("./locales/index.ts?lang=tw"),
  en: () => import("./locales/index.ts?lang=en"),
  ja: () => import("./locales/index.ts?lang=ja"),
  ko: () => import("./locales/index.ts?lang=ko"),
};

/** The tag Intl and <html lang> get for each locale. */
const TAG: Record<Locale, string> = { "zh-Hans": "zh-CN", "zh-Hant": "zh-TW", en: "en-US", ja: "ja-JP", ko: "ko-KR" };

const PREF_KEY = "pkp.language";
const LOCALE_KEY = "pkp.locale";

export function isLocale(v: unknown): v is Locale {
  return LOCALES.some((l) => l.value === v);
}

/**
 * resolveLocale picks the first supported language of a preference list
 * (BCP 47 tags, most wanted first). Chinese is Traditional when the tag says
 * Hant or a Traditional region (TW, HK, MO), else Simplified. Nothing
 * supported reads as English.
 */
export function resolveLocale(tags: readonly string[]): Locale {
  for (const raw of tags) {
    const parts = raw.toLowerCase().replace(/_/g, "-").split("-");
    switch (parts[0]) {
      case "zh":
        if (parts.includes("hant") || (!parts.includes("hans") && parts.some((p) => p === "tw" || p === "hk" || p === "mo"))) return "zh-Hant";
        return "zh-Hans";
      case "en":
        return "en";
      case "ja":
        return "ja";
      case "ko":
        return "ko";
    }
  }
  return "en";
}

function initial(): { pref: LanguagePref; locale: Locale } {
  const saved = preferences.getItem(PREF_KEY);
  const pref: LanguagePref = saved === "system" || isLocale(saved) ? saved : "system";
  if (pref !== "system") return { pref, locale: pref };
  const last = preferences.getItem(LOCALE_KEY);
  return { pref, locale: isLocale(last) ? last : resolveLocale(navigator.languages ?? [navigator.language]) };
}

const saved = initial();
// Source strings need no catalog. Load translations before publishing a
// non-source locale, including to synchronous watchers in dom.ts.
export const i18n = reactive({ pref: saved.pref, locale: "zh-Hans" as Locale });
document.documentElement.lang = TAG[i18n.locale];
let catalog: LocaleCatalog | undefined;
let languageRequest = 0;

export function prepareLanguage() {
  return applyLanguage(saved.pref, saved.locale, false);
}

export function applyLanguageState(s: LanguageState) {
  if (isLocale(s.locale) && (s.preference === "system" || isLocale(s.preference))) return applyLanguage(s.preference, s.locale);
}

/** Switch atomically even if a later choice overtakes a pending catalog read. */
export async function applyLanguage(pref: LanguagePref, locale: Locale, persist = true) {
  const request = ++languageRequest;
  let next = catalog;
  if (locale !== "zh-Hans" && locale !== i18n.locale) {
    try {
      next = (await catalogs[FIELD[locale]]()).default;
    } catch (error) {
      // A failed translation chunk must not strand a locked window. Keep
      // the last usable language and don't overwrite the saved preference.
      if (request === languageRequest) console.error("language: catalog unavailable", error);
      return;
    }
  }
  if (request !== languageRequest) return;
  i18n.pref = pref;
  catalog = locale === "zh-Hans" ? undefined : next;
  i18n.locale = locale;
  document.documentElement.lang = TAG[locale];
  if (!persist) return;
  preferences.setItem(PREF_KEY, pref);
  preferences.setItem(LOCALE_KEY, locale);
}

/** intlTag is the locale's tag for Intl formatters. */
export function intlTag(): string {
  return TAG[i18n.locale];
}

/** num groups a figure the locale's way (12,345). */
export function num(n: number): string {
  return n.toLocaleString(TAG[i18n.locale]);
}

// A context prefix: lowercase ASCII then "|", not part of the Simplified Chinese text.
const CONTEXT = /^[a-z][a-z0-9-]*\|/;

const warned = new Set<string>();

/** t is `key` in the language in force, its `{name}`s filled from params. */
export function t(key: string, params?: Params): string {
  const locale = i18n.locale;
  let text: Text | undefined;
  if (locale !== "zh-Hans") {
    const entry = catalog?.[key];
    text = typeof entry === "object" ? entry[FIELD[locale]] : entry;
    if (text === undefined && import.meta.env.DEV && !warned.has(key)) {
      warned.add(key);
      console.warn(`i18n: no ${locale} text for`, key);
    }
  }
  const values: Record<string, string> = {};
  if (params) for (const [k, v] of Object.entries(params)) values[k] = typeof v === "number" ? num(v) : v;
  if (typeof text === "function") return text(values);
  return (text ?? key.replace(CONTEXT, "")).replace(/\{(\w+)\}/g, (whole, name: string) => values[name] ?? whole);
}

/**
 * N_ marks a key that is translated later, where it is shown: a label in a
 * module-level table uses N_(key), and the template says t(label).
 */
export function N_<T extends string>(key: T): T {
  return key;
}
