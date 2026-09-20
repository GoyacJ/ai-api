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
import { useMemo } from 'react'

import { getUserModels } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getAdminSettings } from '../api'
import {
  DEFAULT_MARKETPLACE_CHANNEL_TYPES,
  type MarketplaceChannelTypeOption,
} from '../constants'
import { marketplaceQueryKeys } from '../query-keys'
import { useMarketplaceAvailability } from './use-marketplace-availability'

/**
 * Channel type options offered to a seller, plus the platform model catalogue
 * used by the channel and listing forms.
 */
export function useMarketplaceChannelOptions(
  labelForType: (type: number) => string
) {
  const enabled = useMarketplaceAvailability().enabled
  const role = useAuthStore((state) => state.auth.user?.role ?? ROLE.GUEST)
  const isAdmin = role >= ROLE.ADMIN

  const settingsQuery = useQuery({
    queryKey: marketplaceQueryKeys.adminSettings(),
    queryFn: async () => requireServerSuccess(await getAdminSettings()),
    // Administrators can read the settings endpoint; sellers cannot, and a 403
    // must not surface as an error toast on the seller page.
    enabled: enabled && isAdmin,
    meta: { errorToast: false },
    retry: false,
  })

  const modelsQuery = useQuery({
    queryKey: ['user-models'],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled,
    meta: { errorToast: false },
    staleTime: 5 * 60 * 1000,
  })

  const typeIds = useMemo(() => {
    const configured = settingsQuery.data?.data?.allowed_channel_types
    if (configured && configured.length > 0) return configured
    return DEFAULT_MARKETPLACE_CHANNEL_TYPES
  }, [settingsQuery.data])

  const channelTypeOptions = useMemo<MarketplaceChannelTypeOption[]>(
    () => typeIds.map((type) => ({ value: type, label: labelForType(type) })),
    [typeIds, labelForType]
  )

  return {
    channelTypeOptions,
    modelOptions: modelsQuery.data?.data ?? [],
    isLoading: settingsQuery.isLoading || modelsQuery.isLoading,
  }
}
