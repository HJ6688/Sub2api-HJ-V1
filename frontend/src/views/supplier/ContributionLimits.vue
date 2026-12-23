<template>
  <fieldset class="space-y-3" :disabled="readonly">
    <legend class="text-sm font-medium">{{ t('supplier.limits') }}</legend>
    <p class="text-xs text-gray-500 dark:text-dark-400">
      {{ t(account ? 'supplier.personalLimitHint' : 'supplier.siteLimitHint') }}
    </p>
    <div class="grid gap-3 sm:grid-cols-2">
      <label v-for="key in keys" :key="key" class="block text-sm">
        {{ t('supplier.limitNames.' + key) }}
        <span v-if="account" class="mt-1 block text-xs text-gray-500 dark:text-dark-400">
          {{ t('supplier.usedLimit', { used: account.usage?.[key] ?? '0', cap: account.site_limits?.[key] || t('supplier.unlimited') }) }}
        </span>
        <input :value="modelValue?.[key] || ''" :name="key" class="input mt-1"
          :inputmode="key.endsWith('_amount') ? 'decimal' : 'numeric'"
          :pattern="key.endsWith('_amount') ? '(0|[1-9][0-9]{0,11})([.][0-9]{1,8})?' : '(0|[1-9][0-9]{0,11})'"
          :placeholder="account ? t('supplier.followSite') : t('supplier.unlimited')"
          @input="change(key, $event)" />
      </label>
    </div>
    <p v-if="account?.limited_until" class="text-sm text-amber-600">
      {{ t('supplier.limitReached', { time: new Date(account.limited_until).toLocaleString() }) }}
    </p>
  </fieldset>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { ContributionLimits, HostingAccount } from '@/api/supplier'
const props = defineProps<{ modelValue: ContributionLimits; account?: HostingAccount; readonly?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [limits: ContributionLimits] }>()
const { t } = useI18n()
const keys = ['day_amount', 'month_amount', 'day_requests', 'month_requests', 'day_tokens', 'month_tokens'] as const
function change(key: keyof ContributionLimits, event: Event) {
  const input = event.target as HTMLInputElement
  const value = input.value.trim()
  const cap = props.account?.site_limits?.[key]
  input.setCustomValidity(cap && Number(value) > Number(cap) ? t('supplier.aboveLimit') : '')
  emit('update:modelValue', { ...props.modelValue, [key]: value })
}
</script>
