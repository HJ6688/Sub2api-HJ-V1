<template>
  <AppLayout>
    <div class="space-y-6">
      <p class="text-sm text-gray-500 dark:text-dark-400">{{ t(admin ? 'supplier.adminDescription' : 'supplier.description') }}</p>
      <template v-if="!admin && summary">
        <p v-if="summary.frozen" role="alert" class="text-amber-600">{{ t('supplier.frozen') }}</p>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <div v-for="key in balanceKeys" :key="key" class="card p-5">
            <p class="text-sm text-gray-500 dark:text-dark-400">{{ t(`supplier.${key}`) }}</p>
            <p class="mt-2 text-xl font-semibold text-gray-900 dark:text-white">{{ summary[key] }}</p>
            <p class="mt-1 text-xs text-gray-400">USD</p>
          </div>
        </div>
        <p class="text-sm text-gray-500">{{ t('supplier.requests') }}: {{ summary.requests }} · {{ t('supplier.tokens') }}: {{ summary.tokens }}</p>
      </template>
      <div class="flex flex-wrap items-center gap-2">
        <button v-for="item in tabs" :key="item" class="btn" :class="tab === item ? 'btn-primary' : 'btn-secondary'" @click="switchTab(item)">{{ t(`supplier.${item}`) }}</button>
        <button class="btn btn-secondary ml-auto" :disabled="loading" @click="load">{{ t('supplier.refresh') }}</button>
        <button v-if="admin" class="btn btn-secondary" @click="openRules">{{ t('supplier.rules') }}</button>
        <button v-if="admin" class="btn btn-secondary" @click="openModelCosts()">{{ t('supplier.modelCosts') }}</button>
        <button v-if="admin" class="btn btn-secondary" @click="openSettings">{{ t('supplier.settings') }}</button>
        <button v-if="!admin" class="btn btn-primary" @click="openSubmission()">{{ t('supplier.submit') }}</button>
        <button v-if="!admin" class="btn btn-secondary" :disabled="summary?.frozen" @click="openWithdrawal">{{ t('supplier.withdraw') }}</button>
      </div>
      <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
      <div class="card overflow-hidden">
        <DataTable :columns="columns" :data="rows" :loading="loading" :server-side-sort="true">
          <template #cell-cost_mode="{ row }">
            {{ t(`supplier.costModes.${row.cost_mode}`) }}
            <span v-if="row.cost_method"> · {{ t(`supplier.costMethods.${row.cost_method}`) }}</span>
            <div v-if="row.cost_method === 'usage' && row.image_count > 0" class="text-xs text-gray-500">
              {{ t('supplier.imagePolicies.' + row.image_policy) }}
            </div>
            <span v-if="row.cost_rule_id" class="text-xs text-gray-500"> #{{ row.cost_rule_id }}</span>
            <span v-else-if="row.basis === 'model_v2'"> · {{ t('supplier.defaultCost') }}</span>
          </template>
          <template #cell-gift_cost="{ row }">
            {{ row.gift_cost ?? '—' }}
            <span v-if="Number(row.gift_cost) > 0" class="text-xs text-gray-500">
              · {{ t('supplier.giftApplied', { rate: Number(row.gift_percent) }) }}
            </span>
          </template>
          <template #cell-cache_tokens="{ row }">
            {{ row.cache_tokens }}
            <div v-if="row.cache_read_tokens != null && row.cache_tokens" class="text-xs text-gray-500">
              {{ t('supplier.cacheDetail', { read: row.cache_read_tokens, write: row.cache_write_tokens }) }}
            </div>
          </template>
          <template #cell-state="{ row }"><span class="badge">{{ t(`supplier.statuses.${row.state}`) }}</span></template>
          <template #cell-check_result="{ row }">{{ t(`supplier.check.${row.check_result}`) }}</template>
          <template #cell-native_status="{ row }">
            <span v-if="row.limited_until" class="block text-xs text-amber-600">
              {{ t('supplier.limitReached', { time: date(row.limited_until) }) }}
            </span>
            {{ row.native_status || '—' }}<span v-if="row.schedulable === false"> · {{ t('supplier.unschedulable') }}</span></template>
          <template #cell-fee_cents="{ row }">{{ cny(row.fee_cents) }}</template>
          <template #cell-net_cents="{ row }">{{ cny(row.net_cents) }}</template>
          <template #cell-channel="{ row }">{{ row.channel ? t(`supplier.${row.channel}`) : '—' }}</template>
          <template #cell-rates="{ row }">{{ row.share_bps / 100 }}% / {{ row.subscription_share_bps / 100 }}%</template>
          <template #cell-created_at="{ row }">{{ date(row.created_at) }}</template>
          <template #cell-available_at="{ row }">{{ date(row.available_at) }}</template>
          <template #cell-exclusion="{ row }">{{ row.reversed ? t('supplier.reversed') : row.exclusion ? t(`supplier.${row.exclusion}`) : '—' }}</template>
          <template #cell-details="{ row }"><span class="break-all text-xs">{{ JSON.stringify(row.details) }}</span></template>
          <template #cell-actions="{ row }">
            <div class="flex flex-wrap gap-2">
              <template v-if="tab === 'accounts'">
                <button v-if="admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openReview(row)">{{ t('supplier.review') }}</button>
                <button v-if="['active','paused'].includes(row.state)" class="btn btn-secondary btn-sm" @click="openLimits(row)">{{ t('supplier.limits') }}</button>
                <button v-if="row.state === 'active'" class="btn btn-secondary btn-sm" @click="openAction('pause', row.id)">{{ t('supplier.pause') }}</button>
                <button v-if="row.state === 'paused' && (admin || !row.admin_paused)" class="btn btn-secondary btn-sm" @click="openAction('resume', row.id)">{{ t('supplier.resume') }}</button>
                <button v-if="!admin && !row.admin_paused && ['active','paused'].includes(row.state)" class="btn btn-secondary btn-sm" @click="openSubmission(row)">{{ t('supplier.renew') }}</button>
                <button v-if="['active','paused','pending'].includes(row.state)" class="btn btn-secondary btn-sm" @click="openAction('retire', row.id)">{{ t('supplier.retire') }}</button>
                <button v-if="admin" class="btn btn-secondary btn-sm" @click="openAction('freeze', row.supplier_id)">{{ t('supplier.walletFreeze') }}</button>
              </template>
              <template v-if="tab === 'withdrawals'">
                <button v-if="admin" class="btn btn-secondary btn-sm" @click="viewPayout(row.id)">{{ t('supplier.viewPayout') }}</button>
                <button v-if="!admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openAction('cancelWithdrawal', row.id)">{{ t('supplier.cancelWithdrawal') }}</button>
                <button v-if="admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openAction('approveWithdrawal', row.id)">{{ t('supplier.approveWithdrawal') }}</button>
                <button v-if="admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openAction('rejectWithdrawal', row.id)">{{ t('supplier.reject') }}</button>
                <button v-if="!admin && row.confirmation_required" class="btn btn-secondary btn-sm" @click="confirmWechat(row.id)">{{ t('supplier.confirmWechat') }}</button>
              </template>
              <button v-if="admin && tab === 'earnings'" class="btn btn-secondary btn-sm" @click="openModelCosts(row)">{{ t('supplier.modelCosts') }}</button>
              <button v-if="admin && tab === 'earnings' && !row.reversed" class="btn btn-secondary btn-sm" @click="openAction('reverse', row.id)">{{ t('supplier.reverse') }}</button>
            </div>
          </template>
        </DataTable>
      </div>
      <div class="flex items-center justify-end gap-3">
        <button class="btn btn-secondary" :disabled="page <= 1 || loading" @click="page--; load()">{{ t('supplier.previous') }}</button>
        <span class="text-sm text-gray-500">{{ t('supplier.page', { page }) }}</span>
        <button class="btn btn-secondary" :disabled="rows.length < 50 || loading" @click="page++; load()">{{ t('supplier.next') }}</button>
      </div>
    </div>

    <BaseDialog :show="dialog === 'submit'" :title="t(selected ? 'supplier.renew' : 'supplier.submit')" @close="closeDialog">
      <form id="supplier-submit" class="space-y-4" @submit.prevent="submitAccount">
        <p v-if="selected" class="text-sm text-amber-600">{{ t('supplier.renewHint') }}</p>
        <label class="block text-sm">{{ t('supplier.name') }}<input v-model="submission.name" class="input mt-1" maxlength="100" :disabled="!!selected" required /></label>
        <div class="grid grid-cols-2 gap-4">
          <label class="block text-sm">{{ t('supplier.platform') }}<select v-model="submission.platform" class="input mt-1" :disabled="!!selected"><option value="openai">GPT / OpenAI</option><option value="anthropic">Claude</option><option value="gemini">Gemini</option></select></label>
          <label class="block text-sm">{{ t('supplier.type') }}<select v-model="submission.type" class="input mt-1" :disabled="!!selected"><option value="oauth">OAuth</option><option value="apikey">API Key</option><option v-if="submission.platform === 'anthropic'" value="setup-token">Setup Token</option></select></label>
        </div>
        <div v-if="submission.type === 'oauth'" class="flex gap-2">
          <button type="button" class="btn" :class="useLogin ? 'btn-primary' : 'btn-secondary'" @click="useLogin=true">{{ t('supplier.login') }}</button>
          <button type="button" class="btn" :class="useLogin ? 'btn-secondary' : 'btn-primary'" @click="useLogin=false">{{ t('supplier.import') }}</button>
        </div>
        <template v-if="submission.type === 'oauth' && useLogin">
          <p class="text-xs text-gray-500">{{ t('supplier.authHint') }}</p>
          <button v-if="!session" type="button" class="btn btn-secondary" :disabled="saving" @click="startLogin">{{ t('supplier.startLogin') }}</button>
          <template v-else>
            <a :href="session.auth_url" target="_blank" rel="noopener noreferrer" class="btn btn-primary">{{ t('supplier.openLogin') }}</a>
            <button type="button" class="btn btn-secondary ml-2" @click="resetLogin">{{ t('supplier.restart') }}</button>
            <label class="block text-sm">{{ t('supplier.callback') }}<textarea v-model="callback" class="input mt-1" rows="3" autocomplete="off" spellcheck="false" required></textarea></label>
          </template>
        </template>
        <template v-else>
          <label class="block text-sm">{{ t('supplier.credentials') }}<textarea v-model="credentials" class="input mt-1 font-mono" rows="5" autocomplete="off" spellcheck="false" required></textarea></label>
          <p class="text-xs text-gray-500">{{ t('supplier.credentialHint') }}</p>
        </template>
        <p class="text-xs text-gray-500">{{ t('supplier.testHint') }}</p>
        <label class="flex items-start gap-2 text-sm"><input v-model="submission.consent" type="checkbox" class="mt-1" required />{{ t('supplier.consent') }}</label>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-submit" type="submit" class="btn btn-primary" :disabled="saving || (submission.type === 'oauth' && useLogin && !session)">{{ t('supplier.save') }}</button></template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'review'" :title="t(editRule ? 'supplier.rules' : 'supplier.review')" @close="closeDialog">
      <form id="supplier-review" class="space-y-4" @submit.prevent="reviewAccount">
        <template v-if="editRule">
          <label class="block text-sm">{{ t('supplier.platform') }}
            <select v-model="rulePlatform" class="input mt-1" @change="loadRule"><option value="openai">GPT / OpenAI</option><option value="anthropic">Claude</option><option value="gemini">Gemini</option></select>
          </label>
          <label class="flex gap-2 text-sm"><input v-model="ruleEnabled" type="checkbox" />{{ t('supplier.autoAdmit') }}</label>
        </template>
        <p v-else class="font-medium">{{ selected?.name }} · {{ selected?.platform }}</p>
        <label v-if="!editRule" class="block text-sm">{{ t('supplier.action') }}<select v-model="review.action" class="input mt-1"><option value="approve">{{ t('supplier.approve') }}</option><option value="reject">{{ t('supplier.reject') }}</option></select></label>
        <template v-if="review.action === 'approve' && (!editRule || ruleEnabled)">
          <p class="text-xs text-amber-600 dark:text-amber-400">{{ t('supplier.terms') }}</p>
          <div class="grid grid-cols-2 gap-4">
            <label class="text-sm">{{ t('supplier.concurrency') }}<input v-model.number="review.concurrency" class="input mt-1" type="number" min="1" max="100" required /></label>
            <label class="text-sm">{{ t('supplier.priority') }}<input v-model.number="review.priority" class="input mt-1" type="number" min="0" max="10000" required /></label>
            <label class="text-sm">{{ t('supplier.proxy') }}<input v-model="review.proxy" class="input mt-1" type="number" min="1" /></label>
          </div>
          <fieldset class="space-y-2"><legend class="text-sm">{{ t('supplier.groups') }}</legend><label v-for="group in groups" :key="group.id" class="flex gap-2 text-sm"><input v-model="review.groups" type="checkbox" :value="group.id" />{{ group.name }}</label></fieldset>
        </template>
        <label v-if="!editRule" class="block text-sm">{{ t('supplier.note') }}<textarea v-model="review.note" class="input mt-1" maxlength="1000" :required="review.action === 'reject'"></textarea></label>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-review" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button></template>
    </BaseDialog>

    <ModelCostDialog
      v-if="admin && dialog === 'model-costs'"
      :rules="modelCosts"
      :initial="costTarget"
      :saving="saving"
      @close="closeDialog"
      @save="saveModelCost"
    />

    <BaseDialog :show="dialog === 'limits'" :title="selected?.name || t('supplier.limits')" @close="closeDialog">
      <form v-if="selected && dialog === 'limits'" id="supplier-limits" @submit.prevent="saveLimits">
        <ContributionLimitsForm v-model="personalLimits" :account="selected" :readonly="admin || saving" />
      </form>
      <template #footer>
        <button class="btn btn-secondary" @click="closeDialog">{{ t('supplier.cancel') }}</button>
        <button v-if="!admin" form="supplier-limits" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button>
      </template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'settings'" :title="t('supplier.settings')" @close="closeDialog">
      <form v-if="settings" id="supplier-settings" class="space-y-4" @submit.prevent="saveSettings">
        <p class="text-xs text-gray-500">{{ t('supplier.terms') }}</p>
        <ContributionLimitsForm v-model="settings.limits" />
        <label class="block text-sm">{{ t('supplier.giftPercent') }}
          <input v-model.trim="settings.gift_percent" name="gift_percent" required inputmode="decimal" class="input mt-1" pattern="(100([.]0{1,8})?|(0|[1-9][0-9]?)([.][0-9]{1,8})?)" />
        </label>
        <p class="text-xs text-gray-500">{{ t('supplier.giftHint') }}</p>
        <label class="block text-sm">{{ t('supplier.holdDays') }}<input v-model.number="settings.hold_days" type="number" min="0" max="90" required class="input mt-1" /></label>
        <label class="block text-sm">{{ t('supplier.minimum') }}<input v-model="settings.minimum_withdrawal" required inputmode="decimal" class="input mt-1" /></label>
        <label class="block text-sm">{{ t('supplier.exchange') }}<input v-model="settings.usd_cny" inputmode="decimal" class="input mt-1" /></label>
        <label class="block text-sm">{{ t('supplier.feeMode') }}<select v-model="settings.fee_mode" class="input mt-1"><option value="fixed">{{ t('supplier.fixed') }}</option><option value="percent">{{ t('supplier.percent') }}</option></select></label>
        <label class="block text-sm">{{ t('supplier.feeValue') }}<input v-model="settings.fee_value" required inputmode="decimal" class="input mt-1" /></label>
        <p class="text-xs text-gray-500">{{ t('supplier.channel') }} · {{ settings.channels.map(k => t(`supplier.${k}`)).join(' / ') || t('supplier.offline') }}</p>
      </form>
      <template #footer><button class="btn btn-secondary" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-settings" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button></template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'withdraw'" :title="t('supplier.withdraw')" @close="closeDialog">
      <form v-if="settings" id="supplier-withdraw" class="space-y-4" @submit.prevent="withdraw">
        <p v-if="!settings.usd_cny || !settings.channels.length" class="text-amber-600">{{ t('supplier.offline') }}</p>
        <template v-else>
          <p class="text-sm text-gray-500">{{ t('supplier.payoutHint', { minimum: settings.minimum_withdrawal, days: settings.hold_days }) }}</p>
          <label class="block text-sm">{{ t('supplier.amount') }}<input v-model="withdrawal.amount" class="input mt-1" inputmode="decimal" pattern="[0-9]+(\.[0-9]{1,8})?" required /></label>
          <label class="block text-sm">{{ t('supplier.channel') }}<select v-model="withdrawal.channel" required class="input mt-1"><option v-for="ch in settings.channels" :key="ch" :value="ch">{{ t(`supplier.${ch}`) }}</option></select></label>
          <div v-if="withdrawal.channel === 'wechat' && settings.wechat_oauth" class="space-y-2">
            <label v-if="settings.wechat_bound" class="flex gap-2 text-sm">
              <input v-model="boundWechat" type="checkbox" />{{ t('supplier.useWechat') }}
            </label>
            <button type="button" class="btn btn-secondary" :disabled="saving" @click="bindWechat">{{ t(settings.wechat_bound ? 'supplier.rebind' : 'supplier.bind') }}</button>
            <button v-if="settings.wechat_bound" type="button" class="btn btn-secondary ml-2" :disabled="saving" @click="unbindWechat">{{ t('supplier.unbind') }}</button>
          </div>
          <label v-if="withdrawal.channel!=='wechat' || !boundWechat" class="block text-sm">{{ t(withdrawal.channel === 'wechat' ? 'supplier.openid' : 'supplier.alipayId') }}<input v-model.trim="withdrawal.payee" autocomplete="off" required class="input mt-1" /></label>
          <label class="block text-sm">{{ t('supplier.realName') }}<input v-model.trim="withdrawal.name" autocomplete="off" required class="input mt-1" /></label>
          <div v-if="quote" class="space-y-1 text-sm">
            <p>{{ t('supplier.exchange') }} · {{ quote.usd_cny }}</p>
            <p>{{ t('supplier.fee') }} · {{ cny(quote.fee_cents) }}</p>
            <p class="font-semibold">{{ t('supplier.net') }} · {{ cny(quote.net_cents) }}</p>
          </div>
        </template>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button v-if="settings?.usd_cny && settings.channels.length" form="supplier-withdraw" type="submit" class="btn btn-primary" :disabled="saving">{{ t(quote ? 'supplier.withdraw' : 'supplier.getQuote') }}</button></template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'action'" :title="t('supplier.confirmAction')" @close="closeDialog">
      <form id="supplier-action" class="space-y-4" @submit.prevent="runAction">
        <p>{{ actionLabel }} · #{{ targetID }}</p>
        <p v-if="action === 'approveWithdrawal'" class="text-sm text-amber-600">{{ t('supplier.paymentHint') }} {{ approvalText }}</p>
        <label v-if="action === 'freeze'" class="block text-sm">{{ t('supplier.state') }}<select v-model="freeze" class="input mt-1"><option :value="true">{{ t('supplier.freeze') }}</option><option :value="false">{{ t('supplier.unfreeze') }}</option></select></label>
        <label v-if="['reverse','freeze','rejectWithdrawal'].includes(action)" class="block text-sm">{{ t('supplier.note') }}<textarea v-model="note" class="input mt-1" maxlength="1000" required></textarea></label>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-action" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button></template>
    </BaseDialog>
    <BaseDialog :show="dialog === 'payout'" :title="t('supplier.payout')" @close="closeDialog"><p class="whitespace-pre-wrap break-all">{{ payoutDetails }}</p></BaseDialog>
    <TotpStepUpDialog :controller="stepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import ContributionLimitsForm from './ContributionLimits.vue'
