<template>
  <BaseDialog :show="show" :title="t('accountRefill.title')" width="extra-wide" :close-on-escape="!busy" :show-close-button="!busy" @close="close">
    <div v-if="loading" class="py-12 text-center" role="status">{{ t('common.loading') }}</div>
    <div v-else-if="view && form" class="space-y-5">
      <label class="block"><span class="input-label">{{ t('accountRefill.ruleGroup') }}</span>
        <select :value="selectedGroup" class="input" data-testid="refill-rule-group" :disabled="busy || dirty || llDirty || muzeDirty || fenduduDirty || !!supplier558669Token || !!manualPending" @change="switchGroup(Number(($event.target as HTMLSelectElement).value))">
          <option :value="0" disabled>{{ t('accountRefill.chooseGroup') }}</option>
          <option v-for="group in ruleGroups" :key="group.id" :value="group.id">{{ group.name }} (#{{ group.id }}) · {{ t(view.rules?.find(r => r.group_id === group.id)?.enabled ? 'accountRefill.ruleOn' : 'accountRefill.ruleOff') }}</option>
        </select>
        <span class="input-hint">{{ t(dirty ? 'accountRefill.groupSaveFirst' : 'accountRefill.groupRulesHint') }}</span>
      </label>
      <RefillSupplierBalances :view="view" />
      <div class="rounded-lg bg-gray-50 px-4 py-3 text-sm dark:bg-dark-800" aria-live="polite">{{ view.message || t('accountRefill.unconfigured') }}</div>
      <nav ref="tabsNav" class="flex gap-1 overflow-x-auto border-b border-gray-200 dark:border-dark-700" :aria-label="t('accountRefill.title')">
        <button v-for="tab in tabs" :key="tab" type="button" class="whitespace-nowrap border-b-2 px-4 py-3 text-sm" :class="activeTab === tab ? 'border-primary-500 text-primary-600 dark:text-primary-400' : 'border-transparent text-gray-500'" :aria-pressed="activeTab === tab" :disabled="busy" @click="activeTab = tab">{{ t(`accountRefill.${tab}`) }}</button>
      </nav>
      <ImportSchedulingThreshold v-if="activeTab === 'rules'" :disabled="busy" />
      <form v-admin-read-only-form id="refill-settings" class="space-y-5" @submit.prevent="save" @invalid.capture.prevent="revealInvalidField">
        <fieldset :disabled="busy" class="space-y-5">
          <div v-show="activeTab === 'connection'" data-refill-tab="connection" class="space-y-5">
            <label class="block"><span class="input-label">{{ t('accountRefill.token') }} · {{ t(view.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</span>
              <input v-model="token" type="password" autocomplete="new-password" class="input" placeholder="rst_…" data-testid="refill-token" />
              <span class="input-hint">{{ t('accountRefill.tokenHint') }}</span>
            </label>
            <dl class="grid gap-4 rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800 sm:grid-cols-2">
              <div><dt class="text-gray-500">{{ t('accountRefill.keyLabel') }}</dt><dd class="mt-1">{{ view.key ? `${view.key.label} / ${view.key.scope}` : t('accountRefill.unknown') }}</dd></div>
              <div><dt class="text-gray-500">{{ t('accountRefill.keyExpiry') }}</dt><dd class="mt-1">{{ date(view.key?.expires_at) }} <span :class="keyDays !== null && keyDays < 7 ? 'text-amber-600' : 'text-gray-500'">{{ keyRemaining }}</span></dd></div>
            </dl>
            <div><p class="input-label">{{ t('accountRefill.deliveryGroups') }}</p><div class="grid gap-3 sm:grid-cols-2"><label v-for="group in openAIGroups" :key="group.id" class="flex items-center gap-2 rounded-lg border border-gray-200 p-3 text-sm dark:border-dark-700"><input v-model="form.delivery_group_ids" type="checkbox" :value="group.id" :disabled="group.id === form.group_id" />{{ group.name }} (#{{ group.id }})</label></div><p class="input-hint">{{ t('accountRefill.groupsHint') }}</p></div>
            <p class="rounded-lg bg-primary-50 p-4 text-sm leading-6 text-primary-800 dark:bg-primary-900/20 dark:text-primary-200">{{ t('accountRefill.importHint', { minutes: form.import_expiry_grace_minutes }) }}</p>
          </div>
          <div v-show="activeTab === 'rules'" data-refill-tab="rules" class="space-y-5">
            <div v-if="view.muze?.token_configured" class="space-y-2 rounded-lg border border-gray-200 p-4 text-xs dark:border-dark-700" data-testid="muze-catalog-settings">
              <div class="flex flex-wrap items-center gap-3">
                <span>Muze · {{ t('accountRefill.muzeUpdated') }} {{ date(view.muze.checked_at) }}</span>
                <button type="button" class="text-primary-600 underline" :disabled="catalogBusy || busy || muzeDirty" data-testid="muze-rules-refresh" @click="refreshMuzeCatalog">{{ t('accountRefill.muzeRefresh') }}</button>
                <span v-if="catalogError" role="alert" class="text-amber-700">{{ catalogError }}</span>
              </div>
              <p class="leading-5 text-gray-500">{{ t('accountRefill.muzeDynamicCatalogHint') }}</p>
            </div>
            <div v-if="view.fendudu?.token_configured" class="flex flex-wrap items-center gap-3 text-xs">
              <span>{{ t('accountRefill.fenduduName') }} · {{ t('accountRefill.fenduduUpdated') }} {{ date(view.fendudu.checked_at) }}</span>
              <button type="button" class="text-primary-600 underline" :disabled="fenduduCatalogBusy || busy || fenduduDirty" data-testid="fendudu-rules-refresh" @click="refreshFenduduCatalog">{{ t('accountRefill.fenduduRefresh') }}</button>
              <span v-if="fenduduCatalogError" role="alert" class="text-amber-700">{{ fenduduCatalogError }}</span>
            </div>
            <div class="flex flex-wrap gap-6"><label class="flex items-center gap-2 text-sm"><input v-model="form.enabled" type="checkbox" data-testid="refill-enabled" />{{ t('accountRefill.enabled') }}</label><label class="flex items-center gap-2 text-sm"><input v-model="form.monitor_enabled" type="checkbox" />{{ t('accountRefill.monitor_enabled') }}</label></div>
            <p class="text-sm leading-6 text-amber-700 dark:text-amber-300">{{ t('accountRefill.enableHint') }}</p>
            <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <label class="flex items-center gap-2 text-sm font-medium"><input v-model="form.immediate_failure_retry" type="checkbox" data-testid="refill-immediate-failure-retry" />{{ t('accountRefill.immediateFailureRetry') }}</label>
              <p class="mt-2 text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('accountRefill.immediateFailureRetryHint') }}</p>
            </div>
            <div v-if="form.emergency_concurrency" class="space-y-2 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <label class="flex items-center gap-2 text-sm font-medium">
                <input v-model="form.emergency_concurrency.enabled" type="checkbox" data-testid="refill-emergency-enabled" />{{ t('accountRefill.emergencyEnabled') }}
              </label>
              <label v-if="form.emergency_concurrency.enabled" class="block max-w-xs">
                <span class="input-label">{{ t('accountRefill.emergencyLimit') }}</span>
                <input v-model.number="form.emergency_concurrency.limit" type="number" min="1" max="10000" step="1" required class="input" data-testid="refill-emergency-limit" />
              </label>
              <p class="input-hint">{{ t('accountRefill.emergencyHint') }}</p>
              <p v-if="view.emergency_since" class="text-sm text-amber-700 dark:text-amber-300" role="status" data-testid="refill-emergency-active">{{ t('accountRefill.emergencyActive', { limit: view.config.emergency_concurrency?.limit, time: date(view.emergency_since) }) }}</p>
            </div>
            <div class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <label class="flex items-center gap-2 text-sm font-medium"><input v-model="form.timeout_retry_enabled" type="checkbox" data-testid="refill-timeout-retry-enabled" />{{ t('accountRefill.timeoutRetryEnabled') }}</label>
              <label class="block sm:max-w-xs"><span class="input-label">{{ t('accountRefill.timeoutRetryMinutes') }}</span><input v-model.number="form.timeout_retry_minutes" type="number" min="1" max="1440" step="1" required class="input" data-testid="refill-timeout-retry-minutes" /></label>
              <label class="flex items-center gap-2 text-sm"><input v-model="form.timeout_retry_notify" type="checkbox" data-testid="refill-timeout-retry-notify" />{{ t('accountRefill.timeoutRetryNotify') }}</label>
              <p class="text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('accountRefill.timeoutRetryNotifyHint') }}</p>
              <p class="text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('accountRefill.timeoutRetryHint') }}</p>
            </div>
            <div v-if="form.muze_fallback" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700" data-testid="refill-muze-fallback">
              <div class="grid gap-3 sm:grid-cols-2">
              <label class="block"><span class="input-label">{{ t('accountRefill.primarySupplier') }}</span>
                <select v-model="form.primary_provider" class="input" data-testid="refill-primary-provider">
                  <option value="1208">1208</option><option value="muze">Muze</option><option value="fendudu">{{ t('accountRefill.fenduduName') }}</option><option value="558669">558669</option><option value="ll">LL</option>
                </select>
              </label>
              <label v-if="!form.rotation_enabled" class="block"><span class="input-label">{{ t('accountRefill.primaryPlan') }}</span><select v-model="form.plan" class="input" data-testid="refill-plan"><option v-for="item in planOptions(form.primary_provider, form.plan)" :key="item.plan" :value="item.plan" :disabled="!item.enabled">{{ planOptionLabel(item) }}</option></select></label>
              </div>
              <div class="grid gap-3 sm:grid-cols-2">
              <label class="block"><span class="input-label">{{ t('accountRefill.backupSupplier') }}</span>
                <select v-model="form.muze_fallback.provider" class="input" data-testid="refill-backup-provider">
                  <option value="">{{ t('accountRefill.legacyBackup') }}</option><option value="1208">1208</option><option value="muze">Muze</option><option value="fendudu">{{ t('accountRefill.fenduduName') }}</option><option value="558669">558669</option><option value="ll">LL</option>
                </select>
              </label>
              <label class="block"><span class="input-label">{{ t('accountRefill.backupPlan') }}</span><select v-model="form.muze_fallback.plan" class="input" data-testid="refill-backup-plan"><option v-for="item in backupPlans" :key="item.plan" :value="item.plan" :disabled="!item.enabled">{{ planOptionLabel(item) }}</option></select></label>
              </div>
              <label class="flex items-center gap-2 text-sm font-medium"><input v-model="form.muze_fallback.enabled" type="checkbox" data-testid="refill-muze-fallback-enabled" />{{ form.rotation_enabled ? t('accountRefill.rotationFallback') : t('accountRefill.fallbackEnabled', { provider: backupName }) }}</label>
              <div class="grid gap-3 sm:grid-cols-2">
                <label class="block"><span class="input-label">{{ t('accountRefill.fallbackFailures') }}</span><input v-model.number="form.muze_fallback.failure_threshold" type="number" min="1" max="100" step="1" required class="input" data-testid="refill-muze-fallback-failures" /></label>
                <label class="block"><span class="input-label">{{ t('accountRefill.fallbackMinutes') }}</span><input v-model.number="form.muze_fallback.timeout_minutes" type="number" min="1" max="1440" step="1" required class="input" data-testid="refill-muze-fallback-minutes" /></label>
              </div>
              <p class="text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('accountRefill.fallbackHint') }}</p>
              <p v-if="fallbackConnectionMissing" class="text-xs text-amber-700 dark:text-amber-300">{{ t('accountRefill.fallbackConnectionRequired') }}</p>
              <p class="text-xs text-gray-500">{{ t('accountRefill.supplier558669Pending') }}</p>
              <p v-if="form.muze_fallback.enabled && backupName === 'Muze' && backupMuzeProduct" class="text-xs text-gray-500" data-testid="refill-backup-product">Muze · {{ backupMuzeProduct.label || backupMuzeProduct.product }} · {{ t('accountRefill.muzeStock', { remaining: backupMuzeProduct.remaining, stock: backupMuzeProduct.stock }) }}</p>
              <p v-if="view.muze_fallback_status" class="text-xs text-gray-500" data-testid="refill-muze-fallback-status">{{ t('accountRefill.fallbackStatus', { count: view.muze_fallback_status.consecutive_failures }) }}<span v-if="view.muze_fallback_status.message"> · {{ view.muze_fallback_status.message }}</span></p>
            </div>
            <div class="space-y-4 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <div class="flex flex-wrap items-center justify-between gap-3"><span class="text-sm font-medium">{{ t('accountRefill.dailyTasks') }}</span><button type="button" class="btn btn-secondary" :disabled="busy || (form.daily_schedules?.length || 0) >= 20" data-testid="refill-daily-add" @click="addDailySchedule">{{ t('accountRefill.dailyAdd') }}</button></div>
              <div v-for="(daily, index) in form.daily_schedules" :key="daily.id" class="space-y-3 border-t border-gray-100 pt-3 dark:border-dark-700" data-testid="refill-daily-row">
                <div class="flex items-center justify-between gap-3"><label class="flex items-center gap-2 text-sm"><input v-model="daily.enabled" type="checkbox" data-testid="refill-daily-enabled" />{{ t('accountRefill.dailyTask', { number: index + 1 }) }}</label><button type="button" class="text-sm text-red-600" :disabled="busy" data-testid="refill-daily-remove" @click="form.daily_schedules?.splice(index, 1)">{{ t('common.delete') }}</button></div>
                <label class="block"><span class="input-label">{{ t('accountRefill.dailyDayMode') }}</span><select v-model="daily.day_mode" class="input" data-testid="refill-daily-day-mode"><option value="">{{ t('accountRefill.dailyEveryDay') }}</option><option value="china_workday">{{ t('accountRefill.dailyChinaWorkday') }}</option></select></label>
                <p v-if="daily.day_mode === 'china_workday'" class="input-hint">{{ t('accountRefill.dailyWorkdayHint') }}</p>
                <div class="grid gap-3 sm:grid-cols-3">
                  <label><span class="input-label">{{ t('accountRefill.dailyTime') }}</span><input v-model="daily.time" type="time" required class="input" data-testid="refill-daily-time" /></label>
                  <label><span class="input-label">{{ t('accountRefill.plan') }}</span><select v-model="daily.plan" class="input" data-testid="refill-daily-plan"><option value="">{{ t('accountRefill.dailyFollowPlan') }}</option><option v-for="item in planOptions(form.primary_provider, daily.plan)" :key="item.plan" :value="item.plan" :disabled="!item.enabled">{{ planOptionLabel(item) }}</option></select></label>
                  <label><span class="input-label">{{ t('accountRefill.dailyQuantity') }}</span><input v-model.number="daily.quantity" type="number" min="1" max="100" step="1" required class="input" data-testid="refill-daily-quantity" /></label>
                </div>
                <div v-if="dailyStatus(daily.id)" class="space-y-1 text-xs text-gray-500" data-testid="refill-daily-status"><p>{{ t('accountRefill.dailyNext') }}: {{ date(dailyStatus(daily.id)?.next_at) }}</p><p>{{ dailyStatus(daily.id)?.message }}</p></div>
              </div>
              <p class="text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('accountRefill.dailyHint') }}</p>
              <div v-if="form.daily_schedules?.some(daily => daily.day_mode === 'china_workday')" class="space-y-1 text-xs text-gray-500 dark:text-gray-400" data-testid="refill-workday-calendar">
                <template v-if="view.workday_calendar">
                  <p>{{ t('accountRefill.calendarYears') }}: {{ view.workday_calendar.years.join('、') || '—' }} · {{ t('accountRefill.calendarSyncedAt') }}: {{ date(view.workday_calendar.synced_at) }}</p>
                  <p>{{ view.workday_calendar.message }}</p>
                </template>
                <p v-else>{{ t('accountRefill.calendarPending') }}</p>
              </div>
            </div>
            <div class="grid gap-4 sm:grid-cols-2">
              <label><span class="input-label">{{ t('accountRefill.mode') }}</span><select v-model="form.mode" class="input"><option v-for="mode in ['capacity', 'fixed', 'interval']" :key="mode" :value="mode">{{ t(`accountRefill.${mode}`) }}</option></select></label>
            </div>
            <label class="flex items-center gap-2 text-sm"><input v-model="form.rotation_enabled" type="checkbox" data-testid="refill-rotation-enabled" @change="initializeRotation" />{{ t('accountRefill.rotationEnabled') }}</label>
            <div v-if="form.rotation_enabled" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <p class="text-sm text-gray-500">{{ t('accountRefill.rotationHint') }}</p>
              <div v-for="(step, index) in form.rotation" :key="index" class="flex flex-wrap items-end gap-3" data-testid="refill-rotation-step">
                <span class="pb-2 text-sm tabular-nums">{{ index + 1 }}.</span>
                <label class="min-w-32 flex-1"><span class="input-label">{{ t('accountRefill.rotationProvider') }}</span><select v-model="step.provider" class="input" :data-testid="`refill-rotation-provider-${index}`"><option :value="undefined">{{ t('accountRefill.followPrimary') }}</option><option value="1208">1208</option><option value="muze">Muze</option><option value="fendudu">{{ t('accountRefill.fenduduName') }}</option><option value="558669">558669</option><option value="ll">LL</option></select></label>
                <label class="min-w-32 flex-1"><span class="input-label">{{ t('accountRefill.plan') }}</span><select v-model="step.plan" class="input" :data-testid="`refill-rotation-plan-${index}`"><option v-for="item in planOptions(step.provider || form.primary_provider, step.plan)" :key="item.plan" :value="item.plan" :disabled="!item.enabled">{{ planOptionLabel(item) }}</option></select></label>
                <label class="w-28"><span class="input-label">{{ t('accountRefill.rotationCount') }}</span><input v-model.number="step.count" class="input" type="number" min="1" max="100" step="1" :data-testid="`refill-rotation-count-${index}`" /></label>
                <button type="button" class="btn btn-secondary" :disabled="index === 0" :aria-label="t('accountRefill.rotationUp')" @click="moveRotation(index)">↑</button>
                <button type="button" class="btn btn-secondary" :disabled="form.rotation.length <= 1" @click="form.rotation.splice(index, 1)">{{ t('accountRefill.rotationRemove') }}</button>
              </div>
              <button type="button" class="btn btn-secondary" data-testid="refill-rotation-add" :disabled="form.rotation.length >= 20" @click="form.rotation.push({ plan: defaultPlan(form.primary_provider), count: 1 })">{{ t('accountRefill.rotationAdd') }}</button>
              <p class="text-sm font-medium" data-testid="refill-rotation-preview">{{ rotationPreview }} → {{ t('accountRefill.rotationRepeat') }}</p>
              <p v-if="view.config.rotation_enabled" class="text-sm text-gray-500">{{ t('accountRefill.rotationNext') }}: {{ providerLabel(view.next_provider || view.config.primary_provider) }} · {{ view.next_plan }} · {{ t('accountRefill.rotationPosition', { position: view.rotation_cursor + 1 }) }}</p>
            </div>
            <div class="rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800" data-testid="refill-primary-quote">
              <template v-if="automaticProvider === 'll'"><p>LL · {{ planLabel(automaticPlan || '', 'll') }} · {{ t('accountRefill.quote') }}: {{ number(quote?.price) }} {{ t('accountRefill.llYuan') }}</p></template>
              <template v-else-if="automaticProvider === 'fendudu'">
                <p>{{ t('accountRefill.fenduduName') }} · {{ planLabel(automaticPlan || '') }} · {{ t('accountRefill.muzeAvailable') }}: <strong>{{ number(view.fendudu?.products?.find(p => p.product === automaticPlan)?.available_now) }}</strong> {{ t('accountRefill.muzeUnit') }}</p>
              </template>
              <template v-else-if="automaticProvider === 'muze'">
                <p>Muze · <span v-if="automaticMuzeProduct">{{ automaticMuzeProduct.label || automaticMuzeProduct.product }} · </span>{{ t('accountRefill.muzeAvailable') }}: <strong>{{ number(automaticMuzeProduct?.available_now) }}</strong> {{ t('accountRefill.muzeUnit') }}</p>
                <p v-if="automaticMuzeProduct" class="mt-1 text-xs">{{ t('accountRefill.muzeStock', { remaining: automaticMuzeProduct.remaining, stock: automaticMuzeProduct.stock }) }}</p>
                <p v-if="automaticMuzeProduct?.blocked_reason" class="mt-2 text-amber-700">{{ automaticMuzeProduct.blocked_reason }}</p>
              </template>
              <template v-else>
                <p>{{ providerLabel(automaticProvider) }} · {{ t('accountRefill.quote') }}: <strong>{{ number(quote?.price) }}</strong> {{ t('accountRefill.points') }}</p>
                <p v-if="quote" class="mt-2 text-gray-500">{{ t('accountRefill.terms') }}: {{ quote.terms }}</p>
                <p v-if="quote && !quote.enabled" class="mt-2 text-amber-700">{{ quote.reason || t('accountRefill.planUnavailable') }}</p>
              </template>
            </div>
            <p class="text-sm leading-6 text-gray-500">{{ t(form.mode === 'interval' ? 'accountRefill.intervalHint' : form.mode === 'fixed' ? 'accountRefill.fixedHint' : 'accountRefill.ruleHint') }}</p>
            <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3"><label v-for="field in ruleFields" :key="field.key"><span class="input-label">{{ ['daily_max_points', 'max_unit_price'].includes(field.key) ? '1208 · ' : '' }}{{ t(`accountRefill.${field.key}`) }}</span><input v-model.number="form[field.key]" type="number" :min="field.min" :max="field.max" :step="field.step || 1" class="input" :data-testid="`refill-${field.key}`" /></label></div>
            <div v-if="form.ll" class="grid gap-4 sm:grid-cols-2">
              <label><span class="input-label">{{ t('accountRefill.llMaxPrice') }}</span><input v-model.number="llMaxPrice" type="number" min="0" max="10000000" step="0.01" class="input" data-testid="ll-max-price" /></label>
              <label><span class="input-label">{{ t('accountRefill.llDailyBudget') }}</span><input v-model.number="llDailyBudget" type="number" min="0" max="10000000" step="0.01" class="input" data-testid="ll-daily-budget" /></label>
            </div>
            <div v-if="form.supplier_558669" class="grid gap-4 sm:grid-cols-2">
              <label><span class="input-label">558669 · {{ t('accountRefill.max_unit_price') }}</span><input v-model.number="form.supplier_558669.max_unit_price" type="number" min="0" max="10000000" step="0.01" class="input" data-testid="558669-max-price" /></label>
              <label><span class="input-label">558669 · {{ t('accountRefill.daily_max_points') }}</span><input v-model.number="form.supplier_558669.daily_max_points" type="number" min="0.01" max="10000000" step="0.01" class="input" data-testid="558669-daily-budget" /></label>
            </div>
            <p v-if="form.mode === 'capacity'" class="input-hint">{{ t('accountRefill.capacityObservationHint') }}</p>
            <div v-if="form.mode === 'capacity'" class="rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <label class="flex items-center gap-2 text-sm font-medium"><input v-model="form.forecast_enabled" type="checkbox" data-testid="refill-forecast-enabled" />{{ t('accountRefill.forecastEnabled') }}</label>
              <p class="mt-2 text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('accountRefill.forecastEnabledHint') }}</p>
            </div>
            <div v-if="form.mode !== 'interval'" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <p class="text-sm font-medium">{{ t('accountRefill.planQuotaTitle') }}</p>
              <p class="input-hint">{{ t('accountRefill.planQuotaHint') }}</p>
              <div v-for="plan in refillPlans" :key="plan" class="space-y-3">
                <label class="flex items-center gap-2 text-sm"><input type="checkbox" :checked="!!form.plan_quota_thresholds?.[plan]" :data-testid="`refill-quota-${plan}-enabled`" @change="togglePlanQuota(plan)" />{{ planLabel(plan) }} · {{ t('accountRefill.planQuotaOverride') }}</label>
                <div v-if="form.plan_quota_thresholds?.[plan]" class="grid gap-3 sm:grid-cols-2">
                  <label><span class="input-label">{{ t('accountRefill.min_remaining_5h') }}</span><input v-model.number="form.plan_quota_thresholds[plan]!.min_remaining_5h" type="number" min="0" max="100" step="0.1" class="input" :data-testid="`refill-quota-${plan}-5h`" /></label>
                  <label><span class="input-label">{{ t('accountRefill.min_remaining_7d') }}</span><input v-model.number="form.plan_quota_thresholds[plan]!.min_remaining_7d" type="number" min="0" max="100" step="0.1" class="input" :data-testid="`refill-quota-${plan}-7d`" /></label>
                </div>
              </div>
            </div>
            <label class="flex items-center gap-2 text-sm"><input v-model="form.window_enabled" type="checkbox" />{{ t('accountRefill.window_enabled') }}</label>
            <div v-if="form.window_enabled" class="grid gap-4 sm:grid-cols-2"><label><span class="input-label">{{ t('accountRefill.window_start') }}</span><input v-model="form.window_start" type="time" class="input" /></label><label><span class="input-label">{{ t('accountRefill.window_end') }}</span><input v-model="form.window_end" type="time" class="input" /></label></div>
            <p class="input-hint">{{ t('accountRefill.windowHint') }}</p>
          </div>
          <div v-show="activeTab === 'delivery'" data-refill-tab="delivery" class="space-y-5">
            <label class="block"><span class="input-label">{{ t('admin.accounts.poolModeRetryCount') }}</span><input v-model.number="form.delivery.same_account_retry_count" data-testid="refill-same-account-retries" type="number" min="0" :max="MAX_SAME_ACCOUNT_RETRY_COUNT" step="1" required class="input" /><p class="input-hint">{{ t('admin.accounts.sameAccountRetryCountHint', { default: DEFAULT_SAME_ACCOUNT_RETRY_COUNT, max: MAX_SAME_ACCOUNT_RETRY_COUNT }) }}</p></label>
            <OpenAIPrivacyControl :model-value="form.delivery.privacy_enabled !== false" @update:model-value="form.delivery.privacy_enabled = $event" />
            <div class="flex items-center justify-between gap-4">
              <div>
                <p id="refill-flatten-namespaces-label" class="input-label mb-0">{{ t('admin.accounts.openai.flattenNamespaces') }}</p>
                <p id="refill-flatten-namespaces-description" class="input-hint">{{ t('admin.accounts.openai.flattenNamespacesDesc') }}</p>
              </div>
              <Toggle v-admin-read-only-control
                :model-value="form.delivery.openai_responses_flatten_namespaces === true"
                data-testid="refill-flatten-namespaces-toggle"
                aria-labelledby="refill-flatten-namespaces-label"
                aria-describedby="refill-flatten-namespaces-description"
                @update:model-value="form.delivery.openai_responses_flatten_namespaces = $event"
              />
            </div>
            <div class="flex items-center justify-between gap-4">
              <div>
                <p id="refill-codex-compression-label" class="input-label mb-0">{{ t('admin.accounts.openai.codexRequestCompression') }}</p>
                <p id="refill-codex-compression-description" class="input-hint">{{ t('admin.accounts.openai.codexRequestCompressionDesc') }}</p>
              </div>
              <Toggle v-admin-read-only-control
                :model-value="form.delivery.codex_request_compression === true"
                data-testid="refill-codex-compression-toggle"
                aria-labelledby="refill-codex-compression-label"
                aria-describedby="refill-codex-compression-description"
                @update:model-value="form.delivery.codex_request_compression = $event"
              />
            </div>
            <label class="flex items-center gap-2 text-sm"><input v-model="form.push_enabled" type="checkbox" />{{ t('accountRefill.push_enabled') }}</label><p class="input-hint">{{ t('accountRefill.pushHint') }}</p>
            <div class="grid gap-4 sm:grid-cols-2">
              <label><span class="input-label">{{ t('accountRefill.ws_mode') }}</span><select v-model="form.delivery.ws_mode" class="input"><option v-for="mode in ['off', 'ctx_pool', 'http_bridge', 'passthrough']" :key="mode" :value="mode">{{ t(`accountRefill.${mode}`) }}</option></select></label>
              <label><span class="input-label">{{ t('accountRefill.fingerprint_mode') }}</span><select v-model="form.delivery.fingerprint_mode" class="input" data-testid="refill-fingerprint-mode"><option v-for="option in codexFingerprintModeOptions" :key="option.value" :value="option.value">{{ option.label }}</option></select></label>
              <label>
                <span class="input-label">{{ t('accountRefill.proxy_mode') }}</span>
                <select v-model="form.delivery.proxy_mode" class="input" data-testid="refill-proxy-mode" @change="form.delivery.proxy_id = null">
                  <option v-for="mode in deliveryProxyModes" :key="mode" :value="mode">{{ deliveryProxyLabel(mode) }}</option>
                </select>
              </label>
              <div v-if="form.delivery.proxy_mode === 'specified'"><span class="input-label">{{ t('accountRefill.proxy_id') }}</span><ProxySelector :model-value="form.delivery.proxy_id" :proxies="manualProxies" :disabled="busy" @update:model-value="form.delivery.proxy_id = $event; if ($event === null) form.delivery.proxy_mode = 'direct'" /><p class="input-hint">{{ t('ovhIPv6.refillSpecifiedHint') }}</p></div>
              <p v-if="form.delivery.proxy_mode === 'ovh_ipv6_backup' || form.delivery.proxy_mode === 'ovh_ipv6_next'" class="input-hint self-center">{{ t('accountRefill.backupPoolHint') }}</p>
              <AccountIPv6RotationControl v-if="form.delivery.ipv6_rotation" v-model="form.delivery.ipv6_rotation" prefix="refill" :disabled="busy" class="sm:col-span-2" />
              <label v-for="plan in refillPlans" :key="plan"><span class="input-label">{{ planLabel(plan) }} · {{ t('accountRefill.import_concurrency') }}</span><input :value="configuredConcurrency(form, plan)" @input="setPlanConcurrency(plan, ($event.target as HTMLInputElement).value)" type="number" min="1" max="10000" step="1" class="input" :data-testid="`refill-concurrency-${plan}`" /></label>
              <label v-for="field in deliveryFields" :key="field.key"><span class="input-label">{{ t(`accountRefill.${field.key}`) }}</span><input v-model.number="form.delivery[field.key]" type="number" min="0" :max="field.max" :step="field.step" class="input" /></label>
              <label><span class="input-label">{{ t('accountRefill.status') }}</span><select v-model="form.delivery.status" class="input"><option value="active">{{ t('accountRefill.active') }}</option><option value="inactive">{{ t('accountRefill.inactive') }}</option></select></label>
              <label><span class="input-label">{{ t('accountRefill.expiry_mode') }}</span><select v-model="form.delivery.expiry_mode" class="input" data-testid="refill-expiry-mode" @change="onExpiryModeChange"><option value="rental">{{ t('accountRefill.rental') }}</option><option value="fixed">{{ t('accountRefill.fixedExpiry') }}</option><option value="health_duration">{{ t('accountRefill.healthDuration') }}</option></select></label>
              <label v-if="form.delivery.expiry_mode === 'fixed'"><span class="input-label">{{ t('accountRefill.fixed_expires_at') }}</span><input v-model="fixedExpiry" type="datetime-local" class="input" /></label>
              <label v-if="form.delivery.expiry_mode === 'health_duration'"><span class="input-label">{{ t('accountRefill.health_duration_minutes') }}</span><input v-model.number="form.delivery.health_duration_minutes" type="number" min="1" max="525600" step="1" required class="input" data-testid="refill-health-duration" /></label>
            </div>
            <div class="flex flex-wrap gap-6"><label class="flex items-center gap-2 text-sm"><input v-model="form.delivery.schedulable" type="checkbox" />{{ t('accountRefill.schedulable') }}</label><label class="flex items-center gap-2 text-sm"><input v-model="form.delivery.auto_pause_on_expired" type="checkbox" :disabled="form.delivery.expiry_mode === 'health_duration'" data-testid="refill-auto-pause" />{{ t('accountRefill.auto_pause_on_expired') }}</label></div>
            <p v-if="form.delivery.expiry_mode === 'health_duration'" class="input-hint">{{ t('accountRefill.healthDurationHint') }}</p>
            <template v-else>
              <label class="block"><span class="input-label">{{ t('accountRefill.import_expiry_grace_minutes') }}</span><input v-model.number="form.import_expiry_grace_minutes" type="number" min="0" max="1440" step="1" class="input" data-testid="refill-import-grace" /></label>
              <p class="input-hint">{{ t('accountRefill.expiryHint') }}</p>
            </template>
            <label class="block"><span class="input-label">{{ t('accountRefill.name_template') }}</span><input v-model="form.delivery.name_template" class="input" maxlength="256" /></label>
            <label class="block"><span class="input-label">{{ t('accountRefill.notes_template') }}</span><textarea v-model="form.delivery.notes_template" class="input" rows="2" maxlength="2000"></textarea></label>
            <p class="input-hint">{{ t('accountRefill.templateHint') }} <code v-pre>{name} {email} {id} {plan_type} {push_time} {expire_time}</code></p>
            <label class="block"><span class="input-label">{{ t('accountRefill.model_mapping') }}</span><textarea v-model="mapping" class="input font-mono text-sm" rows="4" spellcheck="false" placeholder='{"model-a": "model-b"}'></textarea></label>
          </div>
          <div v-show="activeTab === 'notifications'" data-refill-tab="notifications" class="space-y-5">
            <p class="text-sm leading-6 text-gray-500">{{ t('accountRefill.notificationsHint') }}</p>
            <label class="block"><span class="input-label">{{ t('accountRefill.notificationChannel') }}</span><select v-model="form.notifications.channel" class="input" data-testid="refill-notification-channel"><option value="wecom">{{ t('accountRefill.wecomChannel') }}</option><option value="qq">{{ t('accountRefill.qqChannel') }}</option></select></label>
            <template v-if="form.notifications.channel === 'qq'">
              <div class="grid gap-4 sm:grid-cols-2">
                <label><span class="input-label">AppID</span><input v-model="form.notifications.qq_app_id" class="input" inputmode="numeric" maxlength="32" autocomplete="off" data-testid="refill-qq-app-id" /></label>
                <label><span class="input-label">ClientSecret <span v-if="view.qq_secret_configured" class="text-green-600">{{ t('accountRefill.configured') }}</span></span><input v-model="qqSecret" type="password" autocomplete="new-password" maxlength="256" class="input" data-testid="refill-qq-secret" /></label>
                <label><span class="input-label">{{ t('accountRefill.qqTarget') }}</span><select v-model="form.notifications.qq_target_type" class="input" data-testid="refill-qq-target-type"><option value="group">{{ t('accountRefill.qqGroup') }}</option><option value="c2c">{{ t('accountRefill.qqPrivate') }}</option></select></label>
                <label><span class="input-label">{{ t(form.notifications.qq_target_type === 'c2c' ? 'accountRefill.qqUserOpenID' : 'accountRefill.qqGroupOpenID') }}</span><input v-model="form.notifications.qq_target_openid" class="input" maxlength="128" autocomplete="off" data-testid="refill-qq-openid" /></label>
              </div>
              <p class="input-hint">{{ t('accountRefill.qqSecretHint') }}</p>
              <p class="input-hint">{{ t('accountRefill.qqOpenIDHint') }}</p>
            </template>
            <template v-else>
              <label class="block"><span class="input-label">{{ t('accountRefill.wecomWebhook') }} <span v-if="view.webhook_configured" class="text-green-600">{{ t('accountRefill.configured') }}</span></span><input v-model="webhook" type="password" autocomplete="new-password" class="input" data-testid="refill-webhook" :placeholder="t('accountRefill.webhookPlaceholder')" /></label>
              <p class="input-hint">{{ t('accountRefill.webhookHint') }}</p>
            </template>
            <label class="flex items-center gap-2 text-sm"><input v-model="form.notifications.refill_started" type="checkbox" data-testid="refill-notify-start" />{{ t('accountRefill.notifyStarted') }}</label>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('accountRefill.notifyStartedHint') }}</p>
            <label class="flex items-center gap-2 text-sm"><input v-model="form.notifications.refill_needed" type="checkbox" data-testid="refill-notify-needed" />{{ t('accountRefill.notifyNeeded') }}</label>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('accountRefill.notifyNeededHint') }}</p>
            <label class="flex items-center gap-2 text-sm"><input v-model="form.notifications.low_balance" type="checkbox" data-testid="refill-notify-balance" />{{ t('accountRefill.notifyLowBalance') }}</label>
            <label class="block"><span class="input-label">{{ t('accountRefill.lowBalanceThreshold') }}</span><input v-model.number="form.notifications.low_balance_threshold" type="number" min="0" max="10000000" step="0.01" class="input" data-testid="refill-balance-threshold" /></label>
            <p class="input-hint">{{ t('accountRefill.lowBalanceHint') }}</p>
            <section v-if="form.notifications.muze_remaining" class="space-y-3 border-t border-gray-200 pt-4 dark:border-dark-700">
              <label class="flex items-center gap-2 text-sm"><input v-model="form.notifications.muze_remaining.enabled" type="checkbox" data-testid="refill-notify-muze" :disabled="!view.muze?.token_configured && !form.notifications.muze_remaining.enabled" />{{ t('accountRefill.notifyMuzeRemaining') }}</label>
              <p v-if="!view.muze?.token_configured" class="input-hint">{{ t('accountRefill.muzeAlertNeedsKey') }}</p>
              <template v-if="form.notifications.muze_remaining.enabled">
                <label class="block"><span class="input-label">{{ t('accountRefill.muzeAlertThreshold') }}</span><input v-model.number="form.notifications.muze_remaining.threshold" type="number" min="0" max="10000000" step="1" required class="input" data-testid="refill-muze-threshold" /></label>
                <fieldset class="space-y-2">
                  <legend class="input-label">{{ t('accountRefill.muzeAlertProducts') }}</legend>
                  <label v-for="item in muzeAlertOptions" :key="item.id" class="flex items-center gap-2 text-sm">
                    <input v-model="form.notifications.muze_remaining.products" type="checkbox" :value="item.id" :data-testid="`muze-alert-${item.id}`" />
                    <span>{{ item.label }} <span class="text-xs text-gray-500">{{ item.listed ? t('accountRefill.muzeAlertCount', { count: number(item.remaining) }) : t('accountRefill.muzeUnlisted') }}</span></span>
                  </label>
                  <p v-if="!muzeAlertOptions.length" class="input-hint">{{ t('accountRefill.muzeCatalogEmpty') }}</p>
                </fieldset>
                <button type="button" class="text-sm text-primary-600 underline" :disabled="busy || catalogBusy || !view.muze?.token_configured" @click="refreshMuzeCatalog">{{ t('accountRefill.muzeRefresh') }}</button>
                <span v-if="catalogError" role="alert" class="ml-2 text-sm text-amber-700">{{ catalogError }}</span>
                <p class="input-hint">{{ t('accountRefill.muzeAlertHint') }}</p>
              </template>
            </section>
            <button v-admin-write type="button" class="btn btn-secondary" data-testid="refill-notification-test" :disabled="busy || dirty || conflict || !(form.notifications.channel === 'qq' ? view.qq_secret_configured : view.webhook_configured)" @click="testNotification">{{ t('accountRefill.testNotification') }}</button>
            <div v-if="view.notification_status?.at" class="rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800" role="status"><p>{{ view.notification_status.message }}</p><p class="mt-1 text-xs text-gray-500">{{ formatNotificationTime(view.notification_status.at) }}</p></div>
          </div>
        </fieldset>
      </form>
      <div v-if="activeTab === 'manual' || isMuze || isFendudu || is558669 || isLL" class="space-y-4">
        <label class="block"><span class="input-label">{{ t('accountRefill.manualChannel') }}</span><select :value="activeTab" class="input" :disabled="busy" data-testid="manual-refill-channel" @change="selectManualChannel(($event.target as HTMLSelectElement).value)"><option value="manual">1208</option><option value="muze">Muze</option><option value="fendudu">{{ t('accountRefill.fenduduName') }}</option><option value="supplier558669">558669</option><option value="ll">LL</option></select></label>
        <p class="font-medium" data-testid="manual-refill-provider">{{ t('accountRefill.manualProvider', { provider: manualProviderName }) }}</p>
        <p v-if="manualStorageFailed" class="text-sm text-amber-700" role="alert">{{ t('accountRefill.manualStorageError') }}</p>
        <p v-if="otherProviderPending" class="text-sm text-amber-700" data-testid="manual-other-provider-pending">{{ t('accountRefill.otherProviderPending', { provider: otherPendingNames }) }}</p>
        <section v-if="isLL" class="space-y-4" data-testid="ll-connection">
          <div class="grid gap-4 sm:grid-cols-2">
            <label><span class="input-label">{{ t('accountRefill.llBaseURL') }}</span><input v-model="llBaseURL" type="url" autocomplete="off" class="input" placeholder="https://shop.laoliimage2.win" :disabled="busy" data-testid="ll-base-url" /></label>
            <label><span class="input-label">{{ t('accountRefill.llToken') }} · {{ t(view.ll?.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</span><input v-model="llToken" type="password" autocomplete="new-password" class="input" placeholder="mk_…" :disabled="busy" data-testid="ll-token" /></label>
            <label><span class="input-label">{{ t('accountRefill.llFunding') }}</span><select v-model="llFunding" class="input" :disabled="busy" data-testid="ll-funding"><option value="auto">{{ t('accountRefill.llFundingAuto') }}</option><option value="self">{{ t('accountRefill.llFundingSelf') }}</option><option value="shared">{{ t('accountRefill.llFundingShared') }}</option></select></label>
          </div>
          <div class="flex flex-wrap gap-3"><button v-admin-write type="button" class="btn btn-secondary" :disabled="busy || dirty || conflict || !!manualPending" data-testid="ll-save" @click="saveLL">{{ t('accountRefill.llSave') }}</button><button type="button" class="btn btn-secondary" :disabled="busy || llCatalogBusy || llDirty || !view.ll?.token_configured" data-testid="ll-refresh" @click="refreshLLCatalog">{{ t('accountRefill.llRefresh') }}</button></div>
          <p v-if="llCatalogError" role="alert" class="text-sm text-amber-700">{{ llCatalogError }}</p>
          <p v-if="!view.config.ll?.max_unit_price_cents || !view.config.ll?.daily_max_cents" class="text-sm text-amber-700">{{ t('accountRefill.llBudgetRequired') }} <button type="button" class="underline" @click="activeTab = 'rules'">{{ t('accountRefill.rules') }}</button></p>
        </section>
        <div v-if="is558669" class="space-y-4" data-testid="558669-connection">
          <label class="block"><span class="input-label">558669 API Key · {{ t(view.supplier_558669?.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</span><input v-model="supplier558669Token" type="password" autocomplete="new-password" maxlength="4096" class="input" :disabled="busy" data-testid="558669-token" /></label>
          <div class="flex flex-wrap gap-3">
            <button v-admin-write type="button" class="btn btn-secondary" :disabled="busy || dirty || conflict || !!manualPending" data-testid="558669-save" @click="save558669">{{ t('accountRefill.save558669') }}</button>
            <button type="button" class="btn btn-secondary" :disabled="busy || catalog558669Busy || !!supplier558669Token || !view.supplier_558669?.token_configured" data-testid="558669-catalog-refresh" @click="refresh558669Catalog">{{ t('accountRefill.refresh558669') }}</button>
          </div>
          <dl class="grid grid-cols-2 gap-3 text-sm sm:grid-cols-4">
            <div><dt class="text-gray-500">{{ t('accountRefill.available') }}</dt><dd class="mt-1 font-semibold">{{ number(view.supplier_558669?.catalog?.available) }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.held') }}</dt><dd class="mt-1 font-semibold">{{ number(view.supplier_558669?.catalog?.reserved) }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.spent') }}</dt><dd class="mt-1 font-semibold">{{ number(view.supplier_558669?.daily.spent_points) }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.reserved') }}</dt><dd class="mt-1 font-semibold">{{ number(view.supplier_558669?.daily.reserved_points) }}</dd></div>
          </dl>
          <p class="text-xs text-gray-500">{{ t('accountRefill.snapshot') }} {{ date(view.supplier_558669?.checked_at) }}</p>
          <p v-if="catalog558669Error" role="alert" class="text-sm text-amber-700">{{ catalog558669Error }}</p>
        </div>
        <details v-if="isFendudu" :open="!view.fendudu?.token_configured || fenduduDirty" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700" data-testid="fendudu-connection">
          <summary class="cursor-pointer text-sm font-medium">{{ t('accountRefill.fenduduConnectionSettings') }} · {{ t(view.fendudu?.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</summary>
          <label class="block"><span class="input-label">{{ t('accountRefill.fenduduToken') }} · {{ t(view.fendudu?.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</span><input v-model="fenduduToken" type="password" autocomplete="new-password" class="input" placeholder="rvak_…" :disabled="busy" data-testid="fendudu-token" /><span class="input-hint">{{ t('accountRefill.tokenHint') }}</span></label>
          <label class="block"><span class="input-label">{{ t('accountRefill.fenduduConnection') }}</span><input v-model="fenduduConnectionID" class="input" :disabled="busy" data-testid="fendudu-connection-id" /><span class="input-hint">{{ t('accountRefill.fenduduConnectionHint') }}</span></label>
          <button v-admin-write type="button" class="btn btn-secondary" :disabled="busy || dirty || conflict || !!manualPending" data-testid="fendudu-save" @click="saveFendudu">{{ t('accountRefill.fenduduSave') }}</button>
        </details>
        <details v-if="isMuze" :open="!view.muze?.token_configured || muzeDirty" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700" data-testid="muze-connection">
          <summary class="cursor-pointer text-sm font-medium">{{ t('accountRefill.muzeConnectionSettings') }} · {{ t(view.muze?.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</summary>
          <label class="block"><span class="input-label">{{ t('accountRefill.muzeToken') }} · {{ t(view.muze?.token_configured ? 'accountRefill.configured' : 'accountRefill.unconfigured') }}</span><input v-model="muzeToken" type="password" autocomplete="new-password" class="input" placeholder="tk_…" :disabled="busy" data-testid="muze-token" /><span class="input-hint">{{ t('accountRefill.tokenHint') }}</span></label>
          <label class="block"><span class="input-label">{{ t('accountRefill.muzeConnection') }}</span><input v-model="muzeConnectionID" class="input" :disabled="busy" data-testid="muze-connection-id" /><span class="input-hint">{{ t('accountRefill.muzeConnectionHint') }}</span></label>
          <button v-admin-write type="button" class="btn btn-secondary" :disabled="busy || dirty || conflict || !!manualPending" data-testid="muze-save" @click="saveMuze">{{ t('accountRefill.muzeSave') }}</button>
        </details>
        <p class="text-sm leading-6 text-gray-500">{{ t(isLL ? 'accountRefill.llHint' : is558669 ? 'accountRefill.supplier558669Pending' : isFendudu ? 'accountRefill.fenduduHint' : isMuze ? 'accountRefill.muzeHint' : 'accountRefill.manualHint') }}</p>
        <label class="block"><span class="input-label">{{ t('accountRefill.plan') }}</span>
          <select v-model="manualPlan" class="input" :disabled="busy || !!manualPending" data-testid="manual-refill-plan">
            <template v-if="isMuze">
              <option v-if="manualPlan && !muzeProduct" :value="manualPlan">{{ manualPlan }} · {{ t('accountRefill.muzeUnlisted') }}</option>
              <option v-else-if="!muzeProducts.length" value="">{{ t('accountRefill.muzeCatalogEmpty') }}</option>
              <option v-for="item in muzeProducts" :key="item.product" :value="item.product">{{ item.label || item.product }}</option>
            </template>
            <template v-else-if="isFendudu">
              <option v-if="manualPlan && !fenduduProduct" :value="manualPlan">{{ manualPlan }} · {{ t('accountRefill.muzeUnlisted') }}</option>
              <option v-else-if="!fenduduProducts.length" value="">{{ t('accountRefill.fenduduCatalogEmpty') }}</option>
              <option v-for="item in fenduduProducts" :key="item.product" :value="item.product">{{ fenduduPlanLabel(item.product) }}</option>
            </template>
            <template v-else><option v-for="item in planOptions(manualProvider, manualPlan)" :key="item.plan" :value="item.plan" :disabled="!item.enabled">{{ planOptionLabel(item) }}</option></template>
          </select>
        </label>
        <div v-if="isFendudu" class="flex flex-wrap items-center gap-3 text-xs">
          <span class="text-gray-500">{{ t('accountRefill.fenduduUpdated') }} {{ date(view.fendudu?.checked_at) }}</span>
          <button type="button" class="text-primary-600 underline" :disabled="fenduduCatalogBusy || busy || !view.fendudu?.token_configured || fenduduDirty" data-testid="fendudu-catalog-refresh" @click="refreshFenduduCatalog">{{ t('accountRefill.fenduduRefresh') }}</button>
          <span v-if="fenduduCatalogError" role="alert" class="text-amber-700">{{ fenduduCatalogError }}</span>
        </div>
        <div v-if="isMuze" class="flex flex-wrap items-center gap-3 text-xs">
          <span class="text-gray-500">{{ t('accountRefill.muzeUpdated') }} {{ date(view.muze?.checked_at) }}</span>
          <button type="button" class="text-primary-600 underline" :disabled="catalogBusy || busy || !view.muze?.token_configured || muzeDirty" data-testid="muze-catalog-refresh" @click="refreshMuzeCatalog">{{ t('accountRefill.muzeRefresh') }}</button>
          <span v-if="catalogError" role="alert" class="text-amber-700">{{ catalogError }}</span>
        </div>
        <div class="rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800">
          <template v-if="isMuze"><p>{{ t('accountRefill.muzeAvailable') }}: <strong>{{ number(muzeProduct?.available_now) }}</strong> {{ t('accountRefill.muzeUnit') }}</p><p v-if="muzeProduct?.remaining != null && muzeProduct.stock != null" class="mt-1 text-xs">{{ t('accountRefill.muzeStock', { remaining: muzeProduct.remaining, stock: muzeProduct.stock }) }}</p><p v-if="muzeProduct?.blocked_reason || muzeProduct?.expired" class="mt-2 text-amber-700">{{ muzeProduct.blocked_reason || t('accountRefill.expired') }}</p></template>
          <template v-else-if="isFendudu"><p>{{ t('accountRefill.muzeAvailable') }}: <strong>{{ number(fenduduProduct?.available_now) }}</strong> {{ t('accountRefill.muzeUnit') }}</p><p v-if="!fenduduProduct || fenduduProduct.blocked_reason || fenduduProduct.expired" class="mt-2 text-amber-700">{{ fenduduProduct?.blocked_reason || t(fenduduProduct?.expired ? 'accountRefill.expired' : 'accountRefill.planUnavailable') }}</p></template>
          <p v-else>{{ t('accountRefill.quote') }}: <strong>{{ number(manualQuote?.price) }}</strong> {{ t(isLL ? 'accountRefill.llYuan' : 'accountRefill.points') }}</p>
          <p v-if="!isMuze && !isFendudu && manualQuote?.terms" class="mt-2 text-gray-500">{{ t('accountRefill.terms') }}: {{ manualQuote.terms }}</p>
          <p v-if="!isMuze && !isFendudu && !isLL && manualQuote" class="mt-2 text-xs text-gray-500">{{ t('accountRefill.quoteVersion') }}: {{ manualQuote.price_version }}</p>
          <p v-if="!isMuze && !isFendudu && !manualQuote?.enabled" class="mt-2 text-amber-700">{{ manualQuote?.reason || t('accountRefill.planUnavailable') }}</p>
        </div>
        <div class="rounded-lg border border-gray-200 p-4 text-sm dark:border-dark-700" data-testid="manual-refill-settings">
          <p class="font-medium">{{ t('accountRefill.manualSavedSettings') }}</p>
          <dl class="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div><dt class="text-gray-500">{{ t('accountRefill.deliveryGroups') }}</dt><dd>{{ manualGroups }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.import_concurrency') }}</dt><dd data-testid="refill-manual-concurrency">{{ configuredConcurrency(view.config, manualPlan, isMuze) }}</dd></div>
            <div><dt class="text-gray-500">{{ t('admin.accounts.privacyProtection') }}</dt><dd>{{ t(view.config.delivery.privacy_enabled !== false ? 'common.enabled' : 'common.disabled') }}</dd></div>
            <div><dt class="text-gray-500">{{ t('admin.accounts.openai.flattenNamespaces') }}</dt><dd data-testid="refill-manual-flatten-namespaces">{{ t(view.config.delivery.openai_responses_flatten_namespaces === true ? 'common.enabled' : 'common.disabled') }}</dd></div>
            <div><dt class="text-gray-500">{{ t('admin.accounts.openai.codexRequestCompression') }}</dt><dd data-testid="refill-manual-codex-compression">{{ t(view.config.delivery.codex_request_compression === true ? 'common.enabled' : 'common.disabled') }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.proxy_mode') }}</dt><dd>{{ deliveryProxyLabel(view.config.delivery.proxy_mode) }} {{ view.config.delivery.proxy_mode === 'specified' ? `#${view.config.delivery.proxy_id}` : '' }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.ipv6RotationEnabled') }}</dt><dd data-testid="refill-manual-ipv6-rotation">{{ view.config.delivery.ipv6_rotation?.enabled ? t('accountRefill.ipv6RotationSummary', { minutes: view.config.delivery.ipv6_rotation.interval_minutes, pool: deliveryProxyLabel(view.config.delivery.ipv6_rotation.proxy_mode) }) : t('common.disabled') }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.import_expiry_grace_minutes') }}</dt><dd>{{ view.config.import_expiry_grace_minutes }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.priority') }} / {{ t('accountRefill.load_factor') }}</dt><dd>{{ view.config.delivery.priority }} / {{ view.config.delivery.load_factor }}</dd></div>
            <div><dt class="text-gray-500">{{ t('accountRefill.rate_multiplier') }}</dt><dd>{{ view.config.delivery.rate_multiplier }}</dd></div>
          </dl>
          <button type="button" class="mt-3 text-primary-600 underline" @click="activeTab = 'delivery'">{{ t('accountRefill.manualReviewSettings') }}</button>
        </div>
        <p v-if="dirty || conflict || (isLL && llDirty) || (isMuze && muzeDirty) || (isFendudu && fenduduDirty) || (is558669 && supplier558669Token)" class="text-sm text-amber-700">{{ t('accountRefill.manualSaveFirst') }}</p>
        <p v-if="!manualTokenConfigured || !view.config.push_enabled" class="text-sm text-amber-700">{{ t('accountRefill.manualConfigureFirst') }}</p>
        <p v-if="manualPending" class="text-sm text-amber-700" role="status">{{ t('accountRefill.manualUncertain', { provider: manualProviderName }) }}</p>
        <div class="flex flex-wrap gap-3">
          <button v-admin-write type="button" class="btn btn-primary" :disabled="manualDisabled" data-testid="manual-refill-submit" @click="submitManual()">{{ t(manualPending ? 'accountRefill.manualRetry' : isFendudu ? 'accountRefill.fenduduSubmit' : isMuze ? 'accountRefill.muzeSubmit' : 'accountRefill.manualSubmit', { provider: manualProviderName }) }}</button>
          <button v-admin-write type="button" class="btn btn-secondary" :disabled="manualForceDisabled" data-testid="manual-refill-force" @click="submitManual(true)">{{ t('accountRefill.manualForce', { provider: manualProviderName }) }}</button>
        </div>
        <p class="text-xs leading-relaxed text-amber-700 dark:text-amber-300">{{ t(isFendudu ? 'accountRefill.fenduduForceHint' : isMuze ? 'accountRefill.muzeForceHint' : 'accountRefill.manualForceHint') }}</p>
      </div>
      <div v-if="activeTab === 'progress'" class="space-y-5">
        <div class="rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800">
          <p>{{ view.lease_sync_message || t('accountRefill.leaseSyncHint') }}</p>
          <p class="mt-1 text-xs text-gray-500">{{ t('accountRefill.leaseSyncAt') }}: {{ date(view.lease_sync_at) }}</p>
        </div>
        <div v-if="view.capacity_observation && view.config.mode === 'capacity'" class="rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800" aria-live="polite" data-testid="refill-current-observation">
          <p>{{ t('accountRefill.capacityObservation') }}: {{ t(`accountRefill.observation_${view.capacity_observation.status}`) }}</p>
          <p class="mt-1 tabular-nums">{{ t(view.capacity_observation.no_capacity ? 'accountRefill.observationNoCapacity' : 'accountRefill.observationProgress', { elapsed: view.capacity_observation.sustained_seconds, required: view.capacity_observation.required_seconds, utilization: number(view.capacity_observation.utilization_percent) }) }}</p>
          <p class="mt-1 text-xs text-gray-500">{{ t('accountRefill.lastSample') }}: {{ date(view.capacity_observation.last_sample_at) }}</p>
        </div>
        <div v-if="view.config.mode === 'capacity'" class="rounded-lg bg-gray-50 p-4 text-sm dark:bg-dark-800" aria-live="polite" data-testid="refill-forecast-observation">
          <p>{{ t('accountRefill.forecastObservation') }}: {{ t(`accountRefill.observation_${view.config.forecast_enabled === false ? 'disabled' : view.forecast_observation?.status || 'waiting'}`) }}</p>
          <template v-if="view.config.forecast_enabled !== false && view.forecast_observation && !view.evaluation.error">
            <p class="mt-1 tabular-nums">{{ t('accountRefill.forecastCapacity', { count: number(view.evaluation.forecast_accounts), current: number(view.evaluation.capacity), projected: number(view.evaluation.forecast_capacity), pending: number(view.evaluation.pending_capacity), inUse: number(view.evaluation.in_use) }) }}</p>
            <p v-if="forecastAccounts.length" class="mt-1 break-words text-xs text-gray-500">{{ t('accountRefill.forecastAccounts') }}: {{ forecastAccounts.map(account => `#${account.id} ${account.name}`).join('、') }}</p>
            <p class="mt-1 tabular-nums">{{ t(view.forecast_observation.no_capacity ? 'accountRefill.observationNoCapacity' : 'accountRefill.forecastProgress', { elapsed: view.forecast_observation.sustained_seconds, required: view.forecast_observation.required_seconds, utilization: number(view.forecast_observation.utilization_percent) }) }}</p>
          </template>
          <p class="mt-1 text-xs text-gray-500">{{ t('accountRefill.forecastHint') }}</p>
          <p v-if="view.config.forecast_enabled !== false && view.forecast_observation" class="mt-1 text-xs text-gray-500">{{ t('accountRefill.lastSample') }}: {{ date(view.forecast_observation.last_sample_at) }}</p>
        </div>
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-4"><div v-for="item in usageItems" :key="item.key" class="rounded-lg bg-gray-50 p-3 dark:bg-dark-800"><div class="text-xs text-gray-500">{{ ['spent', 'reserved', 'budget'].includes(item.key) ? '1208 · ' : '' }}{{ t(`accountRefill.${item.key}`) }}</div><div class="mt-1 font-semibold tabular-nums">{{ number(item.value) }}</div></div></div>
        <p class="text-xs leading-5 text-gray-500">{{ t('accountRefill.progressHint') }}</p>
        <p v-if="view.evaluation.timed_out_pending" class="text-sm text-amber-700 dark:text-amber-300" data-testid="refill-timeout-ignored">{{ t('accountRefill.timeoutIgnored', { count: view.evaluation.timed_out_pending }) }}</p>
        <div class="flex flex-wrap gap-5 text-sm"><span>{{ t('accountRefill.nextCheck') }}: {{ date(view.next_check_at) }}</span><span v-if="view.config.mode === 'interval'">{{ t('accountRefill.nextInterval') }}: {{ date(view.next_interval_at) }}</span></div>
        <div>
          <div class="overflow-x-auto">
            <table class="w-full min-w-[800px] text-left text-sm" data-testid="refill-jobs">
              <thead class="border-b border-gray-200 text-xs text-gray-500 dark:border-dark-700">
                <tr>
                  <th class="p-2">{{ t('accountRefill.task') }}</th>
                  <th class="p-2">{{ t('accountRefill.reason') }}</th>
                  <th class="p-2">{{ t('accountRefill.status') }}</th>
                  <th class="p-2">{{ t('accountRefill.purchaseCost') }}</th>
                  <th class="p-2">{{ t('accountRefill.elapsed') }}</th>
                  <th class="p-2">{{ t('accountRefill.created') }}</th>
                  <th class="p-2">{{ t('common.actions') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="job in pagedJobs" :key="job.id" class="border-b border-gray-100 align-top dark:border-dark-800">
                  <td class="p-2">
                    <span class="font-medium">{{ job.provider === 'muze' ? (job.muze_product_id || job.plan) : job.provider === '558669' ? (job.plan === 'pro20x' ? 'Pro200' : 'Pro100') : job.plan }}</span><span class="ml-2 text-xs text-gray-500">{{ legacyFendudu(job) ? t('accountRefill.retiredSupplier') : providerLabel(job.provider) }}</span>
                    <div class="max-w-48 break-all text-xs text-gray-500">{{ job.supplier_id || t('accountRefill.supplierIDPending') }}</div>
                    <div v-if="job.account_id" class="text-xs">{{ t('accountRefill.account') }} #{{ job.account_id }}</div>
                    <div v-if="job.provider || job.supplier_expires_at" class="mt-1 text-xs" :data-testid="job.provider === 'muze' ? 'muze-supplier-expiry' : 'refill-supplier-expiry'">
                      {{ t('accountRefill.supplierReclaimAt') }}：{{ job.supplier_expires_at ? formatSupplierTime(new Date(job.supplier_expires_at * 1000)) : job.provider === 'll' && job.ll_receipt_expires_at ? `${formatSupplierTime(new Date(job.ll_receipt_expires_at * 1000))} (${t('accountRefill.llEstimated')})` : legacyFendudu(job) ? '—' : t('accountRefill.supplierExpiryPending') }}
                    </div>
                  </td>
                  <td class="min-w-56 max-w-80 break-words p-2" data-testid="refill-job-reason">
                    <p class="font-medium">{{ job.reason || t('accountRefill.reasonUnknown') }}</p>
                    <p v-if="job.reason_detail" class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-300">{{ job.reason_detail }}</p>
                  </td>
                  <td class="max-w-80 p-2">
                    <span class="font-medium">{{ stateLabel(job.status) }}</span>
                    <div v-if="job.supplier_refund_phase" class="mt-1 text-xs text-gray-500">{{ t('accountRefill.refundPhase') }} · {{ refundPhaseLabel(job.supplier_refund_phase) }}</div>
                    <div v-if="job.supplier_status" class="mt-1 text-xs text-gray-500" data-testid="refill-supplier-status">{{ t('accountRefill.supplierStatus') }}: {{ supplierStateLabel(job.supplier_status, job.provider) }} · {{ job.supplier_status }}</div>
                    <div v-if="job.provider === '558669'" class="mt-1 space-y-1 text-xs text-gray-500" data-testid="558669-delivery-status">
                      <p>{{ t('accountRefill.entitlement') }}: {{ entitlementLabel(job.entitlement_status) }}</p>
                      <p>{{ t('accountRefill.deliveryVersion') }}: {{ job.applied_delivery_version ?? 0 }} / {{ job.delivery_version ?? 0 }}</p>
                      <p v-if="job.billing_status">{{ t('accountRefill.billingStatus') }}: {{ job.billing_status }}</p>
                    </div>
                    <div v-if="job.provider === 'll'" class="mt-1 text-xs text-gray-500">
                      <p v-if="job.billing_status">{{ t('accountRefill.llBillingStatus') }}: {{ job.billing_status }}</p>
                      <p v-if="job.delivery_version">{{ t('accountRefill.deliveryVersion') }}: {{ job.applied_delivery_version || 0 }} / {{ job.delivery_version }}</p>
                    </div>
                    <div v-if="job.supplier_error" class="mt-1 break-words text-xs text-amber-700 dark:text-amber-300">{{ t('accountRefill.supplierError') }}: {{ job.supplier_error }}</div>
                    <div v-if="job.error" class="mt-1 text-xs text-amber-700 dark:text-amber-300">{{ job.error }}</div>
                    <div v-if="job.scheduling_released_at" class="mt-1 text-xs text-gray-500" data-testid="refill-manually-released">{{ t('accountRefill.schedulingReleased') }} · {{ date(job.scheduling_released_at) }}</div>
                    <div v-else-if="job.timeout_ignored_at && view.config.timeout_retry_enabled !== false" class="mt-1 text-xs text-gray-500" data-testid="refill-timeout-released">{{ t('accountRefill.schedulingTimedOut') }} · {{ date(job.timeout_ignored_at) }}</div>
                    <button v-admin-write v-if="!legacyFendudu(job) && ['blocked', 'import_failed'].includes(job.status) && !(['muze', 'fendudu'].includes(job.provider || '') && !job.supplier_id && job.submission_started_at)" type="button" class="mt-2 text-xs text-primary-600 underline" :disabled="busy" :title="t('accountRefill.retryHint')" @click="retry(job.id)">{{ t('accountRefill.retry') }}</button>
                    <div v-if="job.provider === 'muze' && job.status === 'blocked' && !job.supplier_id && job.submission_started_at" class="mt-2 space-y-2"><label class="block text-xs">{{ t('accountRefill.muzeOrderID') }}<input v-model="reconcileIDs[job.id]" class="input mt-1" :disabled="busy" :data-testid="`muze-order-${job.id}`" /></label><button type="button" class="btn btn-secondary text-xs" :disabled="busy || !reconcileIDs[job.id]?.trim()" @click="reconcileMuze(job)">{{ t('accountRefill.muzeReconcile') }}</button></div>
                    <div v-if="job.provider === 'fendudu' && !legacyFendudu(job) && job.status === 'blocked' && !job.supplier_id && job.submission_started_at" class="mt-2 space-y-2"><label class="block text-xs">{{ t('accountRefill.fenduduOrderID') }}<input v-model="reconcileIDs[job.id]" class="input mt-1" :disabled="busy" :data-testid="`fendudu-order-${job.id}`" /></label><button type="button" class="btn btn-secondary text-xs" :disabled="busy || !reconcileIDs[job.id]?.trim()" @click="reconcileFendudu(job)">{{ t('accountRefill.fenduduReconcile') }}</button></div>
                    <details v-if="job.status === 'blocked' && (legacyFendudu(job) || !job.supplier_id)" class="mt-2 text-xs">
                      <summary class="cursor-pointer text-amber-700">{{ t(legacyFendudu(job) ? 'accountRefill.archiveLegacy' : 'accountRefill.dismiss') }}</summary>
                      <label class="mt-2 flex gap-2"><input v-model="confirmedJobs" type="checkbox" :value="job.id" />{{ t(legacyFendudu(job) ? 'accountRefill.confirmLegacy' : 'accountRefill.dismissHint') }}</label>
                      <button type="button" class="btn btn-secondary mt-2 text-xs" :disabled="busy || !confirmedJobs.includes(job.id)" @click="dismiss(job.id)">{{ t(legacyFendudu(job) ? 'accountRefill.archiveLegacy' : 'accountRefill.dismiss') }}</button>
                    </details>
                  </td>
                  <td v-if="job.provider === 'muze' || job.provider === 'fendudu'" class="p-2 tabular-nums">1 {{ t('accountRefill.muzeUnit') }}<div class="mt-1 text-xs text-gray-500">{{ t(job.provider === 'fendudu' && job.supplier_status === 'pay_failed' ? 'accountRefill.fenduduPaymentFundsPending' : 'accountRefill.muzePrepaid') }}</div></td>
                  <td v-else class="p-2 tabular-nums">{{ number(job.price) }} {{ job.provider === 'll' ? t('accountRefill.llYuan') : '' }}<div class="mt-1 whitespace-nowrap text-xs text-gray-500">{{ t(`accountRefill.${job.budget_released ? 'amountReleased' : job.supplier_status === 'succeeded' || job.provider === 'll' && job.billing_status === 'consumed' ? 'amountCharged' : 'amountHeld'}`) }}</div></td>
                  <td class="whitespace-nowrap p-2 tabular-nums">{{ elapsed(job) }}</td>
                  <td class="whitespace-nowrap p-2 text-xs">{{ date(job.created_at) }}</td>
                  <td class="p-2">
                    <button type="button" class="btn btn-secondary whitespace-nowrap text-xs" data-testid="refill-download" :disabled="!!downloadReason(job) || downloading.has(job.id)" :title="t(downloadReason(job) || 'accountRefill.downloadHint')" @click="download(job)">{{ t(downloading.has(job.id) ? 'accountRefill.downloading' : 'accountRefill.downloadJSON') }}</button>
                    <details v-admin-write v-if="canReleaseScheduling(job)" class="mt-2 min-w-48 max-w-64 text-xs" data-testid="refill-release-scheduling">
                      <summary class="cursor-pointer text-primary-600">{{ t('accountRefill.releaseScheduling') }}</summary>
                      <label class="mt-2 flex items-start gap-2"><input v-model="confirmedReleaseJobs" type="checkbox" :value="job.id" :disabled="busy" data-testid="refill-release-confirm" />{{ t('accountRefill.releaseSchedulingConfirm') }}</label>
                      <button type="button" class="btn btn-secondary mt-2 text-xs" :disabled="busy || !confirmedReleaseJobs.includes(job.id)" data-testid="refill-release-submit" @click="releaseScheduling(job.id)">{{ t('accountRefill.releaseScheduling') }}</button>
                    </details>
                  </td>
                </tr>
              </tbody>
            </table>
            <p v-if="!view.jobs.length" class="py-6 text-center text-sm text-gray-500">{{ t('accountRefill.noJobs') }}</p>
          </div>
          <Pagination v-if="view.jobs.length" v-model:page="jobsPage" :total="view.jobs.length" :page-size="jobsPageSize" :show-page-size-selector="false" data-testid="refill-jobs-pagination" />
        </div>
        <h4 class="text-sm font-medium">{{ t('accountRefill.evaluation') }}</h4>
        <p class="text-xs text-gray-500">{{ t('accountRefill.evaluationLocalHint') }} {{ t('accountRefill.evaluationUpdated') }}: {{ date(view.evaluation.checked_at) }}</p>
        <p v-if="view.evaluation.error" class="text-sm text-amber-700" role="alert">{{ view.evaluation.error }}</p>
        <div class="overflow-x-auto" data-testid="refill-evaluation"><table class="w-full text-left text-sm"><thead class="border-b text-xs text-gray-500 dark:border-dark-700"><tr><th class="p-2">{{ t('accountRefill.account') }}</th><th class="p-2">{{ t('accountRefill.status') }}</th><th class="p-2">{{ t('accountRefill.sourceExpiry') }}</th><th class="p-2">{{ t('accountRefill.localExpiry') }}</th><th class="p-2">{{ t('accountRefill.remaining5h') }}</th><th class="p-2">{{ t('accountRefill.remaining7d') }}</th></tr></thead><tbody><tr v-for="account in pagedEvaluation" :key="account.id" class="border-b border-gray-100 dark:border-dark-800"><td class="max-w-48 break-all p-2">#{{ account.id }} {{ account.name }}<div v-if="account.plan" class="text-xs text-gray-500">{{ planLabel(account.plan) }}</div></td><td class="p-2">{{ stateLabel(account.state) }}</td><td class="whitespace-nowrap p-2 text-xs">{{ date(account.source_expires_at) }}<div class="mt-1 text-xs text-gray-500">{{ t(`accountRefill.expirySource_${account.expiry_source || 'local'}`) }}</div></td><td class="whitespace-nowrap p-2 text-xs">{{ date(account.expires_at) }}</td><td class="p-2">{{ account.remaining_5h == null ? t('accountRefill.quotaUnknown') : `${number(account.remaining_5h)}%` }}<div v-if="account.min_remaining_5h != null" class="text-xs text-gray-500">{{ t('accountRefill.quotaThreshold', { percent: number(account.min_remaining_5h) }) }}</div></td><td class="p-2">{{ account.remaining_7d == null ? t('accountRefill.quotaUnknown') : `${number(account.remaining_7d)}%` }}<div v-if="account.min_remaining_7d != null" class="text-xs text-gray-500">{{ t('accountRefill.quotaThreshold', { percent: number(account.min_remaining_7d) }) }}</div></td></tr></tbody></table><p v-if="!view.evaluation.accounts?.length" class="py-4 text-center text-sm text-gray-500">{{ t('accountRefill.noAccounts') }}</p></div>
        <Pagination v-if="evaluationAccounts.length" v-model:page="evaluationPage" :total="evaluationAccounts.length" :page-size="evaluationPageSize" :show-page-size-selector="false" data-testid="refill-evaluation-pagination" />
      </div>
    </div>
    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-end gap-2">
      <p v-if="conflict" class="w-full text-sm text-amber-700" role="alert">{{ t('accountRefill.conflict') }}</p>
      <p v-if="error" class="w-full text-sm text-red-600 dark:text-red-400" role="alert">{{ error }}</p>
      <span class="mr-auto text-xs text-gray-500">{{ dirty ? t('accountRefill.dirty') : '' }}</span>
      <button type="button" class="btn btn-secondary whitespace-nowrap" :disabled="loading" @click="refresh(false)">{{ t('accountRefill.refresh') }}</button>
      <button type="button" class="btn btn-secondary whitespace-nowrap" :disabled="busy || !view || dirty" :title="t('accountRefill.checkHint')" @click="check">{{ t('accountRefill.check') }}</button>
      <button v-admin-write type="submit" form="refill-settings" class="btn btn-primary whitespace-nowrap" :disabled="busy || !dirty || conflict || !form" data-testid="refill-save">{{ t(busy ? 'accountRefill.saving' : 'accountRefill.save') }}</button>
      </div>
    </template>
  </BaseDialog>
  <TotpStepUpDialog :controller="downloadStepUp" />
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatNotificationTime } from '@/utils/beijingTime'
import { formatSupplierTime } from '@/utils/supplierTime'
import { getCodexFingerprintModeOptions } from '@/utils/codexFingerprintMode'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Pagination from '@/components/common/Pagination.vue'
import Toggle from '@/components/common/Toggle.vue'
import ImportSchedulingThreshold from './ImportSchedulingThreshold.vue'
import RefillSupplierBalances from './RefillSupplierBalances.vue'
import { isRefillPlanID, refillCatalogOptions, refillPlanLabel } from './refillPlans'
import { DEFAULT_SAME_ACCOUNT_RETRY_COUNT, MAX_SAME_ACCOUNT_RETRY_COUNT } from '@/components/account/sameAccountRetry'
import OpenAIPrivacyControl from '@/components/account/OpenAIPrivacyControl.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import AccountIPv6RotationControl from '@/components/account/AccountIPv6RotationControl.vue'
import { validIPv6Rotation } from '@/utils/accountIPv6Rotation'
import { accountRefillAPI, type MuzeProduct, type FenduduProduct, type RefillConfig, type RefillView, type RefillJob, type ManualRefillRequest } from '@/api/admin/accountRefill'
import { getAllIncludingInactive } from '@/api/admin/groups'
import type { AdminGroup, Proxy } from '@/types'
import { useAppStore } from '@/stores/app'
import { saveAs } from 'file-saver'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'

const props = defineProps<{ show: boolean; initialTab?: 'connection' | 'manual' | 'muze' | 'fendudu' | 'supplier558669' | 'll'; proxies?: Proxy[] }>()
const emit = defineEmits<{ close: [] }>()
const { t, te } = useI18n()
const deliveryProxyModes = ['direct', 'specified', 'random', 'ovh_ipv6', 'ovh_ipv6_backup', 'ovh_ipv6_next']
function deliveryProxyLabel(mode: string) {
  return t(mode.startsWith('ovh_ipv6') ? `ovhIPv6.mode.${mode}` : `accountRefill.${mode}`)
}
const codexFingerprintModeOptions = computed(() => getCodexFingerprintModeOptions(t))
const app = useAppStore()
const tabs = ['connection', 'rules', 'delivery', 'manual', 'muze', 'fendudu', 'supplier558669', 'll', 'notifications', 'progress'] as const
const activeTab = ref<typeof tabs[number]>('connection')
const tabsNav = ref<HTMLElement | null>(null)
const view = ref<RefillView | null>(null)
const form = ref<RefillConfig | null>(null)
const selectedGroup = ref(0)
const switchingGroup = ref(false)
const groups = ref<AdminGroup[]>([])
const manualProxies = computed(() => (props.proxies || []).filter(proxy => !proxy.managed_ipv6))
const confirmedJobs = ref<string[]>([])
const confirmedReleaseJobs = ref<string[]>([])
const downloading = ref(new Set<string>())
const downloadStepUp = useStepUp()
const jobsPageSize = 10
const jobsPage = ref(1)
const pagedJobs = computed(() => view.value?.jobs.slice((jobsPage.value - 1) * jobsPageSize, jobsPage.value * jobsPageSize) || [])
const evaluationPageSize = 10
const evaluationPage = ref(1)
const evaluationAccounts = computed(() => [...(view.value?.evaluation.accounts || [])].sort((a, b) => a.id - b.id))
const pagedEvaluation = computed(() => evaluationAccounts.value.slice((evaluationPage.value - 1) * evaluationPageSize, evaluationPage.value * evaluationPageSize))
const token = ref(''), mapping = ref('{}'), saved = ref(''), error = ref('')
const webhook = ref('')
const qqSecret = ref('')
const fenduduToken = ref(''), fenduduConnectionID = ref('')
const fenduduCatalogBusy = ref(false), fenduduCatalogError = ref('')
let fenduduCatalogRequest = 0
const muzeToken = ref(''), muzeConnectionID = ref('')
const supplier558669Token = ref('')
const llToken = ref(''), llBaseURL = ref(''), llFunding = ref('auto')
const llCatalogBusy = ref(false), llCatalogError = ref('')
let llCatalogRequest = 0
const llDirty = computed(() => !!llToken.value || llBaseURL.value !== (view.value?.ll?.base_url || '') || llFunding.value !== (view.value?.ll?.funding_mode || 'auto'))
const llProducts = computed(() => view.value?.ll?.products || [])
const llCatalog = computed(() => ({ available: (view.value?.ll?.wallet?.purchasing_power_cents || 0) / 100, items: llProducts.value.map(p => ({
  service: 'refill', plan: p.id, label: p.title ? `${p.title} (${p.id})` : p.id,
  price: p.price_cents / 100, price_version: p.price_cents, terms: p.aftersale_terms || '', reason: '',
  enabled: p.price_cents > 0 && !p.expired && !p.closed && p.can_purchase !== false && (p.stock == null || p.stock > 0 || p.delivery_mode === 'reserve') && (!p.status || ['active', 'available'].includes(p.status)) && (!p.type || p.type === 'account')
})) }))
const llMaxPrice = computed({ get: () => (form.value?.ll?.max_unit_price_cents || 0) / 100, set: value => { if (form.value?.ll) form.value.ll.max_unit_price_cents = Math.round(Number(value) * 100) } })
const llDailyBudget = computed({ get: () => (form.value?.ll?.daily_max_cents || 0) / 100, set: value => { if (form.value?.ll) form.value.ll.daily_max_cents = Math.round(Number(value) * 100) } })
const catalog558669Busy = ref(false), catalog558669Error = ref('')
let catalog558669Request = 0
const reconcileIDs = ref<Record<string, string>>({})
const backupProvider = (primary?: string) => form.value?.muze_fallback?.provider || (primary === 'muze' ? '1208' : 'muze')
const backupName = computed(() => providerLabel(backupProvider(automaticProvider.value)))
function providerConfigured(provider?: string) {
  if (provider === 'll') return !!view.value?.ll?.token_configured
  if (provider === '558669') return !!view.value?.supplier_558669?.token_configured
  if (provider === 'fendudu') return !!view.value?.fendudu?.token_configured
  if (provider === 'muze') return !!view.value?.muze?.token_configured
  return !!view.value?.token_configured || !!token.value.trim()
}
const fallbackConnectionMissing = computed(() => {
  const primary = form.value?.primary_provider || '1208'
  const providers = [primary, ...(form.value?.rotation_enabled ? form.value.rotation.map(step => step.provider || primary) : [])]
  return providers.some(provider => !providerConfigured(provider) || !providerConfigured(backupProvider(provider)))
})
const isFendudu = computed(() => activeTab.value === 'fendudu')
const isMuze = computed(() => activeTab.value === 'muze')
const is558669 = computed(() => activeTab.value === 'supplier558669')
const isLL = computed(() => activeTab.value === 'll')
const manualProvider = computed(() => isLL.value ? 'll' as const : isFendudu.value ? 'fendudu' as const : is558669.value ? '558669' as const : isMuze.value ? 'muze' as const : undefined)
function selectManualChannel(value: string) {
  if (!busy.value && (value === 'manual' || value === 'muze' || value === 'fendudu' || value === 'supplier558669' || value === 'll')) activeTab.value = value
}
const fenduduDirty = computed(() => fenduduToken.value !== '' || fenduduConnectionID.value !== (view.value?.fendudu?.connection_id || ''))
const fenduduProducts = computed(() => view.value?.fendudu?.products || [])
const fenduduProduct = computed(() => fenduduProducts.value.find(p => p.product === manualPlan.value))
const muzeDirty = computed(() => muzeToken.value !== '' || muzeConnectionID.value !== (view.value?.muze?.connection_id || ''))
const manualTokenConfigured = computed(() => providerConfigured(manualProvider.value))
const muzeProducts = computed(() => view.value?.muze?.products || [])
const muzeAlertOptions = computed(() => {
  const options = muzeProducts.value.map(p => ({ id: p.product, label: p.label && p.label !== p.product ? `${p.label} (${p.product})` : p.product, listed: true, remaining: p.remaining }))
  for (const id of form.value?.notifications.muze_remaining?.products || []) {
    if (!options.some(p => p.id === id)) options.push({ id, label: id, listed: false, remaining: 0 })
  }
  return options
})
const catalogBusy = ref(false), catalogError = ref('')
let catalogRequest = 0
function canBuyMuze(item?: MuzeProduct) {
  return !!item && item.available_now > 0 && !item.closed && !item.expired && !item.blocked_reason
}
function preferredMuzeProduct(tier?: string) {
  if (tier && !basePlans.includes(tier)) return muzeProducts.value.find(p => p.product === tier)
  const candidates = muzeProducts.value.filter(p => (p.plan || p.product) === tier)
  const standard = candidates.find(p => p.product === tier)
  return canBuyMuze(standard) ? standard : candidates.find(canBuyMuze) || standard || candidates[0]
}
const muzeProduct = computed(() => muzeProducts.value.find(p => p.product === manualPlan.value))
const manualProviderName = computed(() => providerLabel(manualProvider.value))
const manualRequests = ref<ManualRefillRequest[]>([])
const manualPending = computed(() => manualRequests.value.find(request => request.group_id === selectedGroup.value && request.provider === manualProvider.value))
const otherProviderPending = computed(() => manualRequests.value.some(request => request.group_id === selectedGroup.value && request.provider !== manualProvider.value))
const otherPendingNames = computed(() => [...new Set(manualRequests.value.filter(request => request.group_id === selectedGroup.value && request.provider !== manualProvider.value).map(request => providerLabel(request.provider)))].join(', '))
const manualPlans = ref({ primary: 'pro20x', fendudu: '', muze: '', '558669': 'pro20x', ll: '' })
const manualPlan = computed({
  get(): string {
    if (manualPending.value) return manualPending.value.plan
    if (isLL.value) return manualPlans.value.ll || llCatalog.value.items.find(p => p.enabled)?.plan || llProducts.value[0]?.id || ''
    if (isFendudu.value) return manualPlans.value.fendudu || fenduduProducts.value.find(p => p.product === 'pro50x')?.product || fenduduProducts.value[0]?.product || ''
    if (is558669.value) return manualPlans.value['558669']
    if (!isMuze.value) return manualPlans.value.primary
    if (manualPlans.value.muze) return manualPlans.value.muze
    const preferred = preferredMuzeProduct('pro20x')
    const item = canBuyMuze(preferred) ? preferred : muzeProducts.value.find(canBuyMuze) || preferred || muzeProducts.value[0]
    return item?.product || ''
  },
  set: value => { manualPlans.value[manualProvider.value || 'primary'] = value }
})
const legacyManualStorageKey = 'yoshub:manual-refill:pending'
const manualStorageKey = 'yoshub:manual-refill:pending:v2'
const manualStorageFailed = ref(false)
const notifiedManualImports = new Set<string>()
const loading = ref(false), busy = ref(false), conflict = ref(false), now = ref(Date.now())
let revision = 0, generation = 0, fetching = false
let timer: ReturnType<typeof setInterval> | undefined
const openAIGroups = computed(() => groups.value.filter(g => g.platform === 'openai' && g.status === 'active'))
const ruleGroups = computed(() => groups.value.filter(g => g.platform === 'openai'))
function planOptionLabel(item: { label: string; enabled: boolean }) {
  return item.enabled ? item.label : `${item.label} · ${t('accountRefill.planUnavailable')}`
}
function defaultPlan(provider?: string) {
  if (provider === 'll') return planOptions(provider).find(item => item.enabled)?.plan || ''
  if (provider === 'muze' || provider === 'fendudu') return form.value?.plan || plansForProvider(provider)[0] || ''
  return planOptions(provider).find(item => item.enabled)?.plan || form.value?.plan || 'pro5x'
}
const basePlans = ['pro5x', 'pro20x']
const fenduduPlanLabel = (value: string) => {
  const item = fenduduProducts.value.find(p => p.product === value)
  return item?.label && item.label !== value ? `${item.label} (${value})` : value
}
const muzePlanLabel = (value: string) => {
  const item = muzeProducts.value.find(p => p.product === value)
  if (basePlans.includes(value)) return `${value === 'pro5x' ? 'Pro5x' : 'Pro20x'} · ${t('accountRefill.muzeLegacyTier')}`
  return item ? (item.label && item.label !== value ? `${item.label} (${value})` : value) : `${value} · ${t('accountRefill.muzeUnlisted')}`
}
const planLabel = (value: string, provider?: string) => provider === 'll' ? llCatalog.value.items.find(p => p.plan === value)?.label || value : provider === 'fendudu' ? fenduduPlanLabel(value)
  : provider === 'muze' ? muzePlanLabel(value)
  : provider === '558669' ? ({ pro5x: 'Pro100', pro20x: 'Pro200' })[value] || refillPlanLabel(value)
  : refillCatalogOptions(view.value?.catalog).find(item => item.plan === value)?.label
  || (provider === '1208' ? refillPlanLabel(value)
  : muzeProducts.value.some(p => p.product === value) && !basePlans.includes(value) ? `Muze · ${muzePlanLabel(value)}`
  : ({ pro5x: 'Pro5x', pro20x: 'Pro20x', pro50x: 'Pro50x', promax: 'Pro Max' })[value] || fenduduPlanLabel(value))
const plansForProvider = (provider?: string, selected?: string) => provider === 'fendudu' || provider === 'muze'
  ? [...new Set([...(provider === 'muze' ? [...basePlans, ...muzeProducts.value.map(p => p.product)] : fenduduProducts.value.map(p => p.product)), ...(selected ? [selected] : [])])]
  : !provider || provider === '1208' ? refillCatalogOptions(view.value?.catalog, selected ? [selected] : []).map(item => item.plan)
  : basePlans
function planOptions(provider?: string, selected = '') {
  if (provider === 'll') return refillCatalogOptions(llCatalog.value, [selected])
  if (!provider || provider === '1208') return refillCatalogOptions(view.value?.catalog, [selected])
  const options = plansForProvider(provider, selected).map(plan => ({ plan, label: planLabel(plan, provider), enabled: true }))
  if (selected && !options.some(item => item.plan === selected)) options.push({ plan: selected, label: planLabel(selected, provider), enabled: false })
  return options
}
const validStoredFenduduPlan = (plan: string) => /^[a-zA-Z0-9_-]{1,128}$/.test(plan) && !['__proto__', 'constructor', 'prototype'].includes(plan) && !/rvak_/i.test(plan)
const validStoredMuzePlan = (plan: string) => /^[a-zA-Z0-9_-]{1,128}$/.test(plan) && !['__proto__', 'constructor', 'prototype'].includes(plan) && !/^tk_/i.test(plan)
const validProviderPlan = (provider: string | undefined, plan: string) => provider === 'll' ? isRefillPlanID(plan) && !/^mk_/i.test(plan) : provider === 'muze' ? validStoredMuzePlan(plan) : provider === 'fendudu' ? validStoredFenduduPlan(plan) : !provider || provider === '1208' ? isRefillPlanID(plan) : provider === '558669' && basePlans.includes(plan)
const backupProviders = computed(() => {
  const c = form.value
  return [...new Set([c?.primary_provider, ...(c?.rotation_enabled ? c.rotation.map(step => step.provider || c.primary_provider) : [])].map(backupProvider))]
})
const backupPlans = computed(() => {
  const selected = form.value?.muze_fallback?.plan
  return planOptions(backupProvider(automaticProvider.value), selected).filter(item => item.plan === selected || backupProviders.value.every(provider => validProviderPlan(provider, item.plan)))
})
function configuredConcurrency(config: RefillConfig, product: string, muze = muzeProducts.value.some(p => p.product === product)) {
  const tier = muze ? muzeProducts.value.find(p => p.product === product)?.plan || product.replace(/^(pro[1-9][0-9]*x)v[1-9][0-9]*$/, '$1') : product
  return config.plan_import_concurrency?.[product] ?? config.plan_import_concurrency?.[tier] ?? config.import_concurrency
}
const refillPlans = computed(() => {
  const c = form.value
  const primaryPlans = c ? [c.plan, ...(c.daily_schedules || []).map(row => row.plan)] : []
  const rotationPlans = (c?.rotation || []).map(step => step.plan)
  return [...new Set([...basePlans, ...llProducts.value.map(p => p.id), ...refillCatalogOptions(view.value?.catalog).map(item => item.plan), ...muzeProducts.value.map(p => p.product), ...fenduduProducts.value.map(p => p.product), ...primaryPlans, ...rotationPlans, c?.muze_fallback?.plan || '',
    ...Object.keys(c?.plan_import_concurrency || {}), ...Object.keys(c?.plan_quota_thresholds || {}), ...(view.value?.evaluation.accounts || []).map(account => account.plan || '')])]
    .filter(plan => (isRefillPlanID(plan) || validStoredFenduduPlan(plan)) && !/rvak_/i.test(plan) && !/^tk_/i.test(plan))
})
const legacyFendudu = (job: RefillJob) => job.provider === 'fendudu' && job.fendudu_version !== 2
const providerLabel = (value?: string) => value === 'll' ? 'LL' : value === 'fendudu' ? t('accountRefill.fenduduName') : value === '558669' ? '558669' : value === 'muze' ? 'Muze' : '1208'
const rotationPreview = computed(() => form.value?.rotation?.map(step => `${providerLabel(step.provider || form.value?.primary_provider)} · ${planLabel(step.plan, step.provider || form.value?.primary_provider)} × ${step.count}`).join(' → '))
const dirty = computed(() => !!form.value && (JSON.stringify(form.value) !== saved.value || token.value !== '' || webhook.value !== '' || qqSecret.value !== '' || mapping.value !== JSON.stringify(form.value.delivery.model_mapping || {}, null, 2)))
const usageItems = computed(() => {
  const v = view.value
  return [{ key: 'spent', value: v?.daily.spent_points }, { key: 'reserved', value: v?.daily.reserved_points }, { key: 'count', value: v?.daily.count }, { key: 'budget', value: v?.config.daily_max_points }, { key: 'ready', value: v?.evaluation.ready }, { key: 'expiring', value: v?.evaluation.expiring }, { key: 'pending', value: v?.evaluation.pending }, { key: 'needed', value: v?.evaluation.needed }]
})
const automaticPlan = computed(() => form.value?.rotation_enabled ? (dirty.value ? form.value.rotation[0]?.plan : view.value?.next_plan) : form.value?.plan)
const automaticProvider = computed(() => form.value?.rotation_enabled
  ? (dirty.value ? form.value.rotation[0]?.provider : view.value?.next_provider) || form.value?.primary_provider
  : form.value?.primary_provider)
const automaticMuzeProduct = computed(() => preferredMuzeProduct(automaticPlan.value))
const backupMuzeProduct = computed(() => preferredMuzeProduct(form.value?.muze_fallback?.plan || 'pro20x'))
const supplierPurchaseBlocked = computed(() => isLL.value ? (llDirty.value || llCatalogBusy.value || !manualQuote.value?.enabled || !view.value?.config.ll?.max_unit_price_cents || !view.value?.config.ll?.daily_max_cents) : isFendudu.value ? (fenduduDirty.value || fenduduCatalogBusy.value || !canBuyFendudu(fenduduProduct.value)) : isMuze.value ? (muzeDirty.value || catalogBusy.value || !canBuyMuze(muzeProduct.value)) : (!manualQuote.value?.enabled || (is558669.value && (!!supplier558669Token.value || catalog558669Busy.value))))
const quote = computed(() => (automaticProvider.value === 'll' ? llCatalog.value : automaticProvider.value === '558669' ? view.value?.supplier_558669?.catalog : view.value?.catalog)?.items.find(q => q.service === 'refill' && q.plan === automaticPlan.value))
const manualQuote = computed(() => (isLL.value ? llCatalog.value : is558669.value ? view.value?.supplier_558669?.catalog : view.value?.catalog)?.items.find(q => q.service === 'refill' && q.plan === manualPlan.value))
const manualGroups = computed(() => view.value?.config.delivery_group_ids.map(id => groups.value.find(g => g.id === id)?.name || `#${id}`).join('、'))
const manualDisabled = computed(() => busy.value || !view.value || manualStorageFailed.value || (!manualPending.value && (dirty.value || conflict.value || supplierPurchaseBlocked.value || !manualTokenConfigured.value || !view.value.config.push_enabled)))
const manualForceDisabled = computed(() => busy.value || !view.value || manualStorageFailed.value || dirty.value || conflict.value || supplierPurchaseBlocked.value || !manualTokenConfigured.value || !view.value.config.push_enabled)
const keyDays = computed(() => { const at = view.value?.key?.expires_at; return at && !at.startsWith('0001') ? (Date.parse(at) - now.value) / 86400000 : null })
const keyRemaining = computed(() => keyDays.value === null ? '' : keyDays.value <= 0 ? t('accountRefill.expired') : t('accountRefill.keyRemaining', { days: Math.floor(keyDays.value * 10) / 10 }))
const fixedExpiry = computed({ get: () => form.value?.delivery.fixed_expires_at ? new Date(form.value.delivery.fixed_expires_at * 1000 + 8 * 3600000).toISOString().slice(0, 16) : '', set: v => { if (form.value) form.value.delivery.fixed_expires_at = v ? Math.floor(Date.parse(`${v}:00+08:00`) / 1000) : null } })
type NumericKey = { [K in keyof RefillConfig]-?: RefillConfig[K] extends number ? K : never }[keyof RefillConfig]
const ruleFields = computed<{ key: NumericKey; min: number; max: number; step?: number }[]>(() => [
  ...(['min_ready', 'max_ready'] as const).map(key => ({ key, min: 1, max: 100 })),
  { key: 'lead_minutes', min: 0, max: 1440 },
  ...(['min_remaining_5h', 'min_remaining_7d'] as const).map(key => ({ key, min: 0, max: 100, step: 0.1 })),
  ...(form.value?.mode === 'capacity' ? [{ key: 'target_concurrency_percent' as const, min: 1, max: 100 }, { key: 'concurrency_sustain_seconds' as const, min: 1, max: 3600 }] : []),
  ...(form.value?.mode === 'interval' ? [{ key: 'interval_minutes' as const, min: 1, max: 10080 }, { key: 'interval_quantity' as const, min: 1, max: 100 }] : []),
  { key: 'check_seconds', min: 5, max: 3600 }, { key: 'cooldown_seconds', min: 5, max: 86400 }, { key: 'max_in_flight', min: 1, max: 20 }, { key: 'daily_max_count', min: 1, max: 1000 }, { key: 'daily_max_points', min: 0.01, max: 1e7, step: 0.01 }, { key: 'max_unit_price', min: 0, max: 1e7, step: 0.01 }
])
const deliveryFields = [{ key: 'priority', max: 2147483647, step: 1 }, { key: 'load_factor', max: 10000, step: 1 }, { key: 'rate_multiplier', max: 1000, step: 0.01 }] as const
const number = (v: number | null | undefined) => v == null ? '—' : v.toLocaleString(undefined, { maximumFractionDigits: 8 })
const forecastAccounts = computed(() => view.value?.evaluation.accounts.filter(account => account.forecast_loss) || [])
const refundPhaseLabel = (v: string) => ['none','waiting','pending','free','returned','unknown'].includes(v) ? t(`accountRefill.refundPhase_${v}`) : v
const date = (v: string | null | undefined) => !v || v.startsWith('0001') ? '—' : new Date(v).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false })
const stateLabel = (state: string) => te(`accountRefill.states.${state}`) ? t(`accountRefill.states.${state}`) : state
const entitlementLabel = (state?: string) => state && te(`accountRefill.entitlements.${state}`) ? t(`accountRefill.entitlements.${state}`) : state || t('accountRefill.unknown')
function supplierStateLabel(state: string, provider: RefillJob['provider']) {
  if (provider === 'll' && te(`accountRefill.llStages.${state}`)) return t(`accountRefill.llStages.${state}`)
  if (provider === 'fendudu' && te(`accountRefill.fenduduStages.${state}`)) return t(`accountRefill.fenduduStages.${state}`)
  if (provider === 'muze' && te(`accountRefill.muzeStages.${state}`)) return t(`accountRefill.muzeStages.${state}`)
  return ['queued', 'processing', 'succeeded', 'failed', 'review'].includes(state) ? stateLabel(state) : t('accountRefill.states.supplier_unknown')
}
function downloadReason(job: RefillJob) {
  if (job.provider === 'fendudu') return legacyFendudu(job) ? 'accountRefill.retiredSupplier' : 'accountRefill.fenduduDownload'
  if (job.provider === 'muze') return 'accountRefill.muzeDownload'
  if (job.status === 'delivery_expired' || (job.expires_at != null && job.expires_at * 1000 <= now.value)) return 'accountRefill.downloadExpired'
  if (job.provider === 'll') return job.status === 'imported' && job.account_id ? '' : 'accountRefill.llDownloadPending'
  const ready = job.supplier_status === 'succeeded' || job.provider === '558669' && ['queued', 'processing', 'review'].includes(job.supplier_status || '')
  if (!job.supplier_id || !ready || !job.result_ready) return 'accountRefill.downloadNotReady'
  return ''
}
function canReleaseScheduling(job: RefillJob) {
  return !job.scheduling_released_at && !job.account_id && (!job.provider || ['muze', '558669', 'll'].includes(job.provider) || job.provider === 'fendudu' && !legacyFendudu(job)) &&
    !['imported', 'failed', 'delivery_expired', 'dismissed'].includes(job.status) && !!(job.supplier_id || job.submission_started_at)
}
async function download(job: RefillJob) {
  if (!job.supplier_id || downloadReason(job) || downloading.value.has(job.id)) return
  const groupID = selectedGroup.value
  const current = generation
  downloading.value.add(job.id)
  try {
    const data = await downloadStepUp.run(() => accountRefillAPI.download(job.id, groupID))
    if (current !== generation) return
    saveAs(new Blob([data], { type: 'application/json;charset=utf-8' }), `sub2api-refill-${job.supplier_id.replace(/[^a-zA-Z0-9._-]/g, '_')}.json`)
    app.showSuccess(t('accountRefill.downloaded'))
  } catch (e) {
    if (current !== generation || isStepUpCancelled(e)) return
    error.value = isStepUpBlocked(e) ? t(stepUpBlockReason(e) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN' ? 'stepUp.adminApiKeyForbidden' : 'stepUp.notEnabled') : message(e)
  } finally { downloading.value.delete(job.id) }
}
const elapsed = (job: RefillJob) => { const seconds = Math.max(0, Math.floor(((job.finished_at ? Date.parse(job.finished_at) : now.value) - Date.parse(job.created_at)) / 1000)); return `${Math.floor(seconds / 60)}m ${seconds % 60}s` }
function initializeRotation() {
  if (!form.value?.rotation_enabled || form.value.rotation?.length) return
  if (['muze', 'fendudu'].includes(form.value.primary_provider || '')) {
    form.value.rotation = [{ plan: defaultPlan(form.value.primary_provider), count: 1 }]
    return
  }
  const options = planOptions(form.value.primary_provider).filter(item => item.enabled)
  const first = options.find(item => item.plan === 'pro20x')?.plan || options[0]?.plan || form.value.plan
  const second = options.find(item => item.plan !== first)?.plan
  form.value.rotation = [{ plan: first, count: 1 }, ...(second ? [{ plan: second, count: 2 }] : [])]
}
function setPlanConcurrency(plan: string, value: string) {
  if (!form.value) return
  const overrides = form.value.plan_import_concurrency ??= {}
  if (value === '') delete overrides[plan]
  else overrides[plan] = Number(value)
}
function togglePlanQuota(plan: string) {
  if (!form.value) return
  const thresholds = form.value.plan_quota_thresholds ??= {}
  if (thresholds[plan]) delete thresholds[plan]
  else thresholds[plan] = { min_remaining_5h: form.value.min_remaining_5h, min_remaining_7d: form.value.min_remaining_7d }
}
function moveRotation(index: number) { if (form.value && index > 0) { const rows = form.value.rotation; [rows[index - 1], rows[index]] = [rows[index]!, rows[index - 1]!] } }
async function switchGroup(id: number) {
  if (!id || busy.value || dirty.value || llDirty.value || muzeDirty.value || fenduduDirty.value || supplier558669Token.value || manualPending.value) return
  const current = ++generation
  busy.value = true; switchingGroup.value = true; error.value = ''
  try { const data = await accountRefillAPI.get(id); if (current === generation) accept(data, true) }
  catch (e) { if (current === generation) error.value = message(e) }
  finally { if (current === generation) { busy.value = false; switchingGroup.value = false } }
}
function accept(data: RefillView, reset: boolean) {
  if (!reset && data.config.group_id !== selectedGroup.value) return
  data.config.delivery.same_account_retry_count ??= DEFAULT_SAME_ACCOUNT_RETRY_COUNT
  data.config.delivery.privacy_enabled ??= true
  data.config.delivery.openai_responses_flatten_namespaces ??= false
  data.config.delivery.codex_request_compression ??= false
  data.config.delivery.health_duration_minutes ||= 100
  data.config.delivery.ipv6_rotation ??= { enabled: false, interval_minutes: 20, proxy_mode: 'ovh_ipv6' }
  data.config.forecast_enabled ??= true
  data.config.immediate_failure_retry ??= true
  data.config.emergency_concurrency ??= { enabled: false, limit: data.config.import_concurrency || 60 }
  data.config.timeout_retry_enabled ??= true
  data.config.timeout_retry_notify ??= true
  data.config.timeout_retry_minutes ??= 10
  data.config.primary_provider ||= '1208'
  data.config.muze_fallback ??= { enabled: false, failure_threshold: 3, timeout_minutes: 5 }
  data.config.muze_fallback.provider ??= ''
  data.config.muze_fallback.plan ||= 'pro20x'
  data.config.supplier_558669 ??= { max_unit_price: 60, daily_max_points: 3000 }
  data.config.ll ??= { max_unit_price_cents: 0, daily_max_cents: 0 }
  data.config.daily_schedules ??= data.config.daily_schedule ? [{ id: 'legacy', plan: '', ...data.config.daily_schedule }] : []
  for (const daily of data.config.daily_schedules) daily.day_mode ??= ''
  delete data.config.daily_schedule
  data.config.rotation ??= []
  data.config.rotation_enabled ??= false
  data.config.plan_quota_thresholds ??= {}
  data.config.notifications.refill_needed ??= false
  data.config.notifications.muze_remaining ??= { enabled: false, threshold: 5, products: [] }
  data.config.notifications.muze_remaining.products ??= []
  data.config.notifications.channel ||= 'wecom'
  data.config.notifications.qq_target_type ||= 'group'
  data.config.plan_import_concurrency ??= {}
  if (!reset && data.revision < revision) return
  const previousJobs = view.value?.config.group_id === data.config.group_id
    ? new Map(view.value.jobs.map(job => [job.id, job])) : null
  for (const job of data.jobs) {
    if ((!job.manual_request_id && job.reason !== '手动补号') || job.status !== 'imported' || !job.account_id) continue
    const key = `${data.config.group_id}:${job.id}`
    if (notifiedManualImports.has(key)) continue
    notifiedManualImports.add(key)
    const previous = previousJobs?.get(job.id)
    const pendingRequest = manualRequests.value.some(request => request.group_id === data.config.group_id && request.request_id === job.manual_request_id)
    if ((previous && (previous.status !== 'imported' || !previous.account_id)) || pendingRequest) {
      app.showSuccess(t('accountRefill.manualImported', { plan: job.muze_product_id || job.plan, account: job.account_id }))
    }
  }
  if (!reset && view.value && Date.parse(data.evaluation.checked_at) < Date.parse(view.value.evaluation.checked_at)) data.evaluation = view.value.evaluation
  if (!reset && dirty.value && data.revision !== revision) conflict.value = true
  if (reset || !dirty.value) {
    selectedGroup.value = data.config.group_id
    form.value = JSON.parse(JSON.stringify(data.config))
    mapping.value = JSON.stringify(data.config.delivery.model_mapping || {}, null, 2)
    saved.value = JSON.stringify(form.value)
    revision = data.revision
    conflict.value = false
  }
  if (!view.value || view.value.config.group_id !== data.config.group_id) {
    manualPlans.value.muze = ''
    manualPlans.value.ll = ''
    const options = refillCatalogOptions(data.catalog)
    manualPlans.value.primary = options.find(item => item.plan === 'pro20x' && item.enabled)?.plan || options.find(item => item.enabled)?.plan || options[0]?.plan || ''
    jobsPage.value = 1
    evaluationPage.value = 1
    confirmedJobs.value = []
    confirmedReleaseJobs.value = []
  } else {
    jobsPage.value = Math.min(jobsPage.value, Math.max(1, Math.ceil(data.jobs.length / jobsPageSize)))
    evaluationPage.value = Math.min(evaluationPage.value, Math.max(1, Math.ceil(data.evaluation.accounts.length / evaluationPageSize)))
  }
  if (reset || !fenduduDirty.value) fenduduConnectionID.value = data.fendudu?.connection_id || ''
  if (reset || !llDirty.value) { llBaseURL.value = data.ll?.base_url || ''; llFunding.value = data.ll?.funding_mode || 'auto' }
  if (view.value?.config.group_id === data.config.group_id && view.value.revision === data.revision && view.value.ll?.checked_at && data.ll?.checked_at && Date.parse(view.value.ll.checked_at) > Date.parse(data.ll.checked_at)) data.ll = view.value.ll
  if (view.value?.config.group_id === data.config.group_id && view.value.revision === data.revision && view.value.fendudu?.checked_at && data.fendudu?.checked_at && Date.parse(view.value.fendudu.checked_at) > Date.parse(data.fendudu.checked_at)) data.fendudu = view.value.fendudu
  if (reset || !muzeDirty.value) muzeConnectionID.value = data.muze?.connection_id || ''
  if (view.value?.config.group_id === data.config.group_id && view.value.revision === data.revision && view.value.muze?.checked_at && data.muze?.checked_at && Date.parse(view.value.muze.checked_at) > Date.parse(data.muze.checked_at)) data.muze = view.value.muze
  if (view.value?.config.group_id === data.config.group_id && view.value.revision === data.revision && view.value.supplier_558669?.checked_at && data.supplier_558669?.checked_at && Date.parse(view.value.supplier_558669.checked_at) > Date.parse(data.supplier_558669.checked_at)) data.supplier_558669 = view.value.supplier_558669
  view.value = data
  const currentPending = manualPending.value
  const confirmed = manualRequests.value.filter(request => request.group_id === data.config.group_id && data.jobs.some(job => job.manual_request_id === request.request_id && job.provider === request.provider))
  for (const request of confirmed) clearManualRequest(request)
  if (!reset && currentPending && confirmed.includes(currentPending) && ['manual', 'muze', 'fendudu', 'supplier558669', 'll'].includes(activeTab.value)) {
    activeTab.value = 'progress'; jobsPage.value = 1
  }
  now.value = Date.now()
}
function message(e: unknown) { const v = e as { message?: string; response?: { data?: { message?: string; error?: string } } }; return v.response?.data?.message || v.response?.data?.error || v.message || t('accountRefill.error') }
async function refresh(reset: boolean) {
  if (fetching || switchingGroup.value) return
  const current = generation
  fetching = true
  try { const data = await accountRefillAPI.get(selectedGroup.value || undefined); if (current === generation) { accept(data, reset); if (error.value === t('accountRefill.loadError')) error.value = '' } }
  catch { if (current === generation && !error.value) error.value = t('accountRefill.loadError') }
  finally { fetching = false }
}
function addDailySchedule() {
  if (!form.value || busy.value || (form.value.daily_schedules?.length || 0) >= 20) return
  form.value.daily_schedules ??= []
  form.value.daily_schedules.push({ id: crypto.randomUUID(), enabled: false, time: '08:00', quantity: 1, plan: form.value.plan, day_mode: '' })
}
function dailyStatus(id: string) {
  return view.value?.daily_schedule_statuses?.[id] || (id === 'legacy' ? view.value?.daily_schedule_status : undefined)
}
function saveError(reason: string, tab?: typeof activeTab.value) {
  if (tab) activeTab.value = tab
  error.value = reason
  app.showError(reason)
}
let revealingInvalid = false
async function revealInvalidField(event: Event) {
  const field = event.target
  if (revealingInvalid || !(field instanceof HTMLInputElement || field instanceof HTMLSelectElement || field instanceof HTMLTextAreaElement)) return
  // Native validation can report multiple fields for one click, including hidden tabs.
  revealingInvalid = true
  const tab = tabs.find(key => key === field.closest<HTMLElement>('[data-refill-tab]')?.dataset.refillTab)
  const label = field.labels?.[0]?.querySelector('.input-label')?.textContent?.trim()
  saveError([label, field.validationMessage].filter(Boolean).join(' · '), tab)
  await nextTick()
  field.focus()
  revealingInvalid = false
}
async function save() {
  if (!form.value || busy.value || conflict.value) return
  const emergency = form.value.emergency_concurrency
  if (emergency?.enabled && (!Number.isInteger(emergency.limit) || emergency.limit < 1 || emergency.limit > 10000)) {
    return saveError(t('accountRefill.emergencyInvalid'), 'rules')
  }
  if (form.value.delivery.proxy_mode === 'specified' && !form.value.delivery.proxy_id) {
    return saveError(t('accountRefill.specifiedProxyRequired'), 'delivery')
  }
  const rotation = form.value.delivery.ipv6_rotation
  if (rotation && !validIPv6Rotation(rotation)) {
    return saveError(t('accountRefill.ipv6RotationInvalid'), 'delivery')
  }
  if (rotation?.enabled && rotation.proxy_mode === 'ovh_ipv6_same_pool' && !['ovh_ipv6', 'ovh_ipv6_backup', 'ovh_ipv6_next'].includes(form.value.delivery.proxy_mode)) {
    return saveError(t('accountRefill.ipv6RotationInitialRequired'), 'delivery')
  }
  if (form.value.delivery.expiry_mode === 'health_duration') {
    const minutes = form.value.delivery.health_duration_minutes
    if (!Number.isInteger(minutes) || minutes! < 1 || minutes! > 525600) {
      return saveError(t('accountRefill.healthDurationInvalid'), 'delivery')
    }
    form.value.delivery.auto_pause_on_expired = true
  }
  const alert = form.value.notifications.muze_remaining
  if (alert?.enabled && (!alert.products.length || alert.products.length > 64 || !Number.isInteger(alert.threshold) || alert.threshold < 0 || alert.threshold > 10000000)) {
    return saveError(t('accountRefill.muzeAlertInvalid'), 'notifications')
  }
  const fallback = form.value.muze_fallback
  if (fallback && !backupProviders.value.every(provider => validProviderPlan(provider, fallback.plan || 'pro20x'))) {
    return saveError(t('accountRefill.backupPlanInvalid'), 'rules')
  }
  if (fallback && (!Number.isInteger(fallback.failure_threshold) || fallback.failure_threshold < 1 || fallback.failure_threshold > 100 || !Number.isInteger(fallback.timeout_minutes) || fallback.timeout_minutes < 1 || fallback.timeout_minutes > 1440)) {
    return saveError(t('accountRefill.fallbackInvalid'), 'rules')
  }
  if (fallback?.enabled && fallbackConnectionMissing.value) {
    return saveError(t('accountRefill.fallbackConnectionRequired'), 'rules')
  }
  if (!Number.isInteger(form.value.timeout_retry_minutes) || form.value.timeout_retry_minutes! < 1 || form.value.timeout_retry_minutes! > 1440) {
    return saveError(t('accountRefill.timeoutRetryInvalid'), 'rules')
  }
  if ((form.value.daily_schedules?.length || 0) > 20 || form.value.daily_schedules?.some(daily => !/^([01]\d|2[0-3]):[0-5]\d$/.test(daily.time) || !Number.isInteger(daily.quantity) || daily.quantity < 1 || daily.quantity > 100 || !(daily.plan === '' || validProviderPlan(form.value?.primary_provider, daily.plan)))) {
    return saveError(t('accountRefill.dailyInvalid'), 'rules')
  }
  let parsed: unknown
  try { parsed = JSON.parse(mapping.value); if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object' || Object.values(parsed).some(v => typeof v !== 'string')) throw new Error() }
  catch { return saveError(t('accountRefill.mappingError'), 'delivery') }
  busy.value = true; error.value = ''
  try {
    const config = JSON.parse(JSON.stringify(form.value)) as RefillConfig
    if (config.emergency_concurrency && !config.emergency_concurrency.enabled && !Number.isInteger(config.emergency_concurrency.limit)) {
      config.emergency_concurrency.limit = config.import_concurrency || 60
    }
    config.delivery.model_mapping = parsed as Record<string, string>
    const data = qqSecret.value
      ? await accountRefillAPI.save(config, token.value, revision, webhook.value, qqSecret.value)
      : await accountRefillAPI.save(config, token.value, revision, webhook.value)
    token.value = ''; webhook.value = ''; qqSecret.value = ''; accept(data, true); app.showSuccess(t('accountRefill.saved'))
  } catch (e) { saveError(message(e)) }
  finally { busy.value = false }
}
function onExpiryModeChange() {
  if (form.value?.delivery.expiry_mode === 'health_duration') form.value.delivery.auto_pause_on_expired = true
}
async function testNotification() {
  if (busy.value || dirty.value || conflict.value || !view.value) return
  busy.value = true; error.value = ''
  try { accept(await accountRefillAPI.testNotification(selectedGroup.value, revision), true) }
  catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
async function refreshMuzeCatalog() {
  const group = selectedGroup.value, rev = revision, id = ++catalogRequest
  catalogBusy.value = true; catalogError.value = ''
  try {
    const latest = await accountRefillAPI.muzeProducts(group)
    if (id === catalogRequest && view.value?.config.group_id === group && revision === rev) view.value.muze = latest
  } catch (e) { if (id === catalogRequest) catalogError.value = message(e) }
  finally { if (id === catalogRequest) catalogBusy.value = false }
}
async function refresh558669Catalog() {
  const group = selectedGroup.value, rev = revision, id = ++catalog558669Request
  catalog558669Busy.value = true; catalog558669Error.value = ''
  try {
    const latest = await accountRefillAPI.catalog558669(group)
    if (id === catalog558669Request && view.value?.config.group_id === group && revision === rev) view.value.supplier_558669 = latest
  } catch (e) { if (id === catalog558669Request) catalog558669Error.value = message(e) }
  finally { if (id === catalog558669Request) catalog558669Busy.value = false }
}
async function save558669() {
  if (busy.value || dirty.value || conflict.value || manualPending.value) return
  busy.value = true; error.value = ''; generation++
  try {
    const data = await accountRefillAPI.configure558669(selectedGroup.value, supplier558669Token.value, revision)
    supplier558669Token.value = ''; accept(data, true); app.showSuccess(t('accountRefill.saved'))
  } catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
watch([is558669, selectedGroup, () => view.value?.supplier_558669?.token_configured, () => props.show], () => {
  catalog558669Request++; catalog558669Busy.value = false; catalog558669Error.value = ''
  if (props.show && is558669.value && selectedGroup.value > 0 && view.value?.supplier_558669?.token_configured) void refresh558669Catalog()
})
const showMuzeCatalog = computed(() => isMuze.value || activeTab.value === 'rules' || activeTab.value === 'delivery' || (activeTab.value === 'notifications' && !!form.value?.notifications.muze_remaining?.enabled))
watch([showMuzeCatalog, selectedGroup, () => view.value?.muze?.token_configured, () => props.show], () => {
  catalogRequest++; catalogBusy.value = false; catalogError.value = ''
  if (props.show && showMuzeCatalog.value && selectedGroup.value > 0 && view.value?.muze?.token_configured) void refreshMuzeCatalog()
})
async function saveMuze() {
  if (busy.value || dirty.value || conflict.value || manualPending.value) return
  busy.value = true; error.value = ''; generation++
  try {
    const data = await accountRefillAPI.configureMuze(selectedGroup.value, muzeToken.value, muzeConnectionID.value, revision)
    muzeToken.value = ''; accept(data, true); app.showSuccess(t('accountRefill.saved'))
  } catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
async function reconcileMuze(job: RefillJob) {
  const id = reconcileIDs.value[job.id]?.trim()
  if (busy.value || !id) return
  busy.value = true; error.value = ''; generation++
  try { accept(await accountRefillAPI.reconcileMuze(job.id, selectedGroup.value, id), false); delete reconcileIDs.value[job.id] }
  catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
async function check() { if (busy.value || dirty.value) return; busy.value = true; error.value = ''; try { accept(await accountRefillAPI.check(selectedGroup.value), false) } catch (e) { error.value = message(e) } finally { busy.value = false } }
async function retry(id: string) { if (busy.value) return; busy.value = true; error.value = ''; try { accept(await accountRefillAPI.retry(id, selectedGroup.value), false) } catch (e) { error.value = message(e) } finally { busy.value = false } }
async function dismiss(id: string) { if (busy.value || !confirmedJobs.value.includes(id)) return; busy.value = true; error.value = ''; try { accept(await accountRefillAPI.dismiss(id, selectedGroup.value), false); confirmedJobs.value = confirmedJobs.value.filter(v => v !== id) } catch (e) { error.value = message(e) } finally { busy.value = false } }
async function releaseScheduling(id: string) {
  if (busy.value || !confirmedReleaseJobs.value.includes(id)) return
  const current = generation, groupID = selectedGroup.value
  busy.value = true; error.value = ''
  try {
    const data = await accountRefillAPI.releaseScheduling(id, groupID)
    if (current !== generation) return
    accept(data, false)
    confirmedReleaseJobs.value = confirmedReleaseJobs.value.filter(value => value !== id)
    app.showSuccess(t('accountRefill.schedulingReleased'))
  } catch (e) { if (current === generation) error.value = message(e) }
  finally { if (current === generation) busy.value = false }
}
function persistManualRequests(requests: ManualRefillRequest[]) {
  // Write all suppliers before removing the legacy slot. A failed write must
  // never discard an uncertain request or allow a new purchase without a receipt.
  sessionStorage.setItem(manualStorageKey, JSON.stringify(requests))
  sessionStorage.removeItem(legacyManualStorageKey)
  manualRequests.value = requests
}
function clearManualRequest(request: ManualRefillRequest) {
  if (manualPending.value?.request_id === request.request_id) manualPlan.value = request.plan
  const remaining = manualRequests.value.filter(item => item.request_id !== request.request_id)
  try { persistManualRequests(remaining) }
  catch { manualStorageFailed.value = true; error.value = t('accountRefill.manualStorageError') }
}
function restoreManualRequests() {
  manualRequests.value = []; manualStorageFailed.value = false
  try {
    const raw = sessionStorage.getItem(manualStorageKey)
    const requests: unknown = raw ? JSON.parse(raw) : []
    if (!Array.isArray(requests)) throw new Error('Invalid manual request storage')
    const legacy = sessionStorage.getItem(legacyManualStorageKey)
    if (legacy) requests.push(JSON.parse(legacy))
    for (const request of requests) {
      if (request?.provider === 'fendudu' && request.fendudu_version !== 2) {
        // Retain retired receipts for inspection. Never retry them against either supplier.
        const archiveKey = manualStorageKey + ':retired'
        const archived = JSON.parse(sessionStorage.getItem(archiveKey) || '[]')
        if (!archived.some((r: { request_id: string }) => r.request_id === request.request_id)) sessionStorage.setItem(archiveKey, JSON.stringify([...archived, request]))
        continue
      }
      if (!request || typeof request !== 'object' || typeof request.request_id !== 'string' || typeof request.plan !== 'string' || !validProviderPlan(request.provider, request.plan) || !Number.isInteger(request.revision) || (request.group_id != null && (!Number.isInteger(request.group_id) || request.group_id <= 0)) || (request.provider != null && request.provider !== 'muze' && request.provider !== '558669' && request.provider !== 'fendudu' && request.provider !== 'll') || (request.force != null && typeof request.force !== 'boolean')) throw new Error('Invalid manual request storage')
      if (!manualRequests.value.some(item => item.request_id === request.request_id)) manualRequests.value.push(request as ManualRefillRequest)
    }
  } catch { manualStorageFailed.value = true; error.value = t('accountRefill.manualStorageError') }
}
async function submitManual(force = false) {
  if (!['manual', 'muze', 'fendudu', 'supplier558669', 'll'].includes(activeTab.value) || (force ? manualForceDisabled.value : manualDisabled.value)) return
  const request = (!force && manualPending.value) || { request_id: `${Date.now()}:${crypto.randomUUID()}`, plan: manualPlan.value, revision, group_id: selectedGroup.value, ...(manualProvider.value ? { provider: manualProvider.value } : {}), ...(isFendudu.value ? { fendudu_version: 2 } : {}), ...(force ? { force: true } : {}) }
  const remaining = manualRequests.value.filter(item => item.group_id !== request.group_id || item.provider !== request.provider)
  try { persistManualRequests([...remaining, request]) }
  catch { error.value = t('accountRefill.manualStorageError'); return }
  busy.value = true; error.value = ''; generation++
  try {
    const data = await accountRefillAPI.manual(request)
    accept(data, false); clearManualRequest(request); activeTab.value = 'progress'; jobsPage.value = 1
    if (!data.jobs.some(job => job.manual_request_id === request.request_id && job.status === 'imported' && job.account_id)) {
      app.showSuccess(t('accountRefill.manualAccepted'))
    }
  } catch (e) {
    const failure = e as { status?: number; response?: { status?: number } }
    const status = failure.status ?? failure.response?.status
    if (status === 400 || status === 401 || status === 403) clearManualRequest(request)
    if (status === 400 && isFendudu.value) void refreshFenduduCatalog()
    if (status === 400 && isMuze.value) void refreshMuzeCatalog()
    if (status === 400 && is558669.value) void refresh558669Catalog()
    if (status === 400 && isLL.value) void refreshLLCatalog()
    error.value = message(e)
  } finally { busy.value = false }
}
watch([activeTab, loading], async () => {
  await nextTick()
  tabsNav.value?.querySelector<HTMLElement>('[aria-pressed="true"]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
})
function close() { if (!busy.value) emit('close') }
watch(() => props.show, async show => {
  const current = ++generation
  if (timer) clearInterval(timer)
  token.value = ''; muzeToken.value = ''; fenduduToken.value = ''; fenduduConnectionID.value = ''; supplier558669Token.value = ''; muzeConnectionID.value = ''; reconcileIDs.value = {}
  llToken.value = ''; llBaseURL.value = ''; llFunding.value = 'auto'; llCatalogRequest++
  webhook.value = ''; qqSecret.value = ''
  downloadStepUp.onCancel()
  if (!show) return
  loading.value = true; error.value = ''; form.value = null; view.value = null; activeTab.value = props.initialTab || 'connection'
  restoreManualRequests()
  try {
    const [initial, allGroups] = await Promise.all([accountRefillAPI.get(), getAllIncludingInactive()])
    const firstGroup = initial.rules?.[0]?.group_id || allGroups.find(g => g.platform === 'openai' && g.status === 'active')?.id
    let data = !initial.config.group_id && firstGroup ? await accountRefillAPI.get(firstGroup) : initial
    // Pre-group legacy requests belong to the default rule, not whichever
    // supplier/group the administrator happens to view next.
    for (const request of manualRequests.value) request.group_id ??= data.config.group_id
    const pending = manualRequests.value.find(request => request.provider === manualProvider.value)
    if (['manual', 'muze', 'fendudu', 'supplier558669', 'll'].includes(activeTab.value) && pending?.group_id && pending.group_id !== data.config.group_id) data = await accountRefillAPI.get(pending.group_id)
    if (current === generation) { groups.value = allGroups; accept(data, true) }
  }
  catch { if (current === generation) error.value = t('accountRefill.loadError') }
  finally { if (current === generation) loading.value = false }
  if (current === generation) timer = setInterval(() => { now.value = Date.now(); void refresh(false) }, 15000)
}, { immediate: true })
onBeforeUnmount(() => { generation++; catalog558669Request++; fenduduCatalogRequest++; downloadStepUp.onCancel(); token.value = ''; muzeToken.value = ''; fenduduToken.value = ''; fenduduConnectionID.value = ''; supplier558669Token.value = ''; webhook.value = ''; qqSecret.value = ''; if (timer) clearInterval(timer) })
onBeforeUnmount(() => { llCatalogRequest++; llToken.value = '' })

async function refreshLLCatalog() {
  const group = selectedGroup.value, rev = revision, id = ++llCatalogRequest
  llCatalogBusy.value = true; llCatalogError.value = ''
  try {
    const latest = await accountRefillAPI.llProducts(group)
    if (id === llCatalogRequest && view.value?.config.group_id === group && revision === rev) view.value.ll = latest
  } catch (e) { if (id === llCatalogRequest) llCatalogError.value = message(e) }
  finally { if (id === llCatalogRequest) llCatalogBusy.value = false }
}

async function saveLL() {
  if (busy.value || dirty.value || conflict.value || manualPending.value) return
  busy.value = true; error.value = ''; generation++
  try {
    const data = await accountRefillAPI.configureLL(selectedGroup.value, llBaseURL.value, llToken.value, llFunding.value, revision)
    llToken.value = ''; accept(data, true); app.showSuccess(t('accountRefill.saved'))
  } catch (e) { error.value = message(e) }
  finally { busy.value = false }
}

const showLLCatalog = computed(() => isLL.value || activeTab.value === 'rules' || activeTab.value === 'delivery')
watch([showLLCatalog, selectedGroup, () => view.value?.ll?.token_configured, () => props.show], () => {
  llCatalogRequest++; llCatalogBusy.value = false; llCatalogError.value = ''
  if (props.show && showLLCatalog.value && selectedGroup.value > 0 && view.value?.ll?.token_configured) void refreshLLCatalog()
})


async function refreshFenduduCatalog() {
  const group = selectedGroup.value, rev = revision, id = ++fenduduCatalogRequest
  fenduduCatalogBusy.value = true; fenduduCatalogError.value = ''
  try {
    const latest = await accountRefillAPI.fenduduProducts(group)
    if (id === fenduduCatalogRequest && view.value?.config.group_id === group && revision === rev) view.value.fendudu = latest
  } catch (e) { if (id === fenduduCatalogRequest) fenduduCatalogError.value = message(e) }
  finally { if (id === fenduduCatalogRequest) fenduduCatalogBusy.value = false }
}

async function saveFendudu() {
  if (busy.value || dirty.value || conflict.value || manualPending.value) return
  busy.value = true; error.value = ''; generation++
  try {
    const data = await accountRefillAPI.configureFendudu(selectedGroup.value, fenduduToken.value, fenduduConnectionID.value, revision)
    fenduduToken.value = ''; accept(data, true); app.showSuccess(t('accountRefill.saved'))
  } catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
async function reconcileFendudu(job: RefillJob) {
  const id = reconcileIDs.value[job.id]?.trim()
  if (busy.value || !id) return
  busy.value = true; error.value = ''; generation++
  try { accept(await accountRefillAPI.reconcileFendudu(job.id, selectedGroup.value, id), false); delete reconcileIDs.value[job.id] }
  catch (e) { error.value = message(e) }
  finally { busy.value = false }
}

function canBuyFendudu(item?: FenduduProduct) {
  return !!item && item.available_now > 0 && !item.expired && !item.blocked_reason
}
watch(fenduduProducts, products => {
  if (!manualPlans.value.fendudu && products.length) {
    manualPlans.value.fendudu = products.find(p => p.product === 'pro50x')?.product || products[0]!.product
  }
})
watch([isFendudu, selectedGroup, () => view.value?.fendudu?.token_configured, () => props.show], () => {
  fenduduCatalogRequest++; fenduduCatalogBusy.value = false; fenduduCatalogError.value = ''
  if (props.show && isFendudu.value && selectedGroup.value > 0 && view.value?.fendudu?.token_configured) void refreshFenduduCatalog()
})

</script>
