// First dependency of main.ts: a failed store or binding initializer must not
// erase evidence that this document already reached the native runtime.
import { System } from "@wailsio/runtime";

export const invoke = System.invoke;
window.pkpStartup?.runtime(invoke);
