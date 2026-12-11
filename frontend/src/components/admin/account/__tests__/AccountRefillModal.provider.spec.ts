import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountRefillModal from '../AccountRefillModal.vue'
import type { FenduduProduct, MuzeProduct, ManualRefillRequest } from '@/api/admin/accountRefill'
import zh from '@/i18n/locales/zh/accountRefill'

const { get, manual, configure558669, catalog558669, configureFendudu, fenduduProducts, muzeProducts, save, configureLL, llProducts } = vi.hoisted(() => ({ get: vi.fn(), manual: vi.fn(), configure558669: vi.fn(), catalog558669: vi.fn(), configureFendudu: vi.fn(), fenduduProducts: vi.fn(), muzeProducts: vi.fn(), save: vi.fn(), configureLL: vi.fn(), llProducts: vi.fn() }))
vi.mock('@/api/admin/accountRefill', () => ({ accountRefillAPI: { get, manual, configure558669, catalog558669, configureFendudu, fenduduProducts, muzeProducts, save, configureLL, llProducts, getImportThreshold: async () => 99 } }))
vi.mock('@/api/admin/groups', () => ({ getAllIncludingInactive: async () => [{ id: 2, name: 'First', platform: 'openai', status: 'active' }, { id: 3, name: 'Second', platform: 'openai', status: 'active' }] }))
vi.mock('@/api/admin', () => ({ adminAPI: { proxies: { testProxy: vi.fn() } } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() }) }))
vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: { template: '<div />' } }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ te: () => true, t: (key: string, values: Record<string, string> = {}) => {
  const text = key.startsWith('accountRefill.fenduduStages.')
    ? zh.fenduduStages[key.replace('accountRefill.fenduduStages.', '') as keyof typeof zh.fenduduStages]
    : zh[key.replace('accountRefill.', '') as keyof typeof zh]
  return typeof text === 'string' ? text.replace(/\{(\w+)\}/g, (_, name: string) => values[name] || '') : key
} }) }))

