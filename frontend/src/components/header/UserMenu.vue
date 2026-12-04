<template>
  <div v-if="authStore.user" ref="root" class="user-menu">
    <button
      type="button"
      class="user-menu__avatar"
      :aria-label="t('sidebar.account')"
      :title="authStore.user.username"
      aria-haspopup="menu"
      :aria-expanded="open"
      @click="open = !open"
    >
      {{ initial }}
    </button>

    <div v-if="open" class="user-menu__popup" role="menu">
      <div class="user-menu__identity">
        <span
          class="user-menu__avatar user-menu__avatar--lg"
          aria-hidden="true"
        >
          {{ initial }}
        </span>
        <span class="user-menu__name">{{ authStore.user.username }}</span>
      </div>
      <button
        type="button"
        role="menuitem"
        class="user-menu__item"
        @click="toProfile"
      >
        <i class="material-icons">person</i>
        <span>{{ t("settings.profileSettings") }}</span>
      </button>
      <button
        v-if="canLogout"
        type="button"
        role="menuitem"
        class="user-menu__item user-menu__item--danger"
        @click="logout"
      >
        <i class="material-icons">logout</i>
        <span>{{ t("sidebar.logout") }}</span>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useRoute, useRouter } from "vue-router";
import { useAuthStore } from "@/stores/auth";
import * as auth from "@/utils/auth";
import { loginPage, logoutPage, noAuth } from "@/utils/constants";
import { avatarInitial } from "@/utils/avatar";

const { t } = useI18n();
const authStore = useAuthStore();
const route = useRoute();
const router = useRouter();

const open = ref(false);
const root = ref<HTMLElement | null>(null);

const initial = computed(() => avatarInitial(authStore.user?.username));
const canLogout = !noAuth && (loginPage || logoutPage !== "/login");

const close = () => {
  open.value = false;
};

const onPointerDown = (e: PointerEvent) => {
  if (open.value && !root.value?.contains(e.target as Node)) close();
};
const onKeydown = (e: KeyboardEvent) => {
  if (e.key === "Escape") close();
};

const toProfile = () => {
  close();
  router.push({ path: "/settings/profile" });
};
const logout = () => {
  close();
  auth.logout();
};

watch(() => route.fullPath, close);

onMounted(() => {
  document.addEventListener("pointerdown", onPointerDown);
  document.addEventListener("keydown", onKeydown);
});
onBeforeUnmount(() => {
  document.removeEventListener("pointerdown", onPointerDown);
  document.removeEventListener("keydown", onKeydown);
});
</script>
