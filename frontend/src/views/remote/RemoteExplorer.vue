<template>
  <div class="remote-explorer">
    <header-bar showMenu showLogo>
      <div class="header-title remote-explorer__title">
        <i class="material-icons">{{ targetIcon(target) }}</i>
        <span>{{ target?.name ?? t("remotes.title") }}</span>
        <span v-if="target" class="muted mono">{{
          targetAddress(target, false)
        }}</span>
      </div>
      <template #actions>
        <action
          icon="create_new_folder"
          :label="t('sidebar.newFolder')"
          @action="openDialog('mkdir')"
        />
        <action
          icon="note_add"
          :label="t('sidebar.newFile')"
          @action="openDialog('file')"
        />
        <action
          icon="file_upload"
          :label="t('buttons.upload')"
          @action="pickUpload"
        />
        <action
          v-if="selectedFiles.length === 1"
          icon="file_download"
          :label="t('buttons.download')"
          @action="download"
        />
        <action
          v-if="selected.length === 1"
          icon="mode_edit"
          :label="t('buttons.rename')"
          @action="openDialog('rename')"
        />
        <action
          v-if="selected.length > 0"
          icon="delete"
          :label="t('buttons.delete')"
          @action="openDialog('delete')"
        />
        <action
          :icon="grid ? 'view_list' : 'view_module'"
          :label="t('buttons.switchView')"
          @action="grid = !grid"
        />
        <action icon="refresh" :label="t('remoteFs.refresh')" @action="load" />
      </template>
    </header-bar>

    <input
      ref="uploadInput"
      type="file"
      multiple
      hidden
      @change="onUploadPicked"
    />

    <!-- Breadcrumbs -->
    <div class="breadcrumbs remote-crumbs">
      <router-link :to="linkTo('/')" :title="target?.basePath">
        <i class="material-icons">{{ targetIcon(target) }}</i>
      </router-link>
      <span v-for="c in crumbs" :key="c.path">
        <span class="chevron"
          ><i class="material-icons">keyboard_arrow_right</i></span
        >
        <router-link :to="linkTo(c.path)">{{ c.name }}</router-link>
      </span>
    </div>

    <div v-if="uploads.length" class="remote-uploads">
      <div v-for="u in uploads" :key="u.name" class="remote-uploads__row">
        <i class="material-icons">{{
          u.error ? "error" : u.done ? "check_circle" : "file_upload"
        }}</i>
        <span class="name">{{ u.name }}</span>
        <span v-if="u.error" class="text-danger small">{{ u.error }}</span>
        <span v-else class="muted small"
          >{{ Math.round(u.progress * 100) }}%</span
        >
      </div>
    </div>

    <div v-if="loading" class="message delayed">
      <div class="spinner">
        <div class="bounce1"></div>
        <div class="bounce2"></div>
        <div class="bounce3"></div>
      </div>
    </div>

    <div v-else-if="error" class="message">
      <i class="material-icons">cloud_off</i>
      <span>{{ error }}</span>
      <router-link to="/settings/remotes" class="link small">{{
        t("remotes.title")
      }}</router-link>
    </div>

    <div v-else-if="!items.length" class="message">
      <i class="material-icons">folder_open</i>
      <span>{{ t("remotes.emptyFolder") }}</span>
    </div>

    <div
      v-else
      id="listing"
      class="file-icons"
      :class="grid ? 'mosaic' : 'list'"
      @click.self="selected = []"
    >
      <div>
        <div v-if="!grid" class="item header">
          <div>
            <p class="name">{{ t("files.name") }}</p>
            <p class="size">{{ t("files.size") }}</p>
            <p class="modified">{{ t("files.lastModified") }}</p>
          </div>
        </div>
        <div
          v-for="e in items"
          :key="e.path"
          class="item"
          role="button"
          tabindex="0"
          :data-dir="e.isDir"
          :data-ext="ext(e.name)"
          :data-type="e.isDir ? undefined : fileType(e.name)"
          :aria-label="e.name"
          :aria-selected="isSelected(e)"
          @click="onClick(e, $event)"
          @dblclick="onOpen(e)"
          @keydown.enter="onOpen(e)"
        >
          <div>
            <i class="material-icons">{{ e.symlink ? "link" : "" }}</i>
          </div>
          <div>
            <p class="name">
              {{ e.name }}
              <span
                v-if="e.export"
                class="remote-export"
                :title="t('remotes.drive.exportHint', { ext: e.export })"
                >{{ t("remotes.drive.googleDoc") }}</span
              >
            </p>
            <p class="size">
              {{ e.isDir || e.export ? "—" : formatBytes(e.size) }}
            </p>
            <p class="modified">
              <time :datetime="e.modTime">{{ when(e.modTime) }}</time>
            </p>
          </div>
        </div>
      </div>
      <p v-if="truncated" class="small muted remote-truncated">
        {{ t("remotes.truncated") }}
      </p>
    </div>

    <!-- Name dialog (new folder / new file / rename) -->
    <div
      v-if="dialog && dialog !== 'delete'"
      class="overlay remote-overlay"
      @click.self="dialog = null"
    ></div>
    <form
      v-if="dialog && dialog !== 'delete'"
      class="card floating remote-dialog"
      @submit.prevent="submitDialog"
    >
      <div class="card-title">
        <h2>{{ dialogTitle }}</h2>
      </div>
      <div class="card-content">
        <input
          ref="nameInput"
          v-model.trim="dialogName"
          class="input input--block"
          :placeholder="t('remoteFs.namePlaceholder')"
          spellcheck="false"
          autocomplete="off"
        />
        <p v-if="dialogError" class="remotes-alert remotes-alert--error">
          <i class="material-icons">error</i><span>{{ dialogError }}</span>
        </p>
      </div>
      <div class="card-action">
        <button
          type="button"
          class="button button--flat button--grey"
          @click="dialog = null"
        >
          {{ t("buttons.cancel") }}
        </button>
        <button type="submit" class="button" :disabled="!dialogName || busy">
          {{ dialog === "rename" ? t("buttons.rename") : t("buttons.create") }}
        </button>
      </div>
    </form>

    <!-- Delete confirmation -->
    <div
      v-if="dialog === 'delete'"
      class="overlay remote-overlay"
      @click.self="dialog = null"
    ></div>
    <div v-if="dialog === 'delete'" class="card floating remote-dialog">
      <div class="card-title">
        <h2>{{ t("remoteFs.deleteTitle", { n: selected.length }) }}</h2>
      </div>
      <div class="card-content">
        <p>{{ t("remoteFs.deleteBody", { server: target?.name }) }}</p>
        <ul class="remote-delete-list">
          <li v-for="e in selected" :key="e.path">
            <i class="material-icons">{{
              e.isDir ? "folder" : "description"
            }}</i>
            <code>{{ e.path }}</code>
            <span v-if="e.isDir" class="muted small">{{
              t("remoteFs.andContents")
            }}</span>
          </li>
        </ul>
        <p class="remotes-alert remotes-alert--warn">
          <i class="material-icons">warning</i>
          <span>{{ t("remoteFs.deleteWarning") }}</span>
        </p>
      </div>
      <div class="card-action">
        <button
          type="button"
          class="button button--flat button--grey"
          @click="dialog = null"
        >
          {{ t("buttons.cancel") }}
        </button>
        <button
          type="button"
          class="button button--red"
          :disabled="busy"
          @click="doDelete"
        >
          {{ t("buttons.delete") }}
        </button>
      </div>
    </div>

    <remote-editor
      v-if="editing && target"
      :target-id="target.id"
      :server-name="target.name"
      :path="editing"
      @close="editing = null"
      @saved="load"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, inject, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useRoute, useRouter } from "vue-router";
