import { ref } from "vue";

const KEY = "pkp.seekInterval";
const DEFAULT = 15;

function stored(value: string | null): number {
  const seconds = value === null || value.trim() === "" ? NaN : Number(value);
  return Number.isInteger(seconds) && seconds >= 1 && seconds <= 999 ? seconds : DEFAULT;
}

export const seekInterval = ref(stored(localStorage.getItem(KEY)));

export function setSeekInterval(seconds: number): boolean {
  if (!Number.isInteger(seconds) || seconds < 1 || seconds > 999) return false;
  localStorage.setItem(KEY, String(seconds));
  seekInterval.value = seconds;
  return true;
}

window.addEventListener("storage", (event) => {
  if (event.key === KEY || event.key === null) seekInterval.value = stored(event.key === null ? null : event.newValue);
});
