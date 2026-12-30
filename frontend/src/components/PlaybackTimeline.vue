<script setup lang="ts">
// Keep the playback clock out of the views that lay out the playlist,
// artwork, popovers and controls. Only the timeline needs every sample.
import { computed, ref, watch } from "vue";
import type { Chapter } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { clock } from "../format";
import { t } from "../i18n";
import { useTransport } from "../transport";

const props = defineProps<{ kind: "video" | "audio" | "mini"; chapters?: Chapter[]; hidden?: boolean }>();
const emit = defineEmits<{ scrubbing: [active: boolean] }>();
const { scrubEl, scrub, state, position, progress, cached, percent } = useTransport();
const scrubbing = scrub.scrubbing;
watch(scrubbing, active => emit("scrubbing", active), { flush: "sync" });
const hoverTime = ref<number | null>(null);
const hoverChapter = computed(() => {
  if (!props.chapters || hoverTime.value === null) return;
  let found: Chapter | undefined;
  for (const chapter of props.chapters) if (chapter.time <= hoverTime.value) found = chapter;
  return found;
});
function move(event: PointerEvent) {
  if (props.kind !== "audio") hoverTime.value = scrub.valueAt(event);
  scrub.onPointerMove(event);
}
// Reserve both video labels' width so crossing the hour doesn't move the bar.
const timeWidth = computed(() => props.kind === "video" ? { minWidth: `${clock(state.value.duration).length}ch` } : undefined);
</script>

<template>
  <div :class="[kind, kind === 'audio' ? 'seek-row' : 'timeline', { hidden }]">
    <span v-if="kind !== 'mini'" class="time" :class="{ mono: kind === 'video' }" :style="timeWidth">{{ clock(position) }}</span>
    <div
      ref="scrubEl"
      class="scrub"
      :class="{ scrubbing }"
      role="slider"
      tabindex="0"
      :aria-label="t('播放进度')"
      :aria-valuemin="0"
      :aria-valuemax="Math.round(state.duration)"
      :aria-valuenow="Math.round(position)"
      :aria-valuetext="clock(position)"
      :aria-disabled="state.duration <= 0"
      @pointerdown="scrub.onPointerDown"
      @pointermove="move"
      @pointerup="scrub.onPointerUp"
      @pointercancel="scrub.onPointerUp"
      @pointerleave="hoverTime = null"
      @keydown="scrub.onKeyDown"
    >
      <div class="track">
        <i v-if="kind === 'video'" class="cache" :style="{ transform: `translateX(${cached - 100}%)` }" />
        <i class="played" :style="{ transform: `translateX(${progress - 100}%)` }" />
      </div>
      <i v-for="(c, i) in chapters" :key="i" class="tick" :class="{ passed: c.time <= position }" :style="{ left: percent(c.time) + '%' }" />
      <i v-if="kind !== 'audio' || state.duration > 0" class="knob" :style="{ '--at': progress }" />
      <div v-if="hoverTime !== null" class="hover" :style="{ left: percent(hoverTime) + '%' }">
        <span v-if="hoverChapter?.title" class="hover-chapter">{{ hoverChapter.title }}</span>
        <span class="mono">{{ clock(hoverTime) }}</span>
      </div>
    </div>
    <span v-if="kind === 'mini'" class="time mono">{{ clock(position) }} / {{ clock(state.duration) }}</span>
    <span v-else class="time end" :class="{ mono: kind === 'video' }" :style="timeWidth">{{ kind === 'audio' && state.duration <= 0 ? '--:--' : clock(state.duration) }}</span>
  </div>
</template>