import { remotefs, remotes as remotesApi } from "@/api";
import { errorMessage } from "@/api/remotes";
import Action from "@/components/header/Action.vue";
import HeaderBar from "@/components/header/HeaderBar.vue";
import RemoteEditor from "@/components/remotes/RemoteEditor.vue";
import { formatBytes, targetAddress, targetIcon } from "@/utils/remotes";

const { t } = useI18n();
const route = useRoute();
const router = useRouter();
const $showError = inject<IToastError>("$showError")!;
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;

const target = ref<RemoteTarget | null>(null);
const items = ref<RemoteFsEntry[]>([]);
const truncated = ref(false);
const selected = ref<RemoteFsEntry[]>([]);
const loading = ref(true);
const error = ref("");
const busy = ref(false);
const editing = ref<string | null>(null);
const grid = ref(false);

type Dialog = "mkdir" | "file" | "rename" | "delete";
const dialog = ref<Dialog | null>(null);
const dialogName = ref("");
const dialogError = ref("");
const nameInput = ref<HTMLInputElement | null>(null);
const uploadInput = ref<HTMLInputElement | null>(null);

interface UploadRow {
  name: string;
  progress: number;
  done: boolean;
  error: string;
}
const uploads = ref<UploadRow[]>([]);

const targetId = computed(() => Number(route.params.id));
const currentPath = computed(() => {
  const p = route.params.path;
  const joined = Array.isArray(p) ? p.join("/") : (p ?? "");
  return "/" + joined.replace(/^\/+/, "");
});

