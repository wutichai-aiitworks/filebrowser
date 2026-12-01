<template>
  <div id="editor-container" class="sheet-editor">
    <header-bar>
      <action icon="close" :label="t('buttons.close')" @action="close()" />
      <!-- <title> is a raw-text element: plain text only, no markup inside. -->
      <title>{{ (fileStore.req?.name ?? "") + (dirty ? " ●" : "") }}</title>
      <span class="sheet-chip">{{ format.toUpperCase() }}</span>
      <span v-if="readOnly" class="sheet-chip">{{ t("sheets.readOnly") }}</span>

      <template v-if="!readOnly && ready">
        <action
          icon="file_copy"
          :label="t('sheets.saveAsCopy')"
          @action="saveAsCopy()"
        />
        <action
          v-if="format !== 'fbsheet'"
          icon="inventory_2"
          :label="t('sheets.saveAsNative')"
          @action="saveAs('fbsheet')"
        />
        <action
          id="save-button"
          icon="save"
          :label="t('buttons.save')"
          @action="save()"
        />
      </template>
    </header-bar>

    <Breadcrumbs base="/files" noLink />

    <div v-if="conflict" class="sheet-banner sheet-banner--error" role="alert">
      <i class="material-icons">sync_problem</i>
      <span>{{ t("sheets.conflict") }}</span>
      <button class="button button--flat" @click="reload()">
        {{ t("sheets.reload") }}
      </button>
      <button class="button button--flat" @click="saveAsCopy()">
        {{ t("sheets.saveAsCopy") }}
      </button>
      <button
        class="button button--flat button--red"
        @click="save({ overwrite: true })"
      >
        {{ t("sheets.overwrite") }}
      </button>
    </div>

    <div
      v-else-if="lossList.length && !readOnly"
      class="sheet-banner"
      :class="confirmLoss ? 'sheet-banner--error' : 'sheet-banner--warn'"
      role="status"
    >
      <i class="material-icons">warning_amber</i>
      <span>
        {{ t("sheets.lossy", { format: format.toUpperCase() }) }}
        <strong>{{ lossList.join(", ") }}</strong
        >.
      </span>
      <button class="button button--flat" @click="saveAsCopy()">
        {{ t("sheets.saveAsCopy") }}
      </button>
      <button
        v-if="format !== 'fbsheet'"
        class="button button--flat"
        @click="saveAs('fbsheet')"
      >
        {{ t("sheets.saveAsNative") }}
      </button>
      <button
        v-if="confirmLoss"
        class="button button--flat button--red"
        @click="save({ acceptLoss: true })"
      >
        {{ t("sheets.overwriteAnyway") }}
      </button>
    </div>

    <!-- The host always occupies the full stage (overlays sit on top), so
         Univer measures a real size when it mounts. -->
    <div
      class="sheet-stage"
      @dragenter="onDragEnter"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop"
    >
      <div
        ref="host"
        class="sheet-host"
        :class="{ 'sheet-host--hidden': !ready }"
      ></div>
      <div v-if="loadError" class="sheet-overlay sheet-message">
        <i class="material-icons">error_outline</i>
        <p>{{ loadError }}</p>
        <button class="button button--flat" @click="openAsText()">
          {{ t("sheets.openAsText") }}
        </button>
      </div>
      <div v-if="dragging" class="sheet-drop-hint" aria-live="polite">
        <i class="material-icons">{{
          dragHasFiles ? "post_add" : "playlist_add"
        }}</i>
        <span>{{
          dragHasFiles
            ? dragAlt
              ? t("sheets.drop.filesAtCell")
              : t("sheets.drop.filesAsSheets")
            : t("sheets.drop.textAtCell")
        }}</span>
        <small v-if="dragHasFiles && !dragAlt">{{
          t("sheets.drop.altHint")
        }}</small>
      </div>
      <div v-if="importing" class="sheet-overlay loading">
        <div class="spinner">
          <div class="bounce1"></div>
          <div class="bounce2"></div>
          <div class="bounce3"></div>
        </div>
      </div>
      <div
        v-else-if="!ready && !loadError"
        class="sheet-overlay loading delayed"
      >
        <div class="spinner">
          <div class="bounce1"></div>
          <div class="bounce2"></div>
          <div class="bounce3"></div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  computed,
  inject,
  onBeforeUnmount,
  onMounted,
  ref,
  shallowRef,
  watch,
} from "vue";
import { useI18n } from "vue-i18n";
import {
  onBeforeRouteLeave,
  onBeforeRouteUpdate,
  useRoute,
  useRouter,
  type NavigationGuardNext,
} from "vue-router";

