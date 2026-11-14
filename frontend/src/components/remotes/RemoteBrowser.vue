<template>
  <div class="rbrowser">
    <div class="rbrowser__crumbs" role="navigation" aria-label="Remote path">
      <button type="button" @click="go('/')" :title="basePath">
        <i class="material-icons">dns</i>
      </button>
      <template v-for="(c, i) in crumbs" :key="c.path">
        <i class="material-icons sep">chevron_right</i>
        <button
          type="button"
          :class="{ current: i === crumbs.length - 1 }"
          @click="go(c.path)"
        >
          {{ c.name }}
        </button>
      </template>
    </div>

    <div
      class="rbrowser__list"
      role="listbox"
      :aria-multiselectable="selectable"
    >
      <p v-if="loading" class="rbrowser__state muted">
        {{ t("remotes.loading") }}
      </p>
      <p v-else-if="error" class="rbrowser__state text-danger">{{ error }}</p>
      <p v-else-if="!visible.length" class="rbrowser__state muted">
        {{ t("remotes.emptyFolder") }}
      </p>
      <div
        v-for="e in visible"
        v-else
        :key="e.path"
        class="rbrowser__item"
        role="option"
        :aria-selected="isSelected(e)"
        :class="{ selected: isSelected(e), disabled: e.symlink }"
        @click="onClick(e)"
        @dblclick="e.isDir && !e.symlink && go(e.path)"
      >
        <input
          v-if="selectable"
          type="checkbox"
          :checked="isSelected(e)"
          :disabled="e.symlink"
          @click.stop="toggle(e)"
          :aria-label="e.name"
        />
        <i class="material-icons" :class="{ dir: e.isDir }">{{
          e.symlink ? "link" : e.isDir ? "folder" : "description"
        }}</i>
        <span class="name">{{ e.name }}</span>
        <span class="meta muted">{{ e.isDir ? "" : formatBytes(e.size) }}</span>
        <button
          v-if="e.isDir && !e.symlink"
          type="button"
          class="open"
          :title="t('remotes.open')"
          @click.stop="go(e.path)"
        >
          <i class="material-icons">chevron_right</i>
        </button>
      </div>
    </div>
    <p v-if="truncated" class="small muted">{{ t("remotes.truncated") }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { remotes as api } from "@/api";
import { errorMessage } from "@/api/remotes";
import { formatBytes } from "@/utils/remotes";

const props = defineProps<{
  targetId: number | null;
  /** Multi-select files and folders (pull). Otherwise folders only (push). */
  selectable?: boolean;
}>();
const emit = defineEmits<{
  (e: "update:path", path: string): void;
  (e: "update:selected", paths: string[]): void;
}>();

const { t } = useI18n();
const path = ref("/");
const basePath = ref("/");
const items = ref<RemoteEntry[]>([]);
const selected = ref<string[]>([]);
const loading = ref(false);
const error = ref("");
const truncated = ref(false);

const visible = computed(() =>
  props.selectable ? items.value : items.value.filter((e) => e.isDir)
);

const crumbs = computed(() => {
  const parts = path.value.split("/").filter(Boolean);
  return parts.map((name, i) => ({
    name,
    path: "/" + parts.slice(0, i + 1).join("/"),
  }));
});

const go = async (p: string) => {
  if (props.targetId == null) return;
  loading.value = true;
  error.value = "";
  try {
    const res = await api.browse(props.targetId, p);
    path.value = res.path;
    basePath.value = res.basePath;
    items.value = res.items;
    truncated.value = res.truncated;
    selected.value = [];
    emit("update:path", res.path);
    emit("update:selected", []);
  } catch (e) {
    error.value = errorMessage(e);
    items.value = [];
  } finally {
    loading.value = false;
  }
};

const isSelected = (e: RemoteEntry) => selected.value.includes(e.path);

const toggle = (e: RemoteEntry) => {
  if (e.symlink) return;
  selected.value = isSelected(e)
    ? selected.value.filter((p) => p !== e.path)
    : [...selected.value, e.path];
  emit("update:selected", selected.value);
};

const onClick = (e: RemoteEntry) => {
  if (props.selectable) toggle(e);
  else if (e.isDir && !e.symlink) go(e.path);
};

watch(
  () => props.targetId,
  (id) => {
    if (id != null) go("/");
  },
  { immediate: true }
);
</script>
