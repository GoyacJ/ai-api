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

import { getSellableEndpoints } from '../api'
import type { MarketplaceEndpointEligibility } from '../types'

/**
 * Read the server-published sellable endpoint list.
 *
 * The eligibility rules live on the server (publish validation and the per-relay
 * gate share them), so the UI renders the server's own list instead of restating
 * the rules. That is what keeps a seller from building a package the server will
 * refuse on the buyer's first call.
 *
 * A missing or unreadable list yields an empty array: the pages then simply omit
 * the guidance block, and the server remains the authority.
 */
export function useSellableEndpoints() {
  const query = useQuery({
    queryKey: ['marketplace', 'sellable-endpoints'],
    queryFn: async () => {
      const res = await getSellableEndpoints()
      return res.data ?? []
    },
    staleTime: 5 * 60 * 1000,
  })

  return {
    endpoints: (query.data ?? []) as MarketplaceEndpointEligibility[],
    loading: query.isLoading,
  }
}
