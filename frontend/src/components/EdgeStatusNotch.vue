<script setup lang="ts">
// Desktop Right-Edge Obsidian Liquid Status Notch:
// The native window expands only while its details or menu are interactive.
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { edgeDockYPreset, type EdgeDockSide, type EdgeRingAction, type EdgeRingMetric } from "../edgedock";
import { useOutsideClick } from "../dom";
import { t } from "../i18n";
import Icon from "./Icon.vue";

const props = withDefaults(
  defineProps<{
    rings: readonly EdgeRingMetric[];
    collapsed: boolean;
    locked: boolean;
    side?: EdgeDockSide;
    yRatio?: number;
    lockedPosition?: boolean;
    dropping?: boolean;
    expanded?: boolean;
    accountId?: string;
  }>(),
  {
    side: "right",
    yRatio: 0.5,
    lockedPosition: false,
    dropping: false,
    expanded: false,
    accountId: "",
  },
);

const emit = defineEmits<{
  (e: "trigger", action: EdgeRingAction): void;
  (e: "open", target: string): void;
  (e: "collapse", collapsed: boolean): void;
  (e: "peek", peeking: boolean): void;
  (e: "hide"): void;
  (e: "expandBounds", expanded: boolean): void;
  (e: "side", side: EdgeDockSide): void;
  (e: "yRatio", yRatio: number): void;
  (e: "lockPosition", locked: boolean): void;
  (e: "dragStart"): void;
  (e: "dragMove", dx: number, dy: number): void;
  (e: "dragEnd", dx: number, dy: number): void;
}>();

const CIRCUMFERENCE = 2 * Math.PI * 15; // r=15 in 38x38 viewBox
const PEEK_OPEN_MS = 120;
const SHRINK_SETTLE_MS = 240;
const DRAG_THRESHOLD_PX = 5;

const hostRef = ref<HTMLElement | null>(null);
const hoveredId = ref<string | null>(null);
const menuOpen = ref(false);
const menuView = ref<"main" | "dock">("main");
const hostHovered = ref(false);
const peeking = ref(false);
const dragging = ref(false);
let peekTimer: number | null = null;
let shrinkTimer: number | null = null;
let suppressTimer: number | null = null;
let expandedSent = false;
let suppressNextClick = false;
let dragCleanup: ((suppressClick?: boolean) => void) | null = null;

const isNotchVisible = computed(() => !props.collapsed || peeking.value || props.dropping);
const activePreset = computed(() => edgeDockYPreset(props.yRatio));

function clearPeekTimer() {
  if (peekTimer !== null) {
    window.clearTimeout(peekTimer);
    peekTimer = null;
  }
}

function clearShrinkTimer() {
  if (shrinkTimer !== null) {
    window.clearTimeout(shrinkTimer);
    shrinkTimer = null;
  }
}

function onHandleEnter() {
  if (!props.collapsed || peeking.value || peekTimer !== null) return;
  peekTimer = window.setTimeout(() => {
    peekTimer = null;
    if (!props.collapsed || peeking.value) return;
    peeking.value = true;
    hostHovered.value = true;
    pushExpandBounds(true);
    emit("peek", true);
  }, PEEK_OPEN_MS);
}

function onHandleLeave() {
  clearPeekTimer();
}

function onHandleClick() {
  clearPeekTimer();
  emit("collapse", false);
}

function pushExpandBounds(expanded: boolean) {
  clearShrinkTimer();
  if (expanded) {
    if (!expandedSent) {
      expandedSent = true;
      emit("expandBounds", true);
    }
    return;
  }
  if (!expandedSent && !(props.collapsed && peeking.value)) return;
  shrinkTimer = window.setTimeout(() => {
    shrinkTimer = null;
    if (hostHovered.value || hoveredId.value !== null || menuOpen.value || dragging.value) return;
    if (props.collapsed && peeking.value) {
      peeking.value = false;
      emit("peek", false);
    }
    if (expandedSent) {
      expandedSent = false;
      emit("expandBounds", false);
    }
  }, SHRINK_SETTLE_MS);
}

watch(
  () => (isNotchVisible.value && !dragging.value ? hostHovered.value || hoveredId.value !== null || menuOpen.value : false),
  (needExpanded) => {
    if (!isNotchVisible.value && !peeking.value && !expandedSent) return;
    pushExpandBounds(needExpanded);
  },
);

