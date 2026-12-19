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

import { getBuyerOrders, isMarketplaceDisabledError } from '../../api'
import { ORDER_STATUS_OPTIONS } from '../../constants'
import { marketplaceQueryKeys } from '../../query-keys'
import type { MarketplaceOrder } from '../../types'
import { OrderStatusBadge } from '../marketplace-status-badges'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { PackageModeBadge } from '../package-summary'
import { useMarketplaceOrders } from './buyer-orders-provider'
import { DataTableRowActions } from './data-table-row-actions'
import { OrderTokenCell } from './order-token-cell'
import { OrderUsageBar } from './order-usage-bar'

const DEFAULT_PAGE_SIZE = 20

export interface BuyerOrdersTableProps {
  /**
   * Optional URL-backed state.
   *
   * The standalone marketplace route and the wallet tab both render this
   * table, and each owns a different route: the route module has no single
   * route id the table could bind to. The caller therefore passes its own
   * search state and navigation callback, and the table stays route-agnostic.
   */
  search?: BuyerOrdersSearch
  onSearchChange?: (next: BuyerOrdersSearch) => void
}

export interface BuyerOrdersSearch {
  page?: number
  pageSize?: number
  status?: string[]
  /** Deep link target: the order minted by a marketplace token row. */
  order?: number
}

export function BuyerOrdersTable(props: BuyerOrdersTableProps) {
  const { t } = useTranslation()
  const { refreshTrigger } = useMarketplaceOrders()
  const search = props.search ?? {}
  const navigate = props.onSearchChange

  const highlightOrderId = search.order
  const page = search.page && search.page > 0 ? search.page : 1
  const pageSize = search.pageSize ?? DEFAULT_PAGE_SIZE
  const status = search.status?.[0] ?? ''
  const pagination = { pageIndex: page - 1, pageSize }

  const query = useQuery({
    queryKey: marketplaceQueryKeys.buyerOrders({
      page,
      pageSize,
      status,
      refreshTrigger,
    }),
    queryFn: async () =>
      requireServerSuccess(
        await getBuyerOrders({
          p: page,
          size: pageSize,
          status: status || undefined,
        })
      ),
    meta: { errorToast: false },
    // A disabled marketplace answers 404; retrying cannot help.
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const orders = query.data?.data?.items ?? []
  const total = query.data?.data?.total ?? 0
  const columns = useBuyerOrderColumns()

  const { table } = useDataTable({
    data: orders,
    columns,
    manualPagination: true,
    totalCount: total,
    pagination,
    onPaginationChange: (updater) => {
      const next = typeof updater === 'function' ? updater(pagination) : updater
      navigate?.({
        ...search,
        page: next.pageIndex + 1,
        pageSize: next.pageSize,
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
      emptyTitle={t('No orders yet')}
      emptyDescription={t(
        'Purchases you make in the token marketplace appear here.'
      )}
      skeletonKeyPrefix='marketplace-order-skeleton'
      getRowClassName={(row) =>
        row.original.id === highlightOrderId
          ? 'bg-primary/5 ring-primary/30 ring-1 ring-inset'
          : undefined
      }
      toolbarProps={{
        hideViewOptions: true,
        filters: [
          {
            columnId: 'status',
            title: t('Status'),
            options: ORDER_STATUS_OPTIONS.map((option) => ({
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

function useBuyerOrderColumns(): ColumnDef<MarketplaceOrder>[] {
  const { t } = useTranslation()
  return useMemo(
    (): ColumnDef<MarketplaceOrder>[] => [
      {
        accessorKey: 'id',
        header: t('Order ID'),
        cell: ({ row }) => <TableId value={row.original.id} />,
        size: 70,
      },
      {
        accessorKey: 'listing_title',
        header: t('Listing'),
        cell: ({ row }) => (
          <span className='line-clamp-1 font-medium'>
            {row.original.listing_title || '-'}
          </span>
        ),
        size: 180,
      },
      {
        id: 'status',
        accessorKey: 'status',
        header: t('Status'),
        cell: ({ row }) => <OrderStatusBadge status={row.original.status} />,
        filterFn: (row, id, value: string[]) =>
          value.includes(String(row.getValue(id))),
        size: 110,
      },
      {
        id: 'mode',
        accessorKey: 'mode',
        header: t('Package type'),
        enableSorting: false,
        cell: ({ row }) => <PackageModeBadge mode={row.original.mode} />,
        size: 130,
      },
      {
        id: 'usage',
        accessorKey: 'remain_quota',
        header: t('Usage'),
        enableSorting: false,
        cell: ({ row }) => (
          <div className='w-48 max-w-full'>
            <OrderUsageBar order={row.original} />
          </div>
        ),
        size: 210,
      },
      {
        id: 'models',
        accessorFn: (row) => row.model_count,
        header: t('Models'),
        enableSorting: false,
        cell: ({ row }) => (
          <span className='text-muted-foreground text-xs'>
            {t('{{count}} models', { count: row.original.model_count })}
          </span>
        ),
        size: 100,
        meta: { mobileHidden: true },
      },
      {
        id: 'token',
        accessorKey: 'token_key_masked',
        header: t('Token'),
        enableSorting: false,
        cell: ({ row }) => (
          <OrderTokenCell
            tokenId={row.original.token_id}
            masked={row.original.token_key_masked}
            tokenName={row.original.token_name}
          />
        ),
        size: 190,
      },
      {
        id: 'expired_time',
        accessorKey: 'expired_time',
        header: t('Expires'),
        cell: ({ row }) => {
          if (row.original.expired_time <= 0) {
            return <span className='text-muted-foreground'>{t('Never')}</span>
          }
          return (
            <span className='text-muted-foreground whitespace-nowrap tabular-nums'>
              {formatTimestampToDate(row.original.expired_time)}
            </span>
          )
        },
        size: 170,
        meta: { mobileHidden: true },
      },
      {
        id: 'paid_quota',
        accessorKey: 'paid_quota',
        header: t('Paid'),
        cell: ({ row }) => (
          <span className='tabular-nums'>
            {formatQuota(row.original.paid_quota)}
          </span>
        ),
        size: 110,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: () => t('Actions'),
        cell: ({ row }) => <DataTableRowActions row={row} />,
        meta: { pinned: 'right' as const },
      },
    ],
    [t]
  )
}
