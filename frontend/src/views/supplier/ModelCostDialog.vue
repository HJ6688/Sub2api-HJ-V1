<template>
  <BaseDialog :show="true" :title="t('supplier.modelCosts')" width="wide" @close="emit('close')">
    <form id="supplier-model-cost" class="space-y-4" @submit.prevent="save">
      <p class="text-sm text-gray-500 dark:text-dark-400">{{ t('supplier.costIntro') }}</p>
      <fieldset class="space-y-4" :disabled="saving || resetting">
        <label class="block text-sm">
          {{ t('supplier.configuredCosts') }}
          <select name="version" class="input mt-1" :value="form.id" @change="selectVersion">
            <option :value="0">{{ t('supplier.newCost') }}</option>
            <option v-for="rule in rules" :key="rule.id" :value="rule.id">
              {{ providers[rule.platform] }} · {{ rule.model }} · {{ t('supplier.costModes.' + rule.mode) }} #{{ rule.id }}
            </option>
          </select>
        </label>
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block text-sm">
            {{ t('supplier.platform') }}
            <select v-model="form.platform" name="platform" class="input mt-1" :disabled="!!form.id">
              <option v-for="(label, key) in providers" :key="key" :value="key">{{ label }}</option>
            </select>
          </label>
          <label class="block text-sm">
            {{ t('supplier.model') }}
            <input v-model.trim="form.model" name="model" class="input mt-1" required maxlength="255"
              :disabled="!!form.id" spellcheck="false" autocomplete="off" />
          </label>
        </div>
        <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('supplier.modelMatch') }}</p>
        <label class="block text-sm">
          {{ t('supplier.costMode') }}
          <select v-model="form.mode" name="mode" class="input mt-1">
            <option v-for="mode in modes" :key="mode" :value="mode">{{ t('supplier.costModes.' + mode) }}</option>
          </select>
        </label>
        <template v-if="form.mode === 'operating'">
          <label class="block text-sm">
            {{ t('supplier.costMethod') }}
            <select v-model="form.method" name="method" class="input mt-1" @change="form.value = '0'">
              <option v-for="method in methods" :key="method" :value="method">{{ t('supplier.costMethods.' + method) }}</option>
            </select>
          </label>
          <template v-if="form.method === 'usage'">
            <label class="block text-sm">
              {{ t('supplier.imagePolicy') }}
              <select v-model="form.image_policy" name="image_policy" class="input mt-1">
                <option value="add">{{ t('supplier.imagePolicies.add') }}</option>
                <option value="images_only">{{ t('supplier.imagePolicies.images_only') }}</option>
              </select>
            </label>
            <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('supplier.usageCostHint') }}</p>
            <div class="grid gap-4 sm:grid-cols-2">
              <label v-for="key in fields" :key="key" class="block text-sm">
                {{ t('supplier.costUnits.' + key) }}
                <input v-model.trim="form[key]" :name="key" class="input mt-1" inputmode="decimal"
                  required :pattern="amountPattern" :title="t('supplier.rateFormat')" />
              </label>
            </div>
          </template>
          <label v-else class="block text-sm">
            {{ t('supplier.costUnits.' + form.method) }}
            <input v-model.trim="form.value" name="value" class="input mt-1" inputmode="decimal"
              required :pattern="amountPattern" :title="t('supplier.rateFormat')" />
          </label>
        </template>
      </fieldset>
      <p v-if="resetting" role="alert" class="text-sm text-amber-600">
        {{ t('supplier.resetCostHint', { platform: providers[form.platform], model: form.model }) }}
      </p>
      <p v-else-if="validation" role="alert" class="text-sm text-red-600">{{ validation }}</p>
    </form>
    <template #footer>
      <button v-if="form.id && !resetting" class="btn btn-secondary mr-auto" :disabled="saving" @click="resetting = true">
        {{ t('supplier.resetCost') }}
      </button>
      <button class="btn btn-secondary" :disabled="saving" @click="cancel">{{ t('supplier.cancel') }}</button>
      <button type="submit" form="supplier-model-cost" class="btn btn-primary" :disabled="saving || (!resetting && !!validation)">
        {{ t(resetting ? 'supplier.confirmAction' : 'supplier.save') }}
      </button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { ModelCostChange, ModelCostRule } from '@/api/supplier'

const props = defineProps<{
  rules: ModelCostRule[]
  initial?: Pick<ModelCostRule, 'platform' | 'model'>
  saving: boolean
}>()
const emit = defineEmits<{ close: []; save: [change: ModelCostChange] }>()
const { t } = useI18n()
const providers = { openai: 'GPT / OpenAI', anthropic: 'Claude', gemini: 'Gemini' }
const modes = ['native', 'operating', 'gross'] as const
const methods = ['usage', 'fixed', 'percent'] as const
const fields = ['input_per_million', 'output_per_million', 'cache_read_per_million', 'cache_write_per_million', 'image_each'] as const
const amountPattern = '(0|[1-9][0-9]{0,11})([.][0-9]{1,8})?'
const validRate = new RegExp('^' + amountPattern + '$')
const resetting = ref(false)

function draft(rule?: ModelCostRule): ModelCostRule {
  if (rule) return { ...rule, method: rule.method || 'usage' }
  return {
    id: 0, platform: 'openai', model: '', mode: 'gross', method: 'usage', image_policy: 'add', value: '0',
    input_per_million: '0', output_per_million: '0', cache_read_per_million: '0',
    cache_write_per_million: '0', image_each: '0'
  }
}

const current = props.rules.find(r => r.platform === props.initial?.platform && r.model === props.initial.model)
const form = ref<ModelCostRule>({ ...draft(current), ...props.initial })

function selectVersion(event: Event) {
  const id = Number((event.target as HTMLSelectElement).value)
  form.value = draft(props.rules.find(r => r.id === id))
}

const validation = computed(() => {
  const r = form.value
  if (/[?*]/.test(r.model)) return t('supplier.modelMatch')
  if (!r.id && props.rules.some(rule => rule.platform === r.platform && rule.model === r.model)) {
    return t('supplier.costDuplicate')
  }
  if (r.mode === 'operating') {
    const rates = r.method === 'usage' ? fields.map(key => r[key]) : [r.value]
    if (rates.some(rate => !validRate.test(rate))) return t('supplier.rateFormat')
    if (r.method === 'percent' && Number(r.value) > 100) return t('supplier.rateFormat')
  }
  return ''
})

function cancel() {
  if (resetting.value) resetting.value = false
  else emit('close')
}

function save() {
  const { id, platform, model } = form.value
  if (props.saving || !model) return
  if (id && resetting.value) {
    emit('save', { id, platform, model, mode: 'default' })
  } else if (!validation.value) {
    const result = { ...form.value }
    if (result.mode !== 'operating') result.method = ''
    if (result.method !== 'usage') {
      result.image_policy = 'add'
      fields.forEach(key => { result[key] = '0' })
    }
    if (!result.method || result.method === 'usage') result.value = '0'
    emit('save', result)
  }
}
</script>
