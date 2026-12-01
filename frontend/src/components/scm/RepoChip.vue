<template>
  <router-link
    v-if="info?.repo"
    class="scm-repo-chip"
    :class="{ 'scm-repo-chip--state': info.state }"
    :to="`/scm/${info.repo.id}`"
    :title="t('scm.openSourceControl', { name: info.repo.name })"
  >
    <i class="material-icons">{{ info.detached ? "commit" : "alt_route" }}</i>
    <span class="scm-repo-chip__branch">{{
      info.branch || info.repo.name
    }}</span>
    <span v-if="info.state" class="scm-repo-chip__badge">{{
      t(`scm.stateShort.${info.state}`)
    }}</span>
    <span v-else-if="info.changes" class="scm-repo-chip__badge">{{
      info.changes
    }}</span>
    <span v-if="info.ahead" class="scm-repo-chip__sync">↑{{ info.ahead }}</span>
    <span v-if="info.behind" class="scm-repo-chip__sync"
      >↓{{ info.behind }}</span
    >
  </router-link>
</template>

<script setup lang="ts">
import { ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useRoute } from "vue-router";
import { scm as api } from "@/api";
import { useAuthStore } from "@/stores/auth";
import { useScmStatus } from "@/utils/scm";

// Branch chip in the file browser's breadcrumb bar: shown when the current
// folder is inside a registered repository (admins only).
const { t } = useI18n();
const route = useRoute();
const authStore = useAuthStore();
const { load } = useScmStatus();
const info = ref<ScmLookup | null>(null);
let seq = 0;

const refresh = async () => {
  const mine = ++seq;
  if (!authStore.user?.perm.admin) return;
  const s = await load();
  if (!s?.enabled || mine !== seq) return;
  const path = decodeURIComponent(route.path.replace(/^\/files/, "")) || "/";
  try {
    const res = await api.lookup(path);
    if (mine === seq) info.value = res;
  } catch {
    if (mine === seq) info.value = null;
  }
};

watch(() => route.path, refresh, { immediate: true });
</script>