<style scoped>
.timeline, .seek-row { display: flex; align-items: center; }
.video { height: 28px; gap: 12px; }
.audio { gap: 16px; }
.mini { flex: 0 1 370px; min-width: 200px; gap: 10px; }
.time { font-size: 12px; white-space: nowrap; color: var(--fg-dim); }
.video .time { min-width: 50px; color: #ededed; }
.audio .time { min-width: 38px; color: #c8c8c8; font-variant-numeric: tabular-nums; }
.end { text-align: right; }
.scrub {
  position: relative;
  flex: 1;
  min-width: 0;
  height: 28px;
  display: flex;
  align-items: center;
  cursor: pointer;
  touch-action: none;
  outline: none;
}
.video .scrub { min-width: 90px; }
.audio .scrub { min-width: 80px; height: 24px; }
:is(.audio, .mini) .scrub[aria-disabled="true"] { cursor: default; }
.track {
  position: absolute;
  left: 0;
  right: 0;
  height: 4px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.22);
  overflow: hidden;
}
.audio .track { border-radius: 8px; background: rgba(255, 255, 255, 0.24); }
.mini .track { background: var(--line-strong); transition: height var(--dur) var(--ease); }
.mini .scrub:is(:hover, .scrubbing) .track { height: 6px; }
/* Slide a full-size fill under the rounded clip. Scaling it would also
   scale its end cap, and animating width forces layout on every frame. */
.track i { position: absolute; inset: 0; border-radius: inherit; }
.cache { background: rgba(255, 255, 255, 0.28); }
.played { background: var(--progress); transition: transform 0.2s linear; }
.video .played { transition-duration: 0.12s; }
.tick {
  position: absolute;
  top: 50%;
  width: 6px;
  height: 6px;
  margin: -3px 0 0 -3px;
  border-radius: 50%;
  background: #ededed;
  opacity: 0.85;
  pointer-events: none;
}
.tick.passed { background: #ffffff; }
.knob {
  position: absolute;
  top: 50%;
  left: calc(var(--at) * 1%);
  width: 12px;
  height: 12px;
  margin: -6px 0 0 -6px;
  border-radius: 50%;
  background: white;
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.4);
  transition: transform var(--dur) var(--ease);
  pointer-events: none;
}
.audio .knob {
  width: 13px;
  height: 13px;
  margin: -6.5px 0 0 -6.5px;
  border: 3px solid #f0f0f0;
  background: var(--tone);
  box-shadow: none;
}
.mini .knob {
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.3);
  opacity: 0;
  transform: scale(0.6);
}
:is(.audio, .mini) .knob {
  transition: var(--move, left) 0.2s linear, opacity var(--dur) var(--ease), transform var(--dur) var(--ease);
}
/* Older WebKit retains the same percentage-based positioning. */
@supports (width: 1cqw) and (translate: 1px) {
  .scrub { container-type: inline-size; }
  .knob { --move: translate; left: 0; translate: calc(var(--at) * 1cqw) 0; }
}
.video .scrub:hover .knob, .audio .scrub:is(:hover, .scrubbing) .knob { transform: scale(1.2); }
.mini .scrub:is(:hover, :focus-visible, .scrubbing) .knob { opacity: 1; transform: none; }
.mini .scrub[aria-disabled="true"] .knob { display: none; }
.video .scrub:focus-visible .knob { box-shadow: 0 0 0 3px color-mix(in srgb, var(--progress-from) 60%, transparent); }
.audio .scrub:focus-visible .knob { box-shadow: 0 0 0 3px var(--tone); }
.mini .scrub:focus-visible .knob { box-shadow: 0 0 0 3px color-mix(in srgb, var(--progress-from) 70%, transparent); }
:is(.audio, .mini) .scrubbing :is(.played, .knob) { transition: none; }
.hidden .played { transition: none; }
.hover {
  position: absolute;
  bottom: 26px;
  transform: translateX(-50%);
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 10px;
  border-radius: 10px;
  white-space: nowrap;
  pointer-events: none;
  font-size: 12px;
  color: #f5f5f5;
  background: rgba(28, 28, 30, 0.9);
  border: 1px solid rgba(255, 255, 255, 0.12);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.24);
}
.hover-chapter { color: #c4c4c4; }
.mini .hover {
  bottom: 24px;
  padding: 2px 7px;
  border-radius: 7px;
  color: var(--fg);
  background: var(--glass-panel);
  border: 1px solid var(--glass-edge);
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.25);
}
.mini .hover .mono { font-size: 11px; }
</style>
