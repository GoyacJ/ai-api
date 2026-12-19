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

import {
  MARKETPLACE_PACKAGE_MODES,
  type ListingInputRequest,
  type ListingPackageInput,
  type MarketplaceModelPrice,
  type MarketplacePackage,
  type SellerChannel,
  type SellerListing,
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
  maxTokens: number
  maxRequestsPerMinute: number
  maxConcurrency: number
}

/** Zero on every bound means "the operator configured no limit". */
export const UNBOUNDED_LISTING_LIMITS: ListingLimits = {
  maxQuota: 0,
  maxDurationSeconds: 0,
  maxTokens: 0,
  maxRequestsPerMinute: 0,
  maxConcurrency: 0,
}

// ============================================================================
// Seller channel form
// ============================================================================

export const MARKETPLACE_UPSTREAM_MODES = ['official', 'custom'] as const
export type MarketplaceUpstreamMode =
  (typeof MARKETPLACE_UPSTREAM_MODES)[number]

/** Custom upstream is restricted to protocols with a compatible base URL. */
export const MARKETPLACE_CUSTOM_CHANNEL_TYPES = [1, 14, 24] as const

/**
 * Mirror the server's safe custom URL checks for immediate feedback. The server
 * remains authoritative and performs DNS/SSRF validation before saving.
 */
export function isValidMarketplaceCustomBaseUrl(value: string): boolean {
  try {
    const url = new URL(value.trim())
    return (
      url.protocol === 'https:' &&
      url.hostname !== '' &&
      !url.username &&
      !url.password &&
      !url.search &&
      !url.hash &&
      (url.port === '' || url.port === '443')
    )
  } catch {
    return false
  }
}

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
  return z
    .object({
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
      upstream_mode: z.enum(MARKETPLACE_UPSTREAM_MODES).default('official'),
      base_url: z.string().default(''),
    })
    .superRefine((values, ctx) => {
      if (values.upstream_mode !== 'custom') return
      if (
        !MARKETPLACE_CUSTOM_CHANNEL_TYPES.includes(values.type as 1 | 14 | 24)
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['type'],
          message: t('This channel type does not support custom upstreams'),
        })
      }
      if (!values.base_url.trim()) {
        ctx.addIssue({
          code: 'custom',
          path: ['base_url'],
          message: t('Custom upstream requires a base URL'),
        })
      } else if (!isValidMarketplaceCustomBaseUrl(values.base_url)) {
        ctx.addIssue({
          code: 'custom',
          path: ['base_url'],
          message: t(
            'Use an HTTPS base URL on port 443 without credentials or query parameters'
          ),
        })
      }
    })
}

export type ChannelFormValues = z.infer<ReturnType<typeof getChannelFormSchema>>

export const CHANNEL_FORM_DEFAULTS: ChannelFormValues = {
  type: 0,
  name: '',
  key: '',
  models: [],
  upstream_mode: 'official',
  base_url: '',
}

