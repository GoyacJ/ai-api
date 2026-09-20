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
import { Store } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { isMarketplaceDisabledError } from '../api'
import { DEFAULT_LISTING_SORT, LISTING_SORT_OPTIONS } from '../constants'
import {
  MARKETPLACE_PAGE_SIZE,
  type MarketplaceListingsSearch,
} from '../hooks/use-marketplace-listings-query'
import type { PublicListing } from '../types'
import { ListingCard } from './listing-card'
import { MarketplaceUnavailableState } from './marketplace-unavailable'

export type { MarketplaceListingsSearch }

export interface MarketplaceListingsProps {
  search: MarketplaceListingsSearch
  onSearchChange: (next: MarketplaceListingsSearch) => void
  /** Model names advertised on the current page; drives the model filter. */
  modelOptions: string[]
  total: number
  items: PublicListing[]
  isLoading: boolean
  isError: boolean
  error: unknown
  onRetry: () => void
}

export function MarketplaceListings(props: MarketplaceListingsProps) {
  const { t } = useTranslation()
  const sort = props.search.sort ?? DEFAULT_LISTING_SORT
  const page = props.search.page && props.search.page > 0 ? props.search.page : 1
  const totalPages = Math.max(
    1,
    Math.ceil(props.total / MARKETPLACE_PAGE_SIZE)
  )

  return (
    <div className='space-y-6'>
      <header className='space-y-2'>
        <h1 className='flex items-center gap-2 text-2xl font-bold tracking-tight'>
          <Store className='size-6' aria-hidden='true' />
          {t('Token marketplace')}
        </h1>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Buy prepaid token packages from other operators. Each purchase mints a dedicated API key scoped to the listed models.'
          )}
        </p>
      </header>

      <div className='flex flex-wrap items-center gap-2'>
        <Select
          items={LISTING_SORT_OPTIONS.map((option) => ({
            value: option.value,
            label: t(option.label),
          }))}
          value={sort}
          onValueChange={(value) => {
            if (value === null) return
            props.onSearchChange({ ...props.search, sort: value, page: 1 })
          }}
        >
          <SelectTrigger aria-label={t('Sort by')} className='w-44'>
            <SelectValue />
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectGroup>
              {LISTING_SORT_OPTIONS.map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {t(option.label)}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>

        {props.modelOptions.length > 0 && (
          <Select
            items={[
              { value: '__all__', label: t('All models') },
              ...props.modelOptions.map((model) => ({
                value: model,
                label: model,
              })),
            ]}
            value={props.search.model ?? '__all__'}
            onValueChange={(value) => {
              if (value === null) return
              props.onSearchChange({
                ...props.search,
                model: value === '__all__' ? undefined : value,
                page: 1,
              })
            }}
          >
            <SelectTrigger aria-label={t('Model')} className='w-48'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='__all__'>{t('All models')}</SelectItem>
                {props.modelOptions.map((model) => (
                  <SelectItem key={model} value={model}>
                    {model}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        )}
      </div>

      <MarketplaceListingsBody
        isLoading={props.isLoading}
        isError={props.isError}
        error={props.error}
        items={props.items}
        onRetry={props.onRetry}
      />

      {totalPages > 1 && (
        <nav
          aria-label={t('Page')}
          className='flex items-center justify-between gap-3 text-sm'
        >
          <span className='text-muted-foreground'>
            {t('Total:')} {props.total}
          </span>
          <div className='flex items-center gap-2'>
            <Button
              variant='outline'
              size='sm'
              disabled={page <= 1}
              onClick={() =>
                props.onSearchChange({ ...props.search, page: page - 1 })
              }
            >
              {t('Previous')}
            </Button>
            <span className='tabular-nums'>
              {page} / {totalPages}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={page >= totalPages}
              onClick={() =>
                props.onSearchChange({ ...props.search, page: page + 1 })
              }
            >
              {t('Next')}
            </Button>
          </div>
        </nav>
      )}
    </div>
  )
}

interface MarketplaceListingsBodyProps {
  isLoading: boolean
  isError: boolean
  error: unknown
  items: PublicListing[]
  onRetry: () => void
}

function MarketplaceListingsBody(props: MarketplaceListingsBodyProps) {
  const { t } = useTranslation()
  if (props.isError && isMarketplaceDisabledError(props.error)) {
    return <MarketplaceUnavailableState />
  }
  if (props.isError) {
    return (
      <ErrorState
        description={t('Failed to load data')}
        onRetry={props.onRetry}
      />
    )
  }
  if (props.isLoading) {
    return <LoadingState message={t('Loading...')} />
  }
  if (props.items.length === 0) {
    return (
      <EmptyState
        icon={Store}
        title={t('No listings found')}
        description={t(
          'No active listings match the current filters. Try a different model.'
        )}
      />
    )
  }
  return (
    <div className='grid gap-4 md:grid-cols-2 xl:grid-cols-3'>
      {props.items.map((listing) => (
        <ListingCard key={listing.id} listing={listing} />
      ))}
    </div>
  )
}
