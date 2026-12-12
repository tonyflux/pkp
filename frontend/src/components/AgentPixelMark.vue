<script setup lang="ts">
// AffectUI 3×3 pixel agent mark with diagonal twinkle animation when active.
withDefaults(
  defineProps<{
    active?: boolean;
    tone?: "info" | "warn" | "danger" | "ok";
    size?: "sm" | "md";
  }>(),
  {
    active: false,
    tone: "info",
    size: "md",
  },
);

const CELLS = [
  { on: true, delay: 0 },
  { on: true, delay: 1 },
  { on: true, delay: 2 },
  { on: true, delay: 1 },
  { on: false, delay: 2 },
  { on: true, delay: 3 },
  { on: true, delay: 2 },
  { on: true, delay: 3 },
  { on: false, delay: 4 },
] as const;
</script>

<template>
  <span
    class="agent-pixel-mark"
    :class="[`tone-${tone}`, `size-${size}`, { twinkle: active }]"
    aria-hidden="true"
  >
    <i
      v-for="(cell, idx) in CELLS"
      :key="idx"
      :class="{ on: cell.on }"
      :style="active && cell.on ? { animationDelay: `${cell.delay * 110}ms` } : undefined"
    />
  </span>
</template>

<style scoped>
.agent-pixel-mark {
  --mark-color: var(--aui-info);
  display: inline-grid;
  grid-template-columns: repeat(3, 3px);
  grid-template-rows: repeat(3, 3px);
  gap: 1.5px;
  padding: 1px;
  flex: none;
}

.agent-pixel-mark.size-sm {
  grid-template-columns: repeat(3, 2.5px);
  grid-template-rows: repeat(3, 2.5px);
  gap: 1.2px;
}

.agent-pixel-mark.tone-warn { --mark-color: var(--aui-warn); }
.agent-pixel-mark.tone-danger { --mark-color: var(--aui-danger); }
.agent-pixel-mark.tone-ok { --mark-color: var(--aui-ok); }

.agent-pixel-mark i {
  display: block;
  width: 100%;
  height: 100%;
  border-radius: 0.75px;
  background: var(--mark-color);
  opacity: 0;
}

.agent-pixel-mark i.on {
  opacity: 0.95;
}

.agent-pixel-mark.twinkle i.on {
  animation: pixel-twinkle 1.35s ease-in-out infinite;
}

@keyframes pixel-twinkle {
  0%, 100% { opacity: 0.98; }
  50% { opacity: 0.22; }
}

@media (prefers-reduced-motion: reduce) {
  .agent-pixel-mark.twinkle i.on {
    animation: none;
  }
}
</style>
