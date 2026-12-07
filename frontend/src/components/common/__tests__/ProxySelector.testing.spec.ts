import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ProxySelector from '../ProxySelector.vue'
import type { Proxy } from '@/types'

const testProxy = vi.hoisted(() => vi.fn())
vi.mock('@/api/admin', () => ({ adminAPI: { proxies: { testProxy } } }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.clearAllMocks() })

async function openSelector() {
  const wrapper = mount(ProxySelector, {
    props: { modelValue: null, proxies: [1, 2].map(id => ({
      id, name: `Proxy ${id}`, host: 'localhost', port: 8080, protocol: 'http'
    } as Proxy)) },
    global: { stubs: { Icon: true } }
  })
  await wrapper.get('.select-trigger').trigger('click')
  return wrapper
}

describe('proxy connection tests', () => {
  it('does not restart an individual test when a batch is started', async () => {
    let finish!: (result: object) => void
    testProxy.mockImplementation((id: number) => id === 1
      ? new Promise(resolve => { finish = resolve })
      : Promise.resolve({ success: true, country: 'GB' }))
    const wrapper = await openSelector()
    await wrapper.findAll('.test-btn')[0].trigger('click')
    await wrapper.get('.batch-test-btn').trigger('click')
    await flushPromises()
    expect(testProxy.mock.calls.map(([id]) => id)).toEqual([1, 2])
    expect(wrapper.findAll('.test-btn')[0].attributes('disabled')).toBeDefined()
    finish({ success: true, country: 'US' })
    await flushPromises()
    expect(wrapper.text()).toContain('US')
    expect(wrapper.findAll('.test-btn')[0].attributes('disabled')).toBeUndefined()
  })

  it('shows per-proxy outcomes and allows another batch after a failure', async () => {
    testProxy.mockImplementation((id: number) => id === 1
      ? Promise.reject(new Error('offline'))
      : Promise.resolve({ success: true, country: 'GB' }))
    const wrapper = await openSelector()
    await wrapper.get('.batch-test-btn').trigger('click')
    await flushPromises()
    expect(testProxy).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('admin.proxies.testFailed')
    expect(wrapper.text()).toContain('GB')
    expect(wrapper.get('.batch-test-btn').attributes('disabled')).toBeUndefined()
    await wrapper.get('.batch-test-btn').trigger('click')
    await flushPromises()
    expect(testProxy).toHaveBeenCalledTimes(4)
  })

  it('filters options by name or host/IP case-insensitively and trims whitespace', async () => {
    const wrapper = mount(ProxySelector, {
      props: {
        modelValue: null,
        proxies: [
          { id: 1, name: 'Tokyo Node', host: '198.51.100.10', port: 8080, protocol: 'http' } as Proxy,
          { id: 2, name: 'US West', host: 'Proxy.Example.COM', port: 1080, protocol: 'socks5' } as Proxy
        ]
      },
      global: { stubs: { Icon: true } }
    })
    await wrapper.get('.select-trigger').trigger('click')

    const searchInput = wrapper.get('.select-search-input')
    await searchInput.setValue('  100.10  ')
    expect(wrapper.findAll('.select-option')).toHaveLength(2)
    expect(wrapper.text()).toContain('Tokyo Node')
    expect(wrapper.text()).not.toContain('US West')

    await searchInput.setValue('  example.com  ')
    expect(wrapper.findAll('.select-option')).toHaveLength(2)
    expect(wrapper.text()).toContain('US West')
    expect(wrapper.text()).not.toContain('Tokyo Node')

    await searchInput.setValue('tokyo')
    expect(wrapper.findAll('.select-option')).toHaveLength(2)
    expect(wrapper.text()).toContain('Tokyo Node')
    expect(wrapper.text()).not.toContain('US West')

    await searchInput.setValue('   ')
    expect(wrapper.findAll('.select-option')).toHaveLength(3)
  })
})

