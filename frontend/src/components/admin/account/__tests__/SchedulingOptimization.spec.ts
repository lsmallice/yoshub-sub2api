import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SchedulingOptimization from '../SchedulingOptimization.vue'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import CapacityBadge from '@/components/account/CapacityBadge.vue'
import type { Account } from '@/types'

const { get, save, auth } = vi.hoisted(() => ({ get: vi.fn(), save: vi.fn(), auth: { isReadOnlyAdmin: false } }))
vi.mock('@/api/admin/schedulingOptimization', () => ({ schedulingOptimizationAPI: { get, save } }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string, values?: Record<string, unknown>) => key + (values ? JSON.stringify(values) : '') }) }))

function mountControl() {
  return mount(SchedulingOptimization, { global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' } } } })
}
async function open() {
  const wrapper = mountControl()
  await wrapper.get('[data-testid="open-scheduling-optimization"]').trigger('click')
  await flushPromises()
  return wrapper
}

describe('7D scheduling optimization', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    auth.isReadOnlyAdmin = false
    get.mockResolvedValue({ enabled: true, min_concurrency: 1, rules: [{ used_percent: 90, reduce_by: 10 }, { used_percent: 95, reduce_by: 20 }] })
    save.mockResolvedValue({})
  })

  it('previews cumulative limits and saves rules, not preview values', async () => {
    const w = await open()
    const preview = () => w.get('[data-testid="optimization-preview"]').text()
    expect(preview()).toContain('100')
    expect(preview()).toContain('70')
    await w.get('[data-testid="add-optimization-rule"]').trigger('click')
    expect(w.findAll('[data-testid="optimization-rule"]')).toHaveLength(3)
    expect(preview()).toContain('60')
    await w.get('[data-testid="preview-base"]').setValue(20)
    expect(preview()).not.toContain('70')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save).toHaveBeenCalledWith({ enabled: true, min_concurrency: 1, rules: [
      { used_percent: 80, reduce_by: 10 }, { used_percent: 90, reduce_by: 10 }, { used_percent: 95, reduce_by: 20 }
    ] })
    expect(w.emitted('changed')).toHaveLength(1)
    w.unmount()
  })

  it('supports deleting rules and disabling with no rules', async () => {
    const w = await open()
    for (let i = 0; i < 2; i++) await w.findAll('[data-testid="remove-optimization-rule"]')[0].trigger('click')
    await w.get('form').trigger('submit'); expect(save).not.toHaveBeenCalled()
    await w.get('[data-testid="optimization-enabled"]').setValue(false)
    await w.get('form').trigger('submit'); await flushPromises()
    expect(save).toHaveBeenCalledWith({ enabled: false, min_concurrency: 1, rules: [] })
    w.unmount()
  })

  it.each([
    ['rule-threshold', 0], ['rule-threshold', 101], ['rule-threshold', 95],
    ['rule-reduction', 0], ['rule-reduction', 1.5], ['rule-reduction', ''],
    ['optimization-minimum', 0], ['optimization-minimum', 1000001]
  ])('rejects invalid %s = %s', async (selector, value) => {
    const w = await open()
    await w.get(`[data-testid="${selector}"]`).setValue(value)
    await w.get('form').trigger('submit')
    expect(save).not.toHaveBeenCalled()
    expect(w.get('[role="alert"]').exists()).toBe(true)
    w.unmount()
  })

  it('keeps save disabled after a failed load and can retry', async () => {
    get.mockRejectedValueOnce(new Error('offline'))
    const w = await open()
    await w.get('form').trigger('submit')
    expect(save).not.toHaveBeenCalled()
    expect(w.findAll('[data-testid="optimization-rule"]')).toHaveLength(0)
    await w.get('[role="alert"] button').trigger('click'); await flushPromises()
    expect(w.findAll('[data-testid="optimization-rule"]')).toHaveLength(2)
    w.unmount()
  })

  it('preserves edits after a failed save', async () => {
    save.mockRejectedValue(new Error('offline'))
    const w = await open()
    await w.get('[data-testid="rule-reduction"]').setValue(17)
    await w.get('form').trigger('submit'); await flushPromises()
    expect(w.get<HTMLInputElement>('[data-testid="rule-reduction"]').element.value).toBe('17')
    expect(w.find('[role="alert"]').exists()).toBe(true)
    expect(w.emitted('changed')).toBeUndefined()
    w.unmount()
  })

  it('allows readonly inspection but never saves', async () => {
    auth.isReadOnlyAdmin = true
    const w = await open()
    expect(w.get('fieldset').attributes('disabled')).toBeDefined()
    expect(w.find('[data-testid="save-scheduling-optimization"]').exists()).toBe(false)
    await w.get('form').trigger('submit')
    expect(save).not.toHaveBeenCalled()
    w.unmount()
  })

  it('ignores stale reads when closed and reopened', async () => {
    let resolveFirst!: (value: unknown) => void
    get.mockImplementationOnce(() => new Promise(resolve => { resolveFirst = resolve }))
    const w = mountControl()
    await w.get('[data-testid="open-scheduling-optimization"]').trigger('click')
    const buttons = w.get('form').findAll('button')
    await buttons[buttons.length - 2].trigger('click')
    await w.get('[data-testid="open-scheduling-optimization"]').trigger('click'); await flushPromises()
    resolveFirst({ enabled: false, min_concurrency: 90, rules: [] }); await flushPromises()
    expect(w.get<HTMLInputElement>('[data-testid="optimization-minimum"]').element.value).toBe('1')
    expect(w.findAll('[data-testid="optimization-rule"]')).toHaveLength(2)
    w.unmount()
  })
})

