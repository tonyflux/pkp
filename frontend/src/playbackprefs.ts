import { computed, ref } from "vue";
import { preferences, sharePlaybackPreference } from "./preferences";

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

export const resumePolicy = ref<ResumePolicy>(policyFrom(preferences.getItem(RESUME_KEY)));
const speedPreference = ref(speedPreferenceFrom(preferences.getItem(SPEED_KEY)));
export const rememberSpeed = computed(() => speedPreference.value.remember);
export const savedSpeed = computed(() => speedPreference.value.speed);

const savePolicy = sharePlaybackPreference(RESUME_KEY, resumePolicy, (value) => value === policyFrom(value));
const saveSpeed = sharePlaybackPreference(
  SPEED_KEY, speedPreference,
  (value) => typeof value?.remember === "boolean" && (value.remember ? SPEEDS.includes(value.speed) : value.speed === 1),
  JSON.stringify,
);

export function setResumePolicy(policy: ResumePolicy): void {
  savePolicy(policyFrom(policy));
}

export function setRememberSpeed(on: boolean, currentSpeed: number): void {
  saveSpeed({ remember: on, speed: on && SPEEDS.includes(currentSpeed) ? currentSpeed : 1 });
}

export function recordSpeed(speed: number): void {
  if (rememberSpeed.value && SPEEDS.includes(speed)) saveSpeed({ remember: true, speed });
}

window.addEventListener("storage", (event) => {
  if (event.key === RESUME_KEY || event.key === null) resumePolicy.value = policyFrom(event.newValue);
  if (event.key === SPEED_KEY || event.key === null) speedPreference.value = speedPreferenceFrom(event.newValue);
});
