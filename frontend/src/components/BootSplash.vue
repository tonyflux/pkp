<script setup lang="ts">
// This is an abstract workspace: it never keeps account, file, or avatar data.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import Icon from "./Icon.vue";
import Logo from "./Logo.vue";
import { bootstrap, ui } from "../store";
import { t } from "../i18n";

const props = withDefaults(defineProps<{ ready: boolean; contentReady?: boolean; skipAnimation?: boolean }>(), { contentReady: true });
const emit = defineEmits<{ (event: "done"): void; (event: "handoff", active: boolean): void }>();
type Box = { x: number; y: number; width: number; height: number };
type Part = "nav" | "toolbar" | "page" | "panel";

const EXPAND_MS = 1050;
const CONTENT_WAIT_MS = 1500;
const LAND_MS = 820;
const FADE_MS = 220;

const sizes = ref({ width: window.innerWidth, height: window.innerHeight });
const landing = ref(false);
const fading = ref(false);
const reduced = ref(false);
const failed = computed(() => !!ui.bootError);
const navPlate = ref<HTMLElement>();
const toolbarPlate = ref<HTMLElement>();
const pagePlate = ref<HTMLElement>();
const panelPlate = ref<HTMLElement>();
let mountedAt = 0;
let readyAt: number | undefined;
let generation = 0;
let timer = 0;
let frame = 0;
let stopped = false;
let finished = false;
let resize: ResizeObserver | undefined;
let media: MediaQueryList | undefined;

const parts = computed(() => {
  const { width, height } = sizes.value;
  const compact = width <= 1079;
  const nav = compact ? 72 : 248;
  const panel = width >= 960 ? Math.min(264, width * 0.27) : 0;
  return {
    nav: { x: 0, y: 0, width: nav, height },
    toolbar: { x: nav, y: 0, width: width - nav, height: 56 },
    page: { x: nav, y: 56, width: Math.max(1, width - nav - panel), height: height - 56 },
    panel: { x: width - panel, y: 56, width: panel, height: height - 56 },
  } satisfies Record<Part, Box>;
});

function styleFor(part: Part, index: number) {
  const box = parts.value[part];
  return {
    left: `${box.x}px`, top: `${box.y}px`, width: `${box.width}px`, height: `${box.height}px`,
    "--lift": `${18 + index * 10}px`, "--stagger": `${index * 65}ms`,
  };
}

function measure(): void {
  sizes.value = { width: window.innerWidth, height: window.innerHeight };
}

function finish(): void {
  if (finished || stopped) return;
  finished = true;
  emit("handoff", false);
  emit("done");
}

async function land(ticket: number): Promise<void> {
  if (stopped || ticket !== generation || failed.value || !props.ready) return;
  if (reduced.value || document.visibilityState !== "visible") { finish(); return; }
  await nextTick();
  if (stopped || ticket !== generation || failed.value || !props.ready) return;

  // The login page has no matching workspace panels; do not morph into a fake one.
  if (!document.querySelector(".shell")) {
    fading.value = true;
    timer = window.setTimeout(finish, FADE_MS);
    return;
  }
  // Measure the already-rendered shell once; never read or retain its content.
  const targets: [Part, HTMLElement | undefined, string][] = [
    ["nav", navPlate.value, ".shell > .nav"],
    ["toolbar", toolbarPlate.value, ".shell .stack > .toolbar"],
    ["page", pagePlate.value, ".shell .content > .canvas"],
    ["panel", panelPlate.value, ".shell .content > .panel"],
  ];
  const world = document.querySelector<HTMLElement>(".boot-world");
  const camera = world && getComputedStyle(world).transform;
  const transforms = targets.map(([part, plate, selector]) => {
    const target = document.querySelector<HTMLElement>(selector);
    if (!plate || !target || !target.getClientRects().length) return { plate, transform: "translate3d(0px, 0px, 0px) scale(1, 1)" };
    const rect = target.getBoundingClientRect();
    const from = parts.value[part];
    if (!rect.width || !rect.height || !from.width || !from.height) return { plate, transform: "translate3d(0px, 0px, 0px) scale(1, 1)" };
    return {
      plate,
      transform: `translate3d(${rect.left - from.x}px, ${rect.top - from.y}px, 0px) scale(${rect.width / from.width}, ${rect.height / from.height})`,
    };
  });
  frame = requestAnimationFrame(() => {
    if (stopped || ticket !== generation || failed.value || !props.ready) return;
    if (world && camera) {
      world.style.transform = camera;
      world.style.animation = "none";
    }
    for (const { plate, transform } of transforms) {
      if (!plate) continue;
      plate.style.transform = getComputedStyle(plate).transform;
      plate.style.animation = "none";
      plate.style.setProperty("--land-transform", transform);
    }
    // Commit the current pose before transitioning to the shared camera.
    void world?.offsetWidth;
    frame = requestAnimationFrame(() => {
      if (stopped || ticket !== generation || failed.value || !props.ready) return;
      landing.value = true;
      emit("handoff", true);
      world?.style.removeProperty("transform");
      for (const { plate } of transforms) plate?.style.removeProperty("transform");
      timer = window.setTimeout(finish, LAND_MS);
    });
  });
}

