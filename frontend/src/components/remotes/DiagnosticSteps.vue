<template>
  <ol class="diag" :aria-label="t('remotes.diag.title')">
    <li v-for="s in steps" :key="s.name" class="diag__step" :class="s.status">
      <span class="diag__icon" aria-hidden="true">
        <i class="material-icons">{{ icons[s.status] }}</i>
      </span>
      <span class="diag__body">
        <span class="diag__name">
          {{ t(`remotes.diag.${s.name}`) }}
          <span v-if="s.ms && s.status !== 'skipped'" class="diag__ms"
            >{{ s.ms }} ms</span
          >
        </span>
        <span class="diag__detail">{{ s.detail }}</span>
      </span>
    </li>
  </ol>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";

defineProps<{ steps: RemoteDiagStep[] }>();
const { t } = useI18n();

const icons: Record<RemoteStepStatus, string> = {
  ok: "check_circle",
  warn: "error",
  fail: "cancel",
  skipped: "remove_circle_outline",
};
</script>