const legacyKey = 'yoshub:manual-refill:pending'
const storageKey = `${legacyKey}:v2`
function response(group = 2) {
  return {
    config: { group_id: group, delivery_group_ids: [group], enabled: false, monitor_enabled: false, push_enabled: true,
      plan: 'pro20x', rotation: [], import_concurrency: 60, plan_import_concurrency: { pro50x: 80 } as Record<string, number>, notifications: {},
      delivery: { codex_request_compression: true, model_mapping: {}, fingerprint_mode: 'full', proxy_mode: 'direct', expiry_mode: 'rental' } },
    revision: 447, rules: [{ group_id: 2 }], token_configured: true,
    muze: { token_configured: true, connection_id: 's2e_fixture', checked_at: new Date().toISOString(), products: [{ product: 'pro20x', label: 'Pro20x', plan: 'pro20x', mode: 'standard', remaining: 5, stock: 5, available_now: 5, closed: false, expired: false, blocked_reason: '' }] as MuzeProduct[] },
    fendudu: { token_configured: true, connection_id: 's2e_fixture', checked_at: new Date().toISOString(), products: [
      { product: 'pro50x', label: 'Pro 50X', available_now: 5, expired: false, blocked_reason: '' },
      { product: 'promax', label: 'Pro Max', available_now: 50, expired: false, blocked_reason: '' }
    ] as FenduduProduct[] },
    supplier_558669: { token_configured: true, checked_at: new Date().toISOString(), daily: { spent_points: 12, reserved_points: 3 }, catalog: { available: 100, reserved: 8, items: [{ service: 'refill', plan: 'pro20x', price: 12, price_version: 1280, enabled: true, terms: 'fixture-terms' }] } },
    key: null, wallet: null, catalog: { items: ['pro5x', 'pro20x'].map(plan => ({ service: 'refill', plan, price: 12, price_version: 1, enabled: true })) }, jobs: [], daily: {}, evaluation: { accounts: [], checked_at: new Date().toISOString() }
  }
}
function pending(provider?: 'muze' | '558669', group = 2): ManualRefillRequest {
  return { request_id: `${Date.now()}:${crypto.randomUUID()}`, plan: 'pro20x', revision: 445, group_id: group, ...(provider ? { provider } : {}) }
}
async function open(initialTab: 'manual' | 'muze' | 'fendudu' | 'supplier558669' | 'll') {
  const wrapper = mount(AccountRefillModal, { props: { show: true, initialTab }, global: { stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' } } } })
  await flushPromises()
  return wrapper
}
async function selectTab(wrapper: Awaited<ReturnType<typeof open>>, tab: 'manual' | 'muze' | 'fendudu' | 'supplier558669') {
  await wrapper.findAll('nav button').find(b => b.text() === zh[tab])!.trigger('click')
  await flushPromises()
}
function saved(): ManualRefillRequest[] { return JSON.parse(sessionStorage.getItem(storageKey) || '[]') }

describe('Manual refill supplier isolation', () => {
  it('labels payment failures and unconfirmed funds separately from delivery and retries', async () => {
    get.mockResolvedValue({ ...response(), jobs: ['pay_failed', 'pay_retry', 'pay_timeout'].map((state, i) => ({
      id: `payment-${i}`, provider: 'fendudu', fendudu_version: 2, supplier_id: `rvc_${i}`,
      status: state === 'pay_failed' ? 'failed' : 'processing', supplier_status: state,
      budget_released: false, created_at: new Date().toISOString(), plan: 'promax'
    })) })
    const w = await open('fendudu')
    await w.findAll('nav button').find(b => b.text() === zh.progress)!.trigger('click')
    await flushPromises()
    const statuses = w.findAll('[data-testid="refill-supplier-status"]').map(node => node.text())
    expect(statuses[0]).toContain('支付失败')
    expect(statuses[1]).toContain('支付重试中')
    expect(statuses[2]).toContain('支付超时')
    expect(w.get('[data-testid="refill-jobs"]').text()).toContain(zh.fenduduPaymentFundsPending)
    expect(w.get('[data-testid="refill-jobs"]').text()).not.toContain(zh.amountReleased)
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })
  beforeEach(() => {
    sessionStorage.clear(); vi.useFakeTimers(); vi.resetAllMocks()
    get.mockImplementation(async (group?: number) => response(group))
    manual.mockImplementation(async (request: ManualRefillRequest) => response(request.group_id))
    fenduduProducts.mockImplementation(async () => response().fendudu)
    muzeProducts.mockImplementation(async () => response().muze)
    configureFendudu.mockImplementation(async (group: number) => response(group))
    catalog558669.mockResolvedValue(response().supplier_558669)
    configure558669.mockImplementation(async (group: number) => response(group))
    save.mockImplementation(async config => ({ ...response(config.group_id), config }))
  })
  afterEach(() => { vi.restoreAllMocks(); vi.useRealTimers() })

  it('keeps LL yuan amounts separate, preserves dynamic product IDs and saves cents', async () => {
    const ll = { token_configured: true, base_url: 'https://market.example.test/api/customer/v1', funding_mode: 'auto', checked_at: new Date().toISOString(), wallet: { available_cents: 12345, shared_credit_available_cents: 5000, purchasing_power_cents: 17345 }, daily_cents: 6500, reserved_cents: 0,
      products: [{ id: 'p-50x', title: 'LL Pro 50X', price_cents: 6500, stock: 3 }] }
    const data = { ...response(), ll, config: { ...response().config, ll: { max_unit_price_cents: 10000, daily_max_cents: 50000 } } }
    get.mockResolvedValue(data); llProducts.mockResolvedValue(ll)
    const w = await open('ll')
    expect(w.get('[data-testid="refill-wallet-ll"]').text()).toContain('123.45')
    expect(w.get('[data-testid="refill-wallet-ll"]').text()).toContain('50.00')
    expect(w.get('[data-testid="manual-refill-provider"]').text()).toContain('LL')
    expect(w.get<HTMLSelectElement>('[data-testid="manual-refill-plan"]').element.value).toBe('p-50x')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledWith(expect.objectContaining({ provider: 'll', plan: 'p-50x' }))
    get.mockResolvedValue(data)
    await w.findAll('nav button').find(b => b.text() === zh.rules)!.trigger('click'); await flushPromises()
    await vi.advanceTimersByTimeAsync(15000); await flushPromises()
    await w.get('[data-testid="ll-max-price"]').setValue('70.25')
    await w.get('[data-testid="ll-daily-budget"]').setValue('300.50')
    await w.get('[data-testid="refill-primary-provider"]').setValue('ll')
    await w.get('[data-testid="refill-plan"]').setValue('p-50x')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save.mock.calls.at(-1)![0]).toMatchObject({ primary_provider: 'll', plan: 'p-50x', ll: { max_unit_price_cents: 7025, daily_max_cents: 30050 } })
    w.unmount()
  })

  it('keeps LL connection drafts through refresh and never stores a customer secret', async () => {
    const w = await open('ll')
    await w.get('[data-testid="ll-base-url"]').setValue('https://market.example.test')
    await w.get('[data-testid="ll-token"]').setValue('mk_fixture_secret')
    await w.get('[data-testid="ll-funding"]').setValue('self')
    await vi.advanceTimersByTimeAsync(15000); await flushPromises()
    expect(w.get<HTMLInputElement>('[data-testid="ll-base-url"]').element.value).toBe('https://market.example.test')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    configureLL.mockResolvedValue({ ...response(), ll: { token_configured: true, base_url: 'https://market.example.test/api/customer/v1', funding_mode: 'self', products: [], wallet: null } })
    llProducts.mockResolvedValue({ token_configured: true, base_url: 'https://market.example.test/api/customer/v1', funding_mode: 'self', products: [], wallet: null })
    await w.get('[data-testid="ll-save"]').trigger('click'); await flushPromises()
    expect(configureLL).toHaveBeenCalledWith(2, 'https://market.example.test', 'mk_fixture_secret', 'self', 447)
    expect(w.get<HTMLInputElement>('[data-testid="ll-token"]').element.value).toBe('')
    expect(JSON.stringify(sessionStorage)).not.toContain('mk_fixture_secret')
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('labels an LL receipt estimate separately from a missing lease', async () => {
    get.mockResolvedValue({ ...response(), jobs: [true, false].map((estimated, i) => ({
      id: `ll-lease-${i}`, provider: 'll', status: estimated ? 'imported' : 'import_failed',
      supplier_id: `order-${i}`, supplier_status: 'completed', ll_receipt_expires_at: estimated ? 1796998315 : null,
      created_at: new Date().toISOString(), plan: 'll-product'
    })) })
    const w = await open('ll')
    await w.findAll('nav button').find(b => b.text() === zh.progress)!.trigger('click')
    await flushPromises()
    const leases = w.findAll('[data-testid="refill-supplier-expiry"]')
    expect(leases[0].text()).toContain(zh.llEstimated)
    expect(leases[0].text()).not.toContain(zh.supplierExpiryPending)
    expect(leases[1].text()).toContain(zh.supplierExpiryPending)
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('retains the original LL request when its product disappears', async () => {
    const request: ManualRefillRequest = { request_id: `${Date.now()}:${crypto.randomUUID()}`, provider: 'll', plan: 'old-product', group_id: 2, revision: 447 }
    sessionStorage.setItem(storageKey, JSON.stringify([request]))
    const w = await open('ll')
    expect(w.get<HTMLSelectElement>('[data-testid="manual-refill-plan"]').element.value).toBe('old-product')
    expect(w.get('[data-testid="manual-refill-force"]').attributes('disabled')).toBeDefined()
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledWith(request)
    w.unmount()
  })

  it('saves an independent dynamic backup plan and preserves it through catalog refresh', async () => {
    const catalog = response().muze
    catalog.products.push({ product: 'pro50xv2', label: 'Pro 50x V2', plan: 'pro50x', mode: 'studio', remaining: 2, stock: 3, available_now: 2, closed: false, expired: false, blocked_reason: '' })
    muzeProducts.mockResolvedValue(catalog)
    const w = await open('muze')
    await w.findAll('nav button').find(b => b.text() === zh.rules)!.trigger('click'); await flushPromises()
    await w.get('[data-testid="refill-primary-provider"]').setValue('fendudu')
    await w.get('[data-testid="refill-plan"]').setValue('promax')
    await w.get('[data-testid="refill-backup-provider"]').setValue('muze')
    await w.get('[data-testid="refill-backup-plan"]').setValue('pro50xv2')
    await w.get('[data-testid="refill-muze-fallback-enabled"]').setValue(true)
    expect(w.get('[data-testid="refill-backup-product"]').text()).toContain('Pro 50x V2')
    muzeProducts.mockResolvedValue({ ...catalog, products: [] })
    await w.get('[data-testid="muze-rules-refresh"]').trigger('click'); await flushPromises()
    expect(w.get<HTMLSelectElement>('[data-testid="refill-backup-plan"]').element.value).toBe('pro50xv2')
    expect(w.get('[data-testid="refill-backup-plan"]').text()).toContain(zh.muzeUnlisted)
    expect(w.find('[data-testid="refill-concurrency-pro50xv2"]').exists()).toBe(true)
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save.mock.calls[0]![0]).toMatchObject({ primary_provider: 'fendudu', plan: 'promax', muze_fallback: { provider: 'muze', plan: 'pro50xv2', enabled: true } })
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('rejects a backup plan that cannot be purchased from the selected supplier', async () => {
    const w = await open('fendudu')
    await w.findAll('nav button').find(b => b.text() === zh.rules)!.trigger('click'); await flushPromises()
    await w.get('[data-testid="refill-backup-provider"]').setValue('fendudu')
    await w.get('[data-testid="refill-backup-plan"]').setValue('promax')
    await w.get('[data-testid="refill-backup-provider"]').setValue('558669')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save).not.toHaveBeenCalled()
    expect(w.text()).toContain(zh.backupPlanInvalid)
    await w.get('[data-testid="refill-backup-plan"]').setValue('pro5x')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save.mock.calls[0]![0].muze_fallback).toMatchObject({ provider: '558669', plan: 'pro5x' })
    w.unmount()
  })

  it('refreshes Muze products into all settings and preserves edits and delisted product choices', async () => {
    const catalog = response().muze
    catalog.products.push({ product: 'pro100xv2', label: 'Pro 100x V2', plan: 'pro100x', mode: 'studio', remaining: 2, stock: 3, available_now: 2, closed: false, expired: false, blocked_reason: '' })
    muzeProducts.mockResolvedValue(catalog)
    const w = await open('muze')
    expect(w.get('[data-testid="manual-refill-plan"]').text()).toContain('Pro 100x V2')
    await w.get('[data-testid="manual-refill-plan"]').setValue('pro100xv2')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledWith(expect.objectContaining({ provider: 'muze', plan: 'pro100xv2' }))
    await w.findAll('nav button').find(b => b.text() === zh.rules)!.trigger('click'); await flushPromises()
    await w.get('[data-testid="refill-primary-provider"]').setValue('muze')
    expect(w.get('[data-testid="refill-plan"]').text()).toContain('Pro 100x V2')
    await w.get('[data-testid="refill-plan"]').setValue('pro100xv2')
    await w.get('[data-testid="refill-concurrency-pro100xv2"]').setValue(97)
    await w.get('[data-testid="refill-quota-pro100xv2-enabled"]').setValue(true)
    await w.get('[data-testid="refill-quota-pro100xv2-5h"]').setValue(15)
    await w.get('[data-testid="refill-quota-pro100xv2-7d"]').setValue(10)
    await w.get('[data-testid="refill-daily-add"]').trigger('click')
    expect(w.get('[data-testid="refill-daily-plan"]').text()).toContain('Pro 100x V2')
    await w.get('[data-testid="refill-rotation-enabled"]').setValue(true)
    expect(w.get('[data-testid="refill-rotation-plan-0"]').text()).toContain('Pro 100x V2')
    muzeProducts.mockResolvedValue({ ...catalog, products: [] })
    await w.get('[data-testid="muze-rules-refresh"]').trigger('click'); await flushPromises()
    expect(w.get<HTMLInputElement>('[data-testid="refill-concurrency-pro100xv2"]').element.value).toBe('97')
    expect(w.get('[data-testid="refill-rotation-plan-0"]').text()).toContain(zh.muzeUnlisted)
    await vi.advanceTimersByTimeAsync(15000); await flushPromises()
    expect(w.get<HTMLInputElement>('[data-testid="refill-quota-pro100xv2-5h"]').element.value).toBe('15')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save).toHaveBeenCalledWith(expect.objectContaining({ primary_provider: 'muze', plan: 'pro100xv2', plan_import_concurrency: expect.objectContaining({ pro100xv2: 97 }), plan_quota_thresholds: expect.objectContaining({ pro100xv2: { min_remaining_5h: 15, min_remaining_7d: 10 } }) }), '', 447, '')
    expect(manual).toHaveBeenCalledTimes(1)
    w.unmount()
  })

  it('uses an exact Muze product concurrency override before the shared tier value', async () => {
    const data = response()
    data.config.plan_import_concurrency = { pro50x: 80, pro50xv2: 94 }
    data.muze.products = [{ product: 'pro50xv2', label: 'Pro 50x V2', plan: 'pro50x', mode: 'studio', remaining: 2, stock: 3, available_now: 2, closed: false, expired: false, blocked_reason: '' }]
    get.mockResolvedValue(data); muzeProducts.mockResolvedValue(data.muze)
    const w = await open('muze')
    expect(w.get('[data-testid="refill-manual-concurrency"]').text()).toBe('94')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeUndefined()
    w.unmount()
  })


  it('uses the dedicated Fendudu entry with 50X concurrency and compression from the saved rule', async () => {
    const w = await open('fendudu')
    expect(w.get('nav button[aria-pressed="true"]').text()).toBe(zh.fendudu)
    expect(w.get('[data-testid="manual-refill-provider"]').text()).toContain('粉嘟嘟')
    expect(w.get<HTMLSelectElement>('[data-testid="manual-refill-plan"]').element.value).toBe('pro50x')
    expect(w.get('[data-testid="manual-refill-plan"]').text()).toContain('Pro 50X (pro50x)')
    expect(w.get('[data-testid="refill-manual-concurrency"]').text()).toBe('80')
    expect(w.get('[data-testid="refill-manual-codex-compression"]').text()).toBe('common.enabled')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledWith(expect.objectContaining({ provider: 'fendudu', fendudu_version: 2, plan: 'pro50x', group_id: 2, revision: 447 }))
    w.unmount()
  })

  it('refreshes new product categories into manual, rule, rotation, concurrency and quota controls', async () => {
    const w = await open('fendudu')
    const catalog = response().fendudu
    catalog.products.push({ product: 'Pro100x-night', label: 'Night 100X', available_now: 2, expired: false, blocked_reason: '' })
    fenduduProducts.mockResolvedValue(catalog)
    await w.get('[data-testid="fendudu-catalog-refresh"]').trigger('click'); await flushPromises()
    expect(fenduduProducts).toHaveBeenLastCalledWith(2)
    expect(w.get('[data-testid="manual-refill-plan"]').text()).toContain('Night 100X (Pro100x-night)')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeUndefined()
    expect(manual).not.toHaveBeenCalled()
    await w.get('[data-testid="manual-refill-plan"]').setValue('Pro100x-night')
    expect(w.get('[data-testid="refill-manual-concurrency"]').text()).toBe('60')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledWith(expect.objectContaining({ plan: 'Pro100x-night', provider: 'fendudu', fendudu_version: 2 }))
    // Reload the catalog after the purchase view's older snapshot.
    await selectTab(w, 'fendudu')
    await w.get('[data-testid="fendudu-catalog-refresh"]').trigger('click'); await flushPromises()
    await w.get('[data-testid="refill-primary-provider"]').setValue('fendudu')
    await w.get('[data-testid="refill-plan"]').setValue('Pro100x-night')
    await w.get('[data-testid="refill-concurrency-Pro100x-night"]').setValue(97)
    await w.get('[data-testid="refill-quota-Pro100x-night-enabled"]').setValue(true)
    await w.get('[data-testid="refill-quota-Pro100x-night-5h"]').setValue(15)
    await w.get('[data-testid="refill-quota-Pro100x-night-7d"]').setValue(10)
    await w.get('[data-testid="refill-rotation-enabled"]').setValue(true)
    expect(w.get('[data-testid="refill-rotation-plan-0"]').text()).toContain('Night 100X')
    await w.get('[data-testid="refill-rotation-plan-0"]').setValue('Pro100x-night')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save).toHaveBeenCalledWith(expect.objectContaining({
      primary_provider: 'fendudu', plan: 'Pro100x-night',
      plan_import_concurrency: expect.objectContaining({ 'Pro100x-night': 97 }),
      plan_quota_thresholds: expect.objectContaining({ 'Pro100x-night': { min_remaining_5h: 15, min_remaining_7d: 10 } }),
      rotation: [{ plan: 'Pro100x-night', count: 1 }]
    }), '', 447, '')
    w.unmount()
  })

  it('blocks unavailable 50X without silently switching to Max, and retains a removed selection', async () => {
    const view = response(); view.fendudu.products[0]!.available_now = 0
    get.mockResolvedValue(view); fenduduProducts.mockResolvedValue(view.fendudu)
    const w = await open('fendudu')
    expect(w.get<HTMLSelectElement>('[data-testid="manual-refill-plan"]').element.value).toBe('pro50x')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="manual-refill-force"]').attributes('disabled')).toBeDefined()
    await w.get('[data-testid="manual-refill-plan"]').setValue('promax')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeUndefined()
    fenduduProducts.mockResolvedValue({ ...view.fendudu, products: [] })
    await w.get('[data-testid="fendudu-catalog-refresh"]').trigger('click'); await flushPromises()
    expect(w.get<HTMLSelectElement>('[data-testid="manual-refill-plan"]').element.value).toBe('promax')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('recovers a new Fendudu receipt after reopening even when its product is no longer listed', async () => {
    const primary = pending(), muze = pending('muze')
    sessionStorage.setItem(storageKey, JSON.stringify([primary, muze]))
    manual.mockRejectedValue({ status: 503 })
    let w = await open('fendudu')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    const original = structuredClone(manual.mock.calls[0]![0])
    expect(saved()).toEqual([primary, muze, original])
    expect(original).toMatchObject({ provider: 'fendudu', fendudu_version: 2 })
    w.unmount()
    fenduduProducts.mockResolvedValue({ ...response().fendudu, products: [] })
    w = await open('fendudu')
    expect(w.get('[data-testid="manual-refill-submit"]').text()).toContain('重试确认')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(original)
    expect(saved()).toEqual([primary, muze, original])
    expect(sessionStorage.getItem(storageKey + ':retired')).toBeNull()
    w.unmount()
  })

  it('saves the Fendudu connection separately and clears the key without buying', async () => {
    const w = await open('fendudu')
    await w.get('[data-testid="fendudu-token"]').setValue('rvak_fixture')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="refill-rule-group"]').attributes('disabled')).toBeDefined()
    await w.get('[data-testid="fendudu-save"]').trigger('click'); await flushPromises()
    expect(configureFendudu).toHaveBeenCalledWith(2, 'rvak_fixture', 's2e_fixture', 447)
    expect(w.get<HTMLInputElement>('[data-testid="fendudu-token"]').element.value).toBe('')
    expect(manual).not.toHaveBeenCalled()
    expect(sessionStorage.getItem(storageKey) || '').not.toContain('rvak_fixture')
    w.unmount()
  })

  it('ignores a product refresh from the previous group', async () => {
    const w = await open('fendudu')
    let resolve!: (value: ReturnType<typeof response>['fendudu']) => void
    fenduduProducts.mockImplementationOnce(() => new Promise(r => { resolve = r }))
    await w.get('[data-testid="fendudu-catalog-refresh"]').trigger('click')
    await w.get('[data-testid="refill-rule-group"]').setValue(3); await flushPromises()
    resolve({ ...response().fendudu, products: [{ product: 'old-group-only', label: 'Wrong group', available_now: 5, expired: false, blocked_reason: '' }] })
    await flushPromises()
    expect(w.get('[data-testid="manual-refill-plan"]').text()).not.toContain('Wrong group')
    expect(fenduduProducts).toHaveBeenLastCalledWith(3)
    w.unmount()
  })

  it('keeps every configured supplier balance visible across rule and manual tabs', async () => {
    const w = await open('supplier558669')
    for (const tab of ['manual', 'muze', 'fendudu', 'supplier558669'] as const) {
      await selectTab(w, tab)
      for (const supplier of ['1208', '558669', 'muze', 'fendudu']) expect(w.get(`[data-testid="refill-wallet-${supplier}"]`).isVisible()).toBe(true)
    }
    await w.findAll('nav button').find(b => b.text() === zh.rules)!.trigger('click')
    for (const supplier of ['1208', '558669', 'muze', 'fendudu']) expect(w.get(`[data-testid="refill-wallet-${supplier}"]`).isVisible()).toBe(true)
    expect(manual).not.toHaveBeenCalled()
    expect(save).not.toHaveBeenCalled()
    w.unmount()
  })

  it('selects 558669, shows Pro200 quote, and preserves all three uncertain requests', async () => {
    const primary = pending(), muze = pending('muze')
    sessionStorage.setItem(storageKey, JSON.stringify([primary, muze]))
    manual.mockRejectedValue({ status: 503 })
    let w = await open('supplier558669')
    expect(w.get('[data-testid="manual-refill-provider"]').text()).toContain('558669')
    expect(w.get<HTMLSelectElement>('[data-testid="manual-refill-plan"]').element.value).toBe('pro20x')
    expect(w.get('[data-testid="manual-refill-plan"]').text()).toContain('Pro200')
    expect(w.get('[data-testid="manual-refill-submit"]').text()).toContain('558669')
    expect(w.text()).toContain('1280')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    const original = structuredClone(manual.mock.calls[0]![0])
    expect(original).toMatchObject({ provider: '558669', plan: 'pro20x', group_id: 2 })
    expect(saved()).toEqual([primary, muze, original])
    w.unmount(); w = await open('supplier558669')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(original)
    expect(saved()).toEqual([primary, muze, original])
    await w.get('[data-testid="manual-refill-channel"]').setValue('manual'); await flushPromises()
    expect(w.get('[data-testid="manual-refill-provider"]').text()).toContain('1208')
    w.unmount()
  })

  it('saves 558669 secret separately, clears the input and never submits a purchase', async () => {
    const w = await open('supplier558669')
    await w.get('[data-testid="558669-token"]').setValue('fixture-558669-secret')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    await w.get('[data-testid="558669-save"]').trigger('click'); await flushPromises()
    expect(configure558669).toHaveBeenCalledWith(2, 'fixture-558669-secret', 447)
    expect(w.get<HTMLInputElement>('[data-testid="558669-token"]').element.value).toBe('')
    expect(manual).not.toHaveBeenCalled(); expect(sessionStorage.getItem(storageKey) || '').not.toContain('fixture-558669-secret')
    w.unmount()
  })

  it('retains disabled quote reason and blocks new purchases', async () => {
    const view = response()
    const quote = { ...view.supplier_558669.catalog.items[0]!, enabled: false, reason: 'maintenance' }
    view.supplier_558669.catalog.items = [quote]
    get.mockResolvedValue(view); catalog558669.mockResolvedValue(view.supplier_558669)
    const w = await open('supplier558669')
    expect(w.text()).toContain('maintenance')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="manual-refill-force"]').attributes('disabled')).toBeDefined()
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('saves 558669 primary and an explicit 1208 backup without a Muze connection', async () => {
    const view = response(); view.muze.token_configured = false
    get.mockResolvedValue(view)
    const w = await open('supplier558669')
    await w.get('[data-testid="refill-primary-provider"]').setValue('558669')
    await w.get('[data-testid="refill-backup-provider"]').setValue('1208')
    await w.get('[data-testid="refill-muze-fallback-enabled"]').setValue(true)
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save.mock.calls[0]![0]).toMatchObject({ primary_provider: '558669', muze_fallback: { provider: '1208', enabled: true }, supplier_558669: { max_unit_price: 60, daily_max_points: 3000 } })
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('archives retired browser receipts without replaying them on either supplier', async () => {
    const old = { ...pending(), provider: 'fendudu' }
    sessionStorage.setItem(storageKey, JSON.stringify([old]))
    const w = await open('muze')
    expect(manual).not.toHaveBeenCalled()
    expect(JSON.parse(sessionStorage.getItem(storageKey + ':retired') || '[]')).toEqual([old])
    await w.get('[data-testid="manual-refill-submit"]').trigger('click')
    await flushPromises()
    expect(manual.mock.calls[0]![0].provider).toBe('muze')
    expect(manual.mock.calls[0]![0].request_id).not.toBe(old.request_id)
    w.unmount()
  })

  it.each([
    ['manual', false], ['manual', true], ['muze', false], ['muze', true]
  ] as const)('keeps explicit %s entry with an opposite supplier legacy request, force=%s', async (tab, force) => {
    const original = pending(tab === 'manual' ? 'muze' : undefined)
    sessionStorage.setItem(legacyKey, JSON.stringify(original))
    const w = await open(tab)
    const supplier = tab === 'muze' ? 'Muze' : '1208'
    expect(w.get('nav button[aria-pressed="true"]').text()).toBe(zh[tab])
    expect(w.get('[data-testid="manual-refill-provider"]').text()).toContain(supplier)
    expect(w.get('[data-testid="manual-other-provider-pending"]').text()).toContain(tab === 'manual' ? 'Muze' : '1208')
    const button = w.get(`[data-testid="manual-refill-${force ? 'force' : 'submit'}"]`)
    expect(button.text()).toContain(supplier)
    expect(button.attributes('disabled')).toBeUndefined()
    await button.trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledTimes(1)
    const submitted = manual.mock.calls[0]![0]
    expect(submitted.provider).toBe(tab === 'muze' ? 'muze' : undefined)
    expect(!!submitted.force).toBe(force)
    expect(submitted.request_id).not.toBe(original.request_id)
    expect(saved()).toEqual([original])
    expect(sessionStorage.getItem(legacyKey)).toBeNull()
    w.unmount()
    const reopened = await open(tab === 'manual' ? 'muze' : 'manual')
    expect(reopened.get('[data-testid="manual-refill-submit"]').text()).toContain('重试确认')
    await reopened.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(original)
    reopened.unmount()
  })

  it('retains both suppliers after timeouts, switching tabs and reopening', async () => {
    manual.mockRejectedValue({ status: 503 })
    let w = await open('manual')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    const primary = structuredClone(manual.mock.calls[0]![0])
    await selectTab(w, 'muze')
    await w.get('[data-testid="manual-refill-force"]').trigger('click'); await flushPromises()
    const muze = structuredClone(manual.mock.calls[1]![0])
    expect(saved()).toEqual([primary, muze])
    w.unmount(); w = await open('manual')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(primary)
    await selectTab(w, 'muze')
    expect(w.get('[data-testid="manual-refill-submit"]').text()).toBe('重试确认Muze原请求')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(muze)
    expect(muze).toMatchObject({ provider: 'muze', force: true })
    w.unmount()
  })

  it('removes only the rejected supplier request and retains the selected entry for the next force', async () => {
    const primary = pending(), muze = { ...pending('muze'), force: true }
    sessionStorage.setItem(storageKey, JSON.stringify([primary, muze]))
    manual.mockRejectedValueOnce({ status: 400 })
    const w = await open('manual')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(primary)
    expect(saved()).toEqual([muze])
    expect(w.get('nav button[aria-pressed="true"]').text()).toBe(zh.manual)
    await w.get('[data-testid="manual-refill-force"]').trigger('click'); await flushPromises()
    expect(manual.mock.calls[1]![0]).toMatchObject({ force: true, plan: primary.plan })
    expect(manual.mock.calls[1]![0].provider).toBeUndefined()
    expect(saved()).toEqual([muze])
    w.unmount()
  })

  it('isolates the same supplier requests by group and loads the original request group on reopen', async () => {
    const group3 = pending('muze', 3)
    sessionStorage.setItem(storageKey, JSON.stringify([group3]))
    const w = await open('manual')
    expect(w.get<HTMLSelectElement>('[data-testid="refill-rule-group"]').element.value).toBe('2')
    await selectTab(w, 'muze')
    await w.get('[data-testid="manual-refill-force"]').trigger('click'); await flushPromises()
    expect(manual.mock.calls[0]![0]).toMatchObject({ provider: 'muze', group_id: 2, force: true })
    expect(saved()).toEqual([group3])
    w.unmount()
    const reopened = await open('muze')
    expect(reopened.get<HTMLSelectElement>('[data-testid="refill-rule-group"]').element.value).toBe('3')
    await reopened.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenLastCalledWith(group3)
    reopened.unmount()
  })

  it('clears a confirmed opposite supplier receipt without redirecting the normal entry', async () => {
    const original = pending('muze')
    sessionStorage.setItem(legacyKey, JSON.stringify(original))
    get.mockResolvedValue({ ...response(), jobs: [{ id: 'known', provider: 'muze', manual_request_id: original.request_id, status: 'submitting' }] })
    const w = await open('manual')
    expect(w.get('nav button[aria-pressed="true"]').text()).toBe(zh.manual)
    expect(saved()).toEqual([])
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('blocks purchase if migrating the legacy request cannot be saved', async () => {
    const original = pending('muze')
    sessionStorage.setItem(legacyKey, JSON.stringify(original))
    const w = await open('manual')
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota exceeded') })
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).not.toHaveBeenCalled()
    expect(sessionStorage.getItem(legacyKey)).toBe(JSON.stringify(original))
    expect(w.text()).toContain(zh.manualStorageError)
    w.unmount()
  })

  it.each(['{invalid', 'null', '[{"request_id":"invalid"}]'])('blocks both purchase buttons on unreadable pending state %s', async raw => {
    sessionStorage.setItem(storageKey, raw)
    const w = await open('manual')
    expect(w.get('[data-testid="manual-refill-submit"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="manual-refill-force"]').attributes('disabled')).toBeDefined()
    expect(manual).not.toHaveBeenCalled()
    w.unmount()
  })

  it('keeps a legacy request without group bound to the default group', async () => {
    const original = pending('muze'); delete original.group_id
    sessionStorage.setItem(legacyKey, JSON.stringify(original))
    const w = await open('muze')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click'); await flushPromises()
    expect(manual).toHaveBeenCalledWith({ ...original, group_id: 2 })
    w.unmount()
  })

  it('locks supplier tabs while a purchase response is pending', async () => {
    let resolve!: (value: ReturnType<typeof response>) => void
    manual.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const w = await open('manual')
    await w.get('[data-testid="manual-refill-submit"]').trigger('click')
    expect(w.findAll('nav button').every(button => button.attributes('disabled') !== undefined)).toBe(true)
    resolve(response()); await flushPromises()
    expect(manual.mock.calls[0]![0].provider).toBeUndefined()
    expect(w.get('nav button[aria-pressed="true"]').text()).toBe(zh.progress)
    w.unmount()
  })
})