function schedule(): void {
  if ((landing.value || fading.value) && props.ready && !failed.value) return;
  const ticket = ++generation;
  window.clearTimeout(timer);
  cancelAnimationFrame(frame);
  if (!props.ready || failed.value) {
    readyAt = undefined;
    landing.value = false;
    fading.value = false;
    for (const element of [document.querySelector<HTMLElement>(".boot-world"), navPlate.value, toolbarPlate.value, pagePlate.value, panelPlate.value]) {
      element?.style.removeProperty("transform");
      element?.style.removeProperty("animation");
    }
    emit("handoff", false);
    return;
  }
  if (reduced.value || document.visibilityState !== "visible") { finish(); return; }
  readyAt ??= performance.now();
  const expanded = mountedAt + EXPAND_MS;
  const contentLimit = readyAt + CONTENT_WAIT_MS;
  const next = props.contentReady ? expanded : Math.max(expanded, contentLimit);
  timer = window.setTimeout(() => void land(ticket), Math.max(0, next - performance.now()));
}

function motionChanged(): void {
  reduced.value = media?.matches ?? false;
  if (reduced.value && props.ready && !failed.value) finish();
}

function visibilityChanged(): void {
  if (document.visibilityState !== "visible" && props.ready && !failed.value) finish();
}

onMounted(() => {
  if (props.skipAnimation) return;
  watch(() => [props.ready, props.contentReady, failed.value] as const, schedule);
  mountedAt = performance.now();
  measure();
  media = window.matchMedia("(prefers-reduced-motion: reduce)");
  motionChanged();
  media.addEventListener("change", motionChanged);
  document.addEventListener("visibilitychange", visibilityChanged);
  resize = new ResizeObserver(() => {
    if (sizes.value.width === window.innerWidth && sizes.value.height === window.innerHeight) return;
    if (landing.value) finish();
    else measure();
  });
  resize.observe(document.documentElement);
  schedule();
});
onBeforeUnmount(() => {
  stopped = true;
  generation++;
  window.clearTimeout(timer);
  cancelAnimationFrame(frame);
  resize?.disconnect();
  media?.removeEventListener("change", motionChanged);
  document.removeEventListener("visibilitychange", visibilityChanged);
});
</script>

