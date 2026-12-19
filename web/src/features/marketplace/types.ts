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
import { z } from 'zod'

// ============================================================================
// Schema helpers
// ============================================================================

/**
 * The Go backend marshals a nil slice or empty string as JSON `null`, while a
 * slice it built with `make(..., 0, n)` arrives as `[]`. Every snapshot list
 * therefore has to tolerate both, and the parsed value must stay a plain array
 * so consumers never re-check for null.
 */
function listOf<T extends z.ZodTypeAny>(schema: T) {
  return z.preprocess((value) => (value == null ? [] : value), z.array(schema))
}

function numberOr(fallback: number) {
  return z.preprocess(
    (value) => (value == null ? fallback : value),
    z.coerce.number()
  )
}

function stringOr(fallback: string) {
  return z.preprocess((value) => (value == null ? fallback : value), z.string())
}

// ============================================================================
// Snapshot entities (shared by every marketplace view)
// ============================================================================

/** Seller pricing for one model: USD per 1M tokens. */
export const marketplaceModelPriceSchema = z.object({
  model: z.string(),
  input_price: z.coerce.number(),
  output_price: z.coerce.number(),
})

export type MarketplaceModelPrice = z.infer<typeof marketplaceModelPriceSchema>

/** Selling modes a package can use; `quota` is the legacy allowance mode. */
export const MARKETPLACE_PACKAGE_MODES = ['quota', 'tokens', 'time'] as const
export type MarketplacePackageMode = (typeof MARKETPLACE_PACKAGE_MODES)[number]

/**
 * A purchasable package.
 *
 * `price` is always platform quota units, paid once at purchase. The quantity a
 * package grants depends on `mode` (see `PACKAGE_MODE` in `constants.ts`):
 * `quota` grants `quota` platform quota units for `duration_seconds`, `tokens`
 * grants `total_tokens` normalized tokens with no expiry, and `time` grants
 * `duration_seconds` of service with optional per-order rate limits.
 *
 * Listings written before the mode field existed carry no `mode`; those must
 * keep parsing and mean the legacy `quota` mode rather than the token mode, so
 * a missing or unknown value falls back instead of failing the whole listing.
 */
export const marketplacePackageSchema = z.object({
  id: z.string(),
  mode: z.enum(MARKETPLACE_PACKAGE_MODES).catch('quota'),
  // Every quantity field is optional on the wire: each mode serves only its own
  // fields, and the server omits the others entirely (a tokens package carries
  // no `quota` or `duration_seconds`). Requiring them here would reject a valid
  // token or time listing and blank the marketplace page.
  quota: numberOr(0),
  total_tokens: numberOr(0),
  duration_seconds: numberOr(0),
  price: numberOr(0),
  max_requests_per_minute: numberOr(0),
  max_concurrency: numberOr(0),
})

export type MarketplacePackage = z.infer<typeof marketplacePackageSchema>

// ============================================================================
// Public listings
// ============================================================================

export const marketplaceListingStatsSchema = z.object({
  completed_orders: numberOr(0),
  refunded_orders: numberOr(0),
  outstanding_orders: numberOr(0),
  refund_rate: numberOr(0),
  probe_success_total: numberOr(0),
  probe_failure_total: numberOr(0),
  probe_consecutive_failures: numberOr(0),
  probe_success_rate: numberOr(0),
  last_probe_time: numberOr(0),
  last_probe_model: stringOr(''),
  last_probe_error: stringOr(''),
})

export type MarketplaceListingStats = z.infer<
  typeof marketplaceListingStatsSchema
>

/**
 * Server-published endpoint eligibility per package mode. The publish and
 * purchase UI renders this list so a seller sees which endpoints a package mode
 * can actually serve, instead of discovering the refusal on the first call.
 */
export const marketplaceEndpointEligibilitySchema = z.object({
  endpoint: z.string(),
  modes: z.array(z.enum(MARKETPLACE_PACKAGE_MODES)),
  reason: z.string().optional(),
})

