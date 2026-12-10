<template>
  <section :aria-busy="loading" class="space-y-2">
    <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('ovhIPv6.records') }}</h4>
    <p class="text-xs text-gray-500">{{ t('ovhIPv6.storage.recentHint') }}</p>
    <div v-if="rows.length" class="max-h-56 overflow-auto rounded-lg border border-gray-200 dark:border-dark-600">
      <table class="w-full text-left text-xs">
        <thead class="bg-gray-50 dark:bg-dark-700"><tr>
          <th class="px-3 py-2">IPv6</th><th class="px-3 py-2">{{ t('ovhIPv6.retiredAt') }}</th>
        </tr></thead>
        <tbody><tr v-for="row in rows" :key="row.id" class="border-t border-gray-100 dark:border-dark-700">
          <td class="break-all px-3 py-2 font-mono">{{ row.address }}</td>
          <td class="px-3 py-2">{{ new Date(row.retired_at).toLocaleString(locale) }}</td>
        </tr></tbody>
      </table>
    </div>
    <p v-else-if="!error" class="text-xs text-gray-500" role="status">{{ t(loading ? 'ovhIPv6.loading' : 'ovhIPv6.emptyRecords') }}</p>
    <p v-if="error" role="alert" class="text-xs text-red-600">{{ error }}</p>
    <button v-if="more || error" type="button" class="btn btn-secondary px-2 py-1 text-xs" :disabled="loading" @click="load">
      {{ t(error ? 'ovhIPv6.refresh' : 'ovhIPv6.moreRecords') }}
    </button>
  </section>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ovhIPv6API, type OvhPool, type Retirement } from '@/api/admin/ovhIPv6'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{ pool: OvhPool }>()
const { t, locale } = useI18n()
const rows = ref<Retirement[]>([])
const loading = ref(false)
const error = ref('')
const more = ref(false)
const controller = new AbortController()

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const page = await ovhIPv6API.retirements(rows.value.at(-1)?.id ?? 0, props.pool, controller.signal)
    if (controller.signal.aborted) return
    rows.value.push(...page)
    more.value = page.length === 50
  } catch (cause) {
    if (!controller.signal.aborted) error.value = extractApiErrorMessage(cause, t('ovhIPv6.loadFailed'))
  } finally {
    loading.value = false
  }
}

onMounted(load)
onUnmounted(() => controller.abort())
</script>
