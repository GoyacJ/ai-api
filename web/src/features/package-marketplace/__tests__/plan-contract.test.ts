import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  getEntitlements,
  getPackagePlans,
  packageQueryKeys,
  savePackagePlan,
} from '../api'
import {
  packagePlanDefaults,
  packagePlanFormSchema,
  packagePlanPayload,
} from '../lib/plan-form'

afterEach(() => vi.restoreAllMocks())
describe('package mode payloads', () => {
  it('quota forwards platform units, per-model prices and a multiplier', () => {
    const values = {
      ...packagePlanDefaults(),
      title: 'Quota',
      channel_id: 7,
      models: ['gpt-4o'],
      model_prices: [{ model: 'gpt-4o', input_price: 2, output_price: 8 }],
      billing_multiplier: 0.5,
      service_start_time: 1_700_000_000,
      service_end_time: 1_700_086_400,
      quantity: 5,
    }
    expect(packagePlanPayload(values, 3)).toEqual({
      title: 'Quota',
      description: '',
      channel_id: 7,
      models: ['gpt-4o'],
      mode: 'quota',
      price_amount: 1,
      currency: 'USD',
      service_start_time: 1_700_000_000,
      service_end_time: 1_700_086_400,
      quantity: 5,
      model_prices: [{ model: 'gpt-4o', input_price: 2, output_price: 8 }],
      total_amount: 500000,
      billing_multiplier: 0.5,
      max_requests_per_minute: 0,
      max_concurrency: 0,
      expected_version: 3,
    })
  })
  it('time forwards the window and both admission limits without a quota balance', () => {
    const input = packagePlanPayload({
      ...packagePlanDefaults(),
      mode: 'time',
      service_start_time: 1_700_000_000,
      service_end_time: 1_700_003_600,
      max_requests_per_minute: 30,
      max_concurrency: 2,
    })
    expect(input).toMatchObject({
      service_start_time: 1_700_000_000,
      service_end_time: 1_700_003_600,
      max_requests_per_minute: 30,
      max_concurrency: 2,
    })
    expect(input).not.toHaveProperty('total_amount')
    expect(input).not.toHaveProperty('billing_multiplier')
    expect(input).not.toHaveProperty('model_prices')
  })
  it('only sends a cover when the seller changed it, so an edit keeps the stored image', () => {
    const values = {
      ...packagePlanDefaults(),
      cover_image: 'data:image/png;base64,AAAA',
    }
    expect(packagePlanPayload(values, 4)).not.toHaveProperty('cover_image')
    expect(packagePlanPayload(values, 4, true).cover_image).toBe(
      'data:image/png;base64,AAAA'
    )
  })
  it('requires a start and end window, and an end after the start', () => {
    const base = {
      ...packagePlanDefaults(),
      title: 'Window',
      channel_id: 7,
      models: ['gpt-4o'],
      model_prices: [{ model: 'gpt-4o', input_price: 1, output_price: 1 }],
    }
    expect(
      packagePlanFormSchema.safeParse({
        ...base,
        service_start_time: 0,
        service_end_time: 0,
      }).success
    ).toBe(false)
    expect(
      packagePlanFormSchema.safeParse({
        ...base,
        service_start_time: 100,
        service_end_time: 100,
      }).success
    ).toBe(false)
    expect(packagePlanFormSchema.safeParse(base).success).toBe(true)
  })
  it('requires a price for every selected model in a quota package', () => {
    const values = {
      ...packagePlanDefaults(),
      title: 'Priced',
      channel_id: 7,
      models: ['gpt-4o', 'gpt-4o-mini'],
      model_prices: [{ model: 'gpt-4o', input_price: 1, output_price: 2 }],
    }
    expect(packagePlanFormSchema.safeParse(values).success).toBe(false)
    expect(
      packagePlanFormSchema.safeParse({
        ...values,
        model_prices: [
          { model: 'gpt-4o', input_price: 1, output_price: 2 },
          { model: 'gpt-4o-mini', input_price: 1, output_price: 2 },
        ],
      }).success
    ).toBe(true)
  })
  it('rejects invalid numeric limits and missing model selections', () => {
    expect(
      packagePlanFormSchema.safeParse({
        ...packagePlanDefaults(),
        title: 'Invalid',
        billing_multiplier: Infinity,
      }).success
    ).toBe(false)
    expect(
      packagePlanFormSchema.safeParse({
        ...packagePlanDefaults(),
        title: 'No models',
        channel_id: 7,
        models: [],
      }).success
    ).toBe(false)
  })
})
describe('package API boundaries', () => {
  it('isolates owned plans, channels, quotes and entitlements between accounts', () => {
    for (const key of ['owned', 'channels', 'entitlements'] as const) {
      expect(packageQueryKeys[key](1)).not.toEqual(packageQueryKeys[key](2))
    }
    expect(packageQueryKeys.quote(1, 7)).not.toEqual(
      packageQueryKeys.quote(2, 7)
    )
  })
  it('queries the public plan endpoint without a legacy listing dependency', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { items: null, total: 0 } },
    })
    expect((await getPackagePlans()).items).toEqual([])
    expect(get).toHaveBeenCalledWith('/api/marketplace/plans', { params: {} })
  })
  it('preserves entitlement server pagination and masked token access metadata', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [
            {
              source: 'channel',
              source_id: 7,
              status: 'active',
              token_id: 9,
              token_key_masked: 'sk-***',
              token_name: 'Package token',
            },
          ],
          total: 11,
          page: 2,
          page_size: 10,
        },
      },
    })
    const data = await getEntitlements({ p: 2, size: 10 })
    expect(get).toHaveBeenCalledWith('/api/user/entitlements', {
      params: { p: 2, size: 10 },
    })
    expect(data.total).toBe(11)
    expect(data.items[0]).toMatchObject({
      token_id: 9,
      token_key_masked: 'sk-***',
    })
  })
  it('rejects business failures instead of closing the editor as a successful save', async () => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: false, message: 'Channel unavailable' },
    })
    await expect(
      savePackagePlan(packagePlanPayload(packagePlanDefaults()))
    ).rejects.toThrow()
  })
})
