import { defineComponent, h, type PropType } from "vue";
import { flushPromises, mount } from "@vue/test-utils";
import { createPinia } from "pinia";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { AdminGroup, CodexModelsManifestConfig } from "@/types";
import GroupsView from "@/views/admin/GroupsView.vue";

const {
  listGroups,
  getModelAllowlistCandidates,
  getUsageSummary,
  getCapacitySummary,
  getLiveCapability,
  createGroup,
  updateGroup,
} = vi.hoisted(() => ({
  listGroups: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  getLiveCapability: vi.fn(),
  createGroup: vi.fn(),
  updateGroup: vi.fn(),
}));

vi.mock("@/api/admin", () => ({
  adminAPI: {
    groups: {
      list: listGroups,
      getAll: vi.fn(),
      getModelAllowlistCandidates,
      getUsageSummary,
      getCapacitySummary,
      getLiveCapability,
      create: createGroup,
      update: updateGroup,
      delete: vi.fn(),
      duplicate: vi.fn(),
      updateSortOrder: vi.fn(),
    },
    accounts: {
      list: vi.fn(),
      getById: vi.fn(),
    },
  },
}));

vi.mock("@/stores/app", () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
  }),
}));

vi.mock("@/stores/onboarding", () => ({
  useOnboardingStore: () => ({
    isCurrentStep: vi.fn(() => false),
    nextStep: vi.fn(),
  }),
}));

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  };
});

const sourceGroup = {
  id: 42,
  name: "OpenAI",
  description: null,
  platform: "openai",
  rate_multiplier: 1,
  rpm_limit: 0,
  is_exclusive: false,
  status: "active",
  subscription_type: "standard",
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  long_context_pricing_enabled: true,
  force_openai_fast: false,
  force_openai_ultrafast: false,
  filter_openai_service_tier: false,
  free_openai_fast: false,
  model_pricing: [],
  profit_control_enabled: false,
  profit_min_margin: 0,
  profit_safety_buffer: 0,
  allow_image_generation: false,
  allow_batch_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  batch_image_discount_multiplier: 0.5,
  batch_image_hold_multiplier: 0.6,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  video_rate_independent: false,
  video_rate_multiplier: 1,
  video_price_480p: null,
  video_price_720p: null,
  video_price_1080p: null,
  web_search_price_per_call: null,
  search_price_per_1k: null,
  audio_realtime_price_per_min: null,
  audio_tts_price_per_million_chars: null,
  audio_stt_price_per_hour: null,
  peak_rate_enabled: false,
  peak_start: "",
  peak_end: "",
  peak_rate_multiplier: 1,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  allow_live: false,
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: "2026-09-05T00:00:00Z",
  updated_at: "2026-09-05T00:00:00Z",
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: true,
  supported_model_scopes: [],
  account_count: 1,
  active_account_count: 1,
  rate_limited_account_count: 0,
  models_list_config: undefined,
  codex_models_manifest_config: {
    enabled: false,
    account_ids: [],
    fallback_to_scheduler: false,
  },
  sort_order: 10,
} satisfies AdminGroup;

const AppLayoutStub = defineComponent({
  template: "<main><slot /></main>",
});

const TablePageLayoutStub = defineComponent({
  template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>',
});

const DataTableStub = defineComponent({
  props: {
    data: { type: Array, default: () => [] },
  },
  template: '<div><div v-if="data.length"><slot name="cell-actions" :row="data[0]" /></div></div>',
});

const BaseDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false },
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
});

const ReasoningEffortPolicyFieldsStub = defineComponent({
  setup(_, { expose }) {
    expose({ validate: () => true, resetValidation: () => undefined });
    return () => h("div");
  },
});

const CodexManifestAccountsFieldStub = defineComponent({
  name: "CodexManifestAccountsField",
  props: {
    modelValue: {
      type: Object as PropType<CodexModelsManifestConfig>,
      required: true,
    },
  },
  emits: ["update:modelValue"],
  setup(props, { emit, expose }) {
    expose({ validate: () => true, resetValidation: () => undefined });
    return () =>
      h("div", { "data-testid": "codex-manifest-field" }, [
        h(
          "output",
          { "data-testid": "codex-manifest-value" },
          JSON.stringify(props.modelValue),
        ),
        h(
          "button",
          {
            type: "button",
            "data-testid": "codex-manifest-enable",
            onClick: () =>
              emit("update:modelValue", {
                ...props.modelValue,
                enabled: true,
              }),
          },
          "enable",
        ),
        h(
          "button",
          {
            type: "button",
            "data-testid": "codex-manifest-select-account",
            onClick: () =>
              emit("update:modelValue", {
                ...props.modelValue,
                account_ids: [17],
              }),
          },
          "select account",
        ),
      ]);
  },
});