watch(menuOpen, (open) => {
  if (!open) {
    menuView.value = "main";
  }
});

watch(
  () => props.collapsed,
  () => {
    resetTransientUI(true);
  },
);

useOutsideClick(
  ".notch-stack",
  () => menuOpen.value,
  () => {
    menuOpen.value = false;
  },
);

function resetTransientUI(force = false) {
  if (!force && dragging.value) return;
  if (force && dragging.value) dragCleanup?.(false);
  clearPeekTimer();
  clearShrinkTimer();
  menuOpen.value = false;
  menuView.value = "main";
  hoveredId.value = null;
  hostHovered.value = false;
  if (!force && document.activeElement instanceof HTMLElement && document.activeElement.closest(".edge-notch-host")) {
    document.activeElement.blur();
  }
  if (peeking.value) {
    peeking.value = false;
    emit("peek", false);
  }
  if (expandedSent) {
    expandedSent = false;
    emit("expandBounds", false);
  }
}

function onHostClickCapture(event: MouseEvent) {
  if (!suppressNextClick) return;
  suppressNextClick = false;
  if (suppressTimer !== null) {
    window.clearTimeout(suppressTimer);
    suppressTimer = null;
  }
  event.preventDefault();
  event.stopPropagation();
}

function onDragPointerDown(event: PointerEvent) {
  if (event.button !== 0 || props.lockedPosition) return;
  if (event.target instanceof Element && event.target.closest(".gear-btn")) {
    return;
  }
  dragCleanup?.(false);
  clearPeekTimer();

  const startX = event.screenX;
  const startY = event.screenY;
  const pointerId = event.pointerId;
  const captureEl = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
  let lastDx = 0;
  let lastDy = 0;

  const stopTracking = () => {
    window.removeEventListener("pointermove", onMove);
    window.removeEventListener("pointerup", onUp);
    window.removeEventListener("pointercancel", onUp);
    window.removeEventListener("blur", onUp);
    captureEl?.removeEventListener("lostpointercapture", onUp);
    dragCleanup = null;
    try {
      captureEl?.releasePointerCapture?.(pointerId);
    } catch {
      // Ignore synthetic events without active pointer capture.
    }
  };

  const finishDrag = (suppressClick = true) => {
    stopTracking();
    if (!dragging.value) return;
    dragging.value = false;
    if (suppressClick) {
      suppressNextClick = true;
      if (suppressTimer !== null) window.clearTimeout(suppressTimer);
      suppressTimer = window.setTimeout(() => {
        suppressNextClick = false;
        suppressTimer = null;
      }, 0);
    }
    hoveredId.value = null;
    hostHovered.value = false;
    emit("dragEnd", lastDx, lastDy);
    if (peeking.value) {
      peeking.value = false;
      emit("peek", false);
    }
  };

  const onMove = (moveEvent: PointerEvent) => {
    if (pointerId !== undefined && moveEvent.pointerId !== undefined && moveEvent.pointerId !== pointerId) return;
    const dx = moveEvent.screenX - startX;
    const dy = moveEvent.screenY - startY;
    if (!dragging.value) {
      if (Math.hypot(dx, dy) < DRAG_THRESHOLD_PX) return;
      dragging.value = true;
      try {
        captureEl?.setPointerCapture?.(pointerId);
      } catch {
        // Ignore synthetic events without active pointer capture.
      }
      clearPeekTimer();
      clearShrinkTimer();
      menuOpen.value = false;
      menuView.value = "main";
      hoveredId.value = null;
      if (expandedSent) {
        expandedSent = false;
        emit("expandBounds", false);
      }
      emit("dragStart");
    }
    lastDx = dx;
    lastDy = dy;
    emit("dragMove", dx, dy);
  };

  const onUp = (upEvent?: Event) => {
    if (upEvent instanceof PointerEvent && pointerId !== undefined && upEvent.pointerId !== undefined && upEvent.pointerId !== pointerId) {
      return;
    }
    finishDrag(true);
  };

  dragCleanup = finishDrag;
  window.addEventListener("pointermove", onMove);
  window.addEventListener("pointerup", onUp);
  window.addEventListener("pointercancel", onUp);
  window.addEventListener("blur", onUp);
  captureEl?.addEventListener("lostpointercapture", onUp);
}

