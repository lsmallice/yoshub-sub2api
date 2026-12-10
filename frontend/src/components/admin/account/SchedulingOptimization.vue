<template>
  <button type="button" class="btn btn-secondary" data-testid="open-scheduling-optimization" @click="open">
    {{ t(`${prefix}.title`) }}
  </button>
  <BaseDialog :show="show" :title="t(`${prefix}.title`)" width="wide" @close="close">
    <form class="space-y-5" :aria-busy="loading || saving" @submit.prevent="save">
      <p class="text-sm leading-6 text-gray-500 dark:text-gray-400">{{ t(`${prefix}.description`) }}</p>
      <p v-if="loading" role="status" class="text-sm text-gray-500">{{ t('common.loading') }}</p>
      <div v-if="error" role="alert" class="rounded-lg bg-red-50 p-3 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300">
        {{ error }}
        <button v-if="!loaded" type="button" class="ml-2 underline" :disabled="loading" @click="open">{{ t('common.tryAgain') }}</button>
      </div>

      <fieldset v-if="loaded" class="space-y-5" :disabled="saving || authStore.isReadOnlyAdmin">
        <label class="flex cursor-pointer items-center justify-between gap-4 rounded-xl border border-gray-200 p-4 dark:border-dark-600">
          <span>
            <span class="block text-sm font-medium text-gray-900 dark:text-gray-100">{{ t(`${prefix}.enabled`) }}</span>
            <span class="mt-1 block text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(`${prefix}.enabledHint`) }}</span>
          </span>
          <input v-model="enabled" type="checkbox" role="switch" :aria-checked="enabled" data-testid="optimization-enabled" class="h-5 w-5 shrink-0 accent-primary-600" />
        </label>

        <div class="space-y-3">
          <div class="flex items-center justify-between gap-2">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-gray-100">{{ t(`${prefix}.rules`) }}</h3>
            <button type="button" class="btn btn-secondary btn-sm" data-testid="add-optimization-rule" :disabled="rules.length >= 100" @click="addRule">{{ t(`${prefix}.addRule`) }}</button>
          </div>
          <p v-if="!rules.length" class="rounded-lg border border-dashed border-gray-300 p-4 text-sm text-gray-500 dark:border-dark-600">{{ t(`${prefix}.empty`) }}</p>
          <div v-for="(rule, index) in rules" :key="rule.id" class="grid grid-cols-[1fr_1fr_auto] items-end gap-2 sm:gap-3" data-testid="optimization-rule">
            <label class="min-w-0">
              <span class="input-label">{{ t(`${prefix}.threshold`) }}</span>
              <div class="relative">
                <input v-model.number="rule.used_percent" type="number" min="0" max="100" step="any" required class="input pr-8" data-testid="rule-threshold" :aria-label="t(`${prefix}.thresholdLabel`, { index: index + 1 })" />
                <span class="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm text-gray-400">%</span>
              </div>
            </label>
            <label class="min-w-0">
              <span class="input-label">{{ t(`${prefix}.reduction`) }}</span>
              <input v-model.number="rule.reduce_by" type="number" min="1" max="1000000" step="1" required class="input" data-testid="rule-reduction" :aria-label="t(`${prefix}.reductionLabel`, { index: index + 1 })" />
            </label>
            <button type="button" class="btn btn-secondary h-[42px] px-3" data-testid="remove-optimization-rule" :aria-label="t(`${prefix}.removeLabel`, { index: index + 1 })" @click="rules.splice(index, 1)">{{ t('common.delete') }}</button>
          </div>
          <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(`${prefix}.cumulativeHint`) }}</p>
        </div>

        <label class="block max-w-xs">
          <span class="input-label">{{ t(`${prefix}.minimum`) }}</span>
          <input v-model.number="minimum" type="number" min="1" max="1000000" step="1" required class="input" data-testid="optimization-minimum" />
          <span class="mt-1 block text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(`${prefix}.minimumHint`) }}</span>
        </label>
      </fieldset>

      <p v-if="loaded && validationError" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ validationError }}</p>
      <div v-if="loaded && !validationError" class="rounded-xl bg-gray-50 p-4 dark:bg-dark-800">
        <label class="flex flex-wrap items-center gap-2 text-sm font-medium text-gray-700 dark:text-gray-200">
          {{ t(`${prefix}.preview`) }}
          <input v-model.number="previewBase" type="number" min="1" max="1000000" step="1" class="input w-24" data-testid="preview-base" />
        </label>
        <div v-if="validPreviewBase" class="mt-3 flex flex-wrap items-center gap-2" data-testid="optimization-preview" aria-live="polite">
          <span class="font-mono text-lg font-semibold text-gray-900 dark:text-gray-100">{{ previewBase }}</span>
          <template v-for="step in preview" :key="step.percent">
            <span aria-hidden="true" class="text-gray-400">→</span>
            <span class="rounded-lg border border-gray-200 bg-white px-3 py-2 dark:border-dark-600 dark:bg-dark-700">
              <span class="block text-xs text-gray-500 dark:text-gray-400">{{ t(`${prefix}.previewAt`, { percent: step.percent }) }}</span>
              <span class="font-mono text-lg font-semibold text-gray-900 dark:text-gray-100">{{ step.limit }}</span>
            </span>
          </template>
        </div>
        <p v-if="!enabled" class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t(`${prefix}.previewDisabled`) }}</p>
      </div>

      <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(`${prefix}.scope`) }}</p>
      <div class="flex justify-end gap-3 border-t border-gray-200 pt-4 dark:border-dark-600">
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="close">{{ t('common.close') }}</button>
        <button v-if="!authStore.isReadOnlyAdmin" type="submit" class="btn btn-primary" data-testid="save-scheduling-optimization" :disabled="loading || saving || !loaded || !!validationError">{{ saving ? t('common.saving') : t('common.save') }}</button>
      </div>
    </form>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { schedulingOptimizationAPI, type SchedulingOptimizationRule } from '@/api/admin/schedulingOptimization'