export function channelToFormValues(channel: SellerChannel): ChannelFormValues {
  return {
    type: channel.type,
    name: channel.name,
    key: '',
    models: parseModelList(channel.models),
    upstream_mode: channel.trust_level === 2 ? 'custom' : 'official',
    base_url: channel.base_url ?? '',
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
 * (package quota, token total, validity, rate, concurrency) is read from the
 * operator settings so the seller sees a limit failure before the server
 * rejects the request.
 *
 * A package carries the fields of exactly one mode. The unused fields stay in
 * the form object — React Hook Form needs stable keys — but the refinements
 * below refuse a package that fills a field belonging to another mode, so a
 * half-switched mode cannot reach the server.
 */
export function getListingFormSchema(t: TFunction, limits: ListingLimits) {
  const modelPriceSchema = z.object({
    model: z.string().trim().min(1, t('Model name is required')),
    input_price: z.coerce.number().min(0, t('Input price cannot be negative')),
    output_price: z.coerce
      .number()
      .min(0, t('Output price cannot be negative')),
  })

  const packageSchema = z.object({
    id: z.string().trim().min(1, t('Package ID is required')),
    mode: z.enum(MARKETPLACE_PACKAGE_MODES),
    /** Quota mode only: an amount quota allowance, displayed as money. */
    quota: z.coerce.number(),
    /** Tokens mode only: a normalized token total, never converted as money. */
    total_tokens: z.coerce.number(),
    duration_value: z.coerce.number(),
    duration_unit: z.enum(['seconds', 'minutes', 'hours', 'days']),
    /** Time mode only; 0 means "no per-order limit". */
    max_requests_per_minute: z.coerce.number(),
    /** Time mode only; 0 means "no per-order limit". */
    max_concurrency: z.coerce.number(),
    price: z.coerce.number().min(0, t('Package price cannot be negative')),
  })

  return z
    .object({
      channel_id: z
        .number()
        .int()
        .positive({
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
      // Endpoint keys the seller offers. Empty means the default text endpoints,
      // matching how the server interprets a listing without a declaration.
      endpoints: z.array(z.string()),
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

        addPackageModeIssues(ctx, t, limits, item, index)
      })
    })
}

export interface PackageFormEntry {
  id: string
  mode: MarketplacePackage['mode']
  quota: number
  total_tokens: number
  duration_value: number
  duration_unit: string
  max_requests_per_minute: number
  max_concurrency: number
  price: number
}

/**
 * Validate one package against its declared mode.
 *
 * Keeping this per mode is what makes "only that mode's fields" enforceable:
 * the fields of the other two modes must stay empty, and each mode's own
 * quantity must be a positive whole number for its own unit.
 */
function addPackageModeIssues(
  ctx: z.RefinementCtx,
  t: TFunction,
  limits: ListingLimits,
  item: PackageFormEntry,
  index: number
): void {
  const path = (field: keyof PackageFormEntry) => ['packages', index, field]
  const seconds = item.duration_value * durationUnitSeconds(item.duration_unit)
  const isQuota = item.mode === 'quota'
  const isTokens = item.mode === 'tokens'
  const isTime = item.mode === 'time'

  if (!isQuota && item.quota > 0) {
    ctx.addIssue({
      code: 'custom',
      path: path('quota'),
      message: t('Only a legacy quota package can set a quota'),
    })
  }
  if (!isTokens && item.total_tokens > 0) {
    ctx.addIssue({
      code: 'custom',
      path: path('total_tokens'),
      message: t('Only a token package can set a token total'),
    })
  }
  if (isTokens && seconds > 0) {
    ctx.addIssue({
      code: 'custom',
      path: path('duration_value'),
      message: t('A token package does not expire and cannot set a validity'),
    })
  }
  if (
    !isTime &&
    (item.max_requests_per_minute > 0 || item.max_concurrency > 0)
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('max_requests_per_minute'),
      message: t('Only a time package can set request limits'),
    })
  }

  if (isQuota && (!Number.isInteger(item.quota) || item.quota < 1)) {
    ctx.addIssue({
      code: 'custom',
      path: path('quota'),
      message: t('Package quota must be greater than 0'),
    })
  }
  if (
    isTokens &&
    (!Number.isInteger(item.total_tokens) || item.total_tokens < 1)
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('total_tokens'),
      message: t('Package token total must be greater than 0'),
    })
  }
  if (!isTokens && seconds < 1) {
    ctx.addIssue({
      code: 'custom',
      path: path('duration_value'),
      message: t('Package validity must be greater than 0'),
    })
  }
  if (
    isTime &&
    (!Number.isInteger(item.duration_value) || item.duration_value < 1)
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('duration_value'),
      message: t('Package validity must be greater than 0'),
    })
  }
  // Every mode sells for a fixed one-time price, but the two new modes carry no
  // balance the buyer can fall back on: a time package's bound is its validity,
  // so a zero price would hand out an unlimited-request window for free, and a
  // token package's bound is its token total, which would be equally free. The
  // server rejects both, so catching it here keeps the failure next to the field.
  if (!isQuota && item.price <= 0) {
    ctx.addIssue({
      code: 'custom',
      path: path('price'),
      message: t('Package price must be greater than 0'),
    })
  }

  if (isTime) {
    const rate = item.max_requests_per_minute
    const concurrency = item.max_concurrency
    if (!Number.isInteger(rate) || rate < 0) {
      ctx.addIssue({
        code: 'custom',
        path: path('max_requests_per_minute'),
        message: t('Requests per minute must be a whole number of 0 or more'),
      })
    }
    if (!Number.isInteger(concurrency) || concurrency < 0) {
      ctx.addIssue({
        code: 'custom',
        path: path('max_concurrency'),
        message: t('Max concurrency must be a whole number of 0 or more'),
      })
    }
  }

  if (isQuota && limits.maxQuota > 0 && item.quota > limits.maxQuota) {
    ctx.addIssue({
      code: 'custom',
      path: path('quota'),
      message: t('Package quota exceeds the platform limit'),
    })
  }
  if (
    isTokens &&
    limits.maxTokens > 0 &&
    item.total_tokens > limits.maxTokens
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('total_tokens'),
      message: t('Package token total exceeds the platform limit'),
    })
  }
  if (
    !isTokens &&
    limits.maxDurationSeconds > 0 &&
    seconds > limits.maxDurationSeconds
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('duration_value'),
      message: t('Package validity exceeds the platform limit'),
    })
  }
  if (
    isTime &&
    limits.maxRequestsPerMinute > 0 &&
    item.max_requests_per_minute > limits.maxRequestsPerMinute
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('max_requests_per_minute'),
      message: t('Requests per minute exceeds the platform limit'),
    })
  }
  if (
    isTime &&
    limits.maxConcurrency > 0 &&
    item.max_concurrency > limits.maxConcurrency
  ) {
    ctx.addIssue({
      code: 'custom',
      path: path('max_concurrency'),
      message: t('Max concurrency exceeds the platform limit'),
    })
  }
}

