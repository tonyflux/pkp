import { describe, expect, it } from "vitest";
import { shallowRef } from "vue";
import { fileCells, gridStep, useFileSection } from "./fileWindows";
import { layoutRows } from "./windowing";

describe("file grids", () => {
  it("measures the mounted rows when a second resize beats a pending refill", ({ onTestFinished }) => {
    const items = Array.from({ length: 1200 }, (_, i) => `id${i}`);
    const section = useFileSection(shallowRef(items), () => "grid");
    const root = document.createElement("div");
    Object.defineProperty(root, "clientHeight", { value: 760 });
    const grid = document.createElement("div");
    root.append(grid);
    document.body.append(root);
    onTestFinished(() => root.remove());
    grid.style.gridTemplateColumns = "220px 220px 220px";
    grid.getBoundingClientRect = () => new DOMRect(0, 0, 660, 32000);
    section.element.value = grid;
    function patch() {
      grid.replaceChildren();
      for (const cell of section.cells.value) {
        const el = document.createElement("article");
        if (cell.item) el.dataset.index = String(cell.index);
        el.getBoundingClientRect = () => new DOMRect(0, 0, 220, cell.space ?? 80);
        grid.append(el);
      }
    }
    patch();
    section.measure(root, 0);
    section.measure(root, 0);
    expect(section.position(1199)).toBe(399 * 80);
    root.scrollTop = 31100;
    section.draw(root);
    expect(section.cells.value.some(c => c.item === "id1170")).toBe(true);
    // Simulate Vue patching the deep window before the sidebar expands.
    patch();
    grid.style.gridTemplateColumns = "240px 240px";
    grid.getBoundingClientRect = () => new DOMRect(0, 0, 480, 48000);
    const anchor = grid.querySelector<HTMLElement>('[data-index="1170"]')!;
    const correction = section.measure(root, 0, anchor, 100);
    expect(root.scrollTop + correction).toBe(585 * 80 - 100);
    expect(section.cells.value.some(c => c.item === "id1170")).toBe(true);
  });

  it("preserves fractional track positions, the focused item and the incomplete final row", () => {
    const heights = Float64Array.from({ length: 50 }, (_, i) => i % 3 ? 185.625 : 205.625);
    const rows = layoutRows(heights, 14);
    const items = Array.from({ length: 148 }, (_, i) => `id${i}`);
    for (const [start, end, focus] of [[0, 6, 4], [13, 20, 1], [33, 40, 48], [45, 50, 0], [50, 50, 10]]) {
      const cells = fileCells(items, rows, 3, start, end, focus);
      let y = 0;
      for (const { item, index, space } of cells) {
        if (space !== undefined) y += space + 14;
        else if (index % 3 === 0) {
          expect(item).toBe(items[index]);
          expect(y).toBe(rows.tops[index / 3]);
          y += heights[index / 3] + 14;
        }
      }
      expect(y - 14).toBe(rows.total);
      expect(cells.some(cell => cell.item === items[focus * 3 + 1])).toBe(true);
      expect(cells.at(-1)?.item).toBe(items.at(-1));
      expect(cells.length).toBeLessThan(50);
    }
  });

  it("moves between sections without skipping the short row at either boundary", () => {
    // 8 folders in rows of 3, then 7 files in rows of 4.
    const step = (index: number, down: boolean) => gridStep(index, down, 8, 7, 3, 4);
    expect(step(5, true)).toBe(7);
    expect(step(6, true)).toBe(8);
    expect(step(11, false)).toBe(7);
    expect(step(11, true)).toBe(14);
    expect(step(14, true)).toBe(14);
    expect(step(1, false)).toBe(1);
    expect(gridStep(99, false, 0, 120, 1, 5)).toBe(94);
    expect(gridStep(2, true, 3, 0, 4, 1)).toBe(2);
  });
});
