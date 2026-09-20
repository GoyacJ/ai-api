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
import { useNavigate, useSearch } from '@tanstack/react-router'

import { MarketplacePublicListings } from './marketplace-public-listings'
import type { MarketplaceListingsSearch } from '../hooks/use-marketplace-listings-query'

export function MarketplacePublicListingsPage() {
  const search = useSearch({ from: '/marketplace/' })
  const navigate = useNavigate()

  const onSearchChange = (next: MarketplaceListingsSearch) => {
    void navigate({
      to: '/marketplace',
      search: (previous: Record<string, unknown>) => ({
        ...previous,
        sort: next.sort,
        model: next.model,
        page: next.page,
      }),
    })
  }

  return (
    <MarketplacePublicListings
      search={search as MarketplaceListingsSearch}
      onSearchChange={onSearchChange}
    />
  )
}
