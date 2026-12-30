import { describe, expect, it } from "vitest";
import { comparePlayTime, playFinished, playHasProgress } from "./plays";

it("orders a clear and its one-tick replay across whole seconds and shorter fractions", () => {
  const ordered = ["08:00:00Z", "08:00:00.000000001Z", "08:00:00.1Z", "08:00:00.100000001Z", "08:00:01Z"]
    .map(stamp => `2026-10-22T${stamp}`);
  expect([...ordered].reverse().sort(comparePlayTime)).toEqual(ordered);
  expect(comparePlayTime(ordered[0], "2026-10-22T16:00:00+08:00")).toBe(0);
  expect(comparePlayTime(ordered[2], "2026-10-22T08:00:00.100Z")).toBe(0);
});
describe("playFinished", () => {
  it("matches plays.go: 98% or the last ten seconds, never an unknown runtime", () => {
    expect(playFinished(0, 0)).toBe(false);
    expect(playFinished(5000, 0)).toBe(false);
    expect(playFinished(970, 1000)).toBe(false);
    expect(playFinished(980, 1000)).toBe(true);
    expect(playFinished(90, 100)).toBe(true);
    expect(playFinished(89, 100)).toBe(false);
  });

  it("draws a bar only past the opening seconds", () => {
    expect(playHasProgress(4, 100)).toBe(false);
    expect(playHasProgress(5, 100)).toBe(true);
    expect(playHasProgress(30, 0)).toBe(false);
  });
});