import { useAuthStore } from '@/stores/auth'
import { extractApiErrorMessage } from '@/utils/apiError'

const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const authStore = useAuthStore()
const prefix = 'admin.accounts.schedulingOptimization'
const show = ref(false), loading = ref(false), saving = ref(false), loaded = ref(false), error = ref('')
const enabled = ref(false), minimum = ref(1), previewBase = ref(100)
const rules = ref<(SchedulingOptimizationRule & { id: number })[]>([])
let nextID = 0, generation = 0
let controller: AbortController | undefined

const positiveInteger = (value: number) => Number.isInteger(value) && value >= 1 && value <= 1000000
const validationError = computed(() => {
  if (!positiveInteger(minimum.value)) return t(`${prefix}.invalidMinimum`)
  if (rules.value.length > 100 || (enabled.value && !rules.value.length)) return t(`${prefix}.invalidCount`)
  const seen = new Set<number>()
  for (const rule of rules.value) {
    if (!Number.isFinite(rule.used_percent) || rule.used_percent <= 0 || rule.used_percent > 100) return t(`${prefix}.invalidThreshold`)
    if (!positiveInteger(rule.reduce_by)) return t(`${prefix}.invalidReduction`)
    if (seen.has(rule.used_percent)) return t(`${prefix}.duplicateThreshold`)
    seen.add(rule.used_percent)
  }
  return ''
})
const validPreviewBase = computed(() => positiveInteger(previewBase.value))
const preview = computed(() => {
  if (validationError.value || !validPreviewBase.value) return []
  let limit = previewBase.value
  const floor = Math.min(limit, minimum.value)
  return [...rules.value].sort((a, b) => a.used_percent - b.used_percent).map(rule => {
    limit = Math.max(floor, limit - rule.reduce_by)
    return { percent: rule.used_percent, limit }
  })
})

function addRule() {
  if (rules.value.length < 100) rules.value.push({ id: nextID++, used_percent: 80, reduce_by: 10 })
}
function close() {
  if (saving.value) return
  show.value = false
  generation++
  controller?.abort()
}
async function open() {
  if (saving.value) return
  controller?.abort()
  controller = new AbortController()
  const current = ++generation
  show.value = true; loading.value = true; loaded.value = false; error.value = ''
  try {
    const data = await schedulingOptimizationAPI.get(controller.signal)
    if (current !== generation) return
    enabled.value = data.enabled
    minimum.value = data.min_concurrency
    rules.value = data.rules.map(rule => ({ ...rule, id: nextID++ }))
    loaded.value = true
  } catch (cause) {
    if (current === generation) error.value = extractApiErrorMessage(cause, t(`${prefix}.loadFailed`))
  } finally { if (current === generation) loading.value = false }
}
async function save() {
  if (authStore.isReadOnlyAdmin || !loaded.value || loading.value || saving.value || validationError.value) return
  saving.value = true; error.value = ''
  try {
    await schedulingOptimizationAPI.save({
      enabled: enabled.value,
      min_concurrency: minimum.value,
      rules: rules.value.map(({ used_percent, reduce_by }) => ({ used_percent, reduce_by })).sort((a, b) => a.used_percent - b.used_percent)
    })
    show.value = false
    emit('changed')
  } catch (cause) { error.value = extractApiErrorMessage(cause, t(`${prefix}.saveFailed`)) }
  finally { saving.value = false }
}
onUnmounted(() => { generation++; controller?.abort() })
</script>
