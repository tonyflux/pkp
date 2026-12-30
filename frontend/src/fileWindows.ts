import { computed, nextTick, onBeforeUnmount, onBeforeUpdate, onMounted, onUpdated, ref, shallowRef, watch, type Ref, type ShallowRef } from "vue";
import { layoutRows, sliceRows, type RowLayout } from "./windowing";

// Keep a full CSS row on both ends for native Tab traversal and measurement.
// A spacer replaces complete tracks, never individual cards: CSS still owns
// the column widths, wrapping and the height of every row on screen.
const LIMIT = 80;
const OVERSCAN = 400;

type Cell<T> = { index: number; item?: T; space?: number; spacerKey?: number };

export function fileCells<T>(items: T[], layout: RowLayout, columns: number, start: number, end: number, focus: number) {
  const cells: Cell<T>[] = [];
  const n = layout.heights.length;
  let cursor = 0;
  function draw(from: number, to: number) {
    if (to <= cursor || from >= to) return;
    if (from > cursor) {
      const last = from - 1;
      const space = layout.tops[last] + layout.heights[last] - layout.tops[cursor];
      // The trailing spacer changes its starting row on each refill. Keep
      // its DOM identity so WebKit doesn't temporarily lose the scroll range.
      cells.push({ index: cursor * columns, space, spacerKey: from === n - 1 ? -1 : cursor });
    }
    for (let i = Math.max(cursor, from) * columns; i < Math.min(items.length, to * columns); i++) {
      cells.push({ index: i, item: items[i] });
    }
    cursor = to;
  }
  draw(0, Math.min(n, 1));
  // Keep the neighbours too: Tab from a focused control scrolled off screen
  // must move onto the next real item, not across the intervening spacer.
  if (focus >= 0 && focus < start) draw(Math.max(0, focus - 1), Math.min(n, focus + 2));
  draw(start, end);
  if (focus >= start && focus >= 0) draw(Math.max(0, focus - 1), Math.min(n, focus + 2));
  draw(n - 1, n);
  return cells;
}

/** The closest column in the next visual row, including across the two grids. */
export function gridStep(index: number, down: boolean, folders: number, files: number, folderCols: number, fileCols: number) {
  const folder = index < folders;
  const cols = folder ? folderCols : fileCols;
  const local = folder ? index : index - folders;
  const col = local % cols;
  const next = local - col + (down ? cols : -cols);
  const count = folder ? folders : files;
  if (next >= 0 && next < count) return index - local + Math.min(next + col, count - 1);
  if (down ? !folder || !files : folder || !folders) return index;
  const other = folder ? fileCols : folderCols;
  const first = down ? folders : Math.floor((folders - 1) / other) * other;
  const mid = (col + 0.5) * other / cols;
  const nearest = down ? Math.ceil(mid) - 1 : Math.floor(mid);
  return Math.min(first + nearest, (down ? folders + files : folders) - 1);
}

interface Section<T> {
  items: T[];
  mode: string;
  columns: number;
  gap: number;
  top: number;
  width: number;
  layout: RowLayout;
  uniform: boolean;
  cells: ShallowRef<Cell<T>[]>;
  start: number;
  end: number;
  focus: number;
  viewport: number;
}

