<script setup lang="ts">
// Desktop Right-Edge Floating Window (?window=edgedock):
// Renders the transparent obsidian liquid notch pinned to the system desktop right edge,
// fed directly by Go's EdgeDockService and sized dynamically for click-through fidelity.
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { Events } from "@wailsio/runtime";
import { EdgeDockService } from "../bindings/github.com/tonyflux/pkp/internal/services";
import type { EdgeDockState } from "../bindings/github.com/tonyflux/pkp/internal/services";
import EdgeStatusNotch from "./components/EdgeStatusNotch.vue";
import { computeContextRing, computeQuotaRing, computeTransferRing, type ContextRingInput, type EdgeDockSide, type EdgeRingMetric } from "./edgedock";

const IDLE_WIDTH = 56;
const EXPANDED_WIDTH = 276;
const FULL_HEIGHT = 348;
const COLLAPSED_WIDTH = 18;
const COLLAPSED_HEIGHT = 76;

const DEFAULT_CONTEXT_INPUT: ContextRingInput = {
  playing: false,
  position: 0,
  duration: 0,
  playingName: "",
  syncPairs: [],
  indexProgress: null,
  aiUsed: 0,
  aiLimit: 0,
  pendingArrivals: 0,
};

const state = ref<EdgeDockState | null>(null);
const expandedBounds = ref(false);
const boundsReady = ref(false);
const dropping = ref(false);
const peeking = ref(false);
const draggingDock = ref(false);
let dragDepth = 0;
let desiredSize = "";
let appliedSize = "";
let resizing = false;
let dragGen = 0;
let dragSession: Promise<void> = Promise.resolve();
let dragLoop: Promise<void> | null = null;
let endDragTask: Promise<void> | null = null;
let pendingDrag: { dx: number; dy: number } | null = null;
let hasEventState = false;
let unmounted = false;

function isTucked() {
  return !!state.value?.collapsed && !peeking.value && !dropping.value;
}

async function resizeBounds() {
  if (resizing) return;
  resizing = true;
  try {
    while (desiredSize !== appliedSize && !unmounted) {
      const size = desiredSize;
      const [width, height] = size.split("x").map(Number);
      try {
        await EdgeDockService.Resize(width, height);
      } catch {
        break;
      }
      if (unmounted) break;
      appliedSize = size;
      if (size === desiredSize && expandedBounds.value && !isTucked()) {
        boundsReady.value = true;
      }
    }
  } finally {
    resizing = false;
  }
}

function syncBounds() {
  const tucked = isTucked();
  const w = tucked ? COLLAPSED_WIDTH : !draggingDock.value && (expandedBounds.value || dropping.value) ? EXPANDED_WIDTH : IDLE_WIDTH;
  const h = tucked ? COLLAPSED_HEIGHT : FULL_HEIGHT;
  desiredSize = `${w}x${h}`;
  if (!expandedBounds.value || tucked || draggingDock.value) boundsReady.value = false;
  else if (desiredSize === appliedSize && !resizing) boundsReady.value = true;
  void resizeBounds();
}

const rings = computed<EdgeRingMetric[]>(() => {
  const s = state.value;
  if (!s) {
    return [computeQuotaRing(null), computeTransferRing([], [], []), computeContextRing(DEFAULT_CONTEXT_INPUT)];
  }
  return [
    computeQuotaRing(s.quota),
    computeTransferRing(s.uploads ?? [], s.downloads ?? [], s.cloudTasks ?? []),
    computeContextRing({
      playing: s.playing,
      position: s.playPosition,
      duration: s.playDuration,
      playingName: s.playName,
      syncPairs: (s.syncPairs ?? []).map((p) => ({
        state: p.state,
        progress: { done: p.done, total: p.total, completed: p.completed, files: p.files },
      })),
      indexProgress: s.indexPhase ? { phase: s.indexPhase, percent: s.indexPercent, ready: s.indexReady } : null,
      aiUsed: s.aiUsed,
      aiLimit: s.aiLimit,
      pendingArrivals: s.pendingArrivals,
    }),
  ];
});

function openTarget(target: string) {
  void EdgeDockService.Open(target).catch(() => {});
}

async function onCollapse(collapsed: boolean) {
  peeking.value = false;
  expandedBounds.value = false;
  const next = await EdgeDockService.SetCollapsed(collapsed).catch(() => null);
  if (unmounted) return;
  if (next) state.value = next;
  appliedSize = "";
  syncBounds();
}

async function onHide() {
  peeking.value = false;
  expandedBounds.value = false;
  appliedSize = "";
  const next = await EdgeDockService.SetEnabled(false).catch(() => null);
  if (unmounted) return;
  if (next) state.value = next;
}

function onPeek(next: boolean) {
  if (peeking.value === next) return;
  peeking.value = next;
  syncBounds();
}

function onExpandBounds(expanded: boolean) {
  if (expandedBounds.value === expanded) return;
  expandedBounds.value = expanded;
  syncBounds();
}

function isFileDrag(event: DragEvent): boolean {
  const types = event.dataTransfer?.types;
  return !!types && Array.from(types).includes("Files");
}

function clearFileDrop() {
  dragDepth = 0;
  if (dropping.value) {
    dropping.value = false;
    syncBounds();
  }
}

function onDragEnter(event: DragEvent) {
  if (state.value?.locked || !state.value?.account || !isFileDrag(event)) return;
  dragDepth += 1;
  if (!dropping.value) {
    dropping.value = true;
    syncBounds();
  }
}

function onDragOver(event: DragEvent) {
  if (!state.value?.locked && state.value?.account && isFileDrag(event)) {
    event.preventDefault();
  }
}

