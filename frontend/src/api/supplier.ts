import { apiClient } from './client'

export interface HostingAccount {
  id: number; supplier_id: number; account_id: number | null; name: string
  platform: 'openai' | 'anthropic' | 'gemini'; type: 'oauth' | 'apikey' | 'setup-token'
  state: string; share_bps: number; subscription_share_bps: number; hold_days: number
  review_note: string; native_status: string | null; schedulable: boolean | null; created_at: string
}
export interface Earning {
  id: number; supplier_id: number; hosting_id: number; account_name: string; model: string
  input_tokens: number; output_tokens: number; cache_tokens: number; image_count: number
  balance_cost: string; subscription_cost: string; collected_cost: string; amount: string
  share_bps: number; subscription_share_bps: number; exclusion: string; reversed: boolean
  available_at: string; created_at: string
}
export interface Withdrawal {
  id: number; supplier_id: number; amount: string; state: string; note: string
  payment_reference: string | null; created_at: string; updated_at: string
}
export interface SupplierSummary {
  currency: string; available: string; holding: string; reserved: string; paid: string
  earned: string; requests: number; tokens: number; minimum_withdrawal: string; frozen: boolean
}
export type SupplierTab = 'accounts' | 'earnings' | 'withdrawals' | 'audit'
export interface SupplierAudit { id: number; actor_id: number; supplier_id: number; action: string; resource_id: number; details: Record<string, unknown>; created_at: string }
export const supplierAPI = {
  async summary() { return (await apiClient.get<SupplierSummary>('/supplier/summary')).data },
  async list<T>(admin: boolean, tab: SupplierTab, page: number) {
    return (await apiClient.get<{ items: T[] }>(`${admin ? '/admin/suppliers' : '/supplier'}/${tab}`, { params: { page, page_size: 50 } })).data.items
  },
  async mutate(admin: boolean, path: string, body: unknown) {
    return (await apiClient.post(`${admin ? '/admin/suppliers' : '/supplier'}/${path}`, body)).data
  },
  async payout(id: number) {
    return (await apiClient.get<{ payout_details: string }>(`/admin/suppliers/withdrawals/${id}/payout`)).data.payout_details
  }
}
