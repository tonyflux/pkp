<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { Browser } from "@wailsio/runtime";
import { i18n, LOCALES, t } from "../i18n";
import { parseMarkdown, plainText } from "../markdown";
import Icon from "./Icon.vue";
import MarkdownDoc from "./MarkdownDoc";

const props = defineProps<{ notes: string; compact?: boolean }>();
const titleId = useId();
const blocks = computed(() => parseMarkdown(props.notes).blocks);
const expanded = ref(false);
const notesRoot = ref<HTMLElement>();
const releaseError = ref("");

// Signed releases have one list per language. Keep the full, unabridged
// document available, even if only its first three items fit the preview.
const languageHeading = computed(() => {
  const lang = LOCALES.find(l => l.value === i18n.locale)?.label;
  const preferred = blocks.value.findIndex(b => b.t === "heading" && b.text === lang);
  if (preferred >= 0) return preferred;
  const fallback = LOCALES.find(l => l.value === (i18n.locale === "zh-Hant" ? "zh-Hans" : "en"))?.label;
  return blocks.value.findIndex(b => b.t === "heading" && b.text === fallback);
});
const highlights = computed(() => {
  const source = blocks.value;
  const start = languageHeading.value;
  for (let i = start + 1; i < source.length; i++) {
    const block = source[i];
    if (block.t === "heading" && LOCALES.some(l => l.label === block.text) && start >= 0) break;
    if (block.t === "list") {
      const lines: string[] = [];
      for (const item of block.items) {
        const first = item.c[0];
        if (first?.t === "p") {
          const text = plainText(first.c);
          const end = text.search(/[。！？]|[.!?](?=\s|$)/u);
          lines.push(end < 0 ? text : text.slice(0, end + 1));
        }
        if (lines.length === 3) break;
      }
      return lines;
    }
    if (block.t === "p") return [plainText(block.c)];
  }
  return [];
});

watch([expanded, languageHeading], ([open, index]) => {
  const root = notesRoot.value;
  if (!open || !root) return;
  const block = blocks.value[index];
  // The markdown parser emits only letters, numbers, underscores and hyphens.
  const heading = block?.t === "heading" ? root.querySelector<HTMLElement>(`[data-anchor="${block.anchor}"]`) : null;
  root.scrollTop = heading?.offsetTop ?? 0;
}, { flush: "post" });

async function followReleaseLink(href: string) {
  releaseError.value = "";
  if (href.startsWith("#")) {
    let anchor = href.slice(1);
    try { anchor = decodeURIComponent(anchor); } catch { /* Look up malformed escapes as written. */ }
    notesRoot.value?.querySelector<HTMLElement>(`[data-anchor="${CSS.escape(anchor.toLowerCase())}"]`)?.scrollIntoView({ block: "start" });
    return;
  }
  try {
    await Browser.OpenURL(href);
  } catch (err) {
    releaseError.value = t("无法打开链接：{error}", { error: err instanceof Error ? err.message : String(err) });
  }
}
</script>

<template>
  <section class="release-notes" :class="{ compact }" :aria-labelledby="titleId">
    <h3 :id="titleId">{{ compact && !expanded ? t("本次更新") : t("更新说明") }}</h3>
    <ul v-if="compact && !expanded && highlights.length" class="highlights">
      <li v-for="(line, i) in highlights" :key="i"><span>{{ line }}</span></li>
    </ul>
    <div v-else ref="notesRoot" class="notes" :tabindex="compact ? 0 : undefined"><MarkdownDoc :blocks="blocks" @link="followReleaseLink" /></div>
    <p v-if="releaseError && (!compact || expanded)" class="error" role="alert">{{ releaseError }}</p>
    <button v-if="compact && highlights.length" class="quiet expand" type="button" :aria-expanded="expanded" @click="expanded = !expanded">
      {{ expanded ? t("收起") : t("查看完整更新说明") }}<Icon :name="expanded ? 'chevronUp' : 'chevronDown'" :size="14" />
    </button>
  </section>