it('shows the effective account capacity and restores the base when disabled', async () => {
  const w = mount(AccountCapacityCell, { props: {
    account: { concurrency: 100, current_concurrency: 75, platform: 'openai', type: 'oauth' } as Account,
    optimization: { base_concurrency: 100, effective_concurrency: 70, used_percent: 95, reduction: 30, matched_rules: 2 }
  } })
  expect(w.text()).toContain('70')
  expect(w.get('[data-testid="optimized-capacity"]').text()).toContain('30')
  await w.setProps({ optimization: undefined })
  expect(w.find('[data-testid="optimized-capacity"]').exists()).toBe(false)
  expect(w.text()).toContain('100')
  w.unmount()
})

it('shows emergency capacity without 7D optimization and restores normal capacity after delivery', async () => {
  const w = mount(AccountCapacityCell, { props: {
    account: { concurrency: 100, current_concurrency: 110, platform: 'openai', type: 'oauth' } as Account,
    capacity: { normal_concurrency: 100, effective_concurrency: 120, emergency_groups: [{ group_id: 2, concurrency: 120, effective_concurrency: 120 }] }
  } })
  expect(w.getComponent(CapacityBadge).props('max')).toBe(120)
  expect(w.getComponent(CapacityBadge).props('colorClass')).not.toContain('bg-red')
  expect(w.get('[data-testid="emergency-capacity"]').text()).toContain('100')
  expect(w.get('[data-testid="emergency-capacity"]').attributes('title')).toContain('#2: 120')
  await w.setProps({ capacity: { normal_concurrency: 100, effective_concurrency: 100 } })
  expect(w.getComponent(CapacityBadge).props('max')).toBe(100)
  expect(w.getComponent(CapacityBadge).props('colorClass')).toContain('bg-red')
  expect(w.find('[data-testid="emergency-capacity"]').exists()).toBe(false)
  w.unmount()
})

it('displays emergency limits after 7D reduction without adding multiple groups', () => {
  const w = mount(AccountCapacityCell, { props: {
    account: { concurrency: 100, current_concurrency: 80, platform: 'openai', type: 'oauth' } as Account,
    capacity: { normal_concurrency: 70, effective_concurrency: 90, emergency_groups: [
      { group_id: 2, concurrency: 120, effective_concurrency: 90 },
      { group_id: 7, concurrency: 110, effective_concurrency: 80 }
    ] },
    optimization: { base_concurrency: 120, effective_concurrency: 90, used_percent: 95, reduction: 30, matched_rules: 2 }
  } })
  expect(w.getComponent(CapacityBadge).props('max')).toBe(90)
  expect(w.get('[data-testid="emergency-capacity"]').text()).toContain('70')
  expect(w.get('[data-testid="emergency-capacity"]').attributes('title')).toContain('#7: 80')
  expect(w.get('[data-testid="optimized-capacity"]').text()).toContain('120')
  w.unmount()
})
