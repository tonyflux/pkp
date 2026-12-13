import { computed, onBeforeUnmount, onMounted, ref, watch, type Ref } from "vue";

export const PANEL_WIDTH_MIN = 264;
export const PANEL_WIDTH_MAX = 560;
export const PANEL_DEFAULT_WIDTH = 288;
export const PANEL_WIDE_DEFAULT_WIDTH = 340;
export const PANEL_WIDTH_STORAGE_KEY = "pkp.ui.panelWidth";

export function clampPanelWidth(width: number, containerWidth?: number): number {
  const maxByContainer =
    containerWidth && containerWidth > 0
      ? Math.max(
          PANEL_WIDTH_MIN,
          Math.min(PANEL_WIDTH_MAX, Math.floor(Math.min(containerWidth * 0.5, containerWidth - 420))),
        )
      : PANEL_WIDTH_MAX;
  return Math.round(Math.min(maxByContainer, Math.max(PANEL_WIDTH_MIN, width)));
}

function loadSavedWidth(): number | null {
  try {
    const raw = localStorage.getItem(PANEL_WIDTH_STORAGE_KEY);
    if (!raw) return null;
    const parsed = Number(raw);
    if (!Number.isFinite(parsed) || parsed < PANEL_WIDTH_MIN || parsed > PANEL_WIDTH_MAX) return null;
    return Math.round(parsed);
  } catch {
    return null;
  }
}

function persistSavedWidth(width: number | null) {
  try {
    if (width === null) localStorage.removeItem(PANEL_WIDTH_STORAGE_KEY);
    else localStorage.setItem(PANEL_WIDTH_STORAGE_KEY, String(Math.round(width)));
  } catch {
    // Ignore storage quota or restricted context errors.
  }
}

const savedWidth = ref<number | null>(loadSavedWidth());

export function setSavedPanelWidth(width: number | null) {
  const next = width === null ? null : clampPanelWidth(width);
  savedWidth.value = next;
  persistSavedWidth(next);
}

export function resetSavedPanelWidthForTests() {
  savedWidth.value = null;
  persistSavedWidth(null);
}

export function useRightPanelResize(
  panelRef: Ref<HTMLElement | undefined>,
  options: { enabled: () => boolean; defaultWidth: () => number },
) {
  const containerWidth = ref(0);
  const dragging = ref(false);
  let activeCleanup: (() => void) | null = null;

  function measureContainer() {
    if (!options.enabled()) return;
    containerWidth.value = panelRef.value?.parentElement?.clientWidth ?? 0;
  }

  const width = computed(() =>
    clampPanelWidth(savedWidth.value ?? options.defaultWidth(), containerWidth.value),
  );

  function stopDrag() {
    if (activeCleanup) {
      activeCleanup();
      activeCleanup = null;
    }
  }

  function resetWidth() {
    setSavedPanelWidth(null);
  }

  function onPointerDown(event: PointerEvent) {
    if (!options.enabled() || event.button !== 0) return;
    event.preventDefault();
    stopDrag();
    measureContainer();
    const pointerId = event.pointerId;
    const captureEl = event.currentTarget instanceof Element ? event.currentTarget : null;
    try {
      captureEl?.setPointerCapture?.(pointerId);
    } catch {
      // Synthetic PointerEvents in tests or non-active pointers may throw.
    }
    const startX = event.clientX;
    const startWidth = width.value;
    const prevCursor = document.body.style.cursor;
    const prevUserSelect = document.body.style.userSelect;
    dragging.value = true;
    document.body.style.cursor = "col-resize";
    document.body.style.userSelect = "none";

    const onMove = (moveEvent: PointerEvent) => {
      if (moveEvent.pointerId !== pointerId) return;
      const delta = startX - moveEvent.clientX;
      savedWidth.value = clampPanelWidth(startWidth + delta, containerWidth.value);
    };

    const onEnd = (endEvent?: Event) => {
      if (endEvent instanceof PointerEvent && endEvent.pointerId !== pointerId) return;
      stopDrag();
      persistSavedWidth(savedWidth.value);
    };

    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onEnd);
    window.addEventListener("pointercancel", onEnd);
    captureEl?.addEventListener("lostpointercapture", onEnd);
    window.addEventListener("blur", onEnd);

    activeCleanup = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onEnd);
      window.removeEventListener("pointercancel", onEnd);
      captureEl?.removeEventListener("lostpointercapture", onEnd);
      window.removeEventListener("blur", onEnd);
      try {
        if (captureEl?.hasPointerCapture?.(pointerId)) captureEl.releasePointerCapture(pointerId);
      } catch {
        // Ignore cleanup release errors if pointer already ended.
      }
      dragging.value = false;
      document.body.style.cursor = prevCursor;
      document.body.style.userSelect = prevUserSelect;
    };
  }

  function onHandleKey(event: KeyboardEvent) {
    if (!options.enabled()) return;
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      measureContainer();
      setSavedPanelWidth(clampPanelWidth(width.value + 16, containerWidth.value));
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      measureContainer();
      setSavedPanelWidth(clampPanelWidth(width.value - 16, containerWidth.value));
    } else if (event.key === "Home" || event.key === "Enter" || event.key === "0") {
      event.preventDefault();
      resetWidth();
    }
  }

  let resizeObserver: ResizeObserver | null = null;

  onMounted(() => {
    measureContainer();
    window.addEventListener("resize", measureContainer);
    const parent = panelRef.value?.parentElement;
    if (parent && typeof ResizeObserver !== "undefined") {
      resizeObserver = new ResizeObserver(measureContainer);
      resizeObserver.observe(parent);
    }
  });

  watch(
    () => options.enabled(),
    (on) => {
      if (!on) stopDrag();
      else measureContainer();
    },
  );

  onBeforeUnmount(() => {
    stopDrag();
    window.removeEventListener("resize", measureContainer);
    resizeObserver?.disconnect();
    resizeObserver = null;
  });

  return {
    width,
    dragging,
    onPointerDown,
    resetWidth,
    onHandleKey,
    min: PANEL_WIDTH_MIN,
    max: PANEL_WIDTH_MAX,
  };
}