// A section is either the grid itself or the tbody below its real header.
// The first render samples a bounded number of entries; subsequent windows
// are sliced in pixels with the same sub-pixel row index as TransfersView.
export function useFileSection<T>(entries: Readonly<Ref<T[]>>, mode: () => string) {
  const element = ref<HTMLElement>();
  const state = computed<Section<T>>((previous) => {
    const items = entries.value;
    const kind = mode();
    const same = previous !== undefined && previous.mode === kind && previous.items.length > LIMIT;
    const columns = same ? previous.columns : 1;
    const gap = same ? previous.gap : 0;
    const count = Math.ceil(items.length / columns);
    const heights = new Float64Array(count).fill(same ? previous.layout.heights[0] : 80);
    const append = same && items.length >= previous.items.length && items[0] === previous.items[0] && items[previous.items.length - 1] === previous.items.at(-1);
    if (append) heights.set(previous.layout.heights);
    const layout = layoutRows(heights, gap);
    const start = same && items.length > LIMIT ? Math.min(previous.start, count) : 0;
    const end = items.length <= LIMIT ? count : Math.min(count, same && previous.end ? previous.end : 24);
    const focus = append ? previous.focus : -1;
    const cells = shallowRef(fileCells(items, layout, columns, start, end, focus));
    return { items, mode: kind, columns, gap, top: 0, width: append ? previous.width : 0, layout, uniform: !append || previous.uniform, cells, start, end, focus, viewport: -Infinity };
  });
  const cells = computed(() => state.value.cells.value);

  function draw(root: HTMLElement, changed = false, scrollTop?: number) {
    const el = element.value;
    if (!el) return;
    const s = state.value;
    if (s.items.length <= LIMIT) return;
    const y = (scrollTop ?? root.scrollTop) - s.top;
    const focused = document.activeElement?.closest<HTMLElement>("[data-index]");
    const focus = focused && el.contains(focused) ? Math.floor(Number(focused.dataset.index) / s.columns) : -1;
    // Refill in batches, not on every row crossing the overscan boundary.
    if (!changed && focus === s.focus && Math.abs(y - s.viewport) < OVERSCAN / 3) return;
    s.viewport = y;
    const { start, end } = sliceRows(s.layout, y - OVERSCAN, y + root.clientHeight + OVERSCAN);
    if (!changed && start === s.start && end === s.end && focus === s.focus) return;
    s.start = start;
    s.end = end;
    s.focus = focus;
    s.cells.value = fileCells(s.items, s.layout, s.columns, start, end, focus);
  }

  // Return the scroll correction for newly measured rows above the reader.
  function measure(root: HTMLElement, origin: number, anchor?: HTMLElement | null, offset = 0): number {
    const el = element.value;
    if (!el) return 0;
    const s = state.value;
    const rect = el.getBoundingClientRect();
    s.top = rect.top - origin;
    const grid = el.tagName !== "TBODY";
    const reset = s.width !== rect.width;
    if (!reset && s.items.length <= LIMIT) return 0;
    const style = grid && reset ? getComputedStyle(el) : null;
    const columns = style ? style.gridTemplateColumns.split(" ").length : s.columns;
    const gap = style ? parseFloat(style.rowGap) || 0 : s.gap;
    if (s.items.length <= LIMIT) {
      s.width = rect.width;
      s.columns = columns;
      return 0;
    }
    const old = s.layout;
    // Most frames of a sidebar animation only change column widths. Keep
    // the row index and spacer nodes until a track's geometry actually moves.
    let rebuild = reset && (!s.uniform || columns !== s.columns || gap !== s.gap);
    let heights = old.heights;
    let firstChanged = heights.length;
    let anchorRow = 0;
    // A resize and an updated hook can both run before Vue commits a
    // refill. The DOM, not the pending slice, owns these measurements.
    const children = el.children;
    for (let i = 0; i < children.length; i++) {
      const child = children[i] as HTMLElement;
      const index = Number(child.dataset.index);
      if (index % columns !== 0 || index >= s.items.length) continue;
      // A pressed button scales visually, not in the grid tracks.
      const h = child.tagName === "BUTTON" ? child.offsetHeight : child.getBoundingClientRect().height;
      if (!h) return 0;
      if (reset && !i && (rebuild || h !== heights[0])) {
        rebuild = true;
        heights = new Float64Array(Math.ceil(s.items.length / columns)).fill(h);
        s.uniform = true;
      }
      if (h !== heights[index / columns]) {
        if (!rebuild && firstChanged === heights.length) {
          const y = root.scrollTop - s.top;
          anchorRow = sliceRows(old, y, y + 1).start;
        }
        s.uniform = false;
        heights[index / columns] = h;
        firstChanged = Math.min(firstChanged, index / columns);
      }
      // Old windows need not begin on a row boundary at the new width.
      if (s.columns !== columns) break;
    }
    let correction = 0;
    s.width = rect.width;
    if (rebuild) {
      s.layout = layoutRows(heights, gap);
      s.columns = columns;
      s.gap = gap;
    } else if (firstChanged < heights.length) {
      // Only the suffix after a newly measured track moves. Keep the row
      // under the viewport fixed, including on reverse scroll into taller rows.
      const before = old.tops[anchorRow] ?? old.total;
      for (let i = firstChanged + 1; i < heights.length; i++) old.tops[i] = old.tops[i - 1] + heights[i - 1] + gap;
      old.total = old.tops[heights.length - 1] + heights[heights.length - 1];
      correction = (old.tops[anchorRow] ?? old.total) - before;
    }
    // A column change moves the same file to another row. Slice around
    // that row immediately instead of mounting a screen at the old Y,
    // discarding those nodes and decoding another set of thumbnails.
    if (rebuild && anchor && el.contains(anchor)) {
      const target = position(Number(anchor.dataset.index)) - offset;
      draw(root, true, target);
      return target - root.scrollTop;
    }
    draw(root, rebuild || firstChanged < heights.length);
    return correction;
  }

  function position(index: number) {
    const s = state.value;
    return s.top + s.layout.tops[Math.floor(index / s.columns)];
  }

  function resize() {
    if (element.value) state.value.viewport = -Infinity;
  }

  // Look up the first intersecting track in the actual layout, including
  // fractional heights and any live hover wrapping. Never walk the page.
  function first(top: number): HTMLElement | null {
    const children = element.value?.children;
    if (!children) return null;
    let lo = 0, hi = children.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (children[mid].getBoundingClientRect().bottom <= top) lo = mid + 1;
      else hi = mid;
    }
    const el = children[lo] as HTMLElement | undefined;
    return el?.hasAttribute("data-entry") ? el : null;
  }

  return { element, cells, measure, draw, first, position, resize, columns: () => state.value.columns };
}

