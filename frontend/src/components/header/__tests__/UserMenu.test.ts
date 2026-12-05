import { beforeEach, describe, expect, it, vi } from "vitest";
import UserMenu from "@/components/header/UserMenu.vue";

// Same harness style as views/files/__tests__: run the component's setup()
// directly in the node environment, with stores, router and lifecycle hooks
// captured so their effects can be asserted without a DOM.
const h = vi.hoisted(() => ({
  user: { username: "woody" } as { username: string } | null,
  push: vi.fn(),
  logout: vi.fn(),
  mounted: [] as Array<() => void>,
  unmounted: [] as Array<() => void>,
  watchers: [] as Array<() => void>,
  constants: { noAuth: false, loginPage: true, logoutPage: "/login" },
}));

vi.mock("@/stores/auth", () => ({
  useAuthStore: () => ({ user: h.user }),
}));
vi.mock("@/utils/auth", () => ({ logout: h.logout }));
vi.mock("@/utils/constants", () => ({
  get noAuth() {
    return h.constants.noAuth;
  },
  get loginPage() {
    return h.constants.loginPage;
  },
  get logoutPage() {
    return h.constants.logoutPage;
  },
}));
vi.mock("vue-router", () => ({
  useRoute: () => ({ fullPath: "/files/" }),
  useRouter: () => ({ push: h.push }),
}));
vi.mock("vue-i18n", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue-i18n")>()),
  useI18n: () => ({ t: (key: string) => key }),
}));
vi.mock("vue", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue")>()),
  watch: (_source: unknown, cb: () => void) => h.watchers.push(cb),
  onMounted: (cb: () => void) => h.mounted.push(cb),
  onBeforeUnmount: (cb: () => void) => h.unmounted.push(cb),
  useSSRContext: () => ({ modules: new Set<string>() }),
}));

const doc = {
  addEventListener: vi.fn(),
  removeEventListener: vi.fn(),
};

function setup() {
  return (UserMenu as any).setup({}, { expose: vi.fn() });
}

function openMenu() {
  const b = setup();
  b.open.value = true;
  return b;
}

describe("UserMenu", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.user = { username: "woody" };
    h.mounted.length = 0;
    h.unmounted.length = 0;
    h.watchers.length = 0;
    h.constants = { noAuth: false, loginPage: true, logoutPage: "/login" };
    vi.stubGlobal("document", doc);
  });

  it("starts closed and shows the username initial", () => {
    const b = setup();
    expect(b.open.value).toBe(false);
    expect(b.initial.value).toBe("W");
  });

  it("falls back to ? without a user", () => {
    h.user = null;
    expect(setup().initial.value).toBe("?");
  });

  it("offers logout only when auth is on and logout leads somewhere", () => {
    expect(setup().canLogout).toBe(true);

    h.constants = { noAuth: true, loginPage: true, logoutPage: "/login" };
    expect(setup().canLogout).toBe(false);

    h.constants = { noAuth: false, loginPage: false, logoutPage: "/login" };
    expect(setup().canLogout).toBe(false);

    h.constants = { noAuth: false, loginPage: false, logoutPage: "/sso/out" };
    expect(setup().canLogout).toBe(true);
  });

  it("closes on a pointerdown outside the menu, not inside it", () => {
    const b = openMenu();
    const inside = {};
    b.root.value = { contains: (n: unknown) => n === inside };

    b.onPointerDown({ target: inside });
    expect(b.open.value).toBe(true);

    b.onPointerDown({ target: {} });
    expect(b.open.value).toBe(false);
  });

  it("ignores pointerdown while already closed", () => {
    const b = setup();
    const contains = vi.fn();
    b.root.value = { contains };
    b.onPointerDown({ target: {} });
    expect(contains).not.toHaveBeenCalled();
  });

  it("closes on Escape and ignores other keys", () => {
    const b = openMenu();
    b.onKeydown({ key: "Enter" });
    expect(b.open.value).toBe(true);
    b.onKeydown({ key: "Escape" });
    expect(b.open.value).toBe(false);
  });

  it("goes to profile settings and closes", () => {
    const b = openMenu();
    b.toProfile();
    expect(b.open.value).toBe(false);
    expect(h.push).toHaveBeenCalledWith({ path: "/settings/profile" });
  });

  it("logs out and closes", () => {
    const b = openMenu();
    b.logout();
    expect(b.open.value).toBe(false);
    expect(h.logout).toHaveBeenCalledOnce();
  });

  it("closes when the route changes", () => {
    const b = openMenu();
    h.watchers.forEach((cb) => cb());
    expect(b.open.value).toBe(false);
  });

  it("adds document listeners on mount and removes the same ones on unmount", () => {
    const b = setup();
    h.mounted.forEach((cb) => cb());
    expect(doc.addEventListener).toHaveBeenCalledWith(
      "pointerdown",
      b.onPointerDown
    );
    expect(doc.addEventListener).toHaveBeenCalledWith("keydown", b.onKeydown);

    h.unmounted.forEach((cb) => cb());
    expect(doc.removeEventListener).toHaveBeenCalledWith(
      "pointerdown",
      b.onPointerDown
    );
    expect(doc.removeEventListener).toHaveBeenCalledWith(
      "keydown",
      b.onKeydown
    );
  });
});
