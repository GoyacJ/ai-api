import { z } from 'zod'

export const packagePlanModelPriceSchema = z.object({
  model: z.string(),
  input_price: z.number().nonnegative(),
  output_price: z.number().nonnegative(),
})
export type PackagePlanModelPrice = z.infer<typeof packagePlanModelPriceSchema>

export const packagePlanSchema = z.object({
  id: z.number().int().positive(),
  title: z.string(),
  description: z
    .string()
    .nullish()
    .transform((value) => value ?? ''),
  service_scope: z.enum(['platform', 'channel']).default('channel'),
  channel_id: z.number().default(0),
  owner_user_id: z.number().optional(),
  publication_status: z.string().default('draft'),
  fulfillment_status: z.string().default('active'),
  fulfillment_suspension_reason: z.string().optional(),
  can_resume: z.boolean().optional(),
  review_status: z.string().default('none'),
  version: z.number(),
  models: z
    .array(z.string())
    .nullish()
    .transform((value) => value ?? []),
  endpoints: z
    .array(z.string())
    .nullish()
    .transform((value) => value ?? []),
  mode: z.enum(['quota', 'tokens', 'time']),
  price_amount: z.number().nonnegative(),
  currency: z.literal('USD'),
  total_amount: z.number().default(0),
  total_tokens: z.number().default(0),
  custom_seconds: z.number().default(0),
  billing_multiplier: z.number().default(1),
  max_requests_per_minute: z.number().default(0),
  max_concurrency: z.number().default(0),
  model_prices: z
    .array(packagePlanModelPriceSchema)
    .nullish()
    .transform((value) => value ?? []),
  service_start_time: z.number().default(0),
  service_end_time: z.number().default(0),
  quantity: z.number().default(0),
  sold_count: z.number().default(0),
  has_cover: z.boolean().default(false),
  upstream_mode: z.string().optional(),
  risk_label: z.string().optional(),
  seller_name: z.string().optional(),
  seller_id: z.number().optional(),
})

export type PackagePlan = z.infer<typeof packagePlanSchema>
export type PackageMode = PackagePlan['mode']
export interface PackagePlanInput {
  title: string
  description: string
  channel_id: number
  models: string[]
  model_prices?: PackagePlanModelPrice[]
  endpoints?: string[]
  mode: Exclude<PackageMode, 'tokens'>
  price_amount: number
  currency: 'USD'
  total_amount?: number
  service_start_time: number
  service_end_time: number
  quantity: number
  billing_multiplier?: number
  max_requests_per_minute?: number
  max_concurrency?: number
  cover_image?: string
  expected_version?: number
}

export const packageOfferPricingModelSchema = z.object({
  model: z.string(),
  provider_key: z.string().optional(),
  legacy_input_price: z.number().nonnegative().optional(),
  legacy_output_price: z.number().nonnegative().optional(),
  effective: z.record(z.string(), z.unknown()).optional(),
  cache_write_mode: z.enum(['none', 'standard', 'claude_ttl']).optional(),
  billing_details: z
    .object({
      audio_input_price: z.number().optional(),
      audio_output_price: z.number().optional(),
      audio_text_branches: z.boolean().optional(),
      image_count: z.boolean().optional(),
      request_rules: z
        .array(z.object({ condition: z.string(), multiplier: z.number() }))
        .optional(),
    })
    .optional(),
  usage_schema: z.record(z.string(), z.unknown()).optional(),
})

export const packageOfferSchema = z.object({
  schema_version: z.literal(1),
  plan_id: z.number().int().positive(),
  plan_version: z.number().int().nonnegative(),
  title: z.string(),
  description: z.string(),
  seller_id: z.number().int().positive(),
  seller_name: z.string(),
  price_amount: z.number().nonnegative(),
  currency: z.literal('USD'),
  paid_quota: z.number().nonnegative(),
  sale_price_source: z.enum(['legacy_wallet_quota', 'plan_price']),
  mode: z.enum(['quota', 'tokens', 'time']),
  total_amount: z.number().nonnegative(),
  total_tokens: z.number().nonnegative(),
  duration_seconds: z.number().nonnegative(),
  max_requests_per_minute: z.number().int().nonnegative(),
  max_concurrency: z.number().int().nonnegative(),
  billing_multiplier: z.number().positive(),
  models: z.array(z.string()),
  endpoints: z.array(z.string()),
  pricing_source: z.enum([
    'plan_model_prices',
    'personal_model_pricing',
    'legacy_model_rates',
    'included_in_entitlement',
  ]),
  pricing_rule_version: z.number().int().positive(),
  quota_per_unit: z.number().nonnegative(),
  pricing_models: z.array(packageOfferPricingModelSchema),
  risk_label: z.string(),
  expires_at: z.number().int().positive(),
  quote_version: z.string().min(1),
  service_start_time: z.number().default(0),
  service_end_time: z.number().default(0),
  quantity: z.number().default(0),
})
export type PackageOffer = z.infer<typeof packageOfferSchema>

export const packageQuoteSchema = z
  .object({
    plan_id: z.number().int().positive(),
    snapshot_version: z.number().int().positive(),
    quote_version: z.string().min(1),
    expires_at: z.number(),
    risk_label: z.string().optional(),
    paid_quota: z.number().nonnegative(),
    price_amount: z.number().nonnegative(),
    currency: z.literal('USD'),
    models: z.array(z.string()),
    endpoints: z.array(z.string()),
    offer: packageOfferSchema,
  })
  .superRefine((quote, context) => {
    const mismatch =
      quote.offer.plan_id !== quote.plan_id ||
      quote.offer.quote_version !== quote.quote_version ||
      quote.offer.expires_at !== quote.expires_at ||
      quote.offer.risk_label !== quote.risk_label ||
      quote.offer.price_amount !== quote.price_amount ||
      quote.offer.paid_quota !== quote.paid_quota ||
      quote.offer.currency !== quote.currency ||
      quote.offer.models.join('\u0000') !== quote.models.join('\u0000') ||
      quote.offer.endpoints.join('\u0000') !== quote.endpoints.join('\u0000')
    if (mismatch) {
      context.addIssue({
        code: 'custom',
        message: 'Package quote and displayed offer do not match',
        path: ['offer'],
      })
    }
  })
export type PackageQuote = z.infer<typeof packageQuoteSchema>

export interface OwnedPackageChannel {
  id: number
  name: string
  models: string
  status: number
}

export interface PackagePage<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

export interface PackageQuery {
  p?: number
  size?: number
  model?: string
  keyword?: string
  sort_by?: string
  sort_order?: string
}

export const entitlementSchema = z.object({
  source: z.string(),
  source_id: z.number(),
  subscription_plan_id: z.number().default(0),
  title: z.string().default(''),
  mode: z.string().default('quota'),
  status: z.string(),
  total_quota: z.number().default(0),
  used_quota: z.number().default(0),
  remain_quota: z.number().default(0),
  total_tokens: z.number().default(0),
  remaining_tokens: z.number().default(0),
  duration_seconds: z.number().default(0),
  remaining_seconds: z.number().default(0),
  expired_time: z.number().default(0),
  token_id: z.number().default(0),
  token_key_masked: z.string().default(''),
  token_name: z.string().default(''),
})
export type Entitlement = z.infer<typeof entitlementSchema>
