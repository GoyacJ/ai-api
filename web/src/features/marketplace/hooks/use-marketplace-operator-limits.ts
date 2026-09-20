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
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getAdminSettings } from '../api'
import { DEFAULT_MARKETPLACE_CHANNEL_TYPES } from '../constants'
import { marketplaceQueryKeys } from '../query-keys'

export interface MarketplaceOperatorLimits {
  maxQuota: number
  maxDurationSeconds: number
  allowedChannelTypes: number[]
}

const DEFAULT_LIMITS: MarketplaceOperatorLimits = {
  maxQuota: 0,
  maxDurationSeconds: 0,
  allowedChannelTypes: DEFAULT_MARKETPLACE_CHANNEL_TYPES,
}

/**
 * Operator limits used to bound the seller forms.
 *
 * The only endpoint that exposes them is admin-only, so a non-admin falls back
 * to "no configured bound"; the server still enforces the real values and its
 * rejection message is shown verbatim.
 */
export function useMarketplaceOperatorLimits(): {
  limits: MarketplaceOperatorLimits
  isLoading: boolean
} {
  const role = useAuthStore((state) => state.auth.user?.role ?? ROLE.GUEST)
  const isAdmin = role >= ROLE.ADMIN

  const query = useQuery({
    queryKey: marketplaceQueryKeys.adminSettings(),
    queryFn: async () => requireServerSuccess(await getAdminSettings()),
    enabled: isAdmin,
    meta: { errorToast: false },
    retry: false,
  })

  if (!isAdmin) return { limits: DEFAULT_LIMITS, isLoading: false }
  if (!query.data?.data) return { limits: DEFAULT_LIMITS, isLoading: query.isLoading }

  const settings = query.data.data
  return {
    limits: {
      maxQuota: settings.max_package_quota,
      maxDurationSeconds: settings.max_package_duration_seconds,
      allowedChannelTypes:
        settings.allowed_channel_types.length > 0
          ? settings.allowed_channel_types
          : DEFAULT_MARKETPLACE_CHANNEL_TYPES,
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
