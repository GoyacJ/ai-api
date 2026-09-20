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
import type { QueryClient } from '@tanstack/react-query'

import { readCachedStatus, statusQueryOptions } from '@/lib/status-query'

/**
 * Marketplace enablement.
 *
 * `/api/status` reports `marketplace_enabled`, so a disabled marketplace is
 * known before any request is made. Because the flag is absent from older
 * builds and from a status payload cached before the field existed, absence
 * means "unknown" rather than "enabled": the pages then fall back to the
 * authoritative signal, the 404 that every marketplace route returns while the
 * operator switch is off.
 */
export const MARKETPLACE_ENABLED_STATUS_KEY = 'marketplace_enabled'

/** `/api/status` also publishes the non-secret operator bounds for seller forms. */
export const MARKETPLACE_LIMITS_STATUS_KEY = 'marketplace_limits'

export type MarketplaceGate = 'enabled' | 'disabled' | 'unknown'

export function resolveMarketplaceGate(
  status: Record<string, unknown> | null | undefined
): MarketplaceGate {
  if (!status) return 'unknown'
  const raw = status[MARKETPLACE_ENABLED_STATUS_KEY]
  if (typeof raw === 'boolean') return raw ? 'enabled' : 'disabled'
  if (raw === 1) return 'enabled'
  if (raw === 0) return 'disabled'
  if (typeof raw === 'string') {
    const normalized = raw.trim().toLowerCase()
    if (normalized === 'true' || normalized === '1') return 'enabled'
    if (normalized === 'false' || normalized === '0') return 'disabled'
  }
  return 'unknown'
}

/** Synchronous read for render paths that cannot await (navigation entries). */
export function getMarketplaceGate(): MarketplaceGate {
  return resolveMarketplaceGate(readCachedStatus())
}

/** Render-path gate for navigation and pages. */
export function isMarketplaceVisible(
  status: Record<string, unknown> | null | undefined
): boolean {
  return resolveMarketplaceGate(status as Record<string, unknown> | null) !==
    'disabled'
}

/**
 * Resolve the gate for a router `beforeLoad` guard.
 *
 * Reads through the shared `['status']` cache so a guard on a fresh page load
 * reuses the boot request. On failure the gate stays 'unknown' and the guard
 * must not redirect: the marketplace endpoints still answer 404 when disabled
 * and the page renders its own disabled state.
 */
export async function getMarketplaceGateForGuard(
  queryClient: QueryClient
): Promise<MarketplaceGate> {
  try {
    const status = await queryClient.fetchQuery(statusQueryOptions)
    return resolveMarketplaceGate(status)
  } catch {
    return 'unknown'
  }
}

/** Operator bounds published on `/api/status`, used to pre-validate seller forms. */
export interface MarketplaceStatusLimits {
  allowedChannelTypes: number[] | null
  maxListingsPerSeller: number | null
  maxPackageQuota: number | null
  maxPackageDurationSeconds: number | null
  feeRate: number | null
}

function readNumber(source: Record<string, unknown>, key: string): number | null {
  const raw = source[key]
  if (typeof raw === 'number' && Number.isFinite(raw)) return raw
  if (typeof raw === 'string') {
    const parsed = Number(raw)
    if (Number.isFinite(parsed)) return parsed
  }
  return null
}

/**
 * Parse the operator bounds from a status payload.
 *
 * Every field is optional: an older backend, or a status payload cached before
 * these fields existed, yields `null`, and the caller then simply does not
 * enforce a client-side bound. The server remains authoritative either way.
 */
export function resolveMarketplaceStatusLimits(
  status: Record<string, unknown> | null | undefined
): MarketplaceStatusLimits {
  const none: MarketplaceStatusLimits = {
    allowedChannelTypes: null,
    maxListingsPerSeller: null,
    maxPackageQuota: null,
    maxPackageDurationSeconds: null,
    feeRate: null,
  }
  if (!status) return none
  const raw = status[MARKETPLACE_LIMITS_STATUS_KEY]
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return none
  const source = raw as Record<string, unknown>
  // A malformed list must not silently become "no type is allowed", which would
  // block every seller from creating a channel. Anything unusable means "no
  // client-side constraint"; the server still validates.
  const channelTypes = source.allowed_channel_types
  let allowedChannelTypes: number[] | null = null
  if (Array.isArray(channelTypes)) {
    const numeric = channelTypes.filter(
      (value): value is number => typeof value === 'number' && Number.isFinite(value)
    )
    allowedChannelTypes = numeric.length > 0 ? numeric : null
  }
  return {
    allowedChannelTypes,
    maxListingsPerSeller: readNumber(source, 'max_listings_per_seller'),
    maxPackageQuota: readNumber(source, 'max_package_quota'),
    maxPackageDurationSeconds: readNumber(source, 'max_package_duration_seconds'),
    feeRate: readNumber(source, 'fee_rate'),
  }
}