function onDragLeave(event: DragEvent) {
  if (!dropping.value && dragDepth === 0) return;
  dragDepth = event.relatedTarget === null ? 0 : Math.max(0, dragDepth - 1);
  if (dragDepth === 0 && dropping.value) {
    dropping.value = false;
    syncBounds();
  }
}

function onDrop(event: DragEvent) {
  if (isFileDrag(event)) event.preventDefault();
  clearFileDrop();
}

async function onSide(side: EdgeDockSide) {
  const next = await EdgeDockService.SetSide(side).catch(() => null);
  if (!unmounted && next) state.value = next;
}

async function onYRatio(yRatio: number) {
  const next = await EdgeDockService.SetYRatio(yRatio).catch(() => null);
  if (!unmounted && next) state.value = next;
}

async function onLockPosition(locked: boolean) {
  const next = await EdgeDockService.SetLockedPosition(locked).catch(() => null);
  if (!unmounted && next) state.value = next;
}

function flushDrag() {
  if (dragLoop) return;
  const gen = dragGen;
  const loop = (async () => {
    await dragSession;
    while (pendingDrag && draggingDock.value && gen === dragGen) {
      const nextPos = pendingDrag;
      pendingDrag = null;
      const pos = await EdgeDockService.DragTo(nextPos.dx, nextPos.dy).catch(() => null);
      if (pos && state.value && draggingDock.value && gen === dragGen) {
        state.value = { ...state.value, side: pos.side, yRatio: pos.yRatio };
      }
    }
  })();
  dragLoop = loop;
  void loop.finally(() => {
    if (dragLoop === loop) dragLoop = null;
    if (pendingDrag && draggingDock.value && gen === dragGen) flushDrag();
  });
}

function onDragStart() {
  dragGen += 1;
  const gen = dragGen;
  draggingDock.value = true;
  expandedBounds.value = false;
  boundsReady.value = false;
  pendingDrag = null;
  syncBounds();
  dragSession = Promise.resolve(endDragTask)
    .catch(() => {})
    .then(() => {
      if (gen === dragGen) return EdgeDockService.BeginDrag();
    })
    .catch(() => {});
}

function onDragMove(dx: number, dy: number) {
  if (!draggingDock.value) return;
  pendingDrag = { dx, dy };
  flushDrag();
}

async function onDragEnd(dx: number, dy: number) {
  const gen = dragGen;
  const task = (async () => {
    pendingDrag = null;
    if (dragLoop) await dragLoop;
    await dragSession;
    const finalState = await EdgeDockService.EndDrag(dx, dy).catch(() => null);
    if (finalState && gen === dragGen) state.value = finalState;
    if (gen === dragGen) {
      draggingDock.value = false;
      syncBounds();
    }
  })();
  endDragTask = task.finally(() => {
    if (endDragTask === task) endDragTask = null;
  });
  await task;
}

function onBlur() {
  if (draggingDock.value) return;
  dragDepth = 0;
  dropping.value = false;
  peeking.value = false;
  syncBounds();
}

// Match system theme for quick menu frosted glass styling.
const dark = window.matchMedia("(prefers-color-scheme: dark)");
function applyTheme() {
  document.documentElement.dataset.theme = dark.matches ? "dark" : "light";
}

const offs: (() => void)[] = [];
onMounted(async () => {
  document.documentElement.dataset.window = "edgedock";
  applyTheme();
  dark.addEventListener("change", applyTheme);
  window.addEventListener("dragenter", onDragEnter);
  window.addEventListener("dragover", onDragOver);
  window.addEventListener("dragleave", onDragLeave);
  window.addEventListener("drop", onDrop);
  window.addEventListener("blur", onBlur);

  offs.push(
    Events.On("edgedock:state", (event: { data: EdgeDockState }) => {
      hasEventState = true;
      if (!!state.value?.collapsed !== !!event.data.collapsed || !!state.value?.enabled !== !!event.data.enabled) {
        peeking.value = false;
        expandedBounds.value = false;
        appliedSize = "";
      }
      if (event.data.locked || !event.data.account) {
        dragDepth = 0;
        dropping.value = false;
      }
      state.value = event.data;
      syncBounds();
    }),
  );

  const initial = await EdgeDockService.State().catch(() => null);
  if (initial && !unmounted && !hasEventState) {
    state.value = initial;
    syncBounds();
  }
});

onBeforeUnmount(() => {
  unmounted = true;
  dark.removeEventListener("change", applyTheme);
  window.removeEventListener("dragenter", onDragEnter);
  window.removeEventListener("dragover", onDragOver);
  window.removeEventListener("dragleave", onDragLeave);
  window.removeEventListener("drop", onDrop);
  window.removeEventListener("blur", onBlur);
  for (const off of offs) off();
});
</script>

<template>
  <EdgeStatusNotch
    :rings="rings"
    :collapsed="!!state?.collapsed"
    :locked="!!state?.locked"
    :side="state?.side === 'left' ? 'left' : 'right'"
    :y-ratio="state?.yRatio ?? 0.5"
    :locked-position="!!state?.lockedPosition"
    :dropping="dropping"
    :expanded="boundsReady"
    :account-id="state?.account ?? ''"
    @trigger="openTarget"
    @open="openTarget"
    @collapse="onCollapse"
    @peek="onPeek"
    @hide="onHide"
    @expand-bounds="onExpandBounds"
    @side="onSide"
    @y-ratio="onYRatio"
    @lock-position="onLockPosition"
    @drag-start="onDragStart"
    @drag-move="onDragMove"
    @drag-end="onDragEnd"
  />
</template>

<style>
:root[data-window="edgedock"],
:root[data-window="edgedock"] body,
:root[data-window="edgedock"] #app {
  background: transparent !important;
  margin: 0;
  padding: 0;
  overflow: hidden;
  width: 100%;
  height: 100%;
}
</style>
