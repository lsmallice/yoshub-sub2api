import type { RefillCatalog } from '@/api/admin/accountRefill'

export const isRefillPlanID = (plan: unknown): plan is string => typeof plan === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/.test(plan) && !['constructor', 'prototype'].includes(plan)

export function refillPlanLabel(plan: string) {
  return /^pro\d+x$/i.test(plan) ? `Pro${plan.slice(3)}` : plan
}

export function refillCatalogOptions(catalog?: RefillCatalog | null, retained: string[] = []) {
  const options = new Map<string, { plan: string; label: string; enabled: boolean; reason?: string }>()
  for (const quote of catalog?.items || []) {
    if (quote.service !== 'refill' || !isRefillPlanID(quote.plan)) continue
    const previous = options.get(quote.plan)
    options.set(quote.plan, {
      plan: quote.plan,
      label: quote.label || refillPlanLabel(quote.plan),
      enabled: !previous && quote.enabled,
      reason: quote.reason
    })
  }
  for (const plan of retained) {
    if (isRefillPlanID(plan) && !options.has(plan)) {
      options.set(plan, { plan, label: refillPlanLabel(plan), enabled: false })
    }
  }
  return [...options.values()]
}