/** A single grid/list per scroller. FilesView coordinates its two sections separately. */
export function useWindowedSection<T>(entries: Readonly<Ref<T[]>>, mode: () => string) {
  const scroller = ref<HTMLElement>();
  const section = useFileSection(entries, mode);
  let frame = 0;
  let patchTop = 0;
  let bottom = false;

  function draw() {
    frame = 0;
    const root = scroller.value;
    if (!root) return;
    bottom = root.scrollTop > 0 && root.scrollHeight - root.scrollTop - root.clientHeight < 1;
    section.draw(root);
    if (bottom) void nextTick(() => { bottom = false; });
  }
  function scheduleDraw() {
    if (!frame) frame = requestAnimationFrame(draw);
  }
  function measure() {
    const root = scroller.value;
    if (!root?.clientWidth) return;
    const delta = section.measure(root, root.getBoundingClientRect().top - root.scrollTop);
    if (bottom) root.scrollTop = root.scrollHeight;
    else if (delta) root.scrollTop += delta;
    if (bottom || delta) section.draw(root);
  }
  const resize = new ResizeObserver(() => {
    section.resize();
    measure();
  });
  watch(scroller, (root, previous) => {
    if (previous) resize.unobserve(previous);
    if (root) resize.observe(root);
    patchTop = 0;
  }, { flush: "sync" });
  onMounted(measure);
  // WebKit can clamp scrollTop between removing old spacers and inserting new rows.
  onBeforeUpdate(() => { patchTop = scroller.value?.scrollTop ?? 0; });
  onUpdated(() => {
    const root = scroller.value;
    if (root && root.scrollTop < patchTop) root.scrollTop = patchTop;
    measure();
  });
  onBeforeUnmount(() => {
    resize.disconnect();
    cancelAnimationFrame(frame);
  });
  return { scroller, section, scheduleDraw };
}
