<template>
  <div class="remotes connectivity">
    <div v-if="status && !status.enabled" class="card">
      <div class="card-content">
        <p>{{ t("remotes.disabledIntro") }}</p>
        <router-link to="/settings/remotes" class="link">{{
          t("remotes.title")
        }}</router-link>
      </div>
    </div>

    <template v-else-if="status">
      <div class="remotes-head">
        <div>
          <h2>{{ t("connectivity.title") }}</h2>
          <p class="remotes-sub">
            <template v-if="interval > 0">{{
              t("connectivity.subtitle", { s: interval })
            }}</template>
            <template v-else>{{ t("connectivity.manualOnly") }}</template>
            <span v-if="lastRefresh" class="muted">
              ·
              {{ t("connectivity.updated", { when: ago(lastRefresh) }) }}</span
            >
          </p>
        </div>
        <button class="button" :disabled="sweeping" @click="sweep">
          <i class="material-icons" :class="{ spin: sweeping }">sync</i>
          {{
            sweeping ? t("connectivity.checking") : t("connectivity.checkNow")
          }}
        </button>
      </div>

      <!-- Summary -->
      <div class="conn-summary">
        <div v-for="s in summary" :key="s.key" class="conn-stat" :class="s.key">
          <span class="conn-stat__n">{{ s.n }}</span>
          <span class="conn-stat__label">{{ s.label }}</span>
        </div>
      </div>

      <!-- Graph -->
      <div class="card conn-graph-card">
        <div v-if="!targets.length" class="remotes-empty">
          <i class="material-icons">hub</i>
          <h3>{{ t("connectivity.emptyTitle") }}</h3>
          <p>
            <router-link to="/settings/remotes" class="link">{{
              t("remotes.add")
            }}</router-link>
          </p>
        </div>
        <svg
          v-else
          class="conn-graph"
          :viewBox="`0 0 ${W} ${H}`"
          role="img"
          :aria-label="t('connectivity.title')"
        >
          <!-- edges: hub → key profile -->
          <line
            v-for="g in groups.filter((g) => g.profile)"
            :key="'hp' + g.id"
            :x1="CX"
            :y1="CY"
            :x2="g.x"
            :y2="g.y"
            class="edge edge--trunk"
          />
          <!-- edges: profile/hub → server -->
          <g v-for="n in nodes" :key="'e' + n.t.id">
            <line
              :x1="n.fromX"
              :y1="n.fromY"
              :x2="n.x"
              :y2="n.y"
              class="edge"
              :class="[n.state, { active: n.active }]"
            />
            <text
              v-if="n.latency"
              :x="(n.fromX + n.x) / 2"
              :y="(n.fromY + n.y) / 2 - 6"
              class="edge-label"
              text-anchor="middle"
            >
              {{ n.latency }} ms
            </text>
          </g>

          <!-- hub -->
          <g class="node node--hub" :transform="`translate(${CX},${CY})`">
            <circle r="46" />
            <text class="icon" y="2" text-anchor="middle">folder_shared</text>
            <text class="label" y="70" text-anchor="middle">{{ name }}</text>
          </g>

          <!-- key profile nodes -->
          <g
            v-for="g in groups.filter((g) => g.profile)"
            :key="'k' + g.id"
            class="node node--key"
            :class="{ missing: !g.profile!.name }"
            :transform="`translate(${g.x},${g.y})`"
          >
            <rect x="-15" y="-15" width="30" height="30" rx="8" />
            <text class="icon icon--sm" y="1" text-anchor="middle">key</text>
            <text class="label label--sm" y="32" text-anchor="middle">
              {{ truncate(g.profile!.name || t("remotes.keyMissing"), 18) }}
            </text>
          </g>

          <!-- server nodes -->
          <g
            v-for="n in nodes"
            :key="'n' + n.t.id"
            class="node node--server"
            :class="[n.state, { selected: selected === n.t.id }]"
            :transform="`translate(${n.x},${n.y})`"
            tabindex="0"
            role="button"
            :aria-label="`${n.t.name}: ${t('connectivity.state.' + n.state)}`"
            @click="selected = selected === n.t.id ? null : n.t.id"
            @keydown.enter="selected = selected === n.t.id ? null : n.t.id"
          >
            <circle r="24" class="halo" />
            <circle r="20" class="core" />
            <text class="icon icon--sm" y="1" text-anchor="middle">
              {{ targetIcon(n.t) }}
            </text>
            <text
              class="label"
              :y="n.labelBelow ? 42 : -32"
              text-anchor="middle"
            >
              {{ truncate(n.t.name, 22) }}
            </text>
            <text
              class="sublabel"
              :y="n.labelBelow ? 58 : -48"
              text-anchor="middle"
            >
              {{ t("connectivity.state." + n.state) }}
            </text>
          </g>
        </svg>

        <div class="conn-legend">
          <span v-for="s in legend" :key="s" class="conn-legend__item">
            <span class="dot" :class="s"></span
            >{{ t("connectivity.state." + s) }}
          </span>
          <span class="conn-legend__item">
            <span class="dash"></span>{{ t("connectivity.transferring") }}
          </span>
        </div>
      </div>

      <!-- Table -->
      <div v-if="targets.length" class="card remotes-jobs conn-table">
        <div class="card-title">
          <h2>{{ t("connectivity.servers") }}</h2>
        </div>
        <div class="card-content full">
          <table>
            <tr>
              <th>{{ t("remotes.server") }}</th>
              <th>{{ t("connectivity.key") }}</th>
              <th>{{ t("remotes.state") }}</th>
              <th>{{ t("connectivity.latency") }}</th>
              <th>{{ t("connectivity.lastCheck") }}</th>
              <th></th>
            </tr>
            <template v-for="n in nodes" :key="'r' + n.t.id">
              <tr
                :class="{ selected: selected === n.t.id }"
                @click="selected = n.t.id"
              >
                <td>
                  <strong>{{ n.t.name }}</strong>
                  <div class="small muted mono">
                    {{ targetAddress(n.t) }}
                  </div>
                </td>
                <td>
                  <span class="badge">
                    <i class="material-icons">{{
                      n.t.authType === "password" ? "password" : "key"
                    }}</i>
                    {{ keyLabel(n.t) }}
                  </span>
                </td>
                <td>
                  <span class="pill" :class="pillClass(n.state)">{{
                    t("connectivity.state." + n.state)
                  }}</span>
                  <div v-if="n.h?.error" class="small text-danger conn-error">
                    {{ n.h.error }}
                  </div>
                  <div
                    v-else-if="n.h && n.state === 'ok' && !n.h.basePathExists"
                    class="small muted"
                  >
                    {{ t("remotes.baseMissing", { path: n.t.basePath }) }}
                  </div>
                </td>
                <td class="num">
                  {{ n.h?.latencyMs ? n.h.latencyMs + " ms" : "—" }}
                </td>
                <td class="small muted">
                  {{ n.h?.checkedAt ? ago(new Date(n.h.checkedAt)) : "—" }}
                </td>
                <td class="small">
                  <button
                    class="action"
                    :disabled="checking[n.t.id]"
                    :title="t('connectivity.checkOne')"
                    :aria-label="t('connectivity.checkOne')"
                    @click.stop="checkOne(n.t)"
                  >
                    <i
                      class="material-icons"
                      :class="{ spin: checking[n.t.id] }"
                      >network_check</i
                    >
                  </button>
                </td>
              </tr>
              <tr v-if="diags[n.t.id]" class="diag-row">
                <td colspan="6">
                  <diagnostic-steps :steps="diags[n.t.id].steps" />
                </td>
              </tr>
            </template>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import {
  computed,
  inject,
  onBeforeUnmount,
  onMounted,
  reactive,
  ref,
} from "vue";
import { useI18n } from "vue-i18n";
import { remotes as api } from "@/api";
import { errorMessage } from "@/api/remotes";
import { name } from "@/utils/constants";
import { targetAddress, targetIcon, useRemotesStatus } from "@/utils/remotes";
import DiagnosticSteps from "@/components/remotes/DiagnosticSteps.vue";

