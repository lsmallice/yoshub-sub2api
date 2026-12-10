<template>
  <button v-admin-write
    type="button"
    role="switch"
    :aria-label="label"
    :aria-checked="enabled"
    :disabled="disabled"
    :class="[
      'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 focus-visible:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50',
      enabled ? 'bg-primary-600' : 'bg-gray-300 dark:bg-dark-500'
    ]"
    @click="emit('toggle')"
  >
    <span :class="['inline-block h-4 w-4 rounded-full bg-white transition-transform', enabled ? 'translate-x-6' : 'translate-x-1']" />
  </button>
</template>

<script setup lang="ts">
defineProps<{ enabled: boolean, disabled: boolean, label: string }>()
const emit = defineEmits<{ toggle: [] }>()
</script>
