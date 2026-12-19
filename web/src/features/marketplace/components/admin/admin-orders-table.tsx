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
import type { TFunction } from 'i18next'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { TableId } from '@/components/table-id'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getAdminOrders, isMarketplaceDisabledError } from '../../api'
import { ORDER_STATUS_OPTIONS } from '../../constants'
import { formatOrderQuantity, orderUsage } from '../../lib/format'
import { marketplaceQueryKeys } from '../../query-keys'
import type { MarketplaceOrder } from '../../types'
import { OrderStatusBadge } from '../marketplace-status-badges'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { PackageModeBadge } from '../package-summary'
import { useAdminMarketplace } from './admin-marketplace-provider'
import { AdminOrdersRowActions } from './admin-orders-row-actions'

const route = getRouteApi('/_authenticated/marketplace/admin/orders')
const DEFAULT_PAGE_SIZE = 20

export function AdminOrdersTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useAdminMarketplace()
  const search = route.useSearch()
  const navigate = route.useNavigate()

  const page = search.page && search.page > 0 ? search.page : 1
  const pageSize = search.pageSize ?? DEFAULT_PAGE_SIZE
  const status = search.status?.[0] ?? ''
  const listingId = search.listing_id
  const buyerId = search.buyer_id
  const sellerId = search.seller_id
  const pagination = { pageIndex: page - 1, pageSize }

  const query = useQuery({
    queryKey: marketplaceQueryKeys.adminOrders({
      page,
      pageSize,
      status,
      listingId,
      buyerId,
      sellerId,
      refreshTrigger,
    }),
    queryFn: async () =>
      requireServerSuccess(
        await getAdminOrders({
          p: page,
          size: pageSize,
          status: status || undefined,
          listing_id: listingId,
          buyer_id: buyerId,
          seller_id: sellerId,
        })
      ),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const orders = query.data?.data?.items ?? []
  const total = query.data?.data?.total ?? 0
  const columns = useAdminOrderColumns()

  const { table } = useDataTable({
    data: orders,
    columns,
    manualPagination: true,
    totalCount: total,
    pagination,
    onPaginationChange: (updater) => {
      const next = typeof updater === 'function' ? updater(pagination) : updater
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
      emptyTitle={t('No orders yet')}
      emptyDescription={t('No marketplace orders match the current filters.')}
      skeletonKeyPrefix='admin-marketplace-order-skeleton'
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

/**
 * The purchased quantity and what is left, in the order's own unit.
 *
 * Both go through `orderUsage`, so a token order reports tokens and a time
 * order reports remaining validity instead of the legacy quota fields.
 */
function formatOrderTotal(
  order: MarketplaceOrder,
  t: TFunction,
  locale: Intl.LocalesArgument
): string {
  const usage = orderUsage(order)
  return formatOrderQuantity(usage.total, usage.unit, t, locale)
}

function formatOrderRemaining(
  order: MarketplaceOrder,
  t: TFunction,
  locale: Intl.LocalesArgument
): string {
  const usage = orderUsage(order)
  return formatOrderQuantity(usage.remain, usage.unit, t, locale)
}

function useAdminOrderColumns(): ColumnDef<MarketplaceOrder>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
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
          <span className='line-clamp-1'>
            {row.original.listing_title || '-'}
          </span>
        ),
        size: 160,
      },
      {
        accessorKey: 'buyer_id',
        header: t('Buyer ID'),
        cell: ({ row }) => <TableId value={row.original.buyer_id} />,
        size: 90,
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
        meta: { mobileHidden: true },
      },
      {
        id: 'total_quota',
        accessorKey: 'total_quota',
        header: t('Total'),
        cell: ({ row }) => (
          <span className='tabular-nums'>
            {formatOrderTotal(row.original, t, locale)}
          </span>
        ),
        size: 130,
        meta: { mobileHidden: true },
      },
      {
        id: 'remain_quota',
        accessorKey: 'remain_quota',
        header: t('Remaining'),
        cell: ({ row }) => (
          <span className='tabular-nums'>
            {formatOrderRemaining(row.original, t, locale)}
          </span>
        ),
        size: 130,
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
        cell: ({ row }) => <AdminOrdersRowActions row={row} />,
        meta: { pinned: 'right' as const },
      },
    ],
    [t, locale]
  )
}