const { t } = useI18n();
const $showError = inject<IToastError>("$showError")!;

const W = 1000;
const H = 720;
const CX = W / 2;
const CY = H / 2;
const R_KEY = 150;
const R_SRV = 255;

const { status, load: loadStatus } = useRemotesStatus();
const targets = ref<RemoteTarget[]>([]);
const keys = ref<RemoteKeyProfile[]>([]);
const health = ref<Record<number, RemoteHealth>>({});
const activeTargets = ref<Set<number>>(new Set());
const interval = ref(0);
const lastRefresh = ref<Date | null>(null);
const sweeping = ref(false);
const selected = ref<number | null>(null);
const checking = reactive<Record<number, boolean>>({});
const now = ref(Date.now());

const legend: RemoteHealthState[] = [
  "ok",
  "slow",
  "down",
  "auth",
  "hostkey",
  "unverified",
];

// ───── layout ─────

interface Group {
  id: string;
  profile: RemoteKeyProfile | { name: string; id: number } | null;
  members: RemoteTarget[];
  x: number;
  y: number;
}

/** Angle of the i-th of n servers, starting at 12 o'clock. */
const angleOf = (i: number, n: number) =>
  -Math.PI / 2 + (2 * Math.PI * i) / Math.max(n, 1);

const groups = computed<Group[]>(() => {
  const byKey = new Map<string, Group>();
  for (const tg of targets.value) {
    const gid = tg.authType === "profile" ? `k${tg.keyProfileId}` : "direct";
    if (!byKey.has(gid)) {
      const profile =
        tg.authType === "profile"
          ? (keys.value.find((k) => k.id === tg.keyProfileId) ?? {
              name: "",
              id: tg.keyProfileId,
            })
          : null;
      byKey.set(gid, { id: gid, profile, members: [], x: CX, y: CY });
    }
    byKey.get(gid)!.members.push(tg);
  }
  // Keyed groups first (alphabetical), direct servers last.
  const sorted = [...byKey.values()].sort((a, b) => {
    if (!a.profile) return 1;
    if (!b.profile) return -1;
    return a.profile.name.localeCompare(b.profile.name);
  });
  // Each key node sits at the mean angle of the servers that use it.
  const total = targets.value.length;
  let i = 0;
  for (const g of sorted) {
    const start = i;
    i += g.members.length;
    if (!g.profile) continue;
    const mid = (angleOf(start, total) + angleOf(i - 1, total)) / 2;
    g.x = CX + R_KEY * Math.cos(mid);
    g.y = CY + R_KEY * Math.sin(mid);
  }
  return sorted;
});

