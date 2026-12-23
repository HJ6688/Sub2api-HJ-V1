import { apiClient } from './client'

export type ContributionLimits = Partial<Record<'day_amount' | 'day_requests' | 'day_tokens' | 'month_amount' | 'month_requests' | 'month_tokens', string>>
export interface HostingAccount {
  limits: ContributionLimits
  site_limits: ContributionLimits
  usage: ContributionLimits
  limited_until: string | null
  limit_revision: number
  id: number; supplier_id: number; account_id: number | null; name: string
  platform: 'openai' | 'anthropic' | 'gemini'; type: 'oauth' | 'apikey' | 'setup-token'
  state: string; share_bps: number; subscription_share_bps: number; hold_days: number
  admin_paused: boolean; check_result: string; requests: number; tokens: number; earned: string
  review_note: string; native_status: string | null; schedulable: boolean | null; created_at: string
}
export interface ModelCostRule {
  id: number
  platform: HostingAccount['platform']
  model: string
  mode: 'native' | 'operating' | 'gross'
  image_policy: 'add' | 'images_only'
  method: 'usage' | 'fixed' | 'percent' | ''
  value: string
  input_per_million: string
  output_per_million: string
  cache_read_per_million: string
  cache_write_per_million: string
  image_each: string
}
export type ModelCostChange = ModelCostRule | (Pick<ModelCostRule, 'id' | 'platform' | 'model'> & { mode: 'default' })
export interface Earning {
  platform: HostingAccount['platform']
  gift_cost: string | null
  gift_percent: string | null
  eligible_income: string | null
  cost_rule_id: number | null
  cost_mode: ModelCostRule['mode'] | 'legacy'
  cost_method: ModelCostRule['method'] | null
  image_policy: ModelCostRule['image_policy'] | null
  cache_read_tokens: number | null
  cache_write_tokens: number | null
  id: number; supplier_id: number; hosting_id: number; account_name: string; model: string
  input_tokens: number; output_tokens: number; cache_tokens: number; image_count: number
  platform_cost: string | null; platform_share: string | null; profit: string | null; basis: string
  balance_cost: string; subscription_cost: string; collected_cost: string; amount: string
  share_bps: number; subscription_share_bps: number; exclusion: string; reversed: boolean
  available_at: string; created_at: string
}
export interface Withdrawal {
  id: number; supplier_id: number; amount: string; state: string; note: string
  channel: string; net_cents: number; fee_cents: number; usd_cny: string; confirmation_required: boolean
  payment_reference: string | null; created_at: string; updated_at: string
}
export interface SupplierSummary {
  currency: string; available: string; holding: string; reserved: string; paid: string
  earned: string; requests: number; tokens: number; minimum_withdrawal: string; frozen: boolean
}
export type SupplierTab = 'accounts' | 'earnings' | 'withdrawals' | 'audit'
export interface SupplierAudit { id: number; actor_id: number; supplier_id: number; action: string; resource_id: number; details: Record<string, unknown>; created_at: string }
export interface SettlementSettings {
  limits: ContributionLimits
  gift_percent: string
  wechat_oauth: boolean; wechat_bound: boolean
  hold_days: number; minimum_withdrawal: string; usd_cny: string
  fee_mode: 'fixed' | 'percent'; fee_value: string; revision: number; channels: string[]
}
export interface SupplierQuote { revision: number; usd_cny: string; fee_cents: number; net_cents: number }
export interface AdmissionRule {
  platform: HostingAccount['platform']; enabled: boolean
  terms: { group_ids: number[]; concurrency: number; priority: number; proxy_id: number | null }
}
export const supplierAPI = {
  async wechatLogin(){
    return (await apiClient.post<{auth_url:string}>('/supplier/wechat/start',{})).data
  },
  async start(platform: string) {
    return (await apiClient.post<{auth_url: string; session_id: string}>('/supplier/oauth/start', {platform})).data
  },
  async modelCosts() {
    return (await apiClient.get<{items: ModelCostRule[]}>('/admin/suppliers/model-costs')).data.items
  },
  async rules() {
    return (await apiClient.get<{items: AdmissionRule[]}>('/admin/suppliers/rules')).data.items
  },
  async settings(admin: boolean) {
    return (await apiClient.get<SettlementSettings>(admin ? '/admin/suppliers/settings' : '/supplier/settings')).data
  },
  async quote(amount: string) {
    return (await apiClient.post<SupplierQuote>('/supplier/withdrawals/quote',{amount})).data
  },
  async confirmation(id: number) {
    return (await apiClient.get<{appId: string; mchId: string; package: string}>(`/supplier/withdrawals/${id}/confirmation`)).data
  },
  async summary() { return (await apiClient.get<SupplierSummary>('/supplier/summary')).data },
  async list<T>(admin: boolean, tab: SupplierTab, page: number) {
    return (await apiClient.get<{ items: T[] }>(`${admin ? '/admin/suppliers' : '/supplier'}/${tab}`, { params: { page, page_size: 50 } })).data.items
  },
  async mutate(admin: boolean, path: string, body: unknown) {
    return (await apiClient.post(`${admin ? '/admin/suppliers' : '/supplier'}/${path}`, body, {timeout: 75000})).data
  },
  async payout(id: number) {
    return (await apiClient.get<{ payout_details: string }>(`/admin/suppliers/withdrawals/${id}/payout`)).data.payout_details
  }
}