import { files as api } from "@/api";
import { StatusError } from "@/api/utils";
import Breadcrumbs from "@/components/Breadcrumbs.vue";
import Action from "@/components/header/Action.vue";
import HeaderBar from "@/components/header/HeaderBar.vue";
import { useAuthStore } from "@/stores/auth";
import { useFileStore } from "@/stores/file";
import { useLayoutStore } from "@/stores/layout";
import buttons from "@/utils/buttons";
import { sheetsMaxBytes } from "@/utils/constants";
import url from "@/utils/url";

import {
  classifyFiles,
  detachSheet,
  gridToCells,
  isAcceptableDrag,
  parseDroppedText,
  parseHtmlTable,
  planDrop,
  sheetToCells,
  uniqueSheetName,
} from "@/sheets/drop";
import type { FidelityIssue } from "@/sheets/fidelity";
import { MIME, loadWorkbook, saveIssues, saveWorkbook } from "@/sheets/io";
import type { CsvMeta } from "@/sheets/io/csv";
import { sheetFormatOf, type SheetFormat } from "@/sheets/model";
import {
  activeCell,
  activeSheetId,
  createSheets,
  insertCells,
  insertSheets,
  onContentChange,
  trackDragCell,
  type PointerCell,
  snapshot,
  warmUpFontAliases,
  type SheetsInstance,
} from "@/sheets/univer";

const $showError = inject<IToastError>("$showError")!;
const $showSuccess = inject<IToastSuccess>("$showSuccess")!;

const { t } = useI18n();
const route = useRoute();
const router = useRouter();
const fileStore = useFileStore();
const authStore = useAuthStore();
const layoutStore = useLayoutStore();

const host = ref<HTMLElement | null>(null);
const instance = shallowRef<SheetsInstance | null>(null);
const format = ref<SheetFormat>(
  sheetFormatOf(fileStore.req?.name ?? "") ?? "xlsx"
);
const readOnly = computed(() => !authStore.user?.perm.modify);

const ready = ref(false);
const loadError = ref<string | null>(null);
const dirty = ref(false);
const saving = ref(false);
const conflict = ref(false);
const confirmLoss = ref(false);
/** Features in the source file that overwriting it would destroy. */
const sourceIssues = ref<Set<FidelityIssue>>(new Set());
/** Additional losses caused by the current content (e.g. formulas → CSV). */
const editIssues = ref<Set<FidelityIssue>>(new Set());

let etag: string | null = null;
let csvMeta: CsvMeta | undefined;
let stopChangeWatch: (() => void) | null = null;
let loadController = new AbortController();

const lossList = computed(() =>
  [...new Set([...sourceIssues.value, ...editIssues.value])].map((i) =>
    t(`sheets.issue.${i}`)
  )
);

// ── Lifecycle ──────────────────────────────────────────────────────────────
onMounted(() => {
  window.addEventListener("keydown", onKey, { capture: true });
  window.addEventListener("beforeunload", onBeforeUnload);
  load();
});

onBeforeUnmount(() => {
  window.removeEventListener("keydown", onKey, { capture: true });
  window.removeEventListener("beforeunload", onBeforeUnload);
  loadController.abort();
  teardown();
});