export const publicListingSchema = z.object({
  id: z.number(),
  title: z.string(),
  description: stringOr(''),
  upstream_mode: stringOr('official'),
  risk_label: stringOr('official_upstream'),
  stats: marketplaceListingStatsSchema,
  models: listOf(marketplaceModelPriceSchema),
  packages: listOf(marketplacePackageSchema),
  // What the listing can actually serve. Optional so a response from an older
  // server still parses; the UI hides the section when it is absent.
  endpoints: listOf(marketplaceEndpointEligibilitySchema).optional(),
  status: z.string(),
  created_time: z.number(),
  updated_time: z.number(),
})

export type PublicListing = z.infer<typeof publicListingSchema>

// ============================================================================
// Seller channels
// ============================================================================

export type MarketplaceEndpointEligibility = z.infer<
  typeof marketplaceEndpointEligibilitySchema
>

export const sellerChannelImpactSchema = z.object({
  listing_id: z.number(),
  removed_models: z.array(z.string()),
  status_before: z.string(),
  status_after: z.string(),
  auto_paused: z.boolean(),
})

export const sellerChannelSchema = z.object({
  id: z.number(),
  type: z.number(),
  name: z.string(),
  /** Comma separated upstream model list. */
  models: stringOr(''),
  group: stringOr(''),
  status: z.number(),
  key_masked: stringOr(''),
  base_url: stringOr(''),
  trust_level: numberOr(0),
  created_time: z.number(),
  listing_id: numberOr(0),
  listing_impact: sellerChannelImpactSchema.optional(),
})

export type SellerChannel = z.infer<typeof sellerChannelSchema>

// ============================================================================
// Seller / admin listings
// ============================================================================

export const sellerListingSchema = publicListingSchema.extend({
  seller_id: z.number(),
  channel_id: z.number(),
  fee_rate: numberOr(0),
  /**
   * Endpoint keys the seller declared for sale, echoed back so the edit form can
   * round-trip them. Distinct from `endpoints`, which is the eligibility list
   * (endpoint plus the package modes it may be sold in).
   *
   * Optional so a response from an older server still parses; absent means the
   * default text endpoints.
   */
  declared_endpoints: listOf(z.string()).optional(),
})

export type SellerListing = z.infer<typeof sellerListingSchema>

// ============================================================================
// Orders
// ============================================================================

/**
 * One purchased order.
 *
 * The mode mirrors the purchased package. `total_quota`/`remain_quota`/
 * `used_quota` stay populated for legacy `quota` orders; `total_tokens`/
 * `remaining_tokens`/`used_tokens`/`reserved_tokens` carry the token-mode
 * quantities and `duration_seconds`/`served_seconds` the time-mode ones. An
 * order without a `mode` is a legacy quota order.
 */
export const marketplaceOrderSchema = z.object({
  id: z.number(),
  listing_id: z.number(),
  listing_title: stringOr(''),
  buyer_id: z.number(),
  seller_id: z.number(),
  token_id: z.number(),
  token_name: stringOr(''),
  token_key_masked: stringOr(''),
  mode: z.enum(MARKETPLACE_PACKAGE_MODES).catch('quota'),
  total_quota: z.coerce.number(),
  remain_quota: z.coerce.number(),
  used_quota: z.coerce.number(),
  total_tokens: numberOr(0),
  remaining_tokens: numberOr(0),
  used_tokens: numberOr(0),
  reserved_tokens: numberOr(0),
  duration_seconds: numberOr(0),
  served_seconds: numberOr(0),
  max_requests_per_minute: numberOr(0),
  max_concurrency: numberOr(0),
  paid_quota: z.coerce.number(),
  status: z.string(),
  created_time: z.number(),
  expired_time: numberOr(0),
  closed_time: numberOr(0),
  model_count: numberOr(0),
  models: listOf(z.string()),
})

export type MarketplaceOrder = z.infer<typeof marketplaceOrderSchema>

// ============================================================================
// Ledger
// ============================================================================

export const ledgerEntrySchema = z.object({
  id: z.number(),
  user_id: z.number(),
  order_id: z.number(),
  type: z.string(),
  amount: z.coerce.number(),
  hold_until: numberOr(0),
  balance_pending: z.coerce.number(),
  balance_available: z.coerce.number(),
  created_time: z.number(),
})

