import { z } from 'zod'

import type { BillingUsageSchema } from '@/features/pricing/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  ModelPricingChange,
  ModelPricingEntry,
  ModelPricingDescription,
  ModelPricingConversion,
} from './api'
import type { PricingValues } from './pricing'

const platformPricingTemplateSchema = z.object({
  model_name: z.string(),
  provider_key: z.string(),
  source_version: z.string().min(1),
  pricing: z.record(z.string(), z.unknown()),
  effective: z.record(z.string(), z.unknown()),
  cache_write_mode: z.enum(['none', 'standard', 'claude_ttl']),
  billing_details: z.object({
    audio_input_price: z.number().optional(),
    audio_output_price: z.number().optional(),
    audio_text_branches: z.boolean().optional(),
    image_count: z.boolean().optional(),
    request_rules: z
      .array(z.object({ condition: z.string(), multiplier: z.number() }))
      .optional(),
  }),
  usage_schema: z.record(z.string(), z.unknown()).optional(),
})

export type PlatformPricingTemplate = {
  model_name: string
  provider_key: string
  source_version: string
  pricing: PricingValues
  effective: PricingValues
  cache_write_mode: 'none' | 'standard' | 'claude_ttl'
  billing_details: NonNullable<ModelPricingDescription['billing_details']>
  usage_schema?: BillingUsageSchema
}

export type UserPricingEntry = Omit<ModelPricingEntry, 'effective'> & {
  provider_key: string
  exists: boolean
  schema_version: number
  effective?: PricingValues
  stale?: boolean
}
export type UserPricingSnapshot = {
  entries: UserPricingEntry[]
  empty_version: string
}
export type UserPricingChange = ModelPricingChange & { provider_key: string }
export const userPricingQueryKey = (owner: number) =>
  ['model-pricing-config', 'personal', owner] as const

export async function getUserPricing(
  names: string[] = []
): Promise<UserPricingSnapshot> {
  const params = new URLSearchParams()
  names.forEach((name) => params.append('model', name))
  const response = await api.get('/api/user/model_pricing', { params })
  return requireServerSuccess(response.data).data
}

export async function saveUserPricing(
  changes: UserPricingChange[]
): Promise<UserPricingSnapshot> {
  const response = await api.patch('/api/user/model_pricing', { changes })
  return requireServerSuccess(response.data).data
}

export async function getPlatformPricingTemplate(
  modelName: string,
  providerKey: string
): Promise<PlatformPricingTemplate> {
  const response = await api.get('/api/user/model_pricing/platform-template', {
    params: { model_name: modelName, provider_key: providerKey },
  })
  const data = platformPricingTemplateSchema.parse(
    requireServerSuccess(response.data).data
  )
  return {
    ...data,
    pricing: data.pricing as PricingValues,
    effective: data.effective as PricingValues,
    usage_schema: data.usage_schema as BillingUsageSchema | undefined,
  }
}

export function createUserPricingEditorApi(owner: number, provider: string) {
  return {
    queryKey: ['personal', owner, provider] as const,
    preview: async (request: {
      model_name: string
      pricing: PricingValues
    }) => {
      const response = await api.post('/api/user/model_pricing/preview', {
        ...request,
        provider_key: provider,
      })
      const data: ModelPricingDescription = requireServerSuccess(
        response.data
      ).data
      return {
        effective: data.effective,
        cacheWriteMode: data.cache_write_mode,
        billingDetails: data.billing_details,
      }
    },
    convert: async (request: {
      model_name: string
      pricing: PricingValues
    }): Promise<ModelPricingConversion> => {
      const response = await api.post('/api/user/model_pricing/convert', {
        ...request,
        provider_key: provider,
      })
      return requireServerSuccess(response.data).data
    },
  }
}
