import { describe, expect, it } from 'vitest'
import { isRefillPlanID, refillCatalogOptions, refillPlanLabel } from '../refillPlans'

describe('refill catalog options', () => {
  it('does not turn missing provider fields into a selectable plan', () => {
    expect([undefined, null, '', 'pro50x'].filter(isRefillPlanID)).toEqual(['pro50x'])
  })
  it('keeps opaque supplier IDs, filters other services and retains removed selections', () => {
    const quote = { price: 150, price_version: 2, terms: '', enabled: true }
    const items = [
      { ...quote, service: 'refill', plan: 'pro50x', enabled: false },
      { ...quote, service: 'refill', plan: 'business-v3.2027', label: 'Business 2027' },
      { ...quote, service: 'recharge', plan: 'credit-only' },
      { ...quote, service: 'refill', plan: '../invalid' }
    ]
    expect(refillCatalogOptions({ available: 500, items }, ['saved-old-plan'])).toEqual([
      expect.objectContaining({ plan: 'pro50x', label: 'Pro50x', enabled: false }),
      expect.objectContaining({ plan: 'business-v3.2027', label: 'Business 2027', enabled: true }),
      expect.objectContaining({ plan: 'saved-old-plan', enabled: false })
    ])
    expect(refillPlanLabel('business-v3.2027')).toBe('business-v3.2027')
  })
  it('never enables duplicate catalog identities', () => {
    const item = { service: 'refill', plan: 'pro50x', price: 150, price_version: 2, terms: '', enabled: true }
    expect(refillCatalogOptions({ available: 500, items: [item, item, item] })[0]?.enabled).toBe(false)
  })
})