const crumbs = computed(() => {
  const parts = currentPath.value.split("/").filter(Boolean);
  return parts.map((name, i) => ({
    name,
    path: "/" + parts.slice(0, i + 1).join("/"),
  }));
});

const selectedFiles = computed(() => selected.value.filter((e) => !e.isDir));

const linkTo = (p: string) => ({
  name: "RemoteExplorer",
  params: { id: String(targetId.value), path: p.split("/").filter(Boolean) },
});

const join = (dir: string, name: string) =>
  (dir === "/" ? "" : dir) + "/" + name;

const ext = (name: string) => {
  const i = name.lastIndexOf(".");
  return i > 0 ? name.slice(i).toLowerCase() : "";
};

/** File type for the icon CSS (listing-icons.css keys on data-type). */
const TYPES: Record<string, string[]> = {
  image: [
    "png",
    "jpg",
    "jpeg",
    "gif",
    "webp",
    "svg",
    "bmp",
    "ico",
    "tif",
    "tiff",
    "avif",
    "heic",
  ],
  video: ["mp4", "mkv", "webm", "mov", "avi", "m4v"],
  audio: ["mp3", "wav", "flac", "ogg", "m4a", "aac", "opus"],
  pdf: ["pdf"],
};
const fileType = (name: string) => {
  const e = ext(name).slice(1);
  for (const [type, exts] of Object.entries(TYPES)) {
    if (exts.includes(e)) return type;
  }
  return "text";
};

const when = (iso: string) =>
  new Date(iso).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  });

const isSelected = (e: RemoteFsEntry) =>
  selected.value.some((s) => s.path === e.path);

// ───── loading ─────

const loadTarget = async () => {
  if (target.value?.id === targetId.value) return;
  const all = await remotesApi.list();
  target.value = all.find((x) => x.id === targetId.value) ?? null;
  if (!target.value) throw new Error(t("remoteFs.serverNotFound"));
  if (!target.value.pinned) throw new Error(t("remotes.noPinnedTargets"));
};

const load = async () => {
  loading.value = items.value.length === 0;
  error.value = "";
  try {
    await loadTarget();
    const res = await remotefs.list(targetId.value, currentPath.value);
    if (!res.entry.isDir) {
      // A file path: show its folder and open the file in the editor.
      const dir = currentPath.value.replace(/\/[^/]+$/, "") || "/";
      router.replace(linkTo(dir));
      editing.value = currentPath.value;
      return;
    }
    items.value = res.items;
    truncated.value = res.truncated;
    selected.value = selected.value.filter((s) =>
      res.items.some((i) => i.path === s.path)
    );
  } catch (e) {
    error.value = errorMessage(e);
    items.value = [];
  } finally {
    loading.value = false;
  }
};

watch(
  [targetId, currentPath],
  () => {
    selected.value = [];
    items.value = [];
    load();
  },
  { immediate: true }
);

// ───── selection & open ─────

