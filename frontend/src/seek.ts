import { ref } from "vue";
import { preferences, sharePlaybackPreference } from "./preferences";

const KEY = "pkp.seekInterval";
const DEFAULT = 15;

function valid(seconds: number): boolean {
  return Number.isInteger(seconds) && seconds >= 1 && seconds <= 999;
}

function stored(value: string | null): number {
  const seconds = Number(value);
  return valid(seconds) ? seconds : DEFAULT;
}

export const seekInterval = ref(stored(preferences.getItem(KEY)));
const saveInterval = sharePlaybackPreference(KEY, seekInterval, valid);

export function setSeekInterval(seconds: number): boolean {
  if (!valid(seconds)) return false;
  saveInterval(seconds);
  return true;
}

window.addEventListener("storage", (event) => {
  if (event.key === KEY || event.key === null) seekInterval.value = stored(event.key === null ? null : event.newValue);
});
