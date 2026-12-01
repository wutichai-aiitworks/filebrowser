<template>
  <div id="editor-container" class="remote-editor">
    <header-bar>
      <action icon="close" :label="t('buttons.close')" @action="close" />
      <div class="header-title">
        {{ name }}
        <span
          v-if="dirty"
          class="remote-editor__dirty"
          :title="t('remoteFs.unsaved')"
          >●</span
        >
      </div>
      <action
        icon="add"
        :label="t('buttons.increaseFontSize')"
        @action="setFont(fontSize + 1)"
      />
      <span class="editor-font-size">{{ fontSize }}px</span>
      <action
        icon="remove"
        :label="t('buttons.decreaseFontSize')"
        @action="setFont(fontSize - 1)"
      />
      <action
        id="save-button"
        icon="save"
        :label="t('buttons.save')"
        @action="save(false)"
      />
    </header-bar>

    <div class="editor-header remote-editor__bar">
      <span class="remote-editor__where">
        <i class="material-icons">dns</i>{{ serverName }}
        <span class="muted">{{ path }}</span>
      </span>
      <span v-if="saving" class="muted small">{{ t("remoteFs.saving") }}</span>
      <span v-else-if="savedAt" class="muted small">{{
        t("remoteFs.savedAt", { time: savedAt })
      }}</span>
    </div>

    <div v-if="conflict" class="remote-editor__conflict" role="alert">
      <i class="material-icons">sync_problem</i>
      <span>{{ t("remoteFs.conflict") }}</span>
      <button class="button button--flat" type="button" @click="reload">
        {{ t("remoteFs.reload") }}
      </button>
      <button class="button button--red" type="button" @click="save(true)">
        {{ t("remoteFs.overwrite") }}
      </button>
    </div>

    <div v-if="loadError" class="message">
      <i class="material-icons">error_outline</i>
      <span>{{ loadError }}</span>
    </div>
    <div v-show="!loadError" ref="host" class="remote-editor__ace"></div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { remotefs } from "@/api";
import { errorMessage } from "@/api/remotes";
import { StatusError } from "@/api/utils";
import Action from "@/components/header/Action.vue";
import HeaderBar from "@/components/header/HeaderBar.vue";
import { useAuthStore } from "@/stores/auth";
import ace, { bundledEditorOptions, modelist, type Ace } from "@/utils/ace";
import { getEditorTheme } from "@/utils/theme";

const props = defineProps<{
  targetId: number;
  serverName: string;
  path: string;
}>();
const emit = defineEmits<{ (e: "close"): void; (e: "saved"): void }>();

const { t } = useI18n();
const authStore = useAuthStore();
const $showError = inject<IToastError>("$showError")!;
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;

const host = ref<HTMLElement | null>(null);
const editor = ref<Ace.Editor | null>(null);
const etag = ref("");
const dirty = ref(false);
const saving = ref(false);
const savedAt = ref("");
const conflict = ref(false);
const loadError = ref("");
const fontSize = ref(parseInt(localStorage.getItem("editorFontSize") || "14"));

const name = computed(() => props.path.split("/").pop() || props.path);

const setFont = (n: number) => {
  if (n < 8 || n > 40) return;
  fontSize.value = n;
  editor.value?.setFontSize(n);
  try {
    localStorage.setItem("editorFontSize", String(n));
  } catch {
    /* storage unavailable */
  }
};

const load = async () => {
  loadError.value = "";
  try {
    const res = await remotefs.read(props.targetId, props.path);
    etag.value = res.entry.etag;
    if (!editor.value && host.value) {
      editor.value = ace.edit(host.value, {
        value: res.content,
        showPrintMargin: false,
        theme: getEditorTheme(authStore.user?.aceEditorTheme ?? ""),
        mode: modelist.getModeForPath(name.value).mode,
        wrap: true,
        enableBasicAutocompletion: true,
        enableLiveAutocompletion: true,
        ...bundledEditorOptions,
      });
      editor.value.setFontSize(fontSize.value);
      editor.value.on("change", () => (dirty.value = true));
      editor.value.focus();
    } else {
      editor.value?.setValue(res.content, -1);
    }
    dirty.value = false;
    conflict.value = false;
  } catch (e) {
    loadError.value = errorMessage(e);
  }
};

const save = async (force: boolean) => {
  if (!editor.value || saving.value) return;
  saving.value = true;
  try {
    const entry = await remotefs.write(
      props.targetId,
      props.path,
      editor.value.getValue(),
      etag.value,
      force
    );
    etag.value = entry.etag;
    dirty.value = false;
    conflict.value = false;
    savedAt.value = new Date().toLocaleTimeString();
    $showSuccess(t("remoteFs.saved", { name: name.value }));
    emit("saved");
  } catch (e) {
    if (e instanceof StatusError && e.status === 412) {
      conflict.value = true;
    } else {
      $showError(new Error(errorMessage(e)));
    }
  } finally {
    saving.value = false;
  }
};

const reload = async () => {
  if (dirty.value && !window.confirm(t("remoteFs.discardChanges"))) return;
  await load();
};

const close = () => {
  if (dirty.value && !window.confirm(t("remoteFs.discardChanges"))) return;
  emit("close");
};

const onKey = (e: KeyboardEvent) => {
  if ((e.ctrlKey || e.metaKey) && e.key === "s") {
    e.preventDefault();
    save(false);
  } else if (e.key === "Escape") {
    close();
  }
};

const onUnload = (e: BeforeUnloadEvent) => {
  if (dirty.value) {
    e.preventDefault();
    e.returnValue = "";
  }
};

onMounted(() => {
  window.addEventListener("keydown", onKey);
  window.addEventListener("beforeunload", onUnload);
  load();
});

onBeforeUnmount(() => {
  window.removeEventListener("keydown", onKey);
  window.removeEventListener("beforeunload", onUnload);
  editor.value?.destroy();
});
</script>
