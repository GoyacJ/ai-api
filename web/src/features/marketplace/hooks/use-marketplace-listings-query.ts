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

import { requireServerSuccess } from '@/lib/server-error-message'

import { getPublicListings, isMarketplaceDisabledError } from '../api'
import { parseListingSort } from '../lib'
import { marketplaceQueryKeys } from '../query-keys'

export const MARKETPLACE_PAGE_SIZE = 12

export interface MarketplaceListingsSearch {
  sort?: string
  model?: string
  page?: number
}

/** Page of public listings; the seller/admin views never reuse this query. */
export function useMarketplaceListingsQuery(search: MarketplaceListingsSearch) {
  const page = search.page && search.page > 0 ? search.page : 1
  const { sortBy, sortOrder } = parseListingSort(search.sort)

  return useQuery({
    queryKey: marketplaceQueryKeys.publicListings({
      page,
      size: MARKETPLACE_PAGE_SIZE,
      model: search.model ?? '',
      sortBy,
      sortOrder,
    }),
    queryFn: async () =>
      requireServerSuccess(
        await getPublicListings({
          p: page,
          size: MARKETPLACE_PAGE_SIZE,
          model: search.model,
          sort_by: sortBy,
          sort_order: sortOrder,
        })
      ),
    meta: { errorToast: false },
    // A disabled marketplace answers 404 for every route; never retry it.
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })
}