<template>
  <div class="boot-cover" :class="{ landing, fading, failed }" :aria-busy="!ready && !failed" :role="failed ? undefined : 'status'" :aria-label="failed ? undefined : t('正在连接')" style="--wails-draggable: drag">
    <div v-if="!skipAnimation" class="boot-stage" aria-hidden="true">
      <div class="boot-world" :style="{ width: sizes.width + 'px', height: sizes.height + 'px' }">
        <div ref="navPlate" class="plate nav-plate" :style="styleFor('nav', 0)">
          <div class="brand-mark"><Logo :size="42" /><div class="brand-lines"><i /><i /></div></div>
          <div v-for="n in 8" :key="n" class="nav-line"><b /><i /></div>
          <div class="nav-account"><b /><i /></div>
        </div>
        <div ref="toolbarPlate" class="plate toolbar-plate" :style="styleFor('toolbar', 1)"><b /><b /><i /><b /><b /></div>
        <div ref="pagePlate" class="plate page-plate" :style="styleFor('page', 2)">
          <div class="page-head"><i /><i /></div>
          <div class="page-filters"><b v-for="n in 4" :key="n" /></div>
          <div class="file-grid"><div v-for="n in 6" :key="n" class="file-card"><b /><i /><i /></div></div>
        </div>
        <div v-if="parts.panel.width" ref="panelPlate" class="plate panel-plate" :style="styleFor('panel', 3)">
          <div class="panel-title"><i /><b /></div>
          <div class="panel-orbit"><Logo :size="62" /></div>
          <div v-for="n in 4" :key="n" class="panel-line"><i /><i /></div>
        </div>
      </div>
    </div>
    <section v-if="failed" class="boot-error glass glass-sheet" role="alert" style="--wails-draggable: no-drag">
      <Icon name="alert" :size="18" />
      <span>{{ ui.bootError }}</span>
      <button class="pill" @click="bootstrap()">{{ t("重试") }}</button>
    </section>
    <div v-else class="boot-caption" aria-hidden="true"><Logo :size="28" /><span>PKP</span><small>for PikPak</small></div>
  </div>
</template>

