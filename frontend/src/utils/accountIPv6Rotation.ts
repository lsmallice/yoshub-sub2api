import type { AccountIPv6RotationConfig } from '@/types'

export const ipv6RotationModes = ['ovh_ipv6', 'ovh_ipv6_backup', 'ovh_ipv6_next', 'ovh_ipv6_same_pool']

export function validIPv6Rotation(config: AccountIPv6RotationConfig): boolean {
  return !config.enabled || (Number.isInteger(config.interval_minutes) && config.interval_minutes >= 1 && config.interval_minutes <= 10080 && ipv6RotationModes.includes(config.proxy_mode))
}
