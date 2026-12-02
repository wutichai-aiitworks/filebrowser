<template>
  <div v-show="active" @click="closeHovers" class="overlay"></div>
  <nav :class="{ active }">
    <template v-if="isLoggedIn">
      <button @click="toAccountSettings" class="action account">
        <i class="material-icons">person</i>
        <span>{{ user.username }}</span>
      </button>
      <button
        class="action"
        :class="{ active: $route.path.startsWith('/files') }"
        @click="toRoot"
        :aria-label="$t('sidebar.myFiles')"
        :title="$t('sidebar.myFiles')"
      >
        <i class="material-icons">folder</i>
        <span>{{ $t("sidebar.myFiles") }}</span>
      </button>

      <div v-if="user.perm.create">
        <button
          @click="showHover('newDir')"
          class="action"
          :aria-label="$t('sidebar.newFolder')"
          :title="$t('sidebar.newFolder')"
        >
          <i class="material-icons">create_new_folder</i>
          <span>{{ $t("sidebar.newFolder") }}</span>
        </button>

        <button
          @click="showHover('newFile')"
          class="action"
          :aria-label="$t('sidebar.newFile')"
          :title="$t('sidebar.newFile')"
        >
          <i class="material-icons">note_add</i>
          <span>{{ $t("sidebar.newFile") }}</span>
        </button>
      </div>

      <div
        v-if="user.perm.admin && remoteServers.length"
        class="sidebar-remotes"
      >
        <span class="sidebar-group-label">{{ $t("remotes.title") }}</span>
        <router-link
          v-for="srv in remoteServers"
          :key="srv.id"
          class="action"
          :class="{ active: isActiveRemote(srv.id) }"
          :to="{
            name: 'RemoteExplorer',
            params: { id: String(srv.id), path: [] },
          }"
          :title="targetAddress(srv, false)"
          @click="closeHovers()"
        >
          <i class="material-icons">{{ targetIcon(srv) }}</i>
          <span>{{ srv.name }}</span>
        </router-link>
      </div>

      <div
        v-if="user.perm.admin && repositories.length"
        class="sidebar-remotes"
      >
        <span class="sidebar-group-label">{{ $t("scm.repositories") }}</span>
        <router-link
          v-for="repo in repositories"
          :key="repo.id"
          class="action"
          :class="{ active: isActiveRepo(repo.id) }"
          :to="`/scm/${repo.id}`"
          :title="repo.scopePath || repo.path"
          @click="closeHovers()"
        >
          <i class="material-icons">account_tree</i>
          <span>{{ repo.name }}</span>
        </router-link>
      </div>

      <div v-if="user.perm.admin">
        <button
          class="action"
          :class="{ active: $route.path.startsWith('/settings') }"
          @click="toGlobalSettings"
          :aria-label="$t('sidebar.settings')"
          :title="$t('sidebar.settings')"
        >
          <i class="material-icons">settings_applications</i>
          <span>{{ $t("sidebar.settings") }}</span>
        </button>
      </div>
      <button
        v-if="canLogout"
        @click="logout"
        class="action"
        id="logout"
        :aria-label="$t('sidebar.logout')"
        :title="$t('sidebar.logout')"
      >
        <i class="material-icons">exit_to_app</i>
        <span>{{ $t("sidebar.logout") }}</span>
      </button>
    </template>
    <template v-else>
      <router-link
        v-if="!hideLoginButton"
        class="action"
        to="/login"
        :aria-label="$t('sidebar.login')"
        :title="$t('sidebar.login')"
      >
        <i class="material-icons">exit_to_app</i>
        <span>{{ $t("sidebar.login") }}</span>
      </router-link>

      <router-link
        v-if="signup"
        class="action"
        to="/login"
        :aria-label="$t('sidebar.signup')"
        :title="$t('sidebar.signup')"
      >
        <i class="material-icons">person_add</i>
        <span>{{ $t("sidebar.signup") }}</span>
      </router-link>
    </template>

    <button
      class="action"
      id="help"
      @click="help"
      :aria-label="$t('sidebar.help')"
      :title="$t('sidebar.help')"
    >
      <i class="material-icons">help_outline</i>
      <span>{{ $t("sidebar.help") }}</span>
    </button>

    <!-- Pinned to the bottom of the sidebar: storage, then version -->
    <div class="sidebar-footer">
      <div class="sidebar-usage" v-if="isFiles && !disableUsedPercentage">
        <progress-bar :val="usage.usedPercentage" size="small"></progress-bar>
        <span>{{
          $t("sidebar.diskUsed", { used: usage.used, total: usage.total })
        }}</span>
      </div>
      <p class="sidebar-version" :title="version">{{ version }}</p>
    </div>
  </nav>
