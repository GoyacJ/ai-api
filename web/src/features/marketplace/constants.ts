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
import type { StatusVariant } from '@/components/status-badge'

import { MARKETPLACE_PACKAGE_MODES, type MarketplacePackageMode } from './types'

// ============================================================================
// Package modes
// ============================================================================

export const PACKAGE_MODE = {
  QUOTA: 'quota',
  TOKENS: 'tokens',
  TIME: 'time',
} as const

/**
 * Per-mode presentation config.
 *
 * `quantityField` names the package field that carries the mode's sold amount
 * and `quantityUnit` the unit it is measured in, so a component can pick the
 * right formatter instead of guessing:
 * - `'quota'` → platform quota units, format with `formatQuota`.
 * - `'tokens'` → normalized token counts, format with `formatTokenCount`.
 * - `'time'` → the sold amount is a duration, format with `formatDurationSeconds`.
 */
export const PACKAGE_MODE_CONFIG: Record<
  MarketplacePackageMode,
  {
    /** i18n key; render with `t(config.label)`. */
    label: string
    /** i18n key; render with `t(config.description)`. */
    description: string
    quantityField: 'quota' | 'total_tokens' | 'duration_seconds'
    quantityUnit: 'quota' | 'tokens' | 'time'
  }
> = {
  [PACKAGE_MODE.QUOTA]: {
    label: 'Legacy quota package',
    description:
      'Legacy mode: an amount quota allowance with a validity period. Not a token count.',
    quantityField: 'quota',
    quantityUnit: 'quota',
  },
  [PACKAGE_MODE.TOKENS]: {
    label: 'Token package',
    description:
      'A fixed total of normalized input and output tokens with no expiry.',
    quantityField: 'total_tokens',
    quantityUnit: 'tokens',
  },
  [PACKAGE_MODE.TIME]: {
    label: 'Time package',
    description:
      'Unlimited tokens for a fixed validity period, with optional per-order request rate and concurrency limits.',
    quantityField: 'duration_seconds',
    quantityUnit: 'time',
  },
}

export const PACKAGE_MODE_OPTIONS = MARKETPLACE_PACKAGE_MODES.map((value) => ({
  value,
  label: PACKAGE_MODE_CONFIG[value].label,
}))

/** Resolve a possibly-absent or unknown server mode; legacy data is quota. */
export function resolvePackageMode(
  mode: string | undefined
): MarketplacePackageMode {
  const known = mode
    ? MARKETPLACE_PACKAGE_MODES.includes(mode as MarketplacePackageMode)
    : false
  return known ? (mode as MarketplacePackageMode) : PACKAGE_MODE.QUOTA
}

// ============================================================================
// Listing status
// ============================================================================

export const LISTING_STATUS = {
  DRAFT: 'draft',
  PENDING_REVIEW: 'pending_review',
  ACTIVE: 'active',
  PAUSED: 'paused',
  BANNED: 'banned',
  DISPUTED: 'disputed',
} as const

export type ListingStatus = (typeof LISTING_STATUS)[keyof typeof LISTING_STATUS]

/** `label` is an i18n key; render it with `t(config.label)`. */
export const LISTING_STATUS_CONFIG: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  [LISTING_STATUS.DRAFT]: { label: 'Draft', variant: 'neutral' },
  [LISTING_STATUS.PENDING_REVIEW]: {
    label: 'Pending Review',
    variant: 'warning',
  },
  [LISTING_STATUS.ACTIVE]: { label: 'Active', variant: 'success' },
  [LISTING_STATUS.PAUSED]: { label: 'Paused', variant: 'warning' },
  [LISTING_STATUS.BANNED]: { label: 'Banned', variant: 'danger' },
  [LISTING_STATUS.DISPUTED]: { label: 'Disputed', variant: 'danger' },
}

export const LISTING_STATUS_OPTIONS = [
  { value: LISTING_STATUS.DRAFT, label: 'Draft' },
  { value: LISTING_STATUS.PENDING_REVIEW, label: 'Pending Review' },
  { value: LISTING_STATUS.ACTIVE, label: 'Active' },
  { value: LISTING_STATUS.PAUSED, label: 'Paused' },
  { value: LISTING_STATUS.BANNED, label: 'Banned' },
] as const

// ============================================================================
// Order status
// ============================================================================

export const ORDER_STATUS = {
  ACTIVE: 'active',
  EXHAUSTED: 'exhausted',
  EXPIRED: 'expired',
  REFUNDED: 'refunded',
  CANCELLED: 'cancelled',
} as const

export const ORDER_STATUS_CONFIG: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  [ORDER_STATUS.ACTIVE]: { label: 'Active', variant: 'success' },
  [ORDER_STATUS.EXHAUSTED]: { label: 'Exhausted', variant: 'neutral' },
  [ORDER_STATUS.EXPIRED]: { label: 'Expired', variant: 'warning' },
  [ORDER_STATUS.REFUNDED]: { label: 'Refunded', variant: 'info' },
  [ORDER_STATUS.CANCELLED]: { label: 'Cancelled', variant: 'neutral' },
}

export const ORDER_STATUS_OPTIONS = [
  { value: ORDER_STATUS.ACTIVE, label: 'Active' },
  { value: ORDER_STATUS.EXHAUSTED, label: 'Exhausted' },
  { value: ORDER_STATUS.EXPIRED, label: 'Expired' },
  { value: ORDER_STATUS.REFUNDED, label: 'Refunded' },
  { value: ORDER_STATUS.CANCELLED, label: 'Cancelled' },
] as const

