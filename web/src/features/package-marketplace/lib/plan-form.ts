import { z } from 'zod'

import type { PackagePlan, PackagePlanInput } from '../types'

const DAY_SECONDS = 24 * 60 * 60

/**
 * Personal packages sell an amount quota or a service window. The token-quantity
 * mode is retired, so the editor only offers these two.
 */
export const PACKAGE_PLAN_MODES = ['quota', 'time'] as const
export type PackagePlanMode = (typeof PACKAGE_PLAN_MODES)[number]

export const packagePlanModelPriceFormSchema = z.object({
  model: z.string().min(1),
  input_price: z.number().finite().nonnegative(),
  output_price: z.number().finite().nonnegative(),
})

export const packagePlanFormSchema = z
  .object({
    title: z.string().trim().min(1).max(128),
    description: z.string().max(255),
    channel_id: z.number().int().positive(),
    models: z.array(z.string()).min(1),
    model_prices: z.array(packagePlanModelPriceFormSchema),
    mode: z.enum(PACKAGE_PLAN_MODES),
    price_amount: z.number().finite().nonnegative().max(9999),
    total_amount: z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER),
    service_start_time: z.number().int().nonnegative(),
    service_end_time: z.number().int().nonnegative(),
    quantity: z.number().int().nonnegative().max(1_000_000),
    billing_multiplier: z.number().finite().positive(),
    max_requests_per_minute: z.number().int().nonnegative(),
    max_concurrency: z.number().int().nonnegative(),
    cover_image: z.string(),
  })
  .superRefine((value, ctx) => {
    if (value.service_start_time <= 0 || value.service_end_time <= 0) {
      ctx.addIssue({
        code: 'custom',
        path: ['service_start_time'],
        message: 'Select the start and end of the validity period',
      })
      return
    }
    if (value.service_end_time <= value.service_start_time) {
      ctx.addIssue({
        code: 'custom',
        path: ['service_end_time'],
        message: 'The end must be after the start',
      })
      return
    }
    if (
      value.service_end_time - value.service_start_time >
      Number.MAX_SAFE_INTEGER
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['service_end_time'],
        message: 'The validity period is too long',
      })
    }
    if (value.mode === 'quota') {
      if (value.total_amount <= 0) {
        ctx.addIssue({
          code: 'custom',
          path: ['total_amount'],
          message: 'Must be greater than zero',
        })
      }
      // A quota package prices each sold model, so every selected model needs a
      // price; an omitted one would silently become free at purchase time.
      const priced = new Set(value.model_prices.map((item) => item.model))
      for (const model of value.models) {
        if (!priced.has(model)) {
          ctx.addIssue({
            code: 'custom',
            path: ['model_prices'],
            message: 'Set a price for every selected model',
          })
          break
        }
      }
    }
  })
export type PackagePlanForm = z.infer<typeof packagePlanFormSchema>

function startOfNextHour(): number {
  const date = new Date()
  date.setMinutes(0, 0, 0)
  date.setHours(date.getHours() + 1)
  return Math.floor(date.getTime() / 1000)
}

export function packagePlanDefaults(plan?: PackagePlan): PackagePlanForm {
  const start = plan?.service_start_time || startOfNextHour()
  const end = plan?.service_end_time || start + 30 * DAY_SECONDS
  const models = plan?.models ?? []
  const prices = new Map(
    (plan?.model_prices ?? []).map((item) => [item.model, item])
  )
  return {
    title: plan?.title ?? '',
    description: plan?.description ?? '',
    channel_id: plan?.channel_id ?? 0,
    models,
    model_prices: models.map((model) => ({
      model,
      input_price: prices.get(model)?.input_price ?? 0,
      output_price: prices.get(model)?.output_price ?? 0,
    })),
    mode: plan?.mode === 'time' ? 'time' : 'quota',
    price_amount: plan?.price_amount ?? 1,
    total_amount: plan?.total_amount || 500000,
    service_start_time: start,
    service_end_time: end,
    quantity: plan?.quantity ?? 10,
    billing_multiplier: plan?.billing_multiplier ?? 1,
    max_requests_per_minute: plan?.max_requests_per_minute ?? 0,
    max_concurrency: plan?.max_concurrency ?? 0,
    cover_image: '',
  }
}

/**
 * Keep the per-model price rows in step with the selected models. Existing rows
 * keep their values; a newly selected model starts at the first row's price so a
 * seller pricing a channel's catalogue does not retype the same numbers.
 */
export function syncPlanModelPrices(
  rows: PackagePlanForm['model_prices'],
  models: string[]
): PackagePlanForm['model_prices'] {
  const existing = new Map(rows.map((row) => [row.model, row]))
  if (models.length === 0) return []
  const fallback = rows.at(0) ?? { input_price: 0, output_price: 0 }
  return models.map((model) => existing.get(model) ?? { model, ...fallback })
}

export function packagePlanPayload(
  value: PackagePlanForm,
  version?: number,
  coverChanged = false
): PackagePlanInput {
  const input: PackagePlanInput = {
    title: value.title,
    description: value.description,
    channel_id: value.channel_id,
    models: value.models,
    mode: value.mode,
    price_amount: value.price_amount,
    currency: 'USD',
    service_start_time: value.service_start_time,
    service_end_time: value.service_end_time,
    quantity: value.quantity,
    ...(version === undefined ? {} : { expected_version: version }),
  }
  if (coverChanged) input.cover_image = value.cover_image
  if (value.mode === 'quota') {
    return {
      ...input,
      model_prices: value.models.map((model) => {
        const row = value.model_prices.find((item) => item.model === model)
        return {
          model,
          input_price: row?.input_price ?? 0,
          output_price: row?.output_price ?? 0,
        }
      }),
      total_amount: value.total_amount,
      billing_multiplier: value.billing_multiplier,
      max_requests_per_minute: value.max_requests_per_minute,
      max_concurrency: value.max_concurrency,
    }
  }
  return {
    ...input,
    max_requests_per_minute: value.max_requests_per_minute,
    max_concurrency: value.max_concurrency,
  }
}
