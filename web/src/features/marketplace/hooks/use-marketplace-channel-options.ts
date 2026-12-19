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

import { CHANNEL_TYPE_OPTIONS } from '@/features/channels/constants'
import { getUserModels } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { MarketplaceChannelTypeOption } from '../constants'
import { useMarketplaceAvailability } from './use-marketplace-availability'

/**
 * Channel type options offered to a seller, plus the platform model catalogue
 * used by the channel and listing forms.
 */
export function useMarketplaceChannelOptions(
  labelForType: (type: number) => string
) {
  const enabled = useMarketplaceAvailability().enabled

  const modelsQuery = useQuery({
    queryKey: ['user-models'],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled,
    meta: { errorToast: false },
    staleTime: 5 * 60 * 1000,
  })

  // Every channel type is offered; the platform no longer restricts the
  // marketplace to an operator-managed whitelist.
  const typeIds = useMemo(
    () => CHANNEL_TYPE_OPTIONS.map((option) => option.value),
    []
  )

  const channelTypeOptions = useMemo<MarketplaceChannelTypeOption[]>(
    () => typeIds.map((type) => ({ value: type, label: labelForType(type) })),
    [typeIds, labelForType]
  )

  return {
    channelTypeOptions,
    modelOptions: modelsQuery.data?.data ?? [],
    isLoading: modelsQuery.isLoading,
  }
}
