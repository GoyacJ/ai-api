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
import { useQuery } from '@tanstack/react-query'
import { useCallback } from 'react'

import { getChannelTypeConfig } from '@/features/channels/lib/channel-type-config'
import { statusQueryOptions } from '@/lib/status-query'

import { resolveMarketplaceStatusLimits } from '../lib/marketplace-status'

export interface MarketplaceOperatorLimits {
  /** 0 means "no configured bound" and disables the client-side maximum. */
  maxQuota: number
  maxDurationSeconds: number
  maxTokens: number
  maxRequestsPerMinute: number
  maxConcurrency: number
}

/**
 * Operator limits used to bound the seller forms.
 *
 * `/api/status` publishes these non-secret bounds, so every seller sees the
 * real values rather than a hardcoded default. They are only a UX pre-check:
 * the server re-validates and its rejection message is shown verbatim.
 */
export function useMarketplaceOperatorLimits(): {
  limits: MarketplaceOperatorLimits
  isLoading: boolean
} {
  const query = useQuery(statusQueryOptions)
  const parsed = resolveMarketplaceStatusLimits(query.data)

  return {
    limits: {
      maxQuota: parsed.maxPackageQuota ?? 0,
      maxDurationSeconds: parsed.maxPackageDurationSeconds ?? 0,
      maxTokens: parsed.maxPackageTokens ?? 0,
      maxRequestsPerMinute: parsed.maxPackageRequestsPerMinute ?? 0,
      maxConcurrency: parsed.maxPackageMaxConcurrency ?? 0,
    },
    isLoading: query.isLoading,
  }
}

/**
 * `getChannelTypeConfig` is a module-scope function that already resolves an
 * unknown type to a readable name, so it is a stable label resolver for the
 * channel type selector.
 */
export function useChannelTypeLabel(): (type: number) => string {
  return useCallback((type: number) => getChannelTypeConfig(type).name, [])
}
