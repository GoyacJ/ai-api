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
import { getRouteApi } from '@tanstack/react-router'
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { TableId } from '@/components/table-id'
import { formatQuota, formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getAdminListings, isMarketplaceDisabledError } from '../../api'
import { LISTING_STATUS_OPTIONS } from '../../constants'
import { marketplaceQueryKeys } from '../../query-keys'
import type { SellerListing } from '../../types'
import { ListingStatusBadge } from '../marketplace-status-badges'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { useAdminMarketplace } from './admin-marketplace-provider'
import { AdminListingsRowActions } from './admin-listings-row-actions'

const route = getRouteApi('/_authenticated/marketplace/admin/listings')
const DEFAULT_PAGE_SIZE = 20

export function AdminListingsTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useAdminMarketplace()
  const search = route.useSearch()
  const navigate = route.useNavigate()

  const page = search.page && search.page > 0 ? search.page : 1
  const pageSize = search.pageSize ?? DEFAULT_PAGE_SIZE
  const status = search.status?.[0] ?? ''
  const keyword = search.filter ?? ''
  const pagination = { pageIndex: page - 1, pageSize }

  const query = useQuery({
    queryKey: marketplaceQueryKeys.adminListings({
      page,
      pageSize,
      status,
      keyword,
      refreshTrigger,
    }),
    queryFn: async () =>
      requireServerSuccess(
        await getAdminListings({
          p: page,
          size: pageSize,
          status: status || undefined,
          keyword: keyword || undefined,
        })
      ),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const listings = query.data?.data?.items ?? []
  const total = query.data?.data?.total ?? 0
  const columns = useAdminListingColumns()

  const { table } = useDataTable({
    data: listings,
    columns,
    manualPagination: true,
    totalCount: total,
    pagination,
    onPaginationChange: (updater) => {
      const next =
        typeof updater === 'function' ? updater(pagination) : updater
      void navigate({
        search: (previous: Record<string, unknown>) => ({
          ...previous,
          page: next.pageIndex + 1,
          pageSize: next.pageSize,
        }),
      })
    },
  })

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
      emptyTitle={t('No listings found')}
      emptyDescription={t('No marketplace listings match the current filters.')}
      skeletonKeyPrefix='admin-marketplace-listing-skeleton'
      toolbarProps={{
        searchPlaceholder: t('Filter by title...'),
        searchDebounceMs: 500,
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

function useAdminListingColumns(): ColumnDef<SellerListing>[] {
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
        size: 180,
      },
      {
        accessorKey: 'seller_id',
        header: t('Seller ID'),
        cell: ({ row }) => <TableId value={row.original.seller_id} />,
        size: 90,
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
        size: 80,
        meta: { mobileHidden: true },
      },
      {
        id: 'cheapest',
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
        size: 120,
        meta: { mobileHidden: true },
      },
      {
        id: 'fee_rate',
        accessorKey: 'fee_rate',
        header: t('Fee Rate'),
        cell: ({ row }) => (
          <span className='tabular-nums'>
            {Math.round((row.original.fee_rate ?? 0) * 100)}%
          </span>
        ),
        size: 90,
        meta: { mobileHidden: true },
      },
      {
        accessorKey: 'created_time',
        header: t('Created'),
        cell: ({ row }) => (
          <span className='text-muted-foreground whitespace-nowrap tabular-nums'>
            {formatTimestampToDate(row.original.created_time)}
          </span>
        ),
        size: 160,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: () => t('Actions'),
        cell: ({ row }) => <AdminListingsRowActions row={row} />,
        meta: { pinned: 'right' as const },
      },
    ],
    [t]
  )
}
