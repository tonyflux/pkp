<script setup lang="ts">
// The 64px row under the page while the picture is not up:
// the session carries on — pause, progress (seekable, like the player's
// scrub bar), Restore video back to the immersive player, and stopping stays an
// explicit choice. It is a row of its own, so the page above loses height,
// never width or its last row. While the separate player window has the
// picture, the same bar brings that window forward or the picture back.
import { computed } from "vue";
import Icon from "./Icon.vue";
import PlaybackTimeline from "./PlaybackTimeline.vue";
import { accountLabel, maskLogin } from "../format";
import {
  accounts,
  expandPlayer,
  nowPlaying,
  player,
  playerCommands,
  playingElsewhere,
  playingOwner,
  popOut,
  returnToMain,
  returnToOwner,
  stopPlayback,
} from "../store";
import { t } from "../i18n";

const state = computed(() => player.state);
const popped = computed(() => player.presentation === "window");
// Music has no picture to restore: the bar opens the music page instead.
const expandLabel = computed(() => (nowPlaying.value?.category === "audio" ? t("展开播放器") : t("恢复画面")));
// Whose video this is: shown when several accounts exist or it is not the
// account on screen.
const showOwner = computed(() => !!playingOwner.value && (accounts.list.length > 1 || playingElsewhere.value));
const ownerLabel = computed(() => accountLabel(playingOwner.value) || t("已移除的账号"));
const backLabel = computed(() => {
  const label = accountLabel(playingOwner.value);
  return label ? t("返回「{name}」", { name: label }) : t("返回已移除的账号");
});
const ownerMasked = computed(() => maskLogin(playingOwner.value?.login ?? ""));
const ownerTitle = computed(() =>
  ownerMasked.value
    ? t("所属账号 · {name}（{login}）", { name: ownerLabel.value, login: ownerMasked.value })
    : t("所属账号 · {name}", { name: ownerLabel.value }),
);
</script>

<template>
  <div class="bar glass" data-playback role="region" :aria-label="t('正在播放')">
    <button class="main" :title="state.paused ? t('播放') : t('暂停')" :aria-label="state.paused ? t('播放') : t('暂停')" @click="playerCommands.toggle()">
      <Icon :name="state.paused ? 'play' : 'pause'" :size="18" filled />
    </button>

    <button class="restore" :title="popped ? t('显示播放窗口') : expandLabel" @click="popped ? popOut() : expandPlayer()">
      <strong :title="nowPlaying?.name">{{ nowPlaying?.name ?? "—" }}</strong>
      <span class="meta">
        <span class="status" :title="popped ? (state.paused ? t('在独立窗口播放 · 已暂停') : t('在独立窗口播放')) : undefined">{{ state.paused ? t("已暂停") : t("正在播放") }}</span>
        <span v-if="showOwner" class="owner" :title="ownerTitle">
          <span class="badge">{{ t("所属账号") }} · {{ ownerLabel }}</span>
          <span v-if="ownerMasked" class="masked">{{ ownerMasked }}</span>
        </span>
      </span>
    </button>

    <PlaybackTimeline kind="mini" />

    <button v-if="showOwner && playingElsewhere" class="quiet back" :title="backLabel" @click="returnToOwner">
      {{ t("bar|切回该账号") }}
    </button>

    <div class="actions">
      <template v-if="popped">
        <button class="quiet icon" :title="t('显示播放窗口')" :aria-label="t('显示播放窗口')" @click="popOut">
          <Icon name="popout" :size="17" />
        </button>
        <button class="quiet icon" :title="t('回到主窗口播放')" :aria-label="t('回到主窗口播放')" @click="returnToMain">
          <Icon name="popin" :size="17" />
        </button>
      </template>
      <template v-else>
        <button class="quiet icon" :title="expandLabel" :aria-label="expandLabel" @click="expandPlayer">
          <Icon name="expand" :size="17" />
        </button>
        <button class="quiet icon" :title="t('独立窗口播放')" :aria-label="t('独立窗口播放')" @click="popOut">
          <Icon name="popout" :size="17" />
        </button>
      </template>
      <button class="quiet icon stop" :title="t('停止播放')" :aria-label="t('停止播放')" @click="stopPlayback">
        <Icon name="stop" :size="17" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.bar {
  flex: none;
  min-width: 0;
  height: 64px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 14px;
  border-radius: 12px;
  border-color: transparent;
}

.main {
  flex: none;
  width: 40px;
  height: 40px;
  min-height: 40px;
  padding: 0;
  border-radius: 50%;
  border: 1px solid transparent;
  color: var(--canvas-flat);
  background: var(--fg);
}

.main:hover:not(:disabled) {
  color: var(--canvas-flat);
  background: color-mix(in srgb, var(--fg) 86%, var(--canvas-flat));
  border-color: transparent;
}

.restore {
  flex: 1 1 360px;
  min-width: 100px;
  height: 48px;
  display: flex;
  flex-direction: column;
  align-items: stretch;
  justify-content: center;
  gap: 2px;
  padding: 4px 6px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  text-align: left;
}

.restore:hover:not(:disabled) {
  background: color-mix(in srgb, var(--fg) 6%, transparent);
}

.restore strong {
  font-size: 14px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.meta {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  color: var(--fg-dim);
  font-size: 13px;
  line-height: 1.35;
}

.status,
.badge,
.masked {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.badge {
  flex-shrink: 0;
  max-width: 100%;
}

.owner {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  gap: 5px;
  min-width: 0;
  max-width: 70%;
}

.owner::before {
  content: "·";
  flex: none;
}

.back {
  flex: none;
  white-space: nowrap;
}

.actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: 0;
}

@media (max-width: 900px) {
  .masked {
    display: none;
  }
}

@media (max-width: 800px) {
  .bar {
    height: auto;
    min-height: 64px;
    flex-wrap: wrap;
    gap: 0 8px;
    padding: 8px 10px;
  }

  .bar::before {
    content: "";
    order: 2;
    flex-basis: 100%;
  }

  .restore {
    flex-basis: 120px;
  }

  .actions {
    order: 1;
  }

  .timeline {
    order: 3;
    flex: 1 1 160px;
    min-width: 140px;
    margin-left: 48px;
  }

  .back {
    order: 3;
  }
}

.stop:hover:not(:disabled) {
  color: var(--danger);
}
</style>
