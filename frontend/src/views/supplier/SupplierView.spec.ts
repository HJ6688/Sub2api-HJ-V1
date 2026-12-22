import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import supplier from '@/i18n/locales/zh/supplier'
import SupplierView from './SupplierView.vue'

enableAutoUnmount(afterEach)
const api = vi.hoisted(() => ({
  list: vi.fn(), summary: vi.fn(), settings: vi.fn(), mutate: vi.fn(), quote: vi.fn(), rules: vi.fn()
}))
vi.mock('@/api/supplier', () => ({ supplierAPI: api }))
vi.mock('@/api/admin/groups', () => ({ getAll: vi.fn(async () => [{id:1,name:'OpenAI 已有分组'}]) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({showError: vi.fn(),showSuccess: vi.fn()}) }))
vi.mock('@/composables/useStepUp', () => ({ useStepUp: () => ({run:(work:()=>unknown)=>work()}),isStepUpCancelled:()=>false }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template:'<main><slot /></main>' } }))
vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: { template:'<div />' } }))
vi.mock('@/components/common/DataTable.vue', () => ({ default: { template:'<div />' } }))
vi.mock('@/components/common/BaseDialog.vue', () => ({
  default: {props:['show'],template:'<section v-if="show"><slot /><slot name="footer" /></section>'}
}))

function render(admin=false) {
  const i18n=createI18n({legacy:false,locale:'zh',messages:{zh:{supplier}}})
  return mount(SupplierView,{props:{admin},global:{plugins:[i18n]}})
}

beforeEach(()=>{
  vi.clearAllMocks()
  api.list.mockResolvedValue([])
  api.summary.mockResolvedValue({available:'35',frozen:false})
  api.settings.mockResolvedValue({channels:['alipay','wechat'],wechat_oauth:true,wechat_bound:true,
    hold_days:7,usd_cny:'7.2',fee_mode:'percent',fee_value:'1',minimum_withdrawal:'10',revision:3})
  api.rules.mockResolvedValue([])
  api.quote.mockResolvedValue({net_cents:21384,fee_cents:216,usd_cny:'7.2',revision:3})
  api.mutate.mockResolvedValue({})
})

describe('supplier workflows',()=>{
  it('prefers provider login and allows manual import',async()=>{
    const wrapper=render()
    await flushPromises()
    await wrapper.findAll('button').find(b=>b.text()==='提交账号')!.trigger('click')
    expect(wrapper.text()).toContain('生成授权链接')
    expect(wrapper.find('#supplier-submit textarea').exists()).toBe(false)
    await wrapper.findAll('button').find(b=>b.text()==='导入凭证')!.trigger('click')
    expect(wrapper.find('#supplier-submit textarea').exists()).toBe(true)
  })
  it('previews the quoted CNY amount before accepting a withdrawal',async()=>{
    const wrapper=render()
    await flushPromises()
    await wrapper.findAll('button').find(b=>b.text()==='申请提现')!.trigger('click')
    await flushPromises()
    const form=wrapper.find('#supplier-withdraw')
    await form.find('input').setValue('30')
    await form.trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('¥213.84')
    expect(api.mutate).not.toHaveBeenCalled()
    await form.find('input').setValue('31')
    expect(wrapper.text()).not.toContain('¥213.84')
    await form.find('select').setValue('wechat')
    expect(wrapper.text()).toContain('使用已绑定的微信收款')
    await form.find('input[type="checkbox"]').setValue(false)
    expect(wrapper.text()).toContain('微信 OpenID')
  })
  it('lets the administrator choose existing groups with a fixed profit split',async()=>{
    const wrapper=render(true)
    await flushPromises()
    await wrapper.findAll('button').find(b=>b.text()==='自动入池规则')!.trigger('click')
    await flushPromises()
    await wrapper.find('#supplier-review input[type="checkbox"]').setValue(true)
    expect(wrapper.text()).toContain('OpenAI 已有分组')
    expect(wrapper.text()).toContain('70%')
    expect(wrapper.text()).not.toContain('申请提现')
  })
})