function onKey(event: KeyboardEvent) {
  if (event.key === "Escape" && (menuOpen.value || hoveredId.value !== null)) {
    event.preventDefault();
    resetTransientUI();
  }
}

function onBlur() {
  resetTransientUI();
}

function onDocumentLeave() {
  resetTransientUI();
}

onMounted(() => {
  hostRef.value?.addEventListener("click", onHostClickCapture, true);
  window.addEventListener("keydown", onKey);
  window.addEventListener("blur", onBlur);
  document.addEventListener("mouseleave", onDocumentLeave);
});

onBeforeUnmount(() => {
  hostRef.value?.removeEventListener("click", onHostClickCapture, true);
  clearPeekTimer();
  clearShrinkTimer();
  if (suppressTimer !== null) {
    window.clearTimeout(suppressTimer);
    suppressTimer = null;
  }
  dragCleanup?.(false);
  window.removeEventListener("keydown", onKey);
  window.removeEventListener("blur", onBlur);
  document.removeEventListener("mouseleave", onDocumentLeave);
});

const hasLiveActivity = computed(() => props.rings.some((r) => r.active || r.alert));
const hasAlert = computed(() => props.rings.some((r) => r.alert));

function dashOffset(percent: number | null): number {
  const pct = percent === null ? 0 : Math.min(100, Math.max(0, percent));
  return CIRCUMFERENCE * (1 - pct / 100);
}

function triggerRing(ring: EdgeRingMetric) {
  resetTransientUI();
  emit("trigger", ring.action);
}

function openLocked() {
  resetTransientUI();
  emit("open", "app");
}

function runMenuAction(action: () => void) {
  resetTransientUI();
  action();
}
</script>