</template>

<script>
import { reactive } from "vue";
import { mapActions, mapState } from "pinia";
import { useAuthStore } from "@/stores/auth";
import { useFileStore } from "@/stores/file";
import { useLayoutStore } from "@/stores/layout";

import * as auth from "@/utils/auth";
import {
  version,
  signup,
  hideLoginButton,
  disableUsedPercentage,
  noAuth,
  logoutPage,
  loginPage,
} from "@/utils/constants";
import { files as api, remotes as remotesApi, scm as scmApi } from "@/api";
import { targetAddress, targetIcon, useRemotesStatus } from "@/utils/remotes";
import { useScmStatus } from "@/utils/scm";
import ProgressBar from "@/components/ProgressBar.vue";
import prettyBytes from "pretty-bytes";

const USAGE_DEFAULT = { used: "0 B", total: "0 B", usedPercentage: 0 };

export default {
  name: "sidebar",
  setup() {
    const usage = reactive(USAGE_DEFAULT);
    const { load: loadRemotesStatus } = useRemotesStatus();
    const { load: loadScmStatus } = useScmStatus();
    return {
      usage,
      usageAbortController: new AbortController(),
      loadRemotesStatus,
      loadScmStatus,
    };
  },
  data() {
    return { remoteServers: [], repositories: [] };
  },
  components: {
    ProgressBar,
  },
  inject: ["$showError"],
  computed: {
    ...mapState(useAuthStore, ["user", "isLoggedIn"]),
    ...mapState(useFileStore, ["isFiles", "reload"]),
    ...mapState(useLayoutStore, ["currentPromptName"]),
    active() {
      return this.currentPromptName === "sidebar";
    },
    signup: () => signup,
    hideLoginButton: () => hideLoginButton,
    version: () => version,
    disableUsedPercentage: () => disableUsedPercentage,
    canLogout: () => !noAuth && (loginPage || logoutPage !== "/login"),
  },
  methods: {
    targetAddress,
    targetIcon,
    /** Pinned remote servers, for admins when the feature is enabled. */
    async fetchRemoteServers() {
      if (!this.user?.perm?.admin) return;
      try {
        const status = await this.loadRemotesStatus();
        if (!status?.enabled) return;
        const all = await remotesApi.list();
        this.remoteServers = all.filter((s) => s.pinned);
      } catch {
        this.remoteServers = [];
      }
    },
    /** Registered source-control repositories, for admins. */
    async fetchRepositories() {
      if (!this.user?.perm?.admin) return;
      try {
        const status = await this.loadScmStatus();
        if (!status?.enabled) return;
        this.repositories = await scmApi.repos();
      } catch {
        this.repositories = [];
      }
    },
    isActiveRepo(id) {
      return (
        this.$route.name === "SourceControl" &&
        String(this.$route.params.id) === String(id)
      );
    },
    isActiveRemote(id) {
      return (
        this.$route.name === "RemoteExplorer" &&
        String(this.$route.params.id) === String(id)
      );
    },
    ...mapActions(useLayoutStore, ["closeHovers", "showHover"]),
    abortOngoingFetchUsage() {
      this.usageAbortController.abort();
    },
    async fetchUsage() {
      const path = this.$route.path.endsWith("/")
        ? this.$route.path
        : this.$route.path + "/";
      let usageStats = USAGE_DEFAULT;
      if (this.disableUsedPercentage) {
        return Object.assign(this.usage, usageStats);
      }
      try {
        this.abortOngoingFetchUsage();
        this.usageAbortController = new AbortController();
        const usage = await api.usage(path, this.usageAbortController.signal);
        usageStats = {
          used: prettyBytes(usage.used, { binary: true }),
          total: prettyBytes(usage.total, { binary: true }),
          usedPercentage: Math.round((usage.used / usage.total) * 100),
        };
      } catch {
        // Aborted or unavailable: show the defaults rather than an error.
      }
      return Object.assign(this.usage, usageStats);
    },
    toRoot() {
      this.$router.push({ path: "/files" });
      this.closeHovers();
    },
    toAccountSettings() {
      this.$router.push({ path: "/settings/profile" });
      this.closeHovers();
    },
    toGlobalSettings() {
      this.$router.push({ path: "/settings/global" });
      this.closeHovers();
    },
    help() {
      this.showHover("help");
    },
    logout: auth.logout,
  },
  watch: {
    $route: {
      handler(to) {
        if (to.path.includes("/files")) {
          this.fetchUsage();
        }
      },
      immediate: true,
    },
  },
  mounted() {
    this.fetchRemoteServers();
    this.fetchRepositories();
  },
  unmounted() {
    this.abortOngoingFetchUsage();
  },
};
</script>