export type ListingFormValues = z.infer<ReturnType<typeof getListingFormSchema>>

export const EMPTY_LISTING_FORM_VALUES: ListingFormValues = {
  channel_id: 0,
  title: '',
  description: '',
  models: [{ model: '', input_price: 0, output_price: 0 }],
  endpoints: [],
  packages: [
    {
      id: 'package-1',
      mode: 'quota',
      quota: 0,
      total_tokens: 0,
      duration_value: 30,
      duration_unit: 'days',
      max_requests_per_minute: 0,
      max_concurrency: 0,
      price: 0,
    },
  ],
}

/** Every per-mode field a package row owns, in form order. */
export const PACKAGE_FORM_MODE_FIELDS = [
  'mode',
  'quota',
  'total_tokens',
  'duration_value',
  'duration_unit',
  'max_requests_per_minute',
  'max_concurrency',
  'price',
] as const

/**
 * Convert one form package back into the shape the renderers expect.
 *
 * Used for the seller's live preview, which must show exactly what a buyer will
 * see: quota in quota units, the token total verbatim, seconds as a duration.
 */
export function formValuesToPackage(
  item: PackageFormEntry
): MarketplacePackage {
  return {
    id: item.id,
    mode: item.mode,
    quota:
      item.mode === 'quota'
        ? parseQuotaFromDollars(Number(item.quota || 0))
        : 0,
    total_tokens:
      item.mode === 'tokens' ? Math.round(Number(item.total_tokens || 0)) : 0,
    duration_seconds:
      item.mode === 'tokens'
        ? 0
        : Number(item.duration_value || 0) *
          durationUnitSeconds(item.duration_unit),
    max_requests_per_minute:
      item.mode === 'time'
        ? Math.round(Number(item.max_requests_per_minute || 0))
        : 0,
    max_concurrency:
      item.mode === 'time' ? Math.round(Number(item.max_concurrency || 0)) : 0,
    price: parseQuotaFromDollars(Number(item.price || 0)),
  }
}

/**
 * Build one submitted package from the form row.
 *
 * Only the quantities that belong to the picked mode are included; `price` and
 * `mode` are always sent. Token counts and durations are copied verbatim —
 * they are not money — while the legacy quota and the price keep their
 * display-amount conversion.
 */