<template>
  <aside
    ref="hostRef"
    class="edge-notch-host"
    :class="{
      collapsed: !isNotchVisible,
      peeking,
      'menu-open': menuOpen,
      hovered: hostHovered,
      dropping,
      locked,
      dragging,
      'side-left': side === 'left',
      'position-locked': lockedPosition,
    }"
    :aria-label="t('桌面侧边浮窗')"
  >
    <!-- Collapsed whisper-thin obsidian edge strip -->
    <button
      v-if="!isNotchVisible"
      type="button"
      class="edge-handle"
      :class="{ live: !locked && hasLiveActivity, alert: !locked && hasAlert }"
      :title="t('展开桌面浮窗')"
      :aria-label="t('展开桌面浮窗')"
      data-file-drop-target
      :data-upload-account="accountId"
      data-upload-parent=""
      @pointerdown="onDragPointerDown"
      @mouseenter="onHandleEnter"
      @mouseleave="onHandleLeave"
      @click="onHandleClick"
    >
      <span class="handle-bar" aria-hidden="true" />
      <span v-if="!locked && hasLiveActivity" class="handle-dot" aria-hidden="true" />
    </button>

    <!-- Expanded Obsidian Liquid Notch -->
    <div
      v-else
      class="notch-stack"
      @mouseenter="hostHovered = true"
      @mouseleave="
        hostHovered = false;
        hoveredId = null;
      "
    >
      <div
        class="notch-capsule"
        :class="{ dropping }"
        data-file-drop-target
        :data-upload-account="accountId"
        data-upload-parent=""
        @pointerdown="onDragPointerDown"
      >
        <span v-if="!lockedPosition" class="drag-grip" aria-hidden="true" />
        <!-- Inverted top & bottom concave fillets flush with the desktop right edge -->
        <svg class="fillet top" viewBox="0 0 20 20" preserveAspectRatio="none" aria-hidden="true">
          <path d="M20 0 C20 11.05 11.05 20 0 20 H20 Z" />
        </svg>
        <svg class="fillet bottom" viewBox="0 0 20 20" preserveAspectRatio="none" aria-hidden="true">
          <path d="M0 0 C11.05 0 20 8.95 20 20 V0 Z" />
        </svg>

        <!-- Redacted lock view while App Lock holds -->
        <div v-if="locked" class="ring-list">
          <button
            type="button"
            class="ring-item tone-violet"
            :aria-label="`${t('PKP 已锁定')} · ${t('点击解锁 PKP')}`"
            @mouseenter="hoveredId = 'lock'"
            @mouseleave="hoveredId = null"
            @focus="hoveredId = 'lock'"
            @blur="hoveredId = null"
            @click="openLocked"
          >
            <span class="gauge" aria-hidden="true">
              <svg viewBox="0 0 38 38">
                <circle class="track" cx="19" cy="19" r="15" />
                <circle
                  class="arc"
                  cx="19"
                  cy="19"
                  r="15"
                  :stroke-dasharray="CIRCUMFERENCE"
                  stroke-dashoffset="0"
                />
              </svg>
              <span class="glyph">
                <Icon name="lock" :size="14" />
              </span>
            </span>
            <span class="pct tnum">LOCK</span>

            <Transition name="tip">
              <span v-if="hoveredId === 'lock' && !menuOpen && expanded && !dragging" class="ring-tip" role="tooltip">
                <strong>{{ t("PKP 已锁定") }}</strong>
                <small>{{ t("点击解锁 PKP") }}</small>
              </span>
            </Transition>
          </button>
        </div>

        <!-- 3 Live Telemetry Rings -->
        <div v-else class="ring-list">
          <button
            v-for="ring in rings"
            :key="ring.id"
            type="button"
            class="ring-item"
            :class="[`tone-${ring.tone}`, `kind-${ring.id}`, { active: ring.active, alert: ring.alert }]"
            :aria-label="`${ring.label} · ${ring.display} · ${ring.detail}`"
            @mouseenter="hoveredId = ring.id"
            @mouseleave="hoveredId = null"
            @focus="hoveredId = ring.id"
            @blur="hoveredId = null"
            @click="triggerRing(ring)"
          >
            <span class="gauge" aria-hidden="true">
              <svg viewBox="0 0 38 38">
                <circle class="track" cx="19" cy="19" r="15" />
                <circle
                  v-if="ring.percent !== null && ring.percent > 0"
                  class="arc"
                  cx="19"
                  cy="19"
                  r="15"
                  :stroke-dasharray="CIRCUMFERENCE"
                  :stroke-dashoffset="dashOffset(ring.percent)"
                />
              </svg>
              <span class="glyph">
                <Icon :name="ring.icon" :size="14" />
              </span>
              <span v-if="ring.alert || ring.active" class="status-dot" />
            </span>
            <span class="pct tnum">{{ ring.display }}</span>

            <Transition name="tip">
              <span v-if="hoveredId === ring.id && !menuOpen && expanded && !dragging" class="ring-tip" role="tooltip">
                <strong>{{ ring.label }}</strong>
                <small>{{ ring.detail }}</small>
              </span>
            </Transition>
          </button>
        </div>

        <span v-if="dropping && !locked" class="drop-tip" role="status">
          {{ t("松开以上传到云盘") }}
        </span>
      </div>

      <div class="notch-footer">
        <button
          type="button"
          class="gear-btn"
          :aria-expanded="menuOpen"
          aria-haspopup="menu"
          :title="t('快捷操作与设置')"
          :aria-label="t('快捷操作与设置')"
          @click="menuOpen = !menuOpen"
        >
          <svg class="gear-orbit" viewBox="0 0 40 40" aria-hidden="true">
            <circle cx="20" cy="20" r="15.5" pathLength="100" />
          </svg>
          <span class="gear-icon"><Icon name="settings" :size="17" /></span>
        </button>

        <div v-if="menuOpen && expanded" class="notch-menu" role="menu" :aria-label="t('快捷操作与设置')">
          <template v-if="menuView === 'main'">
            <button type="button" role="menuitem" @click="runMenuAction(() => emit('open', 'copilot'))">
              <Icon name="spark" :size="14" />
              <span>{{ t("打开 AI 助手侧边栏") }}</span>
            </button>
            <button type="button" role="menuitem" @click="runMenuAction(() => emit('open', 'cloudAdd'))">
              <Icon name="cloudAdd" :size="14" />
              <span>{{ t("新建云添加") }}</span>
            </button>
            <div class="menu-sep" role="separator" />
            <button type="button" role="menuitem" class="menu-sub-trigger" @click="menuView = 'dock'">
              <Icon name="settings" :size="14" />
              <span>{{ t("停靠栏设置") }}</span>
              <Icon class="menu-trailing" name="chevronRight" :size="13" />
            </button>
            <button type="button" role="menuitem" @click="runMenuAction(() => emit('collapse', !collapsed))">
              <Icon :name="collapsed ? 'pin' : side === 'left' ? 'chevronLeft' : 'chevronRight'" :size="14" />
              <span>{{ collapsed ? t("固定展开") : t("收起为贴边把手") }}</span>
            </button>
            <button type="button" role="menuitem" class="muted" @click="runMenuAction(() => emit('hide'))">
              <Icon name="eyeOff" :size="14" />
              <span>{{ t("隐藏桌面浮窗") }}</span>
            </button>
          </template>

          <template v-else>
            <button type="button" role="menuitem" class="menu-back" @click="menuView = 'main'">
              <Icon name="chevronLeft" :size="14" />
              <span>{{ t("停靠栏设置") }}</span>
            </button>
            <div class="menu-sep" role="separator" />
            <div class="menu-group">
              <span class="menu-group-label">{{ t("停靠边缘") }}</span>
              <div class="menu-seg" role="group" :aria-label="t('停靠边缘')">
                <button
                  type="button"
                  role="menuitemradio"
                  :aria-checked="side === 'left'"
                  :class="{ on: side === 'left' }"
                  @click="emit('side', 'left')"
                >
                  {{ t("左侧") }}
                </button>
                <button
                  type="button"
                  role="menuitemradio"
                  :aria-checked="side === 'right'"
                  :class="{ on: side === 'right' }"
                  @click="emit('side', 'right')"
                >
                  {{ t("右侧") }}
                </button>
              </div>
            </div>
            <div class="menu-group">
              <span class="menu-group-label">{{ t("垂直位置") }}</span>
              <div class="menu-seg" role="group" :aria-label="t('垂直位置')">
                <button
                  type="button"
                  role="menuitemradio"
                  :aria-checked="activePreset === 'top'"
                  :class="{ on: activePreset === 'top' }"
                  @click="emit('yRatio', 0)"
                >
                  {{ t("顶部") }}
                </button>
                <button
                  type="button"
                  role="menuitemradio"
                  :aria-checked="activePreset === 'middle'"
                  :class="{ on: activePreset === 'middle' }"
                  @click="emit('yRatio', 0.5)"
                >
                  {{ t("居中") }}
                </button>
                <button
                  type="button"
                  role="menuitemradio"
                  :aria-checked="activePreset === 'bottom'"
                  :class="{ on: activePreset === 'bottom' }"
                  @click="emit('yRatio', 1)"
                >
                  {{ t("底部") }}
                </button>
              </div>
            </div>
            <button
              type="button"
              role="menuitemcheckbox"
              :aria-checked="lockedPosition"
              class="menu-toggle-row"
              @click="emit('lockPosition', !lockedPosition)"
            >
              <Icon name="lock" :size="14" />
              <span>{{ t("锁定位置") }}</span>
              <Icon v-if="lockedPosition" class="menu-check" name="check" :size="13" />
            </button>
            <div class="menu-sep" role="separator" />
            <button type="button" role="menuitem" @click="runMenuAction(() => emit('open', 'settings'))">
              <Icon name="palette" :size="14" />
              <span>{{ t("外观设置") }}</span>
            </button>
          </template>
        </div>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.edge-notch-host {
  --notch-bg: #050505;
  --notch-blue: #82b9f0;
  --notch-amber: #f2b75e;
  --notch-emerald: #37d995;
  --notch-lime: #dcea39;
  --notch-violet: #a693ff;
  --notch-danger: #ff5a67;

  width: 100vw;
  height: 100vh;
  padding-top: 14px;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  justify-content: center;
  pointer-events: none;
  user-select: none;
  -webkit-user-select: none;
  overflow: visible;
}

