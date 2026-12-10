<template>
  <div class="mt-3 space-y-2 border-t border-gray-200 pt-3 dark:border-dark-700">
    <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
      <div class="flex items-center gap-3">
        <span class="text-sm font-medium text-gray-900 dark:text-white">{{ t('ovhIPv6.backupAuto') }}</span>
        <OvhIPv6Switch :label="t('ovhIPv6.backupAuto')" :enabled="status?.enabled ?? false"
          :disabled="loading || saving || !status || (!status.enabled && !status.available)" @toggle="toggle" />
        <span class="text-xs text-gray-500 dark:text-gray-400" aria-live="polite">{{ stateLabel }}</span>
      </div>
      <div v-if="status" class="flex flex-wrap items-center gap-3 text-xs text-gray-500 dark:text-gray-400">
        <span v-if="status.prefix" class="break-all">{{ t('ovhIPv6.prefix') }}: <code>{{ status.prefix }}</code></span>
        <span>{{ status.available ? t('ovhIPv6.bound', { count: status.bound }) : t('ovhIPv6.unavailable') }}</span>
      </div>
      <div class="ml-auto flex items-center gap-3">
        <button type="button" class="btn btn-secondary px-3 py-1.5 text-xs" aria-haspopup="dialog"
          data-testid="open-backup-history" @click="visible = true">{{ t('ovhIPv6.records') }}</button>
        <button type="button" class="rounded p-1 text-gray-500 hover:text-primary-600 disabled:opacity-50"
          :aria-label="t('ovhIPv6.refresh')" :title="t('ovhIPv6.refresh')" :disabled="saving || loading" @click="load">
          <Icon name="refresh" size="sm" :class="loading ? 'animate-spin' : ''" />
        </button>
      </div>
    </div>
    <p v-if="error" role="alert" class="text-xs text-red-600">{{ error }}</p>
    <OvhIPv6StorageDialog :show="visible" pool="backup" @close="visible = false" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ovhIPv6API, type OvhIPv6Status } from '@/api/admin/ovhIPv6'
import Icon from '@/components/icons/Icon.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import OvhIPv6Switch from './OvhIPv6Switch.vue'
import OvhIPv6StorageDialog from './OvhIPv6StorageDialog.vue'

const { t } = useI18n()
const status = ref<OvhIPv6Status | null>(null)
const loading = ref(false)
const saving = ref(false)
const visible = ref(false)
const error = ref('')
const stateLabel = computed(() => {
  if (saving.value) return t('ovhIPv6.saving')
  if (loading.value) return t('ovhIPv6.loading')
  if (!status.value) return '—'
  return t(status.value.enabled ? 'ovhIPv6.enabled' : 'ovhIPv6.disabled')
})

async function load() {
  if (loading.value || saving.value) return
  loading.value = true
  error.value = ''
  try {
    status.value = await ovhIPv6API.getBackup()
  } catch (cause) {
    error.value = extractApiErrorMessage(cause, t('ovhIPv6.loadFailed'))
  } finally {
    loading.value = false
  }
}

async function toggle() {
  if (!status.value || saving.value || loading.value) return
  saving.value = true
  error.value = ''
  try {
    status.value = await ovhIPv6API.setBackup(!status.value.enabled)
  } catch (cause) {
    error.value = extractApiErrorMessage(cause, t('ovhIPv6.saveFailed'))
  } finally {
    saving.value = false
  }
}
onMounted(load)
</script>
