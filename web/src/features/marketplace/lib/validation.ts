/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import type {
  ListingInputRequest,
  MarketplaceModelPrice,
  MarketplacePackage,
  SellerChannel,
  SellerListing,
} from '../types'

// ============================================================================
// Shared option lists
// ============================================================================

/** Package duration units; values are i18n keys rendered through `t(...)`. */
export const DURATION_UNIT_OPTIONS = [
  { value: 'seconds', label: 'seconds', seconds: 1 },
  { value: 'minutes', label: 'minutes', seconds: 60 },
  { value: 'hours', label: 'hours', seconds: 3600 },
  { value: 'days', label: 'days', seconds: 86400 },
] as const

export type DurationUnit = (typeof DURATION_UNIT_OPTIONS)[number]['value']

export function durationUnitSeconds(unit: string): number {
  const option = DURATION_UNIT_OPTIONS.find((item) => item.value === unit)
  return option ? option.seconds : 1
}

// ============================================================================
// Limits
// ============================================================================

/**
 * Package upper bounds come from the operator settings and are enforced by the
 * server; the form mirrors them so the seller sees the problem before submit.
 * Zero means "no configured limit" on the backend, so the schema treats it as
 * unbounded.
 */
export interface ListingLimits {
  maxQuota: number
  maxDurationSeconds: number
}

// ============================================================================
// Seller channel form
// ============================================================================

/**
 * The key is mandatory when creating a channel. On update an empty key means
 * "keep the stored key", because the API never returns the original secret.
 */
export function getChannelFormSchema(
  t: TFunction,
  allowedTypes: number[],
  requireKey: boolean
) {
  const typeValues = allowedTypes.length > 0 ? allowedTypes : [0]
  const keySchema = requireKey
    ? z.string().trim().min(1, t('Please enter the channel key'))
    : z.string()
  return z.object({
    type: z
      .number()
      .int()
      .refine((value) => typeValues.includes(value), {
        message: t('Select a supported channel type'),
      }),
    name: z
      .string()
      .trim()
      .min(1, t('Please enter a channel name'))
      .max(50, t('Channel name is too long')),
    key: keySchema,
    models: z.array(z.string()).min(1, t('Please select at least one model')),
  })
}

export type ChannelFormValues = z.infer<
  ReturnType<typeof getChannelFormSchema>
>

export const CHANNEL_FORM_DEFAULTS: ChannelFormValues = {
  type: 0,
  name: '',
  key: '',
  models: [],
}

export function channelToFormValues(
  channel: SellerChannel
): ChannelFormValues {
  return {
    type: channel.type,
    name: channel.name,
    key: '',
    models: parseModelList(channel.models),
  }
}

export function parseModelList(models: string | null | undefined): string[] {
  if (!models) return []
  const seen = new Set<string>()
  const result: string[] = []
  for (const name of models.split(',')) {
    const trimmed = name.trim()
    if (trimmed === '' || seen.has(trimmed)) continue
    seen.add(trimmed)
    result.push(trimmed)
  }
  return result
}

// ============================================================================
// Listing form
// ============================================================================

/**
 * Build the listing schema.
 *
 * The schema is a factory because its messages are translated, and every bound
 * (package quota, package validity) is read from the operator settings so the
 * seller sees a limit failure before the server rejects the request.
 */
export function getListingFormSchema(t: TFunction, limits: ListingLimits) {
  const modelPriceSchema = z.object({
    model: z.string().trim().min(1, t('Model name is required')),
    input_price: z.coerce
      .number()
      .min(0, t('Input price cannot be negative')),
    output_price: z.coerce
      .number()
      .min(0, t('Output price cannot be negative')),
  })

  const packageSchema = z.object({
    id: z.string().trim().min(1, t('Package ID is required')),
    quota: z.coerce.number().min(1, t('Package quota must be greater than 0')),
    duration_value: z.coerce
      .number()
      .min(1, t('Package validity must be greater than 0')),
    duration_unit: z.enum(['seconds', 'minutes', 'hours', 'days']),
    price: z.coerce.number().min(0, t('Package price cannot be negative')),
  })

  return z
    .object({
      channel_id: z.number().int().positive({
        message: t('Please select a channel'),
      }),
      title: z
        .string()
        .trim()
        .min(1, t('Please enter a listing title'))
        .max(128, t('Listing title is too long')),
      description: z.string(),
      models: z
        .array(modelPriceSchema)
        .min(1, t('Please add at least one model price')),
      packages: z
        .array(packageSchema)
        .min(1, t('Please add at least one package')),
    })
    .superRefine((values, ctx) => {
      const modelNames = new Set<string>()
      values.models.forEach((item, index) => {
        const name = item.model.trim()
        if (modelNames.has(name)) {
          ctx.addIssue({
            code: 'custom',
            path: ['models', index, 'model'],
            message: t('Duplicate model'),
          })
        }
        modelNames.add(name)
      })

      const packageIds = new Set<string>()
      values.packages.forEach((item, index) => {
        const id = item.id.trim()
        if (packageIds.has(id)) {
          ctx.addIssue({
            code: 'custom',
            path: ['packages', index, 'id'],
            message: t('Duplicate package ID'),
          })
        }
        packageIds.add(id)

        if (limits.maxQuota > 0 && item.quota > limits.maxQuota) {
          ctx.addIssue({
            code: 'custom',
            path: ['packages', index, 'quota'],
            message: t('Package quota exceeds the platform limit'),
          })
        }

        const seconds = item.duration_value * durationUnitSeconds(item.duration_unit)
        if (
          limits.maxDurationSeconds > 0 &&
          seconds > limits.maxDurationSeconds
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['packages', index, 'duration_value'],
            message: t('Package validity exceeds the platform limit'),
          })
        }
      })
    })
}