.edge-notch-host.side-left {
  align-items: flex-start;
}

.edge-notch-host.dragging,
.edge-notch-host.dragging .edge-handle,
.edge-notch-host.dragging .notch-capsule,
.edge-notch-host.dragging .ring-item {
  cursor: grabbing;
}

/* Collapsed whisper-thin edge strip */
.edge-handle {
  pointer-events: auto;
  position: relative;
  width: 8px;
  height: 62px;
  padding: 0;
  border: 0;
  border-radius: 9px 0 0 9px;
  background: rgba(11, 12, 16, 0.92);
  box-shadow:
    -2px 4px 12px rgba(0, 0, 0, 0.28),
    inset 1px 0 0 rgba(255, 255, 255, 0.14);
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  touch-action: none;
  transition:
    width 0.2s var(--ease),
    background 0.2s var(--ease),
    box-shadow 0.2s var(--ease);
}

.side-left .edge-handle {
  border-radius: 0 9px 9px 0;
  box-shadow:
    2px 4px 12px rgba(0, 0, 0, 0.28),
    inset -1px 0 0 rgba(255, 255, 255, 0.14);
}

.edge-handle:hover {
  width: 16px;
  background: var(--notch-bg);
}

.handle-bar {
  width: 2.5px;
  height: 24px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.45);
}

