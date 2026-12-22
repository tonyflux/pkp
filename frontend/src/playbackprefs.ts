import { computed } from "vue";
import { sharePlaybackPreference } from "./preferences";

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

const [resumePolicy, savePolicy] = sharePlaybackPreference(RESUME_KEY, policyFrom, (value) => value === policyFrom(value));
const [speedPreference, saveSpeed] = sharePlaybackPreference(
  SPEED_KEY, speedPreferenceFrom,
  (value) => typeof value?.remember === "boolean" && (value.remember ? SPEEDS.includes(value.speed) : value.speed === 1),
  JSON.stringify,
);
export { resumePolicy };
export const rememberSpeed = computed(() => speedPreference.value.remember);
export const savedSpeed = computed(() => speedPreference.value.speed);

export function setResumePolicy(policy: ResumePolicy): void {
  savePolicy(policyFrom(policy));
}

export function setRememberSpeed(on: boolean, currentSpeed: number): void {
  const speed = on && SPEEDS.includes(currentSpeed) ? currentSpeed : 1;
  if (rememberSpeed.value !== on || savedSpeed.value !== speed) saveSpeed({ remember: on, speed });
}

export function recordSpeed(speed: number): void {
  if (rememberSpeed.value && speed !== savedSpeed.value && SPEEDS.includes(speed)) saveSpeed({ remember: true, speed });
}