const mountView = () =>
  mount(GroupsView, {
    global: {
      plugins: [createPinia()],
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        Pagination: true,
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        EmptyState: true,
        Select: true,
        PlatformIcon: true,
        Icon: true,
        GroupCapacityBadge: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        ReasoningEffortPolicyFields: ReasoningEffortPolicyFieldsStub,
        CodexManifestAccountsField: CodexManifestAccountsFieldStub,
        PricingEntryCard: true,
        VueDraggable: true,
      },
    },
  });

describe("GroupsView Codex manifest binding", () => {
  beforeEach(() => {
    localStorage.clear();
    listGroups.mockReset();
    getModelAllowlistCandidates.mockReset();
    getUsageSummary.mockReset();
    getCapacitySummary.mockReset();
    getLiveCapability.mockReset();
    createGroup.mockReset().mockResolvedValue(sourceGroup);
    updateGroup.mockReset().mockResolvedValue(sourceGroup);

    listGroups.mockResolvedValue({
      items: [sourceGroup],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    });
    getModelAllowlistCandidates.mockResolvedValue([]);
    getUsageSummary.mockResolvedValue([]);
    getCapacitySummary.mockResolvedValue([]);
    getLiveCapability.mockResolvedValue({ supported: false });
  });

  for (const form of ["create", "edit"] as const) {
    it(`${form}: persists SmartWS policy and keeps the account default explicit`, async () => {
      const wrapper = mountView();
      await flushPromises();
      if (form === "create") {
        await wrapper.get('[data-tour="groups-create-btn"]').trigger("click");
        const vm = wrapper.vm as unknown as { createForm: { platform: string; name: string } };
        vm.createForm.platform = "openai";
        vm.createForm.name = "smart-ws";
      } else {
        await wrapper.findAll("button").find((b) => b.text().includes("common.edit"))!.trigger("click");
      }
      await flushPromises();
      const select = wrapper.get(`[data-testid="${form}-smart-ws"]`);
      expect((select.element as HTMLSelectElement).value).toBe("inherit");
      await select.setValue(form === "create" ? "enabled" : "disabled");
      await wrapper.get("form").trigger("submit");
      await flushPromises();
      const call = (form === "create" ? createGroup : updateGroup).mock.calls[0];
      expect(call[form === "create" ? 0 : 1]).toMatchObject({ smart_ws_mode: form === "create" ? "enabled" : "disabled" });
      wrapper.unmount();
    });
  }

  it("preserves consecutive child updates on the reactive edit config", async () => {
    const wrapper = mountView();
    await flushPromises();

    const editButton = wrapper
      .findAll("button")
      .find((button) => button.text().includes("common.edit"));
    expect(editButton).toBeTruthy();
    await editButton!.trigger("click");
    await flushPromises();

    expect(wrapper.get('[data-testid="codex-manifest-value"]').text()).toBe(
      JSON.stringify({
        ...sourceGroup.codex_models_manifest_config,
        keep_hidden_auto_modes: false,
      }),
    );

    await wrapper.get('[data-testid="codex-manifest-enable"]').trigger("click");
    await flushPromises();
    expect(wrapper.get('[data-testid="codex-manifest-value"]').text()).toContain(
      '"enabled":true',
    );

    await wrapper
      .get('[data-testid="codex-manifest-select-account"]')
      .trigger("click");
    await flushPromises();
    expect(wrapper.get('[data-testid="codex-manifest-value"]').text()).toBe(
      JSON.stringify({
        enabled: true,
        account_ids: [17],
        fallback_to_scheduler: false,
        keep_hidden_auto_modes: false,
      }),
    );

    wrapper.unmount();
  });

  for (const form of ["create", "edit"] as const) {
    it(`${form}: saves reverse priority independently of Fast mode`, async () => {
      const wrapper = mountView();
      await flushPromises();
      if (form === "create") {
        await wrapper.get('[data-tour="groups-create-btn"]').trigger("click");
        const vm = wrapper.vm as unknown as { createForm: { platform: string; name: string } };
        vm.createForm.platform = "openai";
        vm.createForm.name = "reverse-priority";
      } else {
        await wrapper.findAll("button").find((b) => b.text().includes("common.edit"))!.trigger("click");
      }
      await flushPromises();
      const reverse = wrapper.get(`[data-testid="${form}-reverse-account-priority"]`);
      expect(reverse.attributes("aria-checked")).toBe("false");
      await reverse.trigger("click");
      expect(reverse.attributes("aria-checked")).toBe("true");
      await wrapper.get("form").trigger("submit");
      await flushPromises();
      const call = (form === "create" ? createGroup : updateGroup).mock.calls[0];
      expect(call[form === "create" ? 0 : 1]).toMatchObject({
        reverse_account_priority: true,
        force_openai_fast: false,
        force_openai_ultrafast: false,
      });
      wrapper.unmount();
    });

    it(`${form}: clears reverse priority when switching to an unsupported platform`, async () => {
      const wrapper = mountView();
      await flushPromises();
      if (form === "create") {
        await wrapper.get('[data-tour="groups-create-btn"]').trigger("click");
      } else {
        await wrapper.findAll("button").find((b) => b.text().includes("common.edit"))!.trigger("click");
      }
      const vm = wrapper.vm as unknown as Record<"createForm" | "editForm", { platform: string; reverse_account_priority: boolean }>;
      const state = vm[form === "create" ? "createForm" : "editForm"];
      state.platform = "openai";
      await flushPromises();
      await wrapper.get(`[data-testid="${form}-reverse-account-priority"]`).trigger("click");
      expect(state.reverse_account_priority).toBe(true);
      state.platform = "anthropic";
      await flushPromises();
      expect(state.reverse_account_priority).toBe(false);
      expect(wrapper.find(`[data-testid="${form}-reverse-account-priority"]`).exists()).toBe(false);
      wrapper.unmount();
    });

    it(`${form}: combines forced tiers, keeps filtering exclusive, and submits free Ultrafast`, async () => {
      const wrapper = mountView();
      await flushPromises();
      if (form === "create") {
        await wrapper.get('[data-tour="groups-create-btn"]').trigger("click");
        const vm = wrapper.vm as unknown as { createForm: { platform: string; name: string } };
        vm.createForm.platform = "openai";
        vm.createForm.name = "speed-test";
      } else {
        await wrapper.findAll("button").find((b) => b.text().includes("common.edit"))!.trigger("click");
      }
      await flushPromises();
      const selector = (name: string) => `[data-testid="${form}-${name}"]`;
      const fast = () => wrapper.get(selector("force-openai-fast"));
      const ultra = () => wrapper.get(selector("force-openai-ultrafast"));
      const filter = () => wrapper.get(selector("filter-openai-service-tier"));
      const free = () => wrapper.get(selector("free-openai-fast"));
      await fast().trigger("click");
      expect(fast().attributes("aria-checked")).toBe("true");
      await ultra().trigger("click");
      expect(fast().attributes("aria-checked")).toBe("true");
      expect(ultra().attributes("aria-checked")).toBe("true");
      await free().trigger("click");
      await filter().trigger("click");
      expect(filter().attributes("aria-checked")).toBe("true");
      expect(ultra().attributes("aria-checked")).toBe("false");
      expect(fast().attributes("aria-checked")).toBe("false");
      expect(free().attributes("aria-checked")).toBe("true");
      await fast().trigger("click");
      expect(filter().attributes("aria-checked")).toBe("false");
      await ultra().trigger("click");
      await wrapper.get("form").trigger("submit");
      await flushPromises();
      const call = (form === "create" ? createGroup : updateGroup).mock.calls[0];
      expect(call).toBeDefined();
      expect(call[form === "create" ? 0 : 1]).toMatchObject({
        force_openai_fast: true,
        force_openai_ultrafast: true,
        filter_openai_service_tier: false,
        free_openai_fast: true,
      });
      wrapper.unmount();
    });
  }

  it("loads and disables an existing reverse priority setting", async () => {
    listGroups.mockResolvedValue({ items: [{ ...sourceGroup, reverse_account_priority: true }], total: 1, page: 1, page_size: 20, pages: 1 });
    const wrapper = mountView();
    await flushPromises();
    await wrapper.findAll("button").find((b) => b.text().includes("common.edit"))!.trigger("click");
    await flushPromises();
    const reverse = wrapper.get('[data-testid="edit-reverse-account-priority"]');
    expect(reverse.attributes("aria-checked")).toBe("true");
    await reverse.trigger("click");
    await wrapper.get("form").trigger("submit");
    await flushPromises();
    expect(updateGroup.mock.calls[0][1]).toMatchObject({ reverse_account_priority: false });
    wrapper.unmount();
  });
});