.handle-dot {
  position: absolute;
  top: 7px;
  left: 3px;
  width: 4.5px;
  height: 4.5px;
  border-radius: 50%;
  background: var(--notch-emerald);
}

.side-left .handle-dot {
  left: auto;
  right: 3px;
}

.edge-handle.alert .handle-dot {
  background: var(--notch-danger);
}

.edge-handle.live .handle-dot {
  animation: notch-pulse 2s infinite;
}

/* Expanded Obsidian Capsule */
.notch-stack {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  pointer-events: auto;
}

.side-left .notch-stack {
  align-items: flex-start;
}

.notch-capsule {
  pointer-events: auto;
  position: relative;
  width: 56px;
  padding: 27px 4px;
  border-radius: 28px 0 0 28px;
  background: var(--notch-bg);
  touch-action: none;
  transition: box-shadow 0.2s var(--ease);
}

.side-left .notch-capsule {
  border-radius: 0 28px 28px 0;
}

.edge-notch-host:not(.position-locked) .notch-capsule {
  cursor: grab;
}

.drag-grip {
  position: absolute;
  top: 10px;
  left: 50%;
  transform: translateX(-50%);
  width: 16px;
  height: 2.5px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.26);
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.16s ease, background 0.16s ease;
}

.edge-notch-host.hovered .drag-grip,
.edge-notch-host.dragging .drag-grip {
  opacity: 1;
}

.edge-notch-host.dragging .drag-grip {
  background: rgba(255, 255, 255, 0.55);
}

.notch-capsule.dropping {
  box-shadow: inset 2px 0 0 var(--notch-emerald);
}

.side-left .notch-capsule.dropping {
  box-shadow: inset -2px 0 0 var(--notch-emerald);
}

.fillet {
  position: absolute;
  right: 0;
  width: 28px;
  height: 28px;
  display: block;
  pointer-events: none;
  fill: var(--notch-bg);
}

.side-left .fillet {
  right: auto;
  left: 0;
  transform: scaleX(-1);
}

.fillet.top {
  bottom: calc(100% - 0.5px);
}

.fillet.bottom {
  top: calc(100% - 0.5px);
}

.ring-list {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 18px;
}

.ring-item {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 5px;
  width: 46px;
  padding: 0;
  border: 0;
  border-radius: 12px;
  background: transparent;
  color: rgba(255, 255, 255, 0.92);
  cursor: pointer;
}

.ring-item:hover:not(:disabled),
.ring-item:active:not(:disabled) {
  background: transparent;
  border-color: transparent;
  transform: none;
}

.ring-item:focus-visible,
.gear-btn:focus-visible,
.edge-handle:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}

.gauge {
  position: relative;
  width: 36px;
  height: 36px;
  display: grid;
  place-items: center;
  border-radius: 50%;
  background: #121212;
  transition: background 0.16s ease;
}

.ring-item:hover .gauge {
  background: #222;
}

.gauge > svg {
  width: 36px;
  height: 36px;
  transform: rotate(-90deg);
}

.track {
  fill: none;
  stroke: #353535;
  stroke-width: 3.2;
}

.arc {
  fill: none;
  stroke-width: 3.2;
  stroke-linecap: round;
  transition: stroke-dashoffset 0.45s cubic-bezier(0.22, 1, 0.36, 1), stroke 0.25s ease;
}