// Files.vue reuses this component instance when navigating sheet → sheet
// (e.g. after "Save as"), so reload whenever a different file is loaded.
watch(
  () => fileStore.req?.path,
  (path, previous) => {
    if (!path || path === previous || fileStore.req?.isDir) return;
    const next = sheetFormatOf(fileStore.req?.name ?? "");
    if (!next) return;
    format.value = next;
    load();
  }
);

function teardown() {
  stopChangeWatch?.();
  stopChangeWatch = null;
  stopDragTrack?.();
  stopDragTrack = null;
  instance.value?.dispose();
  instance.value = null;
}

async function load() {
  teardown();
  ready.value = false;
  loadError.value = null;
  conflict.value = false;
  confirmLoss.value = false;
  dirty.value = false;
  loadController.abort();
  loadController = new AbortController();

  try {
    const { buffer, etag: tag } = await api.fetchRaw(
      route.path,
      loadController.signal
    );
    etag = tag;
    const name = fileStore.req?.name ?? "Workbook";
    const loaded = await loadWorkbook(format.value, buffer, name);
    csvMeta = loaded.csv;
    sourceIssues.value = loaded.issues;
    editIssues.value = new Set();

    await warmUpFontAliases();
    if (!host.value) return; // unmounted while loading
    instance.value = createSheets({
      container: host.value,
      workbook: loaded.workbook,
      readOnly: readOnly.value,
      dark: document.documentElement.className === "dark",
    });
    stopChangeWatch = onContentChange(instance.value.univerAPI, () => {
      dirty.value = true;
    });
    stopDragTrack = trackDragCell(instance.value.univerAPI, (cell) => {
      pointerCell = cell;
    });
    ready.value = true;
  } catch (e) {
    if (e instanceof StatusError && e.is_canceled) return;
    loadError.value = t("sheets.loadFailed", {
      error: e instanceof Error ? e.message : String(e),
    });
  }
}

// ── Drag & drop ────────────────────────────────────────────────────────────
// Files from the desktop/other apps become new sheets (Alt/⌥: a single CSV/TSV
// is inserted at the drop cell instead); dragged text or HTML tables are
// inserted at the cell under the pointer. Nothing is uploaded: dropped files
// are parsed in the browser and only reach the server when the user saves.
const dragging = ref(false);
const dragHasFiles = ref(false);
const dragAlt = ref(false);
const importing = ref(false);
let dragDepth = 0;
let pointerCell: PointerCell | null = null;
let stopDragTrack: (() => void) | null = null;

const canDrop = () => ready.value && !readOnly.value && !importing.value;

function onDragEnter(e: DragEvent) {
  if (!canDrop() || !isAcceptableDrag(e.dataTransfer)) return;
  e.preventDefault();
  if (dragDepth++ === 0) pointerCell = null;
  dragging.value = true;
  dragHasFiles.value = Array.from(e.dataTransfer?.types ?? []).includes(
    "Files"
  );
}

function onDragOver(e: DragEvent) {
  if (!canDrop() || !isAcceptableDrag(e.dataTransfer)) return;
  e.preventDefault(); // allow the drop
  if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
  dragAlt.value = e.altKey;
}

function onDragLeave() {
  if (dragDepth > 0 && --dragDepth === 0) dragging.value = false;
}

/** Drop target: the cell under the pointer if Univer just reported one. */
function dropTarget() {
  const fresh = pointerCell && Date.now() - pointerCell.at < 1500;
  return fresh ? pointerCell! : activeCell(instance.value!.univerAPI);
}

