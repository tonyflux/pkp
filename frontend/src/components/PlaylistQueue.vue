<script setup lang="ts">
// The playlist's videos, the one playing marked; a click plays one. The full
// player's playlist island shows it, and so does the separate window's
// drawer, compact. The list opens on the video playing.
import { usePlaylistRows } from "../transport";
import Icon from "./Icon.vue";
import Thumb from "./Thumb.vue";
import { clock } from "../format";
import { entryKey, playAt, player } from "../store";
import { t } from "../i18n";

defineProps<{ compact?: boolean }>();

const { scroller, drawn } = usePlaylistRows();
</script>

<template>
  <div ref="scroller" class="queue" :class="{ compact }">
    <div data-list="tracks" :style="drawn.style">
      <button
        v-for="{ item, index: i, style } in drawn.rows"
        :key="entryKey(item)"
        :data-row="entryKey(item)"
        :style="style"
        class="queue-item"
        :class="{ on: i === player.index }"
        :aria-current="i === player.index ? 'true' : undefined"
        @click="playAt(i)"
      >
        <span class="queue-thumb">
          <Thumb :src="item.thumbnail" :alt="item.name" lazy>
            <Icon name="video" :size="20" />
          </Thumb>
          <Icon v-if="i === player.index" class="queue-play" name="play" :size="15" filled />
        </span>
        <span class="queue-text">
          <span class="queue-name" :title="item.name">{{ item.name }}</span>
          <small v-if="item.duration">{{ clock(item.duration) }}</small>
        </span>
      </button>
    </div>
    <p v-if="!player.playlist.length" class="queue-empty">{{ t("从文件页选一个视频开始播放") }}</p>
  </div>
</template>

<style scoped>
.queue {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 2px 10px 12px;
  gap: 3px;
}

[data-list] {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: inherit;
}

/* flex: none — in a list that scrolls, shrinking items squeezed two-line
   names into the padding, up against the hover fill's edge. */
.queue-item {
  flex: none;
  justify-content: flex-start;
  gap: 10px;
  padding: 8px;
  min-height: 64px;
  border-radius: var(--radius-card);
  border: 1px solid transparent;
  background: transparent;
  text-align: left;
}

.queue-item:hover {
  background: color-mix(in srgb, var(--glass-control) 55%, transparent);
}

.queue-item.on {
  border-color: transparent;
  background: var(--accent-soft);
  box-shadow: none;
}

.queue-thumb {
  position: relative;
  width: 80px;
  height: 48px;
  flex: none;
  border-radius: 6px;
  overflow: hidden;
  background: color-mix(in srgb, var(--fg) 12%, transparent);
  display: grid;
  place-items: center;
  color: var(--fg-dim);
}

.queue-play {
  position: absolute;
  left: 8px;
  bottom: 8px;
  color: #fff;
  filter: drop-shadow(0 1px 3px rgba(0, 0, 0, 0.6));
}

.queue-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.queue-name {
  font-size: 13px;
  font-weight: 500;
  line-height: 1.4;
  /* Buttons do not wrap; a name takes up to two lines. */
  white-space: normal;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  overflow-wrap: anywhere;
}

.queue-item.on .queue-name {
  color: var(--fg);
  font-weight: 600;
}

.queue-text small {
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  color: var(--fg-dim);
}

.queue-empty {
  margin: 30px 10px;
  text-align: center;
  font-size: 13px;
  color: var(--fg-dim);
}

/* The drawer over the picture is narrower: smaller pictures and type. */
.compact {
  gap: 6px;
  padding: 2px 8px 10px;
}

.compact .queue-item {
  gap: 12px;
  padding: 7px 12px 7px 7px;
  min-height: 66px;
  border-radius: 9px;
}

.compact .queue-thumb {
  width: 88px;
  height: 50px;
  border-radius: 8px;
}

.compact .queue-name {
  font-size: 14px;
}

.compact .queue-text small {
  font-size: 12px;
}
</style>
