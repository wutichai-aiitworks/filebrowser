import { beforeEach, describe, expect, it, vi } from "vitest";
import FileListing from "@/views/files/FileListing.vue";

// Kind-column sorting. Same setup()-level harness as
// upload-conflict-resolution.test.ts: stores and children are mocked so the
// component's bindings can be driven in the node environment.
const h = vi.hoisted(() => ({
  update: vi.fn(),
  showError: vi.fn(),
  user: { id: 7, perm: { admin: false } } as any,
  fileStore: {
    req: {
      items: [],
      sorting: { by: "name", asc: false },
    } as any,
    selected: [] as number[],
    selectedCount: 0,
    multiple: false,
    preselect: "",
    reload: false,
  },
}));

vi.mock("@/stores/auth", () => ({
  useAuthStore: () => ({
    get user() {
      return h.user;
    },
  }),
}));
vi.mock("@/stores/clipboard", () => ({
  useClipboardStore: () => ({ items: [], $patch: vi.fn() }),
}));
vi.mock("@/stores/file", () => ({
  useFileStore: () => h.fileStore,
}));
vi.mock("@/stores/layout", () => ({
  useLayoutStore: () => ({
    currentPrompt: null,
    showHover: vi.fn(),
    closeHovers: vi.fn(),
  }),
}));
vi.mock("@/stores/upload", () => ({
  useUploadStore: () => ({ upload: vi.fn() }),
}));
vi.mock("@/api", () => ({
  users: { update: h.update },
  files: {},
}));
vi.mock("@/utils/constants", () => ({ enableExec: false }));
vi.mock("@/utils/auth", () => ({}));
vi.mock("@/router", () => ({ default: {} }));
vi.mock("@/i18n", () => ({ default: {} }));
vi.mock("@/utils/upload", () => ({}));
vi.mock("@/utils/css", () => ({ default: vi.fn() }));
vi.mock("@/utils/buttons", () => ({
  default: { loading: vi.fn(), done: vi.fn(), success: vi.fn() },
}));
vi.mock("@/components/header/HeaderBar.vue", () => ({ default: {} }));
vi.mock("@/components/header/Action.vue", () => ({ default: {} }));
vi.mock("@/components/Search.vue", () => ({ default: {} }));
vi.mock("@/components/files/ListingItem.vue", () => ({ default: {} }));
vi.mock("@/components/ContextMenu.vue", () => ({ default: {} }));
vi.mock("vue-router", () => ({
  useRoute: () => ({ path: "/files/" }),
  onBeforeRouteUpdate: vi.fn(),
}));
vi.mock("vue-i18n", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue-i18n")>()),
  useI18n: () => ({ t: (key: string) => key }),
}));
vi.mock("pinia", async (importOriginal) => ({
  ...(await importOriginal<typeof import("pinia")>()),
  storeToRefs: () => ({ req: { value: h.fileStore.req } }),
}));
vi.mock("vue", async (importOriginal) => ({
  ...(await importOriginal<typeof import("vue")>()),
  inject: () => h.showError,
  watch: vi.fn(),
  onMounted: vi.fn(),
  onBeforeUnmount: vi.fn(),
  useSSRContext: () => ({ modules: new Set<string>() }),
}));

function setup() {
  return (FileListing as any).setup({}, { expose: vi.fn() });
}

function sortedBy(by: string, asc: boolean) {
  h.fileStore.req = { items: [], sorting: { by, asc } };
}

describe("listing: Kind column sort", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.user = { id: 7, perm: { admin: false } };
    h.fileStore.reload = false;
    sortedBy("name", false);
    vi.stubGlobal("window", {
      innerWidth: 1024,
      innerHeight: 768,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    vi.stubGlobal("document", { getElementsByClassName: () => [] });
  });

  it("is inactive with an up arrow while another column sorts", () => {
    const b = setup();
    expect(b.kindSorted.value).toBe(false);
    expect(b.kindIcon.value).toBe("arrow_upward");
  });

  it("first click on Kind sorts ascending and reloads", async () => {
    const b = setup();
    await b.sort("kind");
    expect(h.update).toHaveBeenCalledWith(
      { id: 7, sorting: { by: "kind", asc: true } },
      ["sorting"]
    );
    expect(h.fileStore.reload).toBe(true);
  });

  it("clicking Kind while ascending flips to descending", async () => {
    sortedBy("kind", true);
    const b = setup();
    expect(b.kindSorted.value).toBe(true);
    expect(b.kindIcon.value).toBe("arrow_downward");

    await b.sort("kind");
    expect(h.update).toHaveBeenCalledWith(
      { id: 7, sorting: { by: "kind", asc: false } },
      ["sorting"]
    );
  });

  it("clicking Kind while descending flips back to ascending", async () => {
    sortedBy("kind", false);
    const b = setup();
    expect(b.kindIcon.value).toBe("arrow_upward");
    await b.sort("kind");
    expect(h.update.mock.calls[0][0].sorting).toEqual({
      by: "kind",
      asc: true,
    });
  });

  it("without a listing nothing is sorted", () => {
    h.fileStore.req = null;
    expect(setup().kindSorted.value).toBe(false);
  });

  it("reports a failed save and still reloads", async () => {
    const err = new Error("nope");
    h.update.mockRejectedValueOnce(err);
    const b = setup();
    await b.sort("kind");
    expect(h.showError).toHaveBeenCalledWith(err);
    expect(h.fileStore.reload).toBe(true);
  });

  it("skips the save without a signed-in user", async () => {
    h.user = null;
    const b = setup();
    await b.sort("kind");
    expect(h.update).not.toHaveBeenCalled();
    expect(h.fileStore.reload).toBe(true);
  });
});