async function onDrop(e: DragEvent) {
  dragDepth = 0;
  dragging.value = false;
  if (!canDrop()) return;
  const plan = planDrop(e.dataTransfer);
  if (plan.kind === "none") return;
  e.preventDefault();
  e.stopPropagation();

  const api = instance.value!.univerAPI;
  try {
    if (plan.kind === "files") {
      await dropFiles(plan.files, e.altKey);
      return;
    }
    const grid =
      plan.kind === "html"
        ? (parseHtmlTable(plan.html) ?? parseDroppedText(plan.text))
        : parseDroppedText(plan.text);
    const target = dropTarget();
    if (!target) return;
    const { rows, cols } = insertCells(api, target, gridToCells(grid));
    if (rows * cols > 1) {
      $showSuccess(t("sheets.drop.insertedCells", { rows, cols }));
    }
  } catch (err) {
    $showError(err as Error);
  }
}

async function dropFiles(files: File[], alt: boolean) {
  const { sheets, unsupported, tooLarge } = classifyFiles(
    files,
    sheetsMaxBytes
  );
  if (unsupported.length) {
    $showError(
      new Error(
        t("sheets.drop.unsupported", {
          names: unsupported.map((f) => f.name).join(", "),
        })
      ),
      false
    );
  }
  if (tooLarge.length) {
    $showError(
      new Error(
        t("sheets.drop.tooLarge", {
          names: tooLarge.map((f) => f.name).join(", "),
        })
      ),
      false
    );
  }
  if (!sheets.length) return;

  importing.value = true;
  try {
    const api = instance.value!.univerAPI;
    const single = sheets.length === 1 ? sheets[0] : null;
    // Alt/⌥ + one delimited file: insert its values at the drop cell.
    if (alt && single && (single.format === "csv" || single.format === "tsv")) {
      const loaded = await loadWorkbook(
        single.format,
        await single.file.arrayBuffer(),
        single.file.name
      );
      const target = dropTarget();
      if (!target) return;
      const { rows, cols } = insertCells(
        api,
        target,
        sheetToCells(loaded.workbook)
      );
      $showSuccess(t("sheets.drop.insertedCells", { rows, cols }));
      return;
    }

    const added: string[] = [];
    const dropped = new Set<string>();
    for (const { file, format } of sheets) {
      const loaded = await loadWorkbook(
        format,
        await file.arrayBuffer(),
        file.name
      );
      loaded.issues.forEach((i) => dropped.add(t(`sheets.issue.${i}`)));
      const base = file.name.replace(/\.[^.]+$/, "");
      const many = loaded.workbook.sheetOrder.length > 1;
      const sheetsToAdd = loaded.workbook.sheetOrder.map((id) => {
        const src = loaded.workbook.sheets[id];
        // CSV/TSV sheets are named after the file; workbook sheets keep
        // their name (prefixed with the file when it holds several).
        const name =
          format === "csv" || format === "tsv" || !src?.name
            ? base
            : many
              ? `${base} - ${src.name}`
              : src.name;
        return { name, data: detachSheet(loaded.workbook, id) };
      });
      added.push(...insertSheets(api, sheetsToAdd, uniqueSheetName));
    }
    $showSuccess(t("sheets.drop.addedSheets", { names: added.join(", ") }));
    if (dropped.size) {
      $showError(
        new Error(
          t("sheets.drop.notImported", { features: [...dropped].join(", ") })
        ),
        false
      );
    }
  } catch (err) {
    $showError(err as Error);
  } finally {
    importing.value = false;
  }
}

// ── Save ───────────────────────────────────────────────────────────────────
async function serialise(target: SheetFormat): Promise<Blob> {
  const inst = instance.value!;
  const { workbook, resolveFormula } = snapshot(inst.univerAPI);
  const bytes = await saveWorkbook(target, workbook, {
    csv: target === format.value ? csvMeta : undefined,
    resolveFormula,
    sheetId: activeSheetId(inst.univerAPI),
  });
  return new Blob([bytes as BlobPart], { type: MIME[target] });
}

