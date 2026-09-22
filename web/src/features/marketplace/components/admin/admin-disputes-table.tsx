/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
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

import { getAdminDisputes, isMarketplaceDisabledError } from '../../api'
import { marketplaceQueryKeys } from '../../query-keys'
import type { MarketplaceDispute } from '../../types'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { useAdminMarketplace } from './admin-marketplace-provider'

const route = getRouteApi('/_authenticated/marketplace/admin/disputes')
const PAGE_SIZE = 20

export function AdminDisputesTable() {
  const { t } = useTranslation()
  const { refreshTrigger, setCurrentDispute, setOpen } = useAdminMarketplace()
  const search = route.useSearch()
  const navigate = route.useNavigate()
  const page = search.page && search.page > 0 ? search.page : 1
  const pageSize = search.pageSize ?? PAGE_SIZE
  const status = search.status?.[0] ?? ''
  const pagination = { pageIndex: page - 1, pageSize }

  const query = useQuery({
    queryKey: marketplaceQueryKeys.adminDisputes({ page, pageSize, status, refreshTrigger }),
    queryFn: async () => requireServerSuccess(await getAdminDisputes({ p: page, size: pageSize, status: status || undefined })),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })
  const disputes = query.data?.data?.items ?? []
  const total = query.data?.data?.total ?? 0
  const columns = useDisputeColumns((dispute) => {
    setCurrentDispute(dispute)
    setOpen('resolve-dispute')
  })
  const { table } = useDataTable({
    data: disputes,
    columns,
    manualPagination: true,
    totalCount: total,
    pagination,
    onPaginationChange: (updater) => {
      const next = typeof updater === 'function' ? updater(pagination) : updater
      void navigate({ search: (previous: Record<string, unknown>) => ({ ...previous, page: next.pageIndex + 1, pageSize: next.pageSize }) })
    },
  })

  if (query.isError && isMarketplaceDisabledError(query.error)) return <MarketplaceUnavailableState />
  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={query.isLoading}
      isFetching={query.isFetching}
      applyHeaderSize
      emptyTitle={t('No complaints found')}
      emptyDescription={t('No marketplace complaints match the current filters.')}
      skeletonKeyPrefix='marketplace-dispute-skeleton'
      toolbarProps={{
        hideViewOptions: true,
        filters: [{ columnId: 'status', title: t('Status'), singleSelect: true, options: [
          { value: 'open', label: t('Open') },
          { value: 'resolved', label: t('Resolved') },
          { value: 'rejected', label: t('Rejected') },
        ] }],
      }}
    />
  )
}

function useDisputeColumns(onSelect: (dispute: MarketplaceDispute) => void): ColumnDef<MarketplaceDispute>[] {
  const { t } = useTranslation()
  return useMemo(() => [
    { accessorKey: 'id', header: t('ID'), cell: ({ row }) => <TableId value={row.original.id} />, size: 60 },
    { accessorKey: 'order_id', header: t('Order ID'), cell: ({ row }) => <TableId value={row.original.order_id} />, size: 85 },
    { accessorKey: 'status', header: t('Status'), cell: ({ row }) => <span className='capitalize'>{row.original.status}</span>, size: 100 },
    { accessorKey: 'buyer_id', header: t('Buyer ID'), cell: ({ row }) => <TableId value={row.original.buyer_id} />, size: 85 },
    { accessorKey: 'seller_id', header: t('Seller ID'), cell: ({ row }) => <TableId value={row.original.seller_id} />, size: 85 },
    { accessorKey: 'reason', header: t('Reason'), cell: ({ row }) => <span className='line-clamp-2 max-w-64'>{row.original.reason}</span>, size: 240 },
    { accessorKey: 'refund_quota', header: t('Refunded'), cell: ({ row }) => <span className='tabular-nums'>{formatQuota(row.original.refund_quota)}</span>, size: 110 },
    { accessorKey: 'created_time', header: t('Created'), cell: ({ row }) => <span className='whitespace-nowrap text-muted-foreground'>{formatTimestampToDate(row.original.created_time)}</span>, size: 150 },
    { id: 'actions', header: () => t('Actions'), cell: ({ row }) => row.original.status === 'open' ? <button type='button' className='text-primary text-sm hover:underline' onClick={() => { onSelect(row.original) }}>{t('Resolve')}</button> : null, size: 100 },
  ], [onSelect, t])
}
