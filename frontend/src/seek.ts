import { sharePlaybackPreference } from "./preferences";

const KEY = "pkp.seekInterval";
const DEFAULT = 15;

function valid(seconds: number): boolean {
  return Number.isInteger(seconds) && seconds >= 1 && seconds <= 999;
}

function stored(value: string | null): number {
  const seconds = Number(value);
  return valid(seconds) ? seconds : DEFAULT;
}

const [seekInterval, saveInterval] = sharePlaybackPreference(KEY, stored, valid);
export { seekInterval };

export function setSeekInterval(seconds: number): boolean {
  if (!valid(seconds)) return false;
  saveInterval(seconds);
  return true;
}
