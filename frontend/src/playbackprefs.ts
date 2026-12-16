import { computed, ref } from "vue";

export type ResumePolicy = "ask" | "auto" | "start";

const RESUME_KEY = "pkp.resumePolicy";
const SPEED_KEY = "pkp.speedPreference";
const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 2];

function policyFrom(value: string | null): ResumePolicy {
  return value === "auto" || value === "start" ? value : "ask";
}

function speedPreferenceFrom(value: string | null): { remember: boolean; speed: number } {
  try {
    const stored = value === null ? null : JSON.parse(value);
    const remember = stored?.remember === true;
    return { remember, speed: remember && SPEEDS.includes(stored?.speed) ? stored.speed : 1 };
  } catch {
    return { remember: false, speed: 1 };
  }
}

export const resumePolicy = ref<ResumePolicy>(policyFrom(localStorage.getItem(RESUME_KEY)));
const speedPreference = ref(speedPreferenceFrom(localStorage.getItem(SPEED_KEY)));
export const rememberSpeed = computed(() => speedPreference.value.remember);
export const savedSpeed = computed(() => speedPreference.value.speed);

export function setResumePolicy(policy: ResumePolicy): void {
  resumePolicy.value = policyFrom(policy);
  localStorage.setItem(RESUME_KEY, resumePolicy.value);
}

export function setRememberSpeed(on: boolean, currentSpeed: number): void {
  const preference = { remember: on, speed: on && SPEEDS.includes(currentSpeed) ? currentSpeed : 1 };
  localStorage.setItem(SPEED_KEY, JSON.stringify(preference));
  speedPreference.value = preference;
}

export function recordSpeed(speed: number): void {
  if (!rememberSpeed.value || !SPEEDS.includes(speed)) return;
  const preference = { remember: true, speed };
  localStorage.setItem(SPEED_KEY, JSON.stringify(preference));
  speedPreference.value = preference;
}

window.addEventListener("storage", (event) => {
  if (event.key === RESUME_KEY || event.key === null) resumePolicy.value = policyFrom(event.newValue);
  if (event.key === SPEED_KEY || event.key === null) speedPreference.value = speedPreferenceFrom(event.newValue);
});
