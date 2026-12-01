<template>
  <div class="scm-diff">
    <p v-if="diff.note" class="scm-diff__note">
      <i class="material-icons">info</i>{{ diff.note }}
    </p>
    <p v-else-if="diff.binary" class="scm-diff__note">
      <i class="material-icons">insert_drive_file</i>{{ t("scm.binary") }}
    </p>
    <p v-else-if="!rows.length" class="scm-diff__note">
      <i class="material-icons">check</i>{{ t("scm.noDiff") }}
    </p>
    <div v-else class="scm-diff__scroll">
      <table class="scm-diff__table">
        <tbody>
          <tr
            v-for="(r, i) in visible"
            :key="i"
            :class="`scm-diff__row--${r.kind}`"
          >
            <template v-if="r.kind === 'hunk'">
              <td class="ln" colspan="2"></td>
              <td class="code hunk">{{ r.text }}</td>
            </template>
            <template v-else>
              <td class="ln">{{ r.old ?? "" }}</td>
              <td class="ln">{{ r.new ?? "" }}</td>
              <td class="code">
                <span class="sign">{{ sign(r.kind) }}</span
                >{{ r.text }}
              </td>
            </template>
          </tr>
        </tbody>
      </table>
      <button
        v-if="rows.length > limit"
        class="button button--flat scm-diff__more"
        type="button"
        @click="limit += 4000"
      >
        {{ t("scm.showMoreLines", { n: rows.length - limit }) }}
      </button>
    </div>
    <p v-if="diff.truncated" class="scm-diff__note scm-diff__note--warn">
      <i class="material-icons">content_cut</i>{{ t("scm.truncated") }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";

type Kind = "hunk" | "add" | "del" | "ctx" | "meta";
interface Row {
  kind: Kind;
  text: string;
  old?: number;
  new?: number;
}

const props = defineProps<{ diff: ScmDiff }>();
const { t } = useI18n();
const limit = ref(4000);
watch(
  () => props.diff,
  () => (limit.value = 4000)
);

const hunkRe = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$/;

/** Parses a unified diff (one or more files) into display rows. */
const rows = computed<Row[]>(() => {
  const out: Row[] = [];
  let o = 0;
  let n = 0;
  let inHunk = false;
  for (const line of props.diff.patch.split("\n")) {
    const m = hunkRe.exec(line);
    if (m) {
      o = +m[1];
      n = +m[2];
      inHunk = true;
      out.push({ kind: "hunk", text: line });
      continue;
    }
    if (line.startsWith("diff --git ")) {
      inHunk = false;
      continue;
    }
    if (!inHunk) continue; // index/---/+++/mode headers
    if (line.startsWith("+"))
      out.push({ kind: "add", text: line.slice(1), new: n++ });
    else if (line.startsWith("-"))
      out.push({ kind: "del", text: line.slice(1), old: o++ });
    else if (line.startsWith("\\")) out.push({ kind: "meta", text: line });
    else if (line.startsWith(" "))
      out.push({ kind: "ctx", text: line.slice(1), old: o++, new: n++ });
  }
  return out;
});

const visible = computed(() => rows.value.slice(0, limit.value));
const sign = (k: Kind) => (k === "add" ? "+" : k === "del" ? "−" : " ");
</script>