const onClick = (e: RemoteFsEntry, ev: MouseEvent) => {
  if (e.isDir && !ev.ctrlKey && !ev.metaKey && !ev.shiftKey) {
    router.push(linkTo(e.path));
    return;
  }
  if (ev.ctrlKey || ev.metaKey) {
    selected.value = isSelected(e)
      ? selected.value.filter((s) => s.path !== e.path)
      : [...selected.value, e];
  } else {
    selected.value = isSelected(e) && selected.value.length === 1 ? [] : [e];
  }
};

const onOpen = (e: RemoteFsEntry) => {
  if (e.isDir) router.push(linkTo(e.path));
  else if (e.export)
    downloadEntry(e); // native Google doc: read-only, export
  else if (!e.symlink) editing.value = e.path;
};

// ───── dialogs ─────

const dialogTitle = computed(() => {
  switch (dialog.value) {
    case "mkdir":
      return t("sidebar.newFolder");
    case "file":
      return t("sidebar.newFile");
    case "rename":
      return t("buttons.rename");
  }
  return "";
});

const openDialog = async (d: Dialog) => {
  dialog.value = d;
  dialogError.value = "";
  dialogName.value = d === "rename" ? (selected.value[0]?.name ?? "") : "";
  await nextTick();
  nameInput.value?.focus();
  nameInput.value?.select();
};

const submitDialog = async () => {
  const name = dialogName.value;
  if (!name || name.includes("/") || name === "." || name === "..") {
    dialogError.value = t("remoteFs.badName");
    return;
  }
  busy.value = true;
  dialogError.value = "";
  try {
    if (dialog.value === "mkdir") {
      await remotefs.mkdir(targetId.value, join(currentPath.value, name));
    } else if (dialog.value === "file") {
      const path = join(currentPath.value, name);
      await remotefs.createFile(targetId.value, path);
      editing.value = path;
    } else if (dialog.value === "rename") {
      const from = selected.value[0];
      const to = join(currentPath.value, name);
      if (to !== from.path)
        await remotefs.rename(targetId.value, from.path, to);
      selected.value = [];
    }
    dialog.value = null;
    await load();
  } catch (e) {
    dialogError.value = errorMessage(e);
  } finally {
    busy.value = false;
  }
};

const doDelete = async () => {
  busy.value = true;
  let removed = 0;
  try {
    for (const e of selected.value) {
      const res = await remotefs.remove(targetId.value, e.path);
      removed += res.deleted;
    }
    $showSuccess(t("remoteFs.deleted", { n: removed }));
    selected.value = [];
    dialog.value = null;
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    busy.value = false;
    await load();
  }
};

// ───── upload / download ─────

const pickUpload = () => uploadInput.value?.click();

const onUploadPicked = async (ev: Event) => {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files ?? []);
  input.value = "";
  if (!files.length) return;
  const existing = new Set(items.value.map((i) => i.name));
  const clashes = files.filter((f) => existing.has(f.name));
  const overwrite =
    clashes.length > 0 &&
    window.confirm(t("remoteFs.overwriteConfirm", { n: clashes.length }));
  uploads.value = files.map((f) => ({
    name: f.name,
    progress: 0,
    done: false,
    error: "",
  }));
  for (const [i, f] of files.entries()) {
    const row = uploads.value[i];
    if (existing.has(f.name) && !overwrite) {
      row.error = t("remoteFs.skippedExists");
      continue;
    }
    try {
      await remotefs.upload(
        targetId.value,
        currentPath.value,
        f,
        overwrite,
        (p) => (row.progress = p)
      );
      row.progress = 1;
      row.done = true;
    } catch (e) {
      row.error = errorMessage(e);
    }
  }
  await load();
  setTimeout(() => {
    if (uploads.value.every((u) => u.done || u.error)) uploads.value = [];
  }, 4000);
};

const download = () => {
  const f = selectedFiles.value[0];
  if (f) downloadEntry(f);
};

const downloadEntry = (f: RemoteFsEntry) => {
  const a = document.createElement("a");
  a.href = remotefs.downloadURL(targetId.value, f.path);
  a.download = f.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
};
</script>
