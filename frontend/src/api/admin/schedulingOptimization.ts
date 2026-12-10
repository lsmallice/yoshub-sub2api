import { apiClient } from '../client'

export interface SchedulingOptimizationRule {
  used_percent: number
  reduce_by: number
}

export interface SchedulingOptimizationSettings {
  enabled: boolean
  min_concurrency: number
  rules: SchedulingOptimizationRule[]
}

export interface AccountSchedulingOptimization {
  base_concurrency: number
  effective_concurrency: number
  used_percent: number | null
  reduction: number
  matched_rules: number
}

export const schedulingOptimizationAPI = {
  async get(signal?: AbortSignal) {
    return (await apiClient.get<SchedulingOptimizationSettings>('/admin/accounts/scheduling-optimization', { signal })).data
  },
  async save(settings: SchedulingOptimizationSettings) {
    return (await apiClient.put<SchedulingOptimizationSettings>('/admin/accounts/scheduling-optimization', settings)).data
  }
}