export type ListingFormValues = z.infer<
  ReturnType<typeof getListingFormSchema>
>

export const EMPTY_LISTING_FORM_VALUES: ListingFormValues = {
  channel_id: 0,
  title: '',
  description: '',
  models: [{ model: '', input_price: 0, output_price: 0 }],
  packages: [
    {
      id: 'package-1',
      quota: 0,
      duration_value: 30,
      duration_unit: 'days',
      price: 0,
    },
  ],
}

/** Server snapshots are in quota units; the form edits the display amount. */
export function listingToFormValues(
  listing: Pick<SellerListing, 'channel_id' | 'title' | 'description' | 'models' | 'packages'>
): ListingFormValues {
  return {
    channel_id: listing.channel_id,
    title: listing.title,
    description: listing.description ?? '',
    models:
      listing.models.length > 0
        ? listing.models.map((item) => ({
            model: item.model,
            input_price: item.input_price,
            output_price: item.output_price,
          }))
        : EMPTY_LISTING_FORM_VALUES.models,
    packages:
      listing.packages.length > 0
        ? listing.packages.map((item, index) => ({
            id: item.id || `package-${index + 1}`,
            quota: quotaUnitsToDollars(item.quota),
            duration_value: item.duration_seconds,
            duration_unit: 'seconds' as DurationUnit,
            price: quotaUnitsToDollars(item.price),
          }))
        : EMPTY_LISTING_FORM_VALUES.packages,
  }
}

export function formValuesToListingInput(
  values: ListingFormValues
): ListingInputRequest {
  const models: MarketplaceModelPrice[] = values.models.map((item) => ({
    model: item.model.trim(),
    input_price: Number(item.input_price || 0),
    output_price: Number(item.output_price || 0),
  }))
  const packages: MarketplacePackage[] = values.packages.map((item) => ({
    id: item.id.trim(),
    quota: parseQuotaFromDollars(Number(item.quota || 0)),
    duration_seconds:
      Number(item.duration_value || 0) * durationUnitSeconds(item.duration_unit),
    price: parseQuotaFromDollars(Number(item.price || 0)),
  }))

  return {
    title: values.title.trim(),
    description: values.description,
    channel_id: values.channel_id,
    models,
    packages,
  }
}

// ============================================================================
// Admin settings form
// ============================================================================

export function getAdminSettingsSchema(t: TFunction) {
  return z.object({
    enabled: z.boolean(),
    fee_rate: z.coerce
      .number()
      .min(0, t('Fee rate must be between 0 and 1'))
      .max(1, t('Fee rate must be between 0 and 1')),
    pause_refund_after_seconds: z.coerce
      .number()
      .min(0, t('This value cannot be negative')),
    max_listings_per_seller: z.coerce
      .number()
      .int()
      .min(1, t('This value must be greater than 0')),
    max_package_quota: z.coerce
      .number()
      .min(1, t('This value must be greater than 0')),
    max_package_duration_seconds: z.coerce
      .number()
      .min(1, t('This value must be greater than 0')),
    custom_enabled: z.boolean(),
    custom_hold_seconds: z.coerce
      .number()
      .min(0, t('This value cannot be negative')),
    custom_require_review: z.boolean(),
    custom_seller_min_account_age_seconds: z.coerce
      .number()
      .min(0, t('This value cannot be negative')),
    custom_probe_interval_seconds: z.coerce
      .number()
      .min(0, t('This value cannot be negative')),
  })
}

export type AdminSettingsFormValues = z.infer<
  ReturnType<typeof getAdminSettingsSchema>
>
