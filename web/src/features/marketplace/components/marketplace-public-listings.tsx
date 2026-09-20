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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'

import {
  MarketplaceListings,
  type MarketplaceListingsSearch,
} from './marketplace-listings'
import { useMarketplaceListingsQuery } from '../hooks/use-marketplace-listings-query'

export interface MarketplacePublicListingsProps {
  search: MarketplaceListingsSearch
  onSearchChange: (next: MarketplaceListingsSearch) => void
}

export function MarketplacePublicListings(
  props: MarketplacePublicListingsProps
) {
  const { t } = useTranslation()
  const query = useMarketplaceListingsQuery(props.search)
  const items = query.data?.data?.items ?? []
  const total = query.data?.data?.total ?? 0

  // The public payload has no facets endpoint, so the model filter lists the
  // models advertised on the current page. Keyed on the query payload rather
  // than the derived array so the memo does not recompute every render.
  const modelOptions = useMemo(() => {
    const names = new Set<string>()
    for (const listing of query.data?.data?.items ?? []) {
      for (const item of listing.models) names.add(item.model)
    }
    return [...names].sort((a, b) => a.localeCompare(b))
  }, [query.data])

  return (
    <PublicLayout>
      <PageTransition className='space-y-6'>
        <MarketplaceListings
          search={props.search}
          onSearchChange={props.onSearchChange}
          items={items}
          total={total}
          modelOptions={modelOptions}
          isLoading={query.isLoading}
          isError={query.isError}
          error={query.error}
          onRetry={() => void query.refetch()}
        />
        <p className='text-muted-foreground text-center text-xs'>
          {t(
            'Listing availability and refunds follow the operator marketplace policy.'
          )}
        </p>
      </PageTransition>
    </PublicLayout>
  )
}