function formValuesToPackageInput(item: PackageFormEntry): ListingPackageInput {
  const base: ListingPackageInput = {
    id: item.id.trim(),
    mode: item.mode,
    price: parseQuotaFromDollars(Number(item.price || 0)),
  }
  if (item.mode === 'tokens') {
    return { ...base, total_tokens: Math.round(Number(item.total_tokens || 0)) }
  }
  const seconds =
    Number(item.duration_value || 0) * durationUnitSeconds(item.duration_unit)
  if (item.mode === 'time') {
    return {
      ...base,
      duration_seconds: seconds,
      max_requests_per_minute: Math.round(
        Number(item.max_requests_per_minute || 0)
      ),
      max_concurrency: Math.round(Number(item.max_concurrency || 0)),
    }
  }
  return {
    ...base,
    quota: parseQuotaFromDollars(Number(item.quota || 0)),
    duration_seconds: seconds,
  }
}

/**
 * A blank package for one mode.
 *
 * Only the picked mode's fields get a default; the others stay at zero so the
 * seller cannot submit a package that mixes two modes.
 */
export function emptyPackageFormValues(
  mode: MarketplacePackage['mode'],
  index: number
): ListingFormValues['packages'][number] {
  if (mode === 'tokens') {
    return {
      id: `package-${index}`,
      mode,
      quota: 0,
      total_tokens: 1_000_000,
      duration_value: 0,
      duration_unit: 'seconds',
      max_requests_per_minute: 0,
      max_concurrency: 0,
      price: 0,
    }
  }
  return {
    id: `package-${index}`,
    mode,
    quota: 0,
    total_tokens: 0,
    duration_value: 30,
    duration_unit: 'days',
    max_requests_per_minute: 0,
    max_concurrency: 0,
    price: 0,
  }
}

/**
 * Load a server package into the form.
 *
 * `quota` and `price` are platform quota units, so they round-trip through the
 * shared display-amount conversion. `total_tokens` and `duration_seconds` are
 * not money and are copied verbatim.
 */
export function listingToFormValues(
  listing: Pick<
    SellerListing,
    'channel_id' | 'title' | 'description' | 'models' | 'packages'
  > & { declared_endpoints?: string[] }
): ListingFormValues {
  return {
    channel_id: listing.channel_id,
    title: listing.title,
    description: listing.description ?? '',
    // A listing without a declaration was interpreted as the default text
    // endpoints; the server echoes the effective range back, so the form shows
    // exactly what is currently on sale.
    endpoints: listing.declared_endpoints ?? [],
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
            mode: item.mode,
            quota: quotaUnitsToDollars(item.quota),
            total_tokens: item.total_tokens,
            duration_value: item.duration_seconds,
            duration_unit: 'seconds' as DurationUnit,
            max_requests_per_minute: item.max_requests_per_minute,
            max_concurrency: item.max_concurrency,
            price: quotaUnitsToDollars(item.price),
          }))
        : EMPTY_LISTING_FORM_VALUES.packages,
  }
}

/**
 * Build the server payload.
 *
 * Every package is sent with an explicit `mode` and only its own quantities:
 * `quota` in quota units for the legacy mode, `total_tokens` and
 * `duration_seconds` verbatim for the other two (they are counts, not money),
 * and the per-order limits for the time mode. Fields outside the mode are
 * zeroed rather than sent with stale values.
 */
export function formValuesToListingInput(
  values: ListingFormValues
): ListingInputRequest {
  const models: MarketplaceModelPrice[] = values.models.map((item) => ({
    model: item.model.trim(),
    input_price: Number(item.input_price || 0),
    output_price: Number(item.output_price || 0),
  }))
  const packages: ListingPackageInput[] = values.packages.map(
    formValuesToPackageInput
  )

  return {
    title: values.title.trim(),
    description: values.description,
    channel_id: values.channel_id,
    models,
    packages,
    endpoints: values.endpoints ?? [],
  }
}