interface NodeView {
  t: RemoteTarget;
  h?: RemoteHealth;
  state: RemoteHealthState;
  x: number;
  y: number;
  fromX: number;
  fromY: number;
  latency: number;
  labelBelow: boolean;
  active: boolean;
}

const nodes = computed<NodeView[]>(() => {
  const ordered = groups.value.flatMap((g) => g.members.map((m) => ({ g, m })));
  const n = ordered.length;
  const out: NodeView[] = [];

  ordered.forEach(({ g, m }, idx) => {
    const a = angleOf(idx, n);
    const x = CX + R_SRV * Math.cos(a);
    const y = CY + R_SRV * Math.sin(a);
    const h = health.value[m.id];
    const unreachable = h?.state === "down" || h?.state === "blocked";
    const state: RemoteHealthState = !m.pinned
      ? unreachable
        ? h!.state
        : "unverified"
      : (h?.state ?? "pending");
    out.push({
      t: m,
      h,
      state,
      x,
      y,
      fromX: g.profile ? g.x : CX,
      fromY: g.profile ? g.y : CY,
      latency: state === "ok" || state === "slow" ? (h?.latencyMs ?? 0) : 0,
      labelBelow: Math.sin(a) >= -0.2,
      active: activeTargets.value.has(m.id),
    });
  });
  return out;
});