/** Only a paused or banned listing lets the buyer ask for a refund. */
export function isBuyerRefundable(
  orderStatus: string,
  listingStatus: string | undefined
): boolean {
  if (orderStatus !== ORDER_STATUS.ACTIVE) return false
  return (
    listingStatus === LISTING_STATUS.PAUSED ||
    listingStatus === LISTING_STATUS.BANNED
  )
}

// ============================================================================
// Ledger
// ============================================================================

export const LEDGER_TYPE_CONFIG: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  pending: { label: 'Pending', variant: 'warning' },
  release: { label: 'Released', variant: 'success' },
  refund: { label: 'Refunded', variant: 'info' },
  fee: { label: 'Platform fee', variant: 'neutral' },
  withdraw: { label: 'Withdrawal', variant: 'info' },
}

// ============================================================================
// Public listing sorting
// ============================================================================

export const LISTING_SORT_OPTIONS = [
  { value: 'created_time:desc', label: 'Newest first' },
  { value: 'created_time:asc', label: 'Oldest first' },
  { value: 'updated_time:desc', label: 'Recently updated' },
] as const

export const DEFAULT_LISTING_SORT = 'created_time:desc'

// ============================================================================
// Channel status (mirrors the channel management module)
// ============================================================================

export const SELLER_CHANNEL_STATUS = {
  UNKNOWN: 0,
  ENABLED: 1,
  MANUAL_DISABLED: 2,
  AUTO_DISABLED: 3,
} as const

export const SELLER_CHANNEL_STATUS_CONFIG: Record<
  number,
  { label: string; variant: StatusVariant }
> = {
  [SELLER_CHANNEL_STATUS.UNKNOWN]: { label: 'Unknown', variant: 'neutral' },
  [SELLER_CHANNEL_STATUS.ENABLED]: { label: 'Enabled', variant: 'success' },
  [SELLER_CHANNEL_STATUS.MANUAL_DISABLED]: {
    label: 'Disabled',
    variant: 'neutral',
  },
  [SELLER_CHANNEL_STATUS.AUTO_DISABLED]: {
    label: 'Auto Disabled',
    variant: 'danger',
  },
}

// ============================================================================
// Channel type option
// ============================================================================

export interface MarketplaceChannelTypeOption {
  value: number
  label: string
}

// ============================================================================
// Messages (values are i18n keys; always render through `t(...)`)
// ============================================================================

export const SUCCESS_MESSAGES = {
  CHANNEL_CREATED: 'Channel created',
  CHANNEL_UPDATED: 'Channel updated',
  CHANNEL_DELETED: 'Channel deleted',
  LISTING_CREATED: 'Listing created',
  LISTING_UPDATED: 'Listing updated',
  LISTING_DELETED: 'Listing deleted',
  LISTING_PUBLISHED: 'Listing published',
  LISTING_PAUSED: 'Listing paused',
  LISTING_BANNED: 'Listing banned',
  ORDER_CREATED: 'Purchase completed',
  ORDER_REFUNDED: 'Refund completed',
  WITHDRAW_SUCCEEDED: 'Withdrawal submitted',
  SETTINGS_SAVED: 'Settings saved',
} as const

export const ERROR_MESSAGES = {
  UNEXPECTED: 'Something went wrong!',
  LOAD_FAILED: 'Failed to load data',
  CHANNEL_SAVE_FAILED: 'Failed to save channel',
  CHANNEL_DELETE_FAILED: 'Failed to delete channel',
  LISTING_SAVE_FAILED: 'Failed to save listing',
  LISTING_DELETE_FAILED: 'Failed to delete listing',
  LISTING_PUBLISH_FAILED: 'Failed to publish listing',
  LISTING_PAUSE_FAILED: 'Failed to pause listing',
  LISTING_BAN_FAILED: 'Failed to ban listing',
  PURCHASE_FAILED: 'Purchase failed',
  REFUND_FAILED: 'Refund failed',
  WITHDRAW_FAILED: 'Withdrawal failed',
  SETTINGS_SAVE_FAILED: 'Failed to save settings',
} as const

// ============================================================================
// Endpoint keys
// ============================================================================

/**
 * Display label for a server-published endpoint key.
 *
 * The server identifies endpoints by stable keys (language-independent, and the
 * same values used in an order's snapshot and in the relay gate). The UI must
 * translate them for display rather than render the raw key, and an unknown key
 * falls back to the key itself so a newly added endpoint is still visible.
 *
 * The labels double as i18n keys, so they are translated with `t()` at the call
 * site.
 */
export const ENDPOINT_LABEL: Record<string, string> = {
  chat_completions: 'Chat completions',
  completions: 'Completions',
  responses: 'Responses',
  messages: 'Messages',
  gemini_generate_content: 'Gemini generateContent',
  embeddings: 'Embeddings',
  images: 'Images',
  audio: 'Audio',
  rerank: 'Rerank',
  moderations: 'Moderations',
  tasks: 'Tasks',
  realtime: 'Realtime',
}

/** The label to render for an endpoint key, falling back to the key itself. */
export function endpointLabel(endpoint: string): string {
  return ENDPOINT_LABEL[endpoint] ?? endpoint
}