.ring-item.tone-blue .arc { stroke: var(--notch-blue); }
.ring-item.tone-amber .arc { stroke: var(--notch-amber); }
.ring-item.tone-emerald .arc { stroke: var(--notch-emerald); }
.ring-item.tone-lime .arc { stroke: var(--notch-lime); }
.ring-item.tone-violet .arc { stroke: var(--notch-violet); }
.ring-item.tone-danger .arc { stroke: var(--notch-danger); }

.tone-blue { --ring-accent: var(--notch-blue); }
.tone-amber { --ring-accent: var(--notch-amber); }
.tone-emerald { --ring-accent: var(--notch-emerald); }
.tone-lime { --ring-accent: var(--notch-lime); }
.tone-violet { --ring-accent: var(--notch-violet); }
.tone-danger { --ring-accent: var(--notch-danger); }

.glyph {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  color: rgba(255, 255, 255, 0.94);
}

.glyph :deep(.icon) {
  transition: transform 0.24s var(--ease), color 0.2s ease, filter 0.2s ease;
}

.ring-item:hover .glyph :deep(.icon),
.ring-item:focus-visible .glyph :deep(.icon) {
  color: var(--ring-accent);
  filter: drop-shadow(0 0 3px var(--ring-accent));
  transform: scale(1.1);
}

.kind-quota:hover .glyph :deep(.icon),
.kind-quota:focus-visible .glyph :deep(.icon),
.kind-transfers:hover .glyph :deep(.icon),
.kind-transfers:focus-visible .glyph :deep(.icon) {
  transform: translateY(-1px) scale(1.08);
}

.kind-context:hover .glyph :deep(.icon),
.kind-context:focus-visible .glyph :deep(.icon) {
  transform: rotate(10deg) scale(1.1);
}

.kind-transfers.active:not(.alert) .glyph :deep(.icon) {
  animation: transfer-drift 2s ease-in-out infinite;
}

.kind-transfers.active:hover .glyph :deep(.icon),
.kind-transfers.active:focus-visible .glyph :deep(.icon) {
  animation: none;
}

.status-dot {
  position: absolute;
  top: 2px;
  right: 2px;
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: var(--notch-emerald);
  box-shadow: 0 0 0 1.5px var(--notch-bg);
}

.ring-item.alert .status-dot {
  background: var(--notch-danger);
}

.ring-item.active .status-dot {
  animation: notch-pulse 2s infinite;
}

.pct {
  font-size: 11px;
  font-weight: 400;
  line-height: 14px;
  letter-spacing: -0.01em;
  color: rgba(255, 255, 255, 0.88);
}

/* Left-side floating detail pill inside widened desktop window */
.ring-tip,
.drop-tip {
  position: absolute;
  right: calc(100% + 10px);
  top: 50%;
  transform: translateY(-50%);
  min-width: 138px;
  max-width: 190px;
  padding: 8px 11px;
  border-radius: 10px;
  background: rgba(18, 19, 22, 0.96);
  border: 1px solid rgba(255, 255, 255, 0.1);
  box-shadow: 0 5px 16px rgba(0, 0, 0, 0.22);
  display: flex;
  flex-direction: column;
  gap: 2px;
  text-align: left;
  pointer-events: none;
  z-index: 4;
}

.side-left .ring-tip,
.side-left .drop-tip {
  right: auto;
  left: calc(100% + 10px);
}

.tip-enter-active {
  transition: opacity 0.14s ease, transform 0.14s ease;
}

.tip-enter-from {
  opacity: 0;
  transform: translate(-4px, -50%);
}

.side-left .tip-enter-from {
  transform: translate(4px, -50%);
}

.drop-tip {
  font-size: 11.5px;
  font-weight: 500;
  color: var(--notch-emerald);
  border-color: rgba(45, 212, 143, 0.45);
}

.ring-tip strong {
  font-size: 11.5px;
  font-weight: 600;
  color: #ffffff;
}

