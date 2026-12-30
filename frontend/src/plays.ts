import type { RecentPlay } from "../bindings/github.com/tonyflux/pkp/internal/services";

// Go emits canonical UTC RFC3339Nano. Compare without the Z terminator so a
// one-tick replay sorts after its clear, even within the same millisecond.
export function comparePlayTime(a: string, b: string): number {
  if (a === b) return 0;
  if (!a.endsWith("Z") || !b.endsWith("Z")) return (Date.parse(a) || 0) - (Date.parse(b) || 0);
  if (a.length === b.length) return a < b ? -1 : 1;
  const whole = a.slice(0, 19), other = b.slice(0, 19);
  if (whole !== other) return whole < other ? -1 : 1;
  return Number(a.slice(20, -1).padEnd(9, "0")) - Number(b.slice(20, -1).padEnd(9, "0"));
}

// Revision may come from an unrelated file's clock. Only observing the
// cutoff proves that an earlier wall-time play is an intentional replay.
export function clearedPlay(record: Pick<RecentPlay, "playedAt" | "seenClear">, cutoff: string) {
  return comparePlayTime(record.playedAt, cutoff) <= 0 && (!record.seenClear || comparePlayTime(record.seenClear, cutoff) < 0);
}

// Official events have no PKP revision, even when a local copy also exists.
export function compareProgress(a: RecentPlay, b: RecentPlay) {
  if (a.revision && b.revision) return comparePlayTime(a.revision, b.revision);
  // Match mergePlays: a PKP row must be strictly newer to displace an official event.
  return comparePlayTime(a.playedAt, b.playedAt) || Number(!!b.revision) - Number(!!a.revision);
}

/** playFinished matches plays.go finished: watched to the end, credits included. */
export function playFinished(position: number, duration: number): boolean {
  return duration > 0 && (position >= 0.98 * duration || duration - position <= 10);
}

/** playHasProgress is a bar worth drawing: past the first seconds of a known length. */
export function playHasProgress(position: number, duration: number): boolean {
  return duration > 0 && position >= 5;
}