async function save(
  opts: { overwrite?: boolean; acceptLoss?: boolean } = {}
): Promise<boolean> {
  if (!instance.value || saving.value || readOnly.value) return false;

  const { workbook } = snapshot(instance.value.univerAPI);
  editIssues.value = saveIssues(format.value, workbook);
  const lossy = sourceIssues.value.size > 0 || editIssues.value.size > 0;
  if (lossy && !opts.acceptLoss && !opts.overwrite) {
    confirmLoss.value = true;
    return false;
  }

  saving.value = true;
  buttons.loading("save");
  try {
    const blob = await serialise(format.value);
    etag = await api.putIfMatch(route.path, blob, opts.overwrite ? null : etag);
    dirty.value = false;
    conflict.value = false;
    confirmLoss.value = false;
    // The unsupported features are gone from the file now; stop warning.
    sourceIssues.value = new Set();
    buttons.success("save");
    return true;
  } catch (e) {
    buttons.done("save");
    if (e instanceof StatusError && e.status === 412) {
      conflict.value = true;
    } else {
      $showError(e as Error);
    }
    return false;
  } finally {
    saving.value = false;
  }
}

/** "Budget (copy 2).xlsx"-style unique sibling path. */
async function createSibling(
  base: string,
  ext: string,
  blob: Blob
): Promise<string> {
  const dir = url.removeLastDir(route.path) + "/";
  for (let n = 0; n < 50; n++) {
    const suffix = n === 0 ? "" : n === 1 ? " (copy)" : ` (copy ${n})`;
    const path = dir + encodeURIComponent(`${base}${suffix}.${ext}`);
    try {
      await api.createFile(path, blob);
      return path;
    } catch (e) {
      if (e instanceof StatusError && e.status === 409) continue;
      throw e;
    }
  }
  throw new Error(t("sheets.noFreeName"));
}

async function saveAs(target: SheetFormat, forceCopySuffix = false) {
  if (!instance.value) return;
  try {
    const name = fileStore.req?.name ?? "Workbook";
    const base = name.replace(/\.[^.]+$/, "");
    const blob = await serialise(target);
    const path = await createSibling(
      forceCopySuffix ? `${base} (copy)` : base,
      target,
      blob
    );
    $showSuccess(
      t("sheets.savedAs", {
        name: decodeURIComponent(path.split("/").pop() ?? ""),
      })
    );
    dirty.value = false; // the edits now live in the new file
    router.push({ path: path });
  } catch (e) {
    $showError(e as Error);
  }
}

function saveAsCopy() {
  return saveAs(format.value, true);
}

async function reload() {
  await load();
}

function openAsText() {
  if (format.value === "xlsx") {
    // Binary: offer a download instead of a garbage text view.
    window.open(api.getDownloadURL(fileStore.req!, false));
    return;
  }
  router.push({ path: route.path, query: { edit: "true" } });
}

// ── Navigation guards ───────────────────────────────────────────────────────
function guard(next: NavigationGuardNext) {
  if (!dirty.value || readOnly.value) return next();
  layoutStore.showHover({
    prompt: "discardEditorChanges",
    confirm: (event: Event) => {
      event.preventDefault();
      dirty.value = false;
      layoutStore.closeHovers();
      next();
    },
    saveAction: async () => {
      layoutStore.closeHovers();
      if (await save()) next();
      else next(false);
    },
  });
}

onBeforeRouteUpdate((_to, _from, next) => guard(next));
onBeforeRouteLeave((_to, _from, next) => guard(next));

function onBeforeUnload(event: BeforeUnloadEvent) {
  if (dirty.value && !readOnly.value) {
    event.preventDefault();
    event.returnValue = true;
  }
}

function onKey(event: KeyboardEvent) {
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "s") {
    event.preventDefault();
    event.stopPropagation();
    save();
  }
}

function close() {
  router.push({ path: url.removeLastDir(route.path) + "/" });
}
</script>

<style scoped>
.sheet-editor {
  justify-content: flex-start;
}

