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
        <button v-if="!admin" class="btn btn-primary" @click="openSubmission()">{{ t('supplier.submit') }}</button>
        <button v-if="!admin" class="btn btn-secondary" :disabled="summary?.frozen" @click="openWithdrawal">{{ t('supplier.withdraw') }}</button>
      </div>
      <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
      <div class="card overflow-hidden">
        <DataTable :columns="columns" :data="rows" :loading="loading" :server-side-sort="true">
          <template #cell-state="{ row }"><span class="badge">{{ t(`supplier.statuses.${row.state}`) }}</span></template>
          <template #cell-rates="{ row }">{{ row.share_bps / 100 }}% / {{ row.subscription_share_bps / 100 }}%</template>
          <template #cell-created_at="{ row }">{{ date(row.created_at) }}</template>
          <template #cell-available_at="{ row }">{{ date(row.available_at) }}</template>
          <template #cell-exclusion="{ row }">{{ row.reversed ? t('supplier.reversed') : row.exclusion ? t(`supplier.${row.exclusion}`) : '—' }}</template>
          <template #cell-details="{ row }"><span class="break-all text-xs">{{ JSON.stringify(row.details) }}</span></template>
          <template #cell-actions="{ row }">
            <div class="flex flex-wrap gap-2">
              <template v-if="tab === 'accounts'">
                <button v-if="admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openReview(row)">{{ t('supplier.review') }}</button>
                <button v-if="row.state === 'active'" class="btn btn-secondary btn-sm" @click="openAction('pause', row.id)">{{ t('supplier.pause') }}</button>
                <button v-if="row.state === 'paused'" class="btn btn-secondary btn-sm" @click="openAction('resume', row.id)">{{ t('supplier.resume') }}</button>
                <button v-if="!admin && ['active','paused'].includes(row.state)" class="btn btn-secondary btn-sm" @click="openSubmission(row)">{{ t('supplier.renew') }}</button>
                <button v-if="['active','paused','pending'].includes(row.state)" class="btn btn-secondary btn-sm" @click="openAction('retire', row.id)">{{ t('supplier.retire') }}</button>
                <button v-if="admin" class="btn btn-secondary btn-sm" @click="openAction('freeze', row.supplier_id)">{{ t('supplier.walletFreeze') }}</button>
              </template>
              <template v-if="tab === 'withdrawals'">
                <button v-if="admin" class="btn btn-secondary btn-sm" @click="viewPayout(row.id)">{{ t('supplier.viewPayout') }}</button>
                <button v-if="!admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openAction('cancelWithdrawal', row.id)">{{ t('supplier.cancelWithdrawal') }}</button>
                <button v-if="admin && row.state === 'pending'" class="btn btn-secondary btn-sm" @click="openAction('approveWithdrawal', row.id)">{{ t('supplier.approveWithdrawal') }}</button>
                <button v-if="admin && ['pending','approved'].includes(row.state)" class="btn btn-secondary btn-sm" @click="openAction('rejectWithdrawal', row.id)">{{ t('supplier.reject') }}</button>
                <button v-if="admin && row.state === 'approved'" class="btn btn-primary btn-sm" @click="openAction('paid', row.id)">{{ t('supplier.markPaid') }}</button>
              </template>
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
        <label class="block text-sm">{{ t('supplier.credentials') }}<textarea v-model="credentials" class="input mt-1 font-mono" rows="7" autocomplete="off" spellcheck="false" required></textarea></label>
        <p class="text-xs text-gray-500">{{ t('supplier.credentialHint') }}</p>
        <label class="flex items-start gap-2 text-sm"><input v-model="submission.consent" type="checkbox" class="mt-1" required />{{ t('supplier.consent') }}</label>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-submit" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button></template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'review'" :title="t('supplier.review')" @close="closeDialog">
      <form id="supplier-review" class="space-y-4" @submit.prevent="reviewAccount">
        <p class="font-medium">{{ selected?.name }} · {{ selected?.platform }}</p>
        <label class="block text-sm">{{ t('supplier.action') }}<select v-model="review.action" class="input mt-1"><option value="approve">{{ t('supplier.approve') }}</option><option value="reject">{{ t('supplier.reject') }}</option></select></label>
        <template v-if="review.action === 'approve'">
          <p class="text-xs text-amber-600 dark:text-amber-400">{{ t('supplier.terms') }}</p>
          <div class="grid grid-cols-2 gap-4">
            <label class="text-sm">{{ t('supplier.share') }}<input v-model="review.share" class="input mt-1" type="number" min="0" max="100" step="0.01" required /></label>
            <label class="text-sm">{{ t('supplier.subscriptionShare') }}<input v-model="review.subscriptionShare" class="input mt-1" type="number" min="0" max="100" step="0.01" required /></label>
            <label class="text-sm">{{ t('supplier.holdDays') }}<input v-model.number="review.holdDays" class="input mt-1" type="number" min="0" max="90" required /></label>
            <label class="text-sm">{{ t('supplier.concurrency') }}<input v-model.number="review.concurrency" class="input mt-1" type="number" min="1" max="100" required /></label>
            <label class="text-sm">{{ t('supplier.priority') }}<input v-model.number="review.priority" class="input mt-1" type="number" min="0" max="10000" required /></label>
            <label class="text-sm">{{ t('supplier.proxy') }}<input v-model="review.proxy" class="input mt-1" type="number" min="1" /></label>
          </div>
          <fieldset class="space-y-2"><legend class="text-sm">{{ t('supplier.groups') }}</legend><label v-for="group in groups" :key="group.id" class="flex gap-2 text-sm"><input v-model="review.groups" type="checkbox" :value="group.id" />{{ group.name }}</label></fieldset>
        </template>
        <label class="block text-sm">{{ t('supplier.note') }}<textarea v-model="review.note" class="input mt-1" maxlength="1000" :required="review.action === 'reject'"></textarea></label>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-review" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button></template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'withdraw'" :title="t('supplier.withdraw')" @close="closeDialog">
      <form id="supplier-withdraw" class="space-y-4" @submit.prevent="withdraw">
        <p class="text-sm text-gray-500">{{ t('supplier.payoutHint') }}</p>
        <label class="block text-sm">{{ t('supplier.amount') }}<input v-model="withdrawal.amount" class="input mt-1" inputmode="decimal" pattern="[0-9]+(\.[0-9]{1,8})?" required /></label>
        <label class="block text-sm">{{ t('supplier.payout') }}<textarea v-model="withdrawal.payout" class="input mt-1" rows="4" maxlength="2000" required autocomplete="off"></textarea></label>
      </form>
      <template #footer><button class="btn btn-secondary" :disabled="saving" @click="closeDialog">{{ t('supplier.cancel') }}</button><button form="supplier-withdraw" type="submit" class="btn btn-primary" :disabled="saving">{{ t('supplier.save') }}</button></template>
    </BaseDialog>

    <BaseDialog :show="dialog === 'action'" :title="t('supplier.confirmAction')" @close="closeDialog">
      <form id="supplier-action" class="space-y-4" @submit.prevent="runAction">
        <p>{{ actionLabel }} · #{{ targetID }}</p>
        <p v-if="action === 'paid'" class="text-sm text-amber-600">{{ t('supplier.paymentHint') }}</p>
        <label v-if="action === 'paid'" class="block text-sm">{{ t('supplier.paymentReference') }}<input v-model="reference" class="input mt-1" maxlength="200" required /></label>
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
import BaseDialog from '@/components/common/BaseDialog.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { useStepUp, isStepUpCancelled } from '@/composables/useStepUp'
import { useAppStore } from '@/stores/app'
import { getAll as getGroups } from '@/api/admin/groups'
import { supplierAPI, type HostingAccount, type Earning, type Withdrawal, type SupplierAudit, type SupplierSummary, type SupplierTab } from '@/api/supplier'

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
const withdrawal = reactive({ amount: '', payout: '' })
const review = reactive({ action: 'approve', share: '', subscriptionShare: '0', holdDays: 7, concurrency: 3, priority: 50, proxy: '', groups: [] as number[], note: '' })
const groups = ref<{ id: number; name: string }[]>([])
const action = ref('')
const targetID = ref(0)
const reference = ref('')
const note = ref('')
const freeze = ref(true)
const payoutDetails = ref('')
const actionLabel = computed(() => t(`supplier.${({ paid: 'markPaid', rejectWithdrawal: 'reject' } as Record<string,string>)[action.value] || action.value}`))
const columns = computed(() => {
  const keys = tab.value === 'accounts' ? ['id','name','platform','state','native_status','rates','review_note']
    : tab.value === 'earnings' ? ['id','account_name','model','input_tokens','output_tokens','cache_tokens','balance_cost','subscription_cost','amount','exclusion','available_at']
    : tab.value === 'withdrawals' ? ['id','amount','state','payment_reference','note','created_at']
    : ['id','actor_id','supplier_id','action','resource_id','details','created_at']
  if (props.admin && tab.value !== 'audit') keys.splice(1, 0, 'supplier_id')
  if (tab.value !== 'audit') keys.push('actions')
  const labels: Record<string,string> = { native_status:'nativeStatus', review_note:'reviewNote', account_name:'name', supplier_id:'supplier', input_tokens:'input', output_tokens:'output', cache_tokens:'cache', balance_cost:'billed', subscription_cost:'subscriptionBilled', amount:tab.value==='earnings'?'earned':'amount', available_at:'maturity', payment_reference:'paymentReference', created_at:'createdAt', actor_id:'actor', resource_id:'resource' }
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
function closeDialog() { if (saving.value) return; dialog.value=''; credentials.value=''; payoutDetails.value=''; withdrawal.payout='' }
function openSubmission(account: HostingAccount | null = null) {
  selected.value=account; Object.assign(submission,{ name:account?.name || '', platform:account?.platform || 'openai', type:account?.type || 'oauth', consent:false })
  credentials.value=''; operationID.value=crypto.randomUUID(); dialog.value='submit'
}
function openWithdrawal() { Object.assign(withdrawal,{amount:'',payout:''}); operationID.value=crypto.randomUUID(); dialog.value='withdraw' }
async function perform(work: () => Promise<unknown>) {
  if (saving.value) return
  saving.value=true; error.value=''
  try { if(props.admin) await stepUp.run(work); else await work(); saving.value=false; closeDialog(); app.showSuccess(t('supplier.success')); await load() } catch(e) { report(e) } finally { saving.value=false }
}
async function submitAccount() {
  let parsed: unknown
  try { parsed=JSON.parse(credentials.value); if(!parsed || typeof parsed!=='object' || Array.isArray(parsed)) throw new Error() } catch { app.showError(t('supplier.invalidJSON')); return }
  const path = selected.value ? `accounts/${selected.value.id}/credentials` : 'accounts'
  await perform(() => supplierAPI.mutate(false,path,{...submission,credentials:parsed,operation_id:operationID.value}))
}
async function openReview(account: HostingAccount) {
  selected.value=account
  Object.assign(review,{action:'approve',share:account.account_id ? String(account.share_bps/100) : '',subscriptionShare:String(account.subscription_share_bps/100),holdDays:account.hold_days,concurrency:3,priority:50,proxy:'',groups:[],note:''})
  try { groups.value=await getGroups(account.platform); dialog.value='review' } catch(e){report(e)}
}
async function reviewAccount() {
  if(review.action==='approve' && !review.groups.length){app.showError(t('supplier.groupsRequired'));return}
  if(!selected.value) return
  const body={action:review.action,share_bps:Math.round(Number(review.share)*100),subscription_share_bps:Math.round(Number(review.subscriptionShare)*100),hold_days:review.holdDays,concurrency:review.concurrency,priority:review.priority,proxy_id:review.proxy ? Number(review.proxy) : null,group_ids:review.groups,note:review.note}
  await perform(()=>supplierAPI.mutate(true,`accounts/${selected.value!.id}/review`,body))
}
async function withdraw(){await perform(()=>supplierAPI.mutate(false,'withdrawals',{amount:withdrawal.amount,operation_id:operationID.value,payout_details:withdrawal.payout}))}
function openAction(kind:string,id:number){action.value=kind;targetID.value=id;reference.value='';note.value='';freeze.value=true;dialog.value='action'}
async function runAction(){
  const id=targetID.value, kind=action.value
  await perform(()=>{
    if(['pause','resume','retire'].includes(kind)) return supplierAPI.mutate(props.admin,`accounts/${id}/state`,{action:kind})
    if(kind==='cancelWithdrawal') return supplierAPI.mutate(false,`withdrawals/${id}/cancel`,{})
    if(kind==='freeze') return supplierAPI.mutate(true,`wallets/${id}/freeze`,{frozen:freeze.value,reason:note.value})
    if(kind==='reverse') return supplierAPI.mutate(true,`earnings/${id}/reverse`,{reason:note.value})
    return supplierAPI.mutate(true,`withdrawals/${id}/review`,{action:kind==='approveWithdrawal'?'approve':kind==='rejectWithdrawal'?'reject':'paid',note:note.value,payment_reference:reference.value})
  })
}
async function viewPayout(id:number){try{payoutDetails.value=await stepUp.run(()=>supplierAPI.payout(id));dialog.value='payout'}catch(e){report(e)}}
watch(() => props.admin, () => { rows.value=[]; summary.value=null; tab.value='accounts'; page.value=1; closeDialog(); void load() })
onUnmounted(() => { credentials.value=''; withdrawal.payout=''; payoutDetails.value='' })
onMounted(load)
</script>