import ModelCostDialog from './ModelCostDialog.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { useStepUp, isStepUpCancelled } from '@/composables/useStepUp'
import { useAppStore } from '@/stores/app'
import { getAll as getGroups } from '@/api/admin/groups'
import { parseAuthorization } from './authorization'
import { supplierAPI, type ContributionLimits, type ModelCostRule, type ModelCostChange, type AdmissionRule, type SettlementSettings, type SupplierQuote, type HostingAccount, type Earning, type Withdrawal, type SupplierAudit, type SupplierSummary, type SupplierTab } from '@/api/supplier'

const props = withDefaults(defineProps<{ admin?: boolean }>(), { admin: false })
const { t } = useI18n()
const app = useAppStore()
const stepUp = useStepUp()
const tab = ref<SupplierTab>('accounts')
const tabs = computed<SupplierTab[]>(() => props.admin ? ['accounts','earnings','withdrawals','audit'] : ['accounts','earnings','withdrawals'])
const page = ref(1)
const rows = ref<(HostingAccount | Earning | Withdrawal | SupplierAudit)[]>([])
const summary = ref<SupplierSummary | null>(null)
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const balanceKeys = ['available','holding','reserved','paid'] as const
const dialog = ref('')
const selected = ref<HostingAccount | null>(null)
const operationID = ref('')
const credentials = ref('')
const submission = reactive({ name: '', platform: 'openai', type: 'oauth', consent: false })
const withdrawal = reactive({amount:'',channel:'',payee:'',name:''})
const boundWechat = ref(false)
const quote = ref<SupplierQuote | null>(null)
const settings = ref<SettlementSettings | null>(null)
const session = ref<{session_id:string;auth_url:string} | null>(null)
const useLogin = ref(true)
const callback = ref('')
const editRule = ref(false)
const rulePlatform = ref<HostingAccount['platform']>('openai')
const ruleEnabled = ref(false)
const rules = ref<AdmissionRule[]>([])
const modelCosts = ref<ModelCostRule[]>([])
const costTarget = ref<Pick<Earning, 'platform' | 'model'>>()
const review = reactive({ action: 'approve', concurrency: 3, priority: 50, proxy: '', groups: [] as number[], note: '' })
const groups = ref<{ id: number; name: string }[]>([])
const action = ref('')
const targetID = ref(0)
const approvalText = computed(() => {
  const item = rows.value.find(r => r.id === targetID.value) as Withdrawal | undefined
  return item?.channel ? t(`supplier.${item.channel}`) + ' · ' + cny(item.net_cents) : ''
})
const note = ref('')
const freeze = ref(true)
const payoutDetails = ref('')
const actionLabel = computed(() => t(`supplier.${({ paid: 'markPaid', rejectWithdrawal: 'reject' } as Record<string,string>)[action.value] || action.value}`))
const columns = computed(() => {
  const keys = tab.value === 'accounts' ? ['id','name','platform','state','check_result','native_status','requests','tokens','earned','review_note']
    : tab.value === 'earnings' ? ['id','account_name','platform','model','cost_mode','input_tokens','output_tokens','cache_tokens','image_count','balance_cost','collected_cost','gift_cost','subscription_cost','eligible_income','platform_cost','profit','amount','platform_share','exclusion','available_at']
    : tab.value === 'withdrawals' ? ['id','amount','channel','usd_cny','fee_cents','net_cents','state','payment_reference','note','created_at']
    : ['id','actor_id','supplier_id','action','resource_id','details','created_at']
  if (props.admin && tab.value !== 'audit') keys.splice(1, 0, 'supplier_id')
  if (tab.value !== 'audit') keys.push('actions')
  const labels: Record<string,string> = { cost_mode:'costMode', collected_cost:'collected', gift_cost:'giftCost', eligible_income:'eligibleIncome', check_result:'checkResult', image_count:'imageCount', fee_cents:'fee',net_cents:'net',usd_cny:'exchange',platform_cost:'cost',platform_share:'platformShare',native_status:'nativeStatus', review_note:'reviewNote', account_name:'name', supplier_id:'supplier', input_tokens:'input', output_tokens:'output', cache_tokens:'cache', balance_cost:'billed', subscription_cost:'subscriptionBilled', amount:tab.value==='earnings'?'earned':'amount', available_at:'maturity', payment_reference:'paymentReference', created_at:'createdAt', actor_id:'actor', resource_id:'resource' }
  return keys.map(key => ({ key, label: t(`supplier.${labels[key] || key}`) }))
})
function date(value: string) { return value ? new Date(value).toLocaleString() : '—' }
function report(e: unknown) { if (!isStepUpCancelled(e)) { error.value = (e as { message?: string })?.message || String(e); app.showError(error.value) } }
async function load() {
  loading.value = true; error.value = ''
  try {
    const [items, balances] = await Promise.all([supplierAPI.list<HostingAccount | Earning | Withdrawal | SupplierAudit>(props.admin, tab.value, page.value), props.admin ? Promise.resolve(null) : supplierAPI.summary()])
    rows.value = items; summary.value = balances
  } catch (e) { report(e) } finally { loading.value = false }
}
function switchTab(next: SupplierTab) { if (loading.value) return; tab.value=next; page.value=1; void load() }
function closeDialog() { if (saving.value) return; dialog.value=''; credentials.value=''; payoutDetails.value=''; withdrawal.payee='';withdrawal.name='';quote.value=null;resetLogin() }
function openSubmission(account: HostingAccount | null = null) {
  useLogin.value=true; resetLogin(); selected.value=account; Object.assign(submission,{ name:account?.name || '', platform:account?.platform || 'openai', type:account?.type || 'oauth', consent:false })
  credentials.value=''; operationID.value=crypto.randomUUID(); dialog.value='submit'
}
function cny(cents: number) { return cents == null ? '—' : '¥' + (cents / 100).toFixed(2) }
async function openWithdrawal(preferWechat: boolean | MouseEvent = false) {
  try {
    settings.value = await supplierAPI.settings(false)
    Object.assign(withdrawal,{amount:'',channel:preferWechat===true && settings.value.channels.includes('wechat') ? 'wechat' : settings.value.channels[0] || '',payee:'',name:''})
    boundWechat.value=settings.value.wechat_bound && settings.value.wechat_oauth
    operationID.value=crypto.randomUUID()
    dialog.value='withdraw'
  } catch(e) { report(e) }
}
async function openModelCosts(row?: Pick<Earning, 'platform' | 'model'>) {
  if (!props.admin) return
  try {
    const rules = await supplierAPI.modelCosts()
    if (!props.admin) return
    modelCosts.value = rules
    costTarget.value = row && { platform: row.platform, model: row.model.trim() }
    dialog.value = 'model-costs'
  } catch (e) { report(e) }
}
async function saveModelCost(change: ModelCostChange) {
  if (props.admin) await perform(() => supplierAPI.mutate(true, 'model-costs', change))
}
const personalLimits = ref<ContributionLimits>({})
function openLimits(row: HostingAccount) {
  selected.value = row
  personalLimits.value = { ...row.limits }
  dialog.value = 'limits'
}
async function saveLimits() {
  const row = selected.value
  if (!row || props.admin) return
  const data = { revision: row.limit_revision, limits: { ...personalLimits.value } }
  await perform(() => supplierAPI.mutate(false, `accounts/${row.id}/limits`, data))
}
async function openSettings() {
  try { settings.value = await supplierAPI.settings(true); dialog.value='settings' } catch(e) {report(e)}
}
async function saveSettings() {
  await perform(() => supplierAPI.mutate(true,'settings',settings.value))
}
function resetLogin(){ session.value=null;callback.value='' }
watch([() => submission.platform, () => submission.type, useLogin], () => {
  resetLogin(); credentials.value=''
  if(submission.platform!=='anthropic' && submission.type==='setup-token') submission.type='oauth'
})
async function startLogin() {
  const platform = submission.platform
  saving.value=true
  try {
    const result=await supplierAPI.start(platform)
    if(platform===submission.platform && submission.type==='oauth' && useLogin.value) session.value=result
  } catch(e) { report(e) } finally { saving.value=false }
}
async function perform(work: () => Promise<unknown>) {
  if (saving.value) return
  saving.value=true; error.value=''
  try { if(props.admin) await stepUp.run(work); else await work(); saving.value=false; closeDialog(); app.showSuccess(t('supplier.success')); await load() } catch(e) { report(e) } finally { saving.value=false }
}
async function submitAccount() {
  const path = selected.value ? `accounts/${selected.value.id}/credentials` : 'accounts'
  const data={...submission,operation_id:operationID.value}
  if (submission.type==='oauth' && useLogin.value) {
    const params = parseAuthorization(callback.value,submission.platform)
    if (!params || !session.value) { app.showError(t('supplier.invalidCallback')); return }
    const authorization={session_id:session.value.session_id,...params}
    await perform(()=>supplierAPI.mutate(false,path,{...data,authorization}))
    resetLogin()
    return
  }
  let parsed: unknown
  try { parsed=JSON.parse(credentials.value); if(!parsed || typeof parsed!=='object' || Array.isArray(parsed)) throw new Error() } catch { app.showError(t('supplier.invalidJSON')); return }
  await perform(() => supplierAPI.mutate(false,path,{...data,credentials:parsed}))
}
async function openReview(account: HostingAccount) {
  editRule.value=false
  selected.value=account
  Object.assign(review,{action:'approve',concurrency:3,priority:50,proxy:'',groups:[],note:''})
  try { groups.value=await getGroups(account.platform); dialog.value='review' } catch(e){report(e)}
}
async function openRules(){
  try {
    rules.value=await supplierAPI.rules()
    editRule.value=true
    selected.value=null
    await loadRule()
  } catch(e){report(e)}
}
async function loadRule(){
  const platform=rulePlatform.value
  const rule=rules.value.find(r=>r.platform===platform)
  ruleEnabled.value=!!rule?.enabled
  Object.assign(review,{action:'approve',concurrency:rule?.terms.concurrency || 3,priority:rule?.terms.priority ?? 50,proxy:rule?.terms.proxy_id?.toString() || '',groups:[...(rule?.terms.group_ids || [])],note:''})
  groups.value=[]
  try {
    const list=await getGroups(platform)
    if(platform===rulePlatform.value){groups.value=list;dialog.value='review'}
  } catch(e){report(e)}
}
async function reviewAccount() {
  if (review.action==='approve' && (!editRule.value || ruleEnabled.value) && !review.groups.length) {app.showError(t('supplier.groupsRequired'));return}
  const body={action:review.action,concurrency:review.concurrency,priority:review.priority,proxy_id:review.proxy ? Number(review.proxy) : null,group_ids:review.groups,note:review.note}
  if(editRule.value){
    await perform(()=>supplierAPI.mutate(true,'rules',{platform:rulePlatform.value,enabled:ruleEnabled.value,terms:body}))
  }else if(selected.value){
    await perform(()=>supplierAPI.mutate(true,`accounts/${selected.value!.id}/review`,body))
  }
}
watch(()=>withdrawal.amount,()=>{quote.value=null})
watch(()=>withdrawal.channel,()=>{withdrawal.payee='';quote.value=null})
async function withdraw(){
  const amount=withdrawal.amount
  if(!quote.value){
    saving.value=true
    try {
      const q=await supplierAPI.quote(amount)
      if(amount===withdrawal.amount)quote.value=q
    }catch(e){report(e)}finally{saving.value=false}
    return
  }
  const bound=withdrawal.channel==='wechat' && boundWechat.value
  const payload={...withdrawal,use_bound:bound,payee:bound ? '' : withdrawal.payee,operation_id:operationID.value,revision:quote.value.revision,net_cents:quote.value.net_cents}
  await perform(()=>supplierAPI.mutate(false,'withdrawals',payload))
  quote.value=null
}
async function bindWechat(){
  try{
    const data=await supplierAPI.wechatLogin()
    window.location.assign(data.auth_url)
  }catch(e){report(e)}
}
async function unbindWechat(){
  try{
    await supplierAPI.mutate(false,'wechat/unbind',{})
    boundWechat.value=false
    if(settings.value) settings.value.wechat_bound=false
  }catch(e){report(e)}
}
async function finishWechat(){
  if(props.admin) return
  const url=new URL(window.location.href)
  const state=url.searchParams.get('state')
  if(!state?.startsWith('hjwx_')) return
  const code=url.searchParams.get('code')
  url.searchParams.delete('code')
  url.searchParams.delete('state')
  window.history.replaceState(window.history.state,'',url.pathname+url.search+url.hash)
  try{
    await supplierAPI.mutate(false,'wechat/finish',{code,state})
    app.showSuccess(t('supplier.wechatBound'))
    await openWithdrawal(true)
  }catch(e){report(e)}
}
async function confirmWechat(id:number){
  const bridge=(window as unknown as {WeixinJSBridge?:{invoke(name:string,data:unknown,cb:()=>void):void}}).WeixinJSBridge
  if(!bridge){app.showError(t('supplier.wechatBrowser'));return}
  try {
    const data=await supplierAPI.confirmation(id)
    bridge.invoke('requestMerchantTransfer',data,()=>{void load()})
  } catch(e){report(e)}
}
function openAction(kind:string,id:number){action.value=kind;targetID.value=id;note.value='';freeze.value=true;dialog.value='action'}
async function runAction(){
  const id=targetID.value, kind=action.value
  await perform(()=>{
    if(['pause','resume','retire'].includes(kind)) return supplierAPI.mutate(props.admin,`accounts/${id}/state`,{action:kind})
    if(kind==='cancelWithdrawal') return supplierAPI.mutate(false,`withdrawals/${id}/cancel`,{})
    if(kind==='freeze') return supplierAPI.mutate(true,`wallets/${id}/freeze`,{frozen:freeze.value,reason:note.value})
    if(kind==='reverse') return supplierAPI.mutate(true,`earnings/${id}/reverse`,{reason:note.value})
    return supplierAPI.mutate(true,`withdrawals/${id}/review`,{action:kind==='approveWithdrawal'?'approve':kind==='rejectWithdrawal'?'reject':'paid',note:note.value})
  })
}
async function viewPayout(id:number){try{payoutDetails.value=await stepUp.run(()=>supplierAPI.payout(id));dialog.value='payout'}catch(e){report(e)}}
watch(() => props.admin, () => { rows.value=[]; summary.value=null; tab.value='accounts'; page.value=1; closeDialog(); void load() })
onUnmounted(() => { credentials.value=''; withdrawal.payee='';withdrawal.name='';quote.value=null;resetLogin(); payoutDetails.value='' })
onMounted(async () => {await load();await finishWechat()})
</script>
