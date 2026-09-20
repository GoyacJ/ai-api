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

import { BadgeListCell, DataTablePage, useDataTable } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { TableId } from '@/components/table-id'
import { formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getSellerChannels, isMarketplaceDisabledError } from '../../api'
import type { SellerChannel } from '../../types'
import { marketplaceQueryKeys } from '../../query-keys'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { SellerChannelStatusBadge } from '../marketplace-status-badges'
import { SellerChannelsRowActions } from './seller-channels-row-actions'
import { useSellerChannels } from './seller-channels-provider'
import { parseModelList } from '../../lib'

export function SellerChannelsTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useSellerChannels()

  const query = useQuery({
    queryKey: [...marketplaceQueryKeys.sellerChannels(), refreshTrigger],
    queryFn: async () =>
      requireServerSuccess(await getSellerChannels()),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const channels = query.data?.data ?? []
  const columns = useSellerChannelColumns()

  const { table } = useDataTable({ data: channels, columns })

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
      emptyTitle={t('No channels yet')}
      emptyDescription={t(
        'Upload an upstream channel before creating a listing.'
      )}
      skeletonKeyPrefix='seller-channel-skeleton'
      toolbarProps={{ hideViewOptions: true }}
    />
  )
}

function useSellerChannelColumns(): ColumnDef<SellerChannel>[] {
  const { t } = useTranslation()
  return useMemo(
    (): ColumnDef<SellerChannel>[] => [
      {
        accessorKey: 'id',
        header: t('ID'),
        cell: ({ row }) => <TableId value={row.original.id} />,
        size: 60,
      },
      {
        accessorKey: 'name',
        header: t('Name'),
        cell: ({ row }) => (
          <span className='font-medium'>{row.original.name}</span>
        ),
        size: 160,
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        cell: ({ row }) => (
          <SellerChannelStatusBadge status={row.original.status} />
        ),
        size: 110,
      },
      {
        id: 'key_masked',
        accessorKey: 'key_masked',
        header: t('Channel key'),
        enableSorting: false,
        cell: ({ row }) => (
          <span className='font-mono text-xs'>
            {row.original.key_masked || '-'}
          </span>
        ),
        size: 160,
      },
      {
        id: 'models',
        accessorKey: 'models',
        header: t('Models'),
        enableSorting: false,
        cell: ({ row }) => (
          <BadgeListCell
            items={parseModelList(row.original.models).map((model) => (
              <StatusBadge
                key={model}
                label={model}
                variant='neutral'
                copyable={false}
              />
            ))}
            max={2}
          />
        ),
        size: 200,
      },
      {
        id: 'listing',
        accessorFn: (row) => row.listing_id,
        header: t('Listing'),
        enableSorting: false,
        cell: ({ row }) =>
          row.original.listing_id > 0 ? (
            <TableId value={`#${row.original.listing_id}`} />
          ) : (
            <span className='text-muted-foreground text-xs'>{t('None')}</span>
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
        cell: ({ row }) => <SellerChannelsRowActions row={row} />,
        meta: { pinned: 'right' as const },
      },
    ],
    [t]
  )
}
