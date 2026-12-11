import { beforeEach, describe, expect, it, vi } from 'vitest'
import { accountRefillAPI } from '../accountRefill'

const { get, post, put } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, post, put } }))

describe('refill delivery download transport', () => {
  beforeEach(() => { get.mockReset(); post.mockReset(); put.mockReset() })

  it('reads LL catalog and saves the group connection without purchasing', async () => {
    get.mockResolvedValue({ data: { products: [] } }); put.mockResolvedValue({ data: {} })
    await accountRefillAPI.llProducts(7)
    expect(get).toHaveBeenCalledWith('/admin/accounts/refill/ll/products', { params: { group_id: 7 }, timeout: 65000 })
    await accountRefillAPI.configureLL(7, 'https://market.example.test', 'mk_fixture', 'self', 3)
    expect(put).toHaveBeenCalledWith('/admin/accounts/refill/ll', { base_url: 'https://market.example.test', api_token: 'mk_fixture', funding_mode: 'self', revision: 3 }, { params: { group_id: 7 }, timeout: 65000 })
    expect(post).not.toHaveBeenCalled()
  })

  it('scopes Fendudu catalog, configuration and original-order reconciliation to the selected group', async () => {
    get.mockResolvedValue({ data: { products: [{ product: 'new-category' }] } })
    expect(await accountRefillAPI.fenduduProducts(7)).toEqual({ products: [{ product: 'new-category' }] })
    expect(get).toHaveBeenCalledWith('/admin/accounts/refill/fendudu/products', { params: { group_id: 7 }, timeout: 40000 })
    expect(post).not.toHaveBeenCalled()
    put.mockResolvedValue({ data: {} })
    await accountRefillAPI.configureFendudu(7, 'rvak_fixture', 'connection', 3)
    expect(put).toHaveBeenCalledWith('/admin/accounts/refill/fendudu', { api_token: 'rvak_fixture', connection_id: 'connection', revision: 3 }, { params: { group_id: 7 }, timeout: 70000 })
    post.mockResolvedValue({ data: {} })
    await accountRefillAPI.reconcileFendudu('local/order', 7, 'supplier')
    expect(post).toHaveBeenCalledWith('/admin/accounts/refill/jobs/local%2Forder/fendudu-reconcile', { supplier_id: 'supplier' }, { params: { group_id: 7 }, timeout: 40000 })
  })

  it('confirms a group-scoped scheduling release without dismissing or purchasing', async () => {
    post.mockResolvedValue({ data: { jobs: [] } })
    await accountRefillAPI.releaseScheduling('local/order', 7)
    expect(post).toHaveBeenCalledWith('/admin/accounts/refill/jobs/local%2Forder/release-scheduling', { confirm_continue: true }, { params: { group_id: 7 } })
  })

  it('preserves the raw JSON file and parses error envelopes for shared auth handling', async () => {
    const raw = '{ "type":"sub2api-data", "version":1, "proxies":[], "future_id":1234567890123456789, "accounts":[{"platform":"openai","type":"oauth","credentials":{"access_token":"fixture"}}] }'
    get.mockResolvedValue({ data: raw })
    expect(await accountRefillAPI.download('local/order', 7)).toBe(raw)
    expect(get).toHaveBeenCalledWith('/admin/accounts/refill/jobs/local%2Forder/delivery', expect.objectContaining({ params: { group_id: 7 }, timeout: 60000 }))
    const transform = get.mock.calls[0]![1].transformResponse[0]
    expect(transform(raw)).toBe(raw)
    const error = { code: 403, reason: 'STEP_UP_REQUIRED', message: 'verification required' }
    expect(transform(JSON.stringify(error))).toEqual(error)
  })

  it.each([
    '<!doctype html><html>proxy unavailable</html>', '', '{broken', 'null', '[]', '{}',
    '{"code":0,"data":null}',
    '{"proxies":[],"accounts":[{"platform":"openai","type":"oauth","credentials":{"access_token":" "}}]}',
    '{"type":"cpa","proxies":[],"accounts":[{"platform":"openai","type":"oauth","credentials":{"access_token":"fixture"}}]}',
    '{"version":999,"proxies":[],"accounts":[{"platform":"openai","type":"oauth","credentials":{"access_token":"fixture"}}]}',
    '{"accounts":[{"platform":"openai","type":"oauth","credentials":{"access_token":"fixture"}}]}'
  ])('rejects an invalid successful response instead of downloading it: %s', async raw => {
    get.mockResolvedValue({ data: raw })
    await expect(accountRefillAPI.download('order-1', 7)).rejects.toThrow('JSON')
  })
})
