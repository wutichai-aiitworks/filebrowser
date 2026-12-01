<template>
  <div class="card floating remote-prompt">
    <div class="card-title">
      <h2>{{ t("remotes.pullTitle") }}</h2>
    </div>
    <div class="card-content">
      <p class="small muted">
        {{ t("remotes.pullIntro", { path: destination }) }}
      </p>

      <label class="field">
        <span>{{ t("remotes.server") }}</span>
        <select v-model="targetId" class="input input--block">
          <option
            v-for="tg in targets"
            :key="tg.id"
            :value="tg.id"
            :disabled="!tg.pinned"
          >
            {{ tg.name }} — {{ targetAddress(tg, false)
            }}{{ tg.pinned ? "" : ` (${t("remotes.unverified")})` }}
          </option>
        </select>
      </label>
      <p
        v-if="!loading && !pinnedTargets.length"
        class="remotes-alert remotes-alert--warn"
      >
        <i class="material-icons">gpp_maybe</i>
        <span>{{ t("remotes.noPinnedTargets") }}</span>
      </p>

      <template v-if="targetId != null">
        <span class="field-label"
          >{{ t("remotes.selectItems") }}
          <span v-if="selected.length" class="muted"
            >· {{ t("remotes.nSelected", { n: selected.length }) }}</span
          ></span
        >
        <remote-browser
          :target-id="targetId"
          selectable
          @update:selected="(s) => (selected = s)"
        />
      </template>

      <label class="field">
        <span>{{ t("remotes.ifExists") }}</span>
        <select v-model="conflict" class="input input--block">
          <option v-for="c in conflicts" :key="c" :value="c">
            {{ t(`remotes.conflict.${c}`) }}
          </option>
        </select>
      </label>
      <p class="small muted">{{ t("remotes.copyOnly") }}</p>
    </div>
    <div class="card-action">
      <button class="button button--flat button--grey" @click="close">
        {{ t("buttons.cancel") }}
      </button>
      <button
        class="button"
        :disabled="targetId == null || busy || !selected.length"
        @click="submit"
      >
        <i class="material-icons">south_west</i>{{ t("remotes.pull") }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { remotes as api } from "@/api";
import { errorMessage } from "@/api/remotes";
import { useFileStore } from "@/stores/file";
import { useLayoutStore } from "@/stores/layout";
import RemoteBrowser from "@/components/remotes/RemoteBrowser.vue";
import { targetAddress } from "@/utils/remotes";

const { t } = useI18n();
const fileStore = useFileStore();
const layoutStore = useLayoutStore();
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;
const $showError = inject<IToastError>("$showError")!;

const conflicts: RemoteConflict[] = ["skip", "newer", "rename", "overwrite"];
const targets = ref<RemoteTarget[]>([]);
const targetId = ref<number | null>(null);
const selected = ref<string[]>([]);
const conflict = ref<RemoteConflict>("skip");
const busy = ref(false);
const loading = ref(true);

const pinnedTargets = computed(() => targets.value.filter((x) => x.pinned));
const destination = computed(() => fileStore.req?.path || "/");

onMounted(async () => {
  try {
    targets.value = await api.list();
    targetId.value = pinnedTargets.value[0]?.id ?? null;
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    loading.value = false;
  }
});

const close = () => layoutStore.closeHovers();

/** Refresh the listing once the pull lands, so new files appear. */
const watchJob = (id: string) => {
  let tries = 0;
  const tick = async () => {
    tries++;
    try {
      const all = await api.jobs();
      const j = all.find((x) => x.id === id);
      if (
        j &&
        (j.status === "running" || j.status === "queued") &&
        tries < 400
      ) {
        window.setTimeout(tick, 1500);
        return;
      }
      fileStore.reload = true;
      if (j?.status === "done")
        $showSuccess(t("remotes.pullDone", { n: j.filesDone }));
      else if (j)
        $showError(new Error(j.error || t(`remotes.status.${j.status}`)));
    } catch {
      /* ignore */
    }
  };
  window.setTimeout(tick, 1000);
};

const submit = async () => {
  if (targetId.value == null) return;
  busy.value = true;
  try {
    const job = await api.pull(
      targetId.value,
      selected.value,
      destination.value,
      conflict.value
    );
    layoutStore.closeHovers();
    $showSuccess(t("remotes.transferStarted", { name: job.targetName }));
    watchJob(job.id);
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    busy.value = false;
  }
};
</script>