.sheet-stage {
  flex: 1 1 auto;
  min-height: 0;
  position: relative;
}

.sheet-host,
.sheet-overlay {
  position: absolute;
  inset: 0;
}

.sheet-host--hidden {
  visibility: hidden;
}

.sheet-drop-hint {
  position: absolute;
  inset: 0.5em;
  z-index: 50;
  pointer-events: none; /* let Univer keep hit-testing the cell under the cursor */
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: flex-start;
  gap: 0.25em;
  padding-top: 1.5em;
  border: 2px dashed var(--blue, #2196f3);
  border-radius: 8px;
  background: rgba(33, 150, 243, 0.06);
  color: var(--textPrimary, inherit);
  font-size: 0.9rem;
}

.sheet-drop-hint .material-icons {
  font-size: 2rem;
  color: var(--blue, #2196f3);
}

.sheet-drop-hint small {
  opacity: 0.7;
}

.sheet-overlay {
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--background);
}

.sheet-chip {
  font-size: 0.7rem;
  font-weight: 600;
  letter-spacing: 0.04em;
  padding: 0.15em 0.55em;
  margin: 0 0.25em;
  border-radius: 999px;
  border: 1px solid var(--borderPrimary, currentColor);
  color: var(--textSecondary, inherit);
  white-space: nowrap;
}

.sheet-banner {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5em;
  padding: 0.5em 1em;
  font-size: 0.85rem;
  border-bottom: 1px solid var(--borderPrimary, transparent);
}

.sheet-banner > span {
  flex: 1 1 18em;
}

.sheet-banner--warn {
  background: rgba(255, 179, 0, 0.14);
}

.sheet-banner--error {
  background: rgba(244, 67, 54, 0.14);
}

.sheet-message {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.5em;
  margin: 3em auto;
  max-width: 40em;
  text-align: center;
}

.sheet-message .material-icons {
  font-size: 2.5rem;
  opacity: 0.6;
}
</style>

<style>
/*
 * Office default fonts → locally installed metric-compatible faces (Carlito,
 * Caladea…) or common sans fallbacks. local() only: nothing is downloaded, and
 * the real font wins when it is installed. See warmUpFontAliases().
 */
@font-face {
  font-family: "Calibri";
  src: local("Calibri"), local("Carlito"), local("Arial"), local("Helvetica");
}
@font-face {
  font-family: "Calibri";
  font-weight: bold;
  src:
    local("Calibri Bold"), local("Calibri-Bold"), local("Carlito Bold"),
    local("Arial Bold"), local("Arial-BoldMT"), local("Helvetica Bold");
}
@font-face {
  font-family: "Calibri Light";
  src:
    local("Calibri Light"), local("Carlito"), local("Arial"), local("Helvetica");
}
@font-face {
  font-family: "Cambria";
  src:
    local("Cambria"), local("Caladea"), local("Georgia"),
    local("Times New Roman");
}
@font-face {
  font-family: "Aptos";
  src: local("Aptos"), local("Arial"), local("Helvetica");
}
@font-face {
  font-family: "Consolas";
  src:
    local("Consolas"), local("Menlo"), local("DejaVu Sans Mono"),
    local("Courier New");
}

/*
 * The app styles the bare `header` element globally (css/header.css: fixed,
 * 4em tall, z-index 1000). Univer renders its own <header> elements, which
 * would be pinned over the app bar. :where() keeps this reset at the same
 * specificity as the global rule (it wins by loading later), so Univer's own
 * utility classes still take precedence.
 */
:where(.sheet-host) header {
  position: static;
  top: auto;
  left: auto;
  z-index: auto;
  width: auto;
  height: auto;
  padding: 0;
  display: block;
  align-items: normal;
  background: none;
  border-bottom: 0;
  box-shadow: none;
}

:where(.sheet-host) header > * {
  flex: initial;
}
</style>