<style scoped>
.boot-cover {
  position: fixed; inset: 0; z-index: 100; overflow: hidden;
  background: var(--scene-background) var(--scene-image) center / cover no-repeat;
  pointer-events: auto;
}
.boot-stage { position: absolute; inset: 0; display: grid; place-items: center; overflow: hidden; }
.boot-world {
  position: relative; flex: none; transform-style: preserve-3d;
  transform: perspective(1600px) scale(.76) rotateX(12deg) rotateY(-12deg) rotateZ(1deg);
  animation: boot-arrive 850ms var(--ease) both;
  transition: transform 820ms cubic-bezier(.22,.61,.36,1);
}
.plate {
  position: absolute; overflow: hidden; border: 1px solid color-mix(in srgb, var(--fg) 22%, transparent);
  border-radius: 14px; background: color-mix(in srgb, var(--canvas-flat) 88%, transparent);
  box-shadow: 0 18px 50px rgba(14, 34, 62, .14), 0 1px 0 var(--glass-rim) inset;
  transform: translate3d(0, 0, var(--lift)) scale(1, 1);
  animation: boot-plate 750ms var(--ease) var(--stagger) both;
  transform-origin: top left;
  transition: transform 820ms cubic-bezier(.22,.61,.36,1);
}
.plate i, .plate b { display: block; flex: none; background: color-mix(in srgb, var(--fg) 20%, transparent); border-radius: 99px; }
.nav-plate { padding: 44px 18px 22px; }
.brand-mark { display: flex; align-items: center; gap: 10px; margin-bottom: 34px; }
.brand-lines { flex: 1; min-width: 0; display: grid; gap: 7px; }
.brand-lines i:first-child { width: 65%; height: 7px; }
.brand-lines i:last-child { width: 45%; height: 4px; }
.nav-line { display: flex; align-items: center; gap: 13px; height: 43px; }
.nav-line b { width: 20px; height: 20px; border-radius: 6px; background: var(--accent-soft); }
.nav-line i { width: 45%; height: 5px; }
.nav-account { position: absolute; display: flex; align-items: center; gap: 12px; left: 18px; right: 18px; bottom: 24px; }
.nav-account b { width: 32px; height: 32px; border-radius: 50%; background: var(--accent-soft); }
.nav-account i { width: 48%; height: 5px; }
.toolbar-plate { display: flex; align-items: center; gap: 16px; padding: 0 20px; }
.toolbar-plate b { width: 18px; height: 18px; border-radius: 5px; background: var(--accent-soft); }
.toolbar-plate i { height: 6px; width: min(36%, 260px); margin-right: auto; }
.page-plate { padding: 32px clamp(20px, 3vw, 42px); }
.page-head { display: grid; gap: 12px; margin-bottom: 28px; }
.page-head i:first-child { width: 110px; height: 13px; }
.page-head i:last-child { width: 165px; height: 5px; }
.page-filters { display: flex; gap: 10px; margin-bottom: 32px; }
.page-filters b { width: 64px; height: 25px; border-radius: 8px; background: var(--accent-soft); }
.file-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; }
.file-card { display: grid; gap: 9px; min-width: 0; padding: 10px; border: 1px solid var(--line); border-radius: 10px; }
.file-card b { width: 100%; height: clamp(50px, 11vh, 112px); border-radius: 7px; background: var(--accent-soft); }
.file-card i { width: 70%; height: 5px; }
.file-card i:last-child { width: 42%; height: 4px; }
.panel-plate { padding: 30px 22px; }
.panel-title { display: flex; justify-content: space-between; align-items: center; }
.panel-title i { width: 82px; height: 7px; }
.panel-title b { width: 18px; height: 18px; border-radius: 5px; }
.panel-orbit { display: grid; place-items: center; width: 104px; height: 104px; margin: 45px auto; border: 1px solid color-mix(in srgb, var(--accent) 25%, transparent); border-radius: 50%; }
.panel-line { display: flex; justify-content: space-between; gap: 12px; margin: 20px 0; }
.panel-line i { width: 38%; height: 5px; }
.panel-line i:last-child { width: 28%; }
.boot-caption { position: absolute; left: 50%; bottom: 22px; display: flex; align-items: center; gap: 7px; transform: translateX(-50%); font-size: 13px; font-weight: 650; letter-spacing: .02em; color: var(--fg); }
.boot-caption small { color: var(--fg-dim); font-size: 11px; font-weight: 400; }
.boot-error { position: absolute; left: 50%; top: 50%; display: flex; align-items: center; gap: 12px; width: min(440px, calc(100% - 32px)); padding: 20px; border-radius: var(--radius-sheet); transform: translate(-50%, -50%); color: var(--danger); }
.boot-error span { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.failed .boot-stage { opacity: .22; }
.landing { background: transparent; }
.landing .boot-world { transform: perspective(1600px) scale(1) rotateX(0deg) rotateY(0deg) rotateZ(0deg); animation: none; }
.landing .plate { transform: var(--land-transform, translate3d(0, 0, 0) scale(1, 1)); animation: none; opacity: 0; transition: transform 820ms cubic-bezier(.22,.61,.36,1), opacity 620ms ease; }
.landing .boot-caption { opacity: 0; transition: opacity 250ms ease; }
.fading { opacity: 0; transition: opacity 220ms ease; }
@keyframes boot-arrive { from { transform: perspective(1600px) scale(.69) rotateX(19deg) rotateY(-18deg) rotateZ(2deg); } to { transform: perspective(1600px) scale(.76) rotateX(12deg) rotateY(-12deg) rotateZ(1deg); } }
@keyframes boot-plate { from { transform: translate3d(0, 0, 0) scale(1, 1); } to { transform: translate3d(0, 0, var(--lift)) scale(1, 1); } }
@media (max-width: 1079px) { .nav-plate { padding-inline: 16px; } .brand-lines, .nav-line i, .nav-account i { display: none; } }
@media (max-width: 640px) { .file-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } .page-filters b { width: 42px; } }
@media (prefers-reduced-motion: reduce) { .boot-world { transform: none; animation: none; } .plate { transform: none; animation: none; } }
</style>