export type LedgerEntry = z.infer<typeof ledgerEntrySchema>

export const ledgerSummarySchema = z.object({
  pending: z.coerce.number(),
  available: z.coerce.number(),
  held: z.coerce.number(),
  withdrawable: z.coerce.number(),
})

export type LedgerSummary = z.infer<typeof ledgerSummarySchema>

// ============================================================================
// Admin settings
// ============================================================================

export const marketplaceSettingsSchema = z.object({
  enabled: z.boolean(),
  purchases_enabled: z.boolean(),
  fee_rate: z.coerce.number(),
  pause_refund_after_seconds: z.coerce.number(),
  max_listings_per_seller: z.coerce.number(),
  max_package_duration_seconds: z.coerce.number(),
  max_package_quota: z.coerce.number(),
  max_package_tokens: numberOr(0),
  max_package_requests_per_minute: numberOr(0),
  max_package_max_concurrency: numberOr(0),
  custom_enabled: z.boolean(),
  custom_hold_seconds: z.coerce.number(),
  custom_require_review: z.boolean(),
  custom_seller_min_account_age_seconds: z.coerce.number(),
  custom_probe_interval_seconds: z.coerce.number(),
  custom_channel_usage_deviation_threshold: z.coerce.number().default(0.5),
})

export type MarketplaceSettings = z.infer<typeof marketplaceSettingsSchema>

// ============================================================================
// Requests
// ============================================================================

/** Uploaded seller channel; phase one accepts no `base_url`. */
export interface SellerChannelCreateRequest {
  type: number
  key: string
  models: string
  name: string
  base_url?: string
  upstream_mode?: 'official' | 'custom'
}

export interface SellerChannelUpdateRequest {
  key?: string
  models?: string
  name?: string
  base_url?: string
  upstream_mode?: 'official' | 'custom'
}

export interface ListingInputRequest {
  title: string
  description: string
  channel_id: number
  models: MarketplaceModelPrice[]
  /**
   * Only the selected mode's fields are populated. The server treats the modes
   * as mutually exclusive and rejects a package that sets another mode's
   * quantity, so an off-mode field must be omitted rather than sent as `0`.
   */
  packages: ListingPackageInput[]
  /**
   * Endpoint keys the seller declares for sale. Omitted/empty means the default
   * text endpoints, which is what a historical listing is interpreted as.
   *
   * Declaring the range is what lets publish probe exactly what is offered: the
   * server cannot tell whether a channel merely does not implement an endpoint or
   * the seller chose not to sell it.
   */
  endpoints?: string[]
}

/** One package as submitted by the seller form. */
export type ListingPackageInput = Pick<
  MarketplacePackage,
  'id' | 'mode' | 'price'
> &
  Partial<
    Pick<
      MarketplacePackage,
      | 'quota'
      | 'total_tokens'
      | 'duration_seconds'
      | 'max_requests_per_minute'
      | 'max_concurrency'
    >
  >

export interface PurchaseOrderRequest {
  listing_id: number
  package_id: string
  idempotency_key: string
  consent?: boolean
  consent_time?: number
}

export interface ChannelTestResult {
  success_all: boolean
  results: Record<string, string>
}

export interface RefundResult {
  order_id: number
  refund_quota: number
  seller_debt: number
}

export interface BanListingResult {
  id: number
  status: string
  refunded: number
}

export const marketplaceDisputeSchema = z.object({
  id: z.number(),
  order_id: z.number(),
  listing_id: z.number(),
  buyer_id: z.number(),
  seller_id: z.number(),
  reason: z.string(),
  status: z.string(),
  refund_rate: numberOr(0),
  resolution: stringOr(''),
  refund_quota: numberOr(0),
  resolver_id: numberOr(0),
  created_time: numberOr(0),
  resolved_time: numberOr(0),
})

export type MarketplaceDispute = z.infer<typeof marketplaceDisputeSchema>

// ============================================================================
// Shared response types
// ============================================================================

export interface MarketplaceApiResponse<T = unknown> {
  success: boolean
  message?: string
  data?: T
}

export interface MarketplacePage<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}
