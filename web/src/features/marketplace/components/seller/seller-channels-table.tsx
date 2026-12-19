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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { RefreshCw } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  BadgeListCell,
  DataTablePage,
  useDataTable,
} from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { TableId } from '@/components/table-id'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { getChannelTypeLabel } from '@/features/channels/lib/channel-utils'
import { formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getSellerChannels, isMarketplaceDisabledError } from '../../api'
import { parseModelList } from '../../lib'
import { marketplaceQueryKeys } from '../../query-keys'
import type { SellerChannel } from '../../types'
import { SellerChannelStatusBadge } from '../marketplace-status-badges'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'
import { SellerChannelsBulkActions } from './seller-channels-bulk-actions'
import { useSellerChannels } from './seller-channels-provider'
import { SellerChannelsRowActions } from './seller-channels-row-actions'

const SELLER_CHANNEL_STATUS_FILTERS = [
  { label: 'Unknown', value: '0' },
  { label: 'Enabled', value: '1' },
  { label: 'Disabled', value: '2' },
  { label: 'Auto Disabled', value: '3' },
]

const LISTING_RELATIONSHIP_FILTERS = [
  { label: 'Has listing', value: 'listed' },
  { label: 'No listing', value: 'unlisted' },
]

const CHANNEL_TRUST_LABELS: Record<number, string> = {
  0: 'Platform',
  1: 'Official',
  2: 'Custom',
}

export function SellerChannelsTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useSellerChannels()
  const queryClient = useQueryClient()

  const query = useQuery({
    queryKey: [...marketplaceQueryKeys.sellerChannels(), refreshTrigger],
    queryFn: async () => requireServerSuccess(await getSellerChannels()),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const channels = query.data?.data ?? []
  const columns = useSellerChannelColumns()

  const { table } = useDataTable({
    data: channels,
    columns,
    enableRowSelection: (row) => row.original.listing_id <= 0,
    getRowId: (row) => String(row.id),
  })

  if (query.isError && isMarketplaceDisabledError(query.error)) {
    return <MarketplaceUnavailableState />
  }

  return (
    <DataTablePage
      table={table}
      columns={columns}
      showMobileBulkActions
      mobileProps={{
        enableRowSelection: channels.some((channel) => channel.listing_id <= 0),
      }}
      bulkActions={<SellerChannelsBulkActions table={table} />}
      isLoading={query.isLoading}
      isFetching={query.isFetching}
      applyHeaderSize
      emptyTitle={
        query.data !== undefined && channels.length > 0
          ? t('No channels match the current filters')
          : t('No channels yet')
      }
      emptyDescription={
        query.data !== undefined && channels.length > 0
          ? t('Adjust your search or filters to see channels.')
          : t('Upload an upstream channel before creating a listing.')
      }
      skeletonKeyPrefix='seller-channel-skeleton'
      toolbarProps={{
        searchPlaceholder: t('Filter by name, ID, model, or key...'),
        hideViewOptions: true,
        filters: [
          {
            columnId: 'status',
            title: t('Status'),
            singleSelect: true,
            options: SELLER_CHANNEL_STATUS_FILTERS.map((filter) => ({
              ...filter,
              label: t(filter.label),
            })),
          },
          {
            columnId: 'listing_relationship',
            title: t('Listing relationship'),
            singleSelect: true,
            options: LISTING_RELATIONSHIP_FILTERS.map((filter) => ({
              ...filter,
              label: t(filter.label),
            })),
          },
        ],
        preActions: (
          <Button
            type='button'
            variant='outline'
            size='icon-sm'
            aria-label={t('Refresh')}
            disabled={query.isFetching}
            onClick={() => {
              void queryClient.invalidateQueries({
                queryKey: marketplaceQueryKeys.sellerChannels(),
              })
            }}
          >
            <RefreshCw className={query.isFetching ? 'animate-spin' : ''} />
          </Button>
        ),
      }}
    />
  )
}

function useSellerChannelColumns(): ColumnDef<SellerChannel>[] {
  const { t } = useTranslation()
  return useMemo(
    (): ColumnDef<SellerChannel>[] => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(value) =>
              table.toggleAllPageRowsSelected(Boolean(value))
            }
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) =>
          row.getCanSelect() ? (
            <Checkbox
              checked={row.getIsSelected()}
              onCheckedChange={(value) => row.toggleSelected(Boolean(value))}
              aria-label={t('Select row')}
            />
          ) : null,
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'id',
        header: t('ID'),
        cell: ({ row }) => <TableId value={row.original.id} />,
        size: 60,
      },
      {
        id: 'name',
        accessorFn: (row) =>
          `${row.name} ${row.id} ${row.key_masked} ${row.models}`,
        header: t('Name'),
        cell: ({ row }) => (
          <span className='font-medium'>{row.original.name}</span>
        ),
        size: 160,
        filterFn: (row, _columnId, value) =>
          row.original.name
            .toLowerCase()
            .includes(String(value).toLowerCase()) ||
          String(row.original.id).includes(String(value)) ||
          row.original.key_masked
            .toLowerCase()
            .includes(String(value).toLowerCase()) ||
          row.original.models
            .toLowerCase()
            .includes(String(value).toLowerCase()),
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        filterFn: (row, columnId, value) =>
          String(row.getValue(columnId)) === String(value),
        cell: ({ row }) => (
          <SellerChannelStatusBadge status={row.original.status} />
        ),
        size: 110,
      },
      {
        accessorKey: 'type',
        header: t('Type'),
        enableSorting: false,
        cell: ({ row }) => (
          <StatusBadge
            label={t(getChannelTypeLabel(row.original.type))}
            variant='neutral'
            copyable={false}
            className='-ml-1.5'
          />
        ),
        size: 130,
        meta: { mobileHidden: true },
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
        id: 'trust_level',
        accessorKey: 'trust_level',
        header: t('Upstream trust'),
        enableSorting: false,
        cell: ({ row }) => (
          <StatusBadge
            label={t(
              CHANNEL_TRUST_LABELS[row.original.trust_level] ?? 'Unknown'
            )}
            variant={row.original.trust_level === 2 ? 'warning' : 'neutral'}
            copyable={false}
          />
        ),
        size: 120,
        meta: { mobileHidden: true },
      },
      {
        id: 'listing_relationship',
        accessorFn: (row) => (row.listing_id > 0 ? 'listed' : 'unlisted'),
        header: t('Listing'),
        enableSorting: false,
        filterFn: (row, columnId, value) =>
          row.getValue(columnId) === String(value),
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