</template>

<style scoped>
h3 { margin: 0; font-size: 14px; }
.compact { background: var(--glass-inset); padding: 16px 18px 10px; border-radius: 16px; min-width: 0; }
.compact .notes { position: relative; max-height: min(32vh, 280px); overflow: auto; overscroll-behavior: contain; padding: 0 6px 0 0; scrollbar-width: thin; user-select: text; -webkit-user-select: text; }
.compact .notes:focus-visible { outline: 2px solid var(--accent); outline-offset: 3px; }
.highlights { margin: 11px 0 0; padding: 0; list-style: none; }
.highlights li { display: flex; align-items: baseline; gap: 10px; margin-top: 8px; font-size: 13px; line-height: 1.55; }
.highlights li::before { content: ""; flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--accent); transform: translateY(-2px); }
.highlights span { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; overflow-wrap: anywhere; }
.expand { color: var(--accent); margin: 6px 0 0 -6px; padding: 4px 6px; font-size: 12px; white-space: normal; text-align: start; }
.error { color: var(--danger); font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; margin: 10px 0 0; }
.notes { overflow-wrap: anywhere; font-size: 13px; line-height: 1.8; margin: 9px 0 0; }
.notes :deep(h1), .notes :deep(h2), .notes :deep(h3), .notes :deep(h4), .notes :deep(h5), .notes :deep(h6) { margin: 22px 0 8px; font-weight: 600; line-height: 1.4; letter-spacing: -.2px; }
.notes :deep(h1) { font-size: 20px; }
.notes :deep(h2) { font-size: 17px; }
.notes :deep(h3) { font-size: 15px; }
.notes :deep(h4), .notes :deep(h5), .notes :deep(h6) { font-size: 13px; }
.notes :deep(.md > :first-child) { margin-top: 0; }
.notes :deep(p), .notes :deep(ul), .notes :deep(ol) { margin: 0 0 12px; }
.notes :deep(ul), .notes :deep(ol) { padding-left: 22px; }
.notes :deep(li + li) { margin-top: 6px; }
.notes :deep(li > ul), .notes :deep(li > ol) { margin-bottom: 0; }
.notes :deep(blockquote) { margin: 14px 0; padding-left: 14px; border-left: 2px solid var(--accent); color: var(--fg-dim); }
.notes :deep(code) { font-family: ui-monospace, "SF Mono", Menlo, monospace; font-size: .9em; background: var(--glass-inset); padding: 2px 5px; border-radius: 4px; }
.notes :deep(.md-code) { margin: 12px 0; padding: 12px 14px; background: var(--glass-inset); border-radius: 10px; white-space: pre-wrap; overflow-wrap: anywhere; }
.notes :deep(.md-code code) { padding: 0; background: none; }
.notes :deep(a) { color: var(--accent); text-decoration: underline; text-underline-offset: 3px; }
.notes :deep(a:focus-visible) { outline: 2px solid var(--accent); outline-offset: 3px; border-radius: 3px; }
.notes :deep(hr) { margin: 20px 0; border: 0; border-top: 1px solid var(--line); }
.notes :deep(.md-table) { overflow-x: auto; margin: 12px 0; }
.notes :deep(table) { width: 100%; border-collapse: collapse; }
.notes :deep(th), .notes :deep(td) { padding: 6px 10px; border: 1px solid var(--line); }
.notes :deep(.md-image), .notes :deep(.md-link-off) { color: var(--fg-dim); border-bottom: 1px dashed var(--line-strong); }
.notes :deep(.task) { list-style: none; }
.notes :deep(.box) { display: inline-block; width: 12px; height: 12px; margin-right: 6px; border: 1px solid var(--line-strong); border-radius: 3px; vertical-align: -1px; }
.notes :deep(.box.on) { background: var(--accent); border-color: var(--accent); }
</style>