describe('managed IPv6 proxy selection', () => {
  const proxies = [
    { id: 1, name: 'manual', host: 'proxy.example', port: 8080, protocol: 'http' },
    { id: 2, name: 'current-ipv6', host: 'egress.internal', port: 1080, protocol: 'socks5', managed_ipv6: '2001:db8::2' },
    { id: 3, name: 'another-ipv6', host: 'egress.internal', port: 1080, protocol: 'socks5', managed_ipv6: '2001:db8::3' }
  ] as Proxy[]

  it('does not describe an assigned proxy missing from the list as direct routing', async () => {
    const wrapper = mount(ProxySelector, { props: { modelValue: 99, proxies }, global: { stubs: { Icon: true } } })
    expect(wrapper.get('.select-trigger').text()).toBe('ovhIPv6.currentProxyUnavailable')
    await wrapper.get('.select-trigger').trigger('click')
    expect(wrapper.find('.select-option-selected').exists()).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.setProps({ modelValue: null })
    expect(wrapper.get('.select-trigger').text()).toBe('admin.accounts.noProxy')
  })

  it('keeps the current IPv6 visible and hides other accounts IPv6 addresses', async () => {
    const wrapper = mount(ProxySelector, { props: { modelValue: 2, proxies }, global: { stubs: { Icon: true } } })
    expect(wrapper.get('.select-trigger').text()).toContain('2001:db8::2')
    await wrapper.get('.select-trigger').trigger('click')
    expect(wrapper.text()).toContain('manual')
    expect(wrapper.text()).toContain('current-ipv6')
    expect(wrapper.text()).not.toContain('another-ipv6')
    expect(wrapper.text()).not.toContain('egress.internal')
    await wrapper.get('.select-search-input').setValue('2001:db8::2')
    expect(wrapper.findAll('.test-btn')).toHaveLength(1)
    await wrapper.get('.select-search-input').setValue('2001:db8::3')
    expect(wrapper.findAll('.test-btn')).toHaveLength(0)
  })

  it('offers and tests only manual proxies for an unbound account', async () => {
    testProxy.mockResolvedValue({ success: true })
    const wrapper = mount(ProxySelector, { props: { modelValue: null, proxies }, global: { stubs: { Icon: true } } })
    await wrapper.get('.select-trigger').trigger('click')
    expect(wrapper.text()).toContain('manual')
    expect(wrapper.text()).not.toContain('current-ipv6')
    expect(wrapper.text()).not.toContain('another-ipv6')
    await wrapper.get('.batch-test-btn').trigger('click')
    await flushPromises()
    expect(testProxy.mock.calls.map(([id]) => id)).toEqual([1])
  })
})


describe('explicit allocation and reservations', () => {
  it('emits a mode separately from numeric proxy IDs and clears it on manual selection', async () => {
    const wrapper = mount(ProxySelector, { props: { modelValue: 1, proxyMode: '', allowAutomatic: true, proxies: [{ id: 1, name: 'manual', host: 'proxy.example', port: 8080, protocol: 'http' } as Proxy] }, global: { stubs: { Icon: true } } })
    await wrapper.get('.select-trigger').trigger('click')
    await wrapper.get('[data-proxy-mode="ovh_ipv6"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([null])
    expect(wrapper.emitted('update:proxyMode')?.at(-1)).toEqual(['ovh_ipv6'])
    await wrapper.setProps({ modelValue: null, proxyMode: 'ovh_ipv6' })
    expect(wrapper.get('.select-trigger').text()).toContain('ovhIPv6.mode.ovh_ipv6')
    await wrapper.get('.select-trigger').trigger('click')
    await wrapper.findAll('.select-option').find(item => item.text().includes('manual'))!.trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([1])
    expect(wrapper.emitted('update:proxyMode')?.at(-1)).toEqual([''])
  })

  it('only offers unused reserved addresses when explicitly permitted', async () => {
    const proxies = [
      { id: 2, name: 'reserved address', managed_ipv6: '2001:db8::2', managed_ipv6_state: 'reserved', protocol: 'socks5', port: 1080, host: 'internal' },
      { id: 3, name: 'bound address', managed_ipv6: '2001:db8::3', managed_ipv6_state: 'bound', protocol: 'socks5', port: 1080, host: 'internal' }
    ] as Proxy[]
    const wrapper = mount(ProxySelector, { props: { modelValue: null, proxies }, global: { stubs: { Icon: true } } })
    await wrapper.get('.select-trigger').trigger('click')
    expect(wrapper.text()).not.toContain('reserved address')
    await wrapper.setProps({ allowReserved: true })
    expect(wrapper.text()).toContain('reserved address')
    expect(wrapper.text()).not.toContain('bound address')
    await wrapper.findAll('.select-option').find(item => item.text().includes('reserved address'))!.trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([2])
  })
})


it('distinguishes an explicit no-proxy choice from untouched import routing', async () => {
  const wrapper = mount(ProxySelector, { props: { modelValue: null, proxyMode: '', allowAutomatic: true, proxies: [] }, global: { stubs: { Icon: true } } })
  expect(wrapper.emitted('update:proxyMode')).toBeUndefined()
  await wrapper.get('.select-trigger').trigger('click')
  await wrapper.findAll('.select-option').find(option => option.text() === 'admin.accounts.noProxy')!.trigger('click')
  expect(wrapper.emitted('update:proxyMode')?.at(-1)).toEqual(['direct'])
  expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([null])
  await wrapper.setProps({ proxyMode: 'direct' })
  await wrapper.get('.select-trigger').trigger('click')
  expect(wrapper.get('.select-option-selected').text()).toBe('admin.accounts.noProxy')
})
