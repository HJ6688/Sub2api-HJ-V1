import { mount, flushPromises, enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import supplier from '@/i18n/locales/zh/supplier'
import SupplierView from './SupplierView.vue'

enableAutoUnmount(afterEach)
const api = vi.hoisted(() => ({
  list: vi.fn(), summary: vi.fn(), settings: vi.fn(), mutate: vi.fn(), quote: vi.fn(), rules: vi.fn(), modelCosts: vi.fn()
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
  api.modelCosts.mockResolvedValue([])
  api.quote.mockResolvedValue({net_cents:21384,fee_cents:216,usd_cny:'7.2',revision:3})
  api.mutate.mockResolvedValue({})
})

describe('supplier workflows',()=>{
  it('prefers provider login and allows manual import',async()=>{
    const wrapper=render()
    await flushPromises()
    await wrapper.findAll('button').find(b=>b.text()==='提交账号')!.trigger('click')
    expect(wrapper.text()).toContain('生成授权链接')
    expect(wrapper.text()).not.toContain('模型分成规则')
    expect(api.modelCosts).not.toHaveBeenCalled()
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
  it('defaults to C and saves distinct token and image prices for B', async () => {
    const wrapper = render(true)
    await flushPromises()
    await wrapper.findAll('button').find(b => b.text() === '模型分成规则')!.trigger('click')
    await flushPromises()
    const form = wrapper.get('#supplier-model-cost')
    expect((form.get('[name="mode"]').element as HTMLSelectElement).value).toBe('gross')
    expect(form.find('[name="image_each"]').exists()).toBe(false)
    await form.get('[name="model"]').setValue('  example-x  ')
    await form.get('[name="platform"]').setValue('gemini')
    await form.get('[name="mode"]').setValue('operating')
    expect((form.get('[name="image_policy"]').element as HTMLSelectElement).value).toBe('add')
    await form.get('[name="image_policy"]').setValue('images_only')
    await form.get('[name="input_per_million"]').setValue('2')
    await form.get('[name="output_per_million"]').setValue('4')
    await form.get('[name="image_each"]').setValue('-1')
    await form.trigger('submit')
    expect(api.mutate).not.toHaveBeenCalled()
    await form.get('[name="image_each"]').setValue('0.25')
    await form.get('[name="cache_read_per_million"]').setValue('1')
    await form.get('[name="cache_write_per_million"]').setValue('2')
    await form.trigger('submit')
    await flushPromises()
    expect(api.mutate).toHaveBeenCalledWith(true, 'model-costs', {
      id: 0, model: 'example-x', platform: 'gemini', mode: 'operating', method: 'usage', image_policy: 'images_only',
      input_per_million: '2', output_per_million: '4', cache_read_per_million: '1',
      cache_write_per_million: '2', image_each: '0.25', value: '0'
    })
  })

  it('guards duplicate rules, versioned edits and explicit reset to C', async () => {
    const existing = {
      id: 33, platform: 'openai', model: 'example', mode: 'native', method: '', value: '0', image_policy: 'add',
      input_per_million: '0', output_per_million: '0', image_each: '0',
      cache_read_per_million: '0', cache_write_per_million: '0'
    }
    api.modelCosts.mockResolvedValue([existing])
    const wrapper = render(true)
    await flushPromises()
    const open = async () => {
      await wrapper.findAll('button').find(b => b.text() === '模型分成规则')!.trigger('click')
      await flushPromises()
      return wrapper.get('#supplier-model-cost')
    }
    const form = await open()
    await form.get('[name="model"]').setValue('example')
    await form.trigger('submit')
    expect(api.mutate).not.toHaveBeenCalled()
    await form.get('[name="version"]').setValue('33')
    expect(form.get('[name="model"]').attributes('disabled')).toBeDefined()
    await form.get('[name="mode"]').setValue('operating')
    await form.get('[name="method"]').setValue('percent')
    await form.get('[name="value"]').setValue('100.1')
    await form.trigger('submit')
    expect(api.mutate).not.toHaveBeenCalled()
    await form.get('[name="value"]').setValue('10')
    await form.trigger('submit')
    await flushPromises()
    expect(api.mutate).toHaveBeenCalledWith(true, 'model-costs', { ...existing, mode: 'operating', method: 'percent', value: '10' })
    const reset = await open()
    await reset.get('[name="version"]').setValue('33')
    await wrapper.findAll('button').find(b => b.text() === '恢复默认 C')!.trigger('click')
    expect(api.mutate).toHaveBeenCalledTimes(1)
    expect(reset.get('[role="alert"]').text()).toContain('example')
    await reset.trigger('submit')
    await flushPromises()
    expect(api.mutate).toHaveBeenLastCalledWith(true, 'model-costs', { id: 33, platform: 'openai', model: 'example', mode: 'default' })
  })
})