const summary = computed(() => {
  const count = (pred: (s: RemoteHealthState) => boolean) =>
    nodes.value.filter((n) => pred(n.state)).length;
  return [
    { key: "total", n: nodes.value.length, label: t("connectivity.total") },
    {
      key: "ok",
      n: count((s) => s === "ok"),
      label: t("connectivity.state.ok"),
    },
    {
      key: "slow",
      n: count((s) => s === "slow"),
      label: t("connectivity.state.slow"),
    },
    {
      key: "down",
      n: count((s) => ["down", "auth", "hostkey", "blocked"].includes(s)),
      label: t("connectivity.problems"),
    },
    {
      key: "unverified",
      n: count((s) => s === "unverified"),
      label: t("connectivity.state.unverified"),
    },
  ];
});

// ───── data ─────

const loadHealth = async () => {
  const res = await api.health();
  interval.value = res.intervalSeconds;
  health.value = Object.fromEntries(res.items.map((h) => [h.targetId, h]));
  lastRefresh.value = new Date();
};

const loadJobs = async () => {
  try {
    const jobs = await api.jobs();
    activeTargets.value = new Set(
      jobs.filter((j) => j.status === "running").map((j) => j.targetId)
    );
  } catch {
    /* ignore */
  }
};

const loadAll = async () => {
  const [ts, ks] = await Promise.all([api.list(), api.keys()]);
  targets.value = ts;
  keys.value = ks;
  await Promise.all([loadHealth(), loadJobs()]);
};

let timer: number | undefined;
let clock: number | undefined;
const poll = async () => {
  try {
    await Promise.all([loadHealth(), loadJobs()]);
  } catch {
    /* transient */
  }
  timer = window.setTimeout(poll, activeTargets.value.size ? 3000 : 10000);
};

onMounted(async () => {
  try {
    const s = await loadStatus(true);
    if (!s?.enabled) return;
    await loadAll();
    timer = window.setTimeout(poll, 10000);
    clock = window.setInterval(() => (now.value = Date.now()), 15000);
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  }
});

onBeforeUnmount(() => {
  window.clearTimeout(timer);
  window.clearInterval(clock);
});

const sweep = async () => {
  sweeping.value = true;
  try {
    const res = await api.checkAll();
    health.value = Object.fromEntries(res.items.map((h) => [h.targetId, h]));
    lastRefresh.value = new Date();
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    sweeping.value = false;
  }
};

const diags = reactive<Record<number, RemoteDiagnosis>>({});

const checkOne = async (tg: RemoteTarget) => {
  checking[tg.id] = true;
  selected.value = tg.id;
  try {
    const d = await api.diagnose(tg.id);
    diags[tg.id] = d;
    health.value = { ...health.value, [tg.id]: d.health };
  } catch (e) {
    $showError(new Error(errorMessage(e)));
  } finally {
    checking[tg.id] = false;
  }
};

// ───── helpers ─────

const keyLabel = (tg: RemoteTarget) => {
  if (tg.authType === "password") return t("remotes.authPassword");
  if (tg.authType === "key") return t("remotes.embeddedKey");
  return (
    keys.value.find((k) => k.id === tg.keyProfileId)?.name ??
    t("remotes.keyMissing")
  );
};

const pillClass = (s: RemoteHealthState) =>
  s === "ok"
    ? "done"
    : s === "slow" || s === "unverified"
      ? "queued"
      : s === "pending"
        ? ""
        : "failed";

const truncate = (s: string, n: number) =>
  s.length > n ? s.slice(0, n - 1) + "…" : s;

const ago = (d: Date) => {
  const sec = Math.max(0, Math.round((now.value - d.getTime()) / 1000));
  if (sec < 10) return t("connectivity.justNow");
  if (sec < 60) return t("connectivity.secondsAgo", { n: sec });
  const min = Math.round(sec / 60);
  if (min < 60) return t("connectivity.minutesAgo", { n: min });
  return d.toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  });
};
</script>
