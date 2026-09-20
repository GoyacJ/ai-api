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
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { TableId } from '@/components/table-id'
import { formatQuota, formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getSellerListings, isMarketplaceDisabledError } from '../../api'
import { LISTING_STATUS_OPTIONS } from '../../constants'
import { marketplaceQueryKeys } from '../../query-keys'
import type { SellerListing } from '../../types'
import { ListingStatusBadge } from '../marketplace-status-badges'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { SellerListingsRowActions } from './seller-listings-row-actions'
import { useSellerListings } from './seller-listings-provider'

export function SellerListingsTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useSellerListings()

  const query = useQuery({
    queryKey: [...marketplaceQueryKeys.sellerListings(), refreshTrigger],
    queryFn: async () =>
      requireServerSuccess(await getSellerListings()),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const listings = query.data?.data ?? []
  const columns = useSellerListingColumns()

  const { table } = useDataTable({ data: listings, columns })

  if (query.isError && isMarketplaceDisabledError(query.error)) {
    return <MarketplaceUnavailableState />
  }

  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={query.isLoading}
      isFetching={query.isFetching}
      applyHeaderSize
      emptyTitle={t('No listings yet')}
      emptyDescription={t(
        'Create a listing from one of your channels, then publish it once every model passes the connectivity test.'
      )}
      skeletonKeyPrefix='seller-listing-skeleton'
      toolbarProps={{
        hideViewOptions: true,
        filters: [
          {
            columnId: 'status',
            title: t('Status'),
            options: LISTING_STATUS_OPTIONS.map((option) => ({
              label: t(option.label),
              value: option.value,
            })),
            singleSelect: true,
          },
        ],
      }}
    />
  )
}

function useSellerListingColumns(): ColumnDef<SellerListing>[] {
  const { t } = useTranslation()
  return useMemo(
    (): ColumnDef<SellerListing>[] => [
      {
        accessorKey: 'id',
        header: t('ID'),
        cell: ({ row }) => <TableId value={row.original.id} />,
        size: 60,
      },
      {
        accessorKey: 'title',
        header: t('Title'),
        cell: ({ row }) => (
          <span className='line-clamp-1 font-medium'>{row.original.title}</span>
        ),
        size: 200,
      },
      {
        id: 'status',
        accessorKey: 'status',
        header: t('Status'),
        cell: ({ row }) => <ListingStatusBadge status={row.original.status} />,
        filterFn: (row, id, value: string[]) =>
          value.includes(String(row.getValue(id))),
        size: 110,
      },
      {
        id: 'models',
        accessorFn: (row) => row.models.length,
        header: t('Models'),
        enableSorting: false,
        cell: ({ row }) => (
          <span className='tabular-nums'>{row.original.models.length}</span>
        ),
        size: 90,
        meta: { mobileHidden: true },
      },
      {
        id: 'packages',
        accessorFn: (row) => row.packages.length,
        header: t('Packages'),
        enableSorting: false,
        cell: ({ row }) => {
          const cheapest = row.original.packages.reduce<number | null>(
            (lowest, item) =>
              lowest === null || item.price < lowest ? item.price : lowest,
            null
          )
          return (
            <span className='text-muted-foreground tabular-nums'>
              {cheapest === null ? '-' : formatQuota(cheapest)}
            </span>
          )
        },
        size: 130,
      },
      {
        id: 'fee_rate',
        accessorKey: 'fee_rate',
        header: t('Fee Rate'),
        cell: ({ row }) => (
          <span className='text-muted-foreground tabular-nums'>
            {Math.round((row.original.fee_rate ?? 0) * 100)}%
          </span>
        ),
        size: 100,
        meta: { mobileHidden: true },
      },
      {
        accessorKey: 'updated_time',
        header: t('Updated'),
        cell: ({ row }) => (
          <span className='text-muted-foreground whitespace-nowrap tabular-nums'>
            {formatTimestampToDate(row.original.updated_time)}
          </span>
        ),
        size: 160,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: () => t('Actions'),
        cell: ({ row }) => <SellerListingsRowActions row={row} />,
        meta: { pinned: 'right' as const },
      },
    ],
    [t]
  )
}