.ring-tip small {
  font-size: 11px;
  color: rgba(255, 255, 255, 0.68);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Liquid Morphing Footer */
.notch-footer {
  pointer-events: auto;
  position: relative;
  width: 56px;
  height: 52px;
  display: flex;
  align-items: center;
  justify-content: center;
  padding-top: 8px;
}

.gear-btn {
  position: relative;
  width: 40px;
  height: 40px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: rgba(255, 255, 255, 0.92);
  display: grid;
  place-items: center;
  cursor: pointer;
  transition: background 0.16s ease;
}

.gear-orbit {
  position: absolute;
  inset: 0;
  width: 40px;
  height: 40px;
  fill: none;
  stroke: var(--notch-bg);
  stroke-width: 3;
  stroke-linecap: round;
  stroke-dasharray: 26 74;
  transform: rotate(-100deg);
  transition: stroke-dasharray 0.2s ease, stroke 0.2s ease;
}

.gear-icon {
  position: relative;
  opacity: 0;
  transform: scale(0.8);
  transition: opacity 0.16s ease, transform 0.16s ease;
}

.edge-notch-host.hovered .gear-btn,
.edge-notch-host:focus-within .gear-btn,
.edge-notch-host.menu-open .gear-btn,
.gear-btn:hover:not(:disabled) {
  background: var(--notch-bg);
}

.edge-notch-host.hovered .gear-orbit,
.edge-notch-host:focus-within .gear-orbit,
.edge-notch-host.menu-open .gear-orbit {
  stroke-dasharray: 100 0;
}

.edge-notch-host.hovered .gear-icon,
.edge-notch-host:focus-within .gear-icon,
.edge-notch-host.menu-open .gear-icon {
  opacity: 1;
  transform: scale(1);
}

.gear-btn:active:not(:disabled) {
  transform: none;
}

/* Quick Popover Menu */
.notch-menu {
  position: absolute;
  right: calc(100% + 10px);
  bottom: 0;
  width: 196px;
  padding: 6px;
  border-radius: 14px;
  background: var(--glass-sheet);
  border: 1px solid var(--glass-edge);
  box-shadow: var(--shadow-sheet);
  backdrop-filter: blur(22px) saturate(1.3);
  -webkit-backdrop-filter: blur(22px) saturate(1.3);
  display: flex;
  flex-direction: column;
  gap: 2px;
  z-index: 20;
}

.side-left .notch-menu {
  right: auto;
  left: calc(100% + 10px);
}

.notch-menu > button {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 9px;
  width: 100%;
  min-height: 30px;
  padding: 0 10px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--fg);
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}

.notch-menu > button span {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.notch-menu > button:hover {
  background: var(--glass-control);
}

.notch-menu > button.muted {
  color: var(--fg-dim);
}

.notch-menu > button svg {
  flex: none;
  color: var(--fg-dim);
}

.menu-back {
  font-weight: 600;
}

.menu-trailing,
.menu-check {
  margin-left: auto;
}

.menu-check {
  color: var(--accent) !important;
}

.menu-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 4px 6px;
}

.menu-group-label {
  font-size: 11px;
  font-weight: 500;
  color: var(--fg-dim);
}

.menu-seg {
  display: flex;
  gap: 2px;
  padding: 2px;
  border-radius: 8px;
  background: rgba(128, 134, 146, 0.14);
}

.menu-seg button {
  flex: 1;
  min-height: 24px;
  padding: 0 6px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--fg-dim);
  font-size: 11.5px;
  font-weight: 500;
  cursor: pointer;
  transition: background 0.14s ease, color 0.14s ease;
}

.menu-seg button:hover:not(:disabled) {
  background: color-mix(in srgb, var(--fg) 8%, transparent);
  color: var(--fg);
}

.menu-seg button.on {
  background: var(--primary);
  color: var(--on-primary);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.16);
}

.menu-sep {
  height: 1px;
  margin: 4px 6px;
  background: var(--line);
}

@keyframes transfer-drift {
  0%, 100% { transform: translateY(0); }
  50% { transform: translateY(-1.5px); }
}

@keyframes notch-pulse {
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.45;
    transform: scale(1.25);
  }
}

@media (prefers-reduced-motion: reduce) {
  .edge-handle,
  .edge-handle.live .handle-dot,
  .ring-item,
  .arc,
  .gear-orbit,
  .gear-icon,
  .gear-btn,
  .gauge,
  .tip-enter-active,
  .notch-capsule {
    transition: none;
    animation: none;
  }

  .glyph :deep(.icon),
  .kind-transfers.active:not(.alert) .glyph :deep(.icon),
  .ring-item.active .status-dot {
    transition: none;
    animation: none;
  }
}
</style>
