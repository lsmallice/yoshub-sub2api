<template>
  <div class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
    <label class="flex items-center gap-2 text-sm">
      <input v-model="value.enabled" type="checkbox" :disabled="disabled" :data-testid="`${prefix}-ipv6-rotation-enabled`" />
      {{ t('accountRefill.ipv6RotationEnabled') }}
    </label>
    <div v-if="value.enabled" class="grid gap-3 sm:grid-cols-2">
      <label><span class="input-label">{{ t('accountRefill.ipv6RotationInterval') }}</span><input v-model.number="value.interval_minutes" type="number" min="1" max="10080" step="1" required class="input" :disabled="disabled" :data-testid="`${prefix}-ipv6-rotation-interval`" /></label>
      <label><span class="input-label">{{ t('accountRefill.ipv6RotationPool') }}</span><select v-model="value.proxy_mode" class="input" :disabled="disabled" :data-testid="`${prefix}-ipv6-rotation-pool`"><option v-for="mode in ipv6RotationModes" :key="mode" :value="mode">{{ t(`ovhIPv6.mode.${mode}`) }}</option></select></label>
      <p v-if="value.proxy_mode === 'ovh_ipv6_same_pool'" class="input-hint sm:col-span-2">{{ t('accountRefill.ipv6RotationSamePoolHint') }}</p>
      <p v-else-if="value.proxy_mode !== 'ovh_ipv6'" class="input-hint sm:col-span-2">{{ t('accountRefill.backupPoolHint') }}</p>
    </div>
    <p class="input-hint">{{ t(prefix === 'refill' ? 'accountRefill.ipv6RotationHint' : 'accountRefill.ipv6RotationEditHint') }}</p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { AccountIPv6RotationConfig } from '@/types'
import { ipv6RotationModes } from '@/utils/accountIPv6Rotation'

defineProps<{ prefix: 'account' | 'refill'; disabled?: boolean }>()
const value = defineModel<AccountIPv6RotationConfig>({ required: true })
const { t } = useI18n()
</script>
