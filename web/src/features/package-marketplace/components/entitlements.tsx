import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { OrderTokenCell } from '@/features/marketplace/components/buyer/order-token-cell'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatQuota } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { getEntitlements, packageQueryKeys } from '../api'
import type { Entitlement } from '../types'

export function Entitlements() {
  const { t, i18n } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 10 })
  const query = useQuery({
    queryKey: [...packageQueryKeys.entitlements(userId), pagination],
    queryFn: () =>
      getEntitlements({
        p: pagination.pageIndex + 1,
        size: pagination.pageSize,
      }),
    enabled: !!userId,
  })
  const columns = useMemo<ColumnDef<Entitlement>[]>(
    () => [
      { accessorKey: 'title', header: t('Title') },
      {
        accessorKey: 'source',
        header: t('Source'),
        cell: ({ row }) =>
          t(
            row.original.source === 'platform' ? 'Platform' : 'Personal channel'
          ),
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        cell: ({ row }) => t(row.original.status),
      },
      {
        id: 'remaining',
        header: t('Remaining'),
        cell: ({ row }) => {
          const item = row.original
          if (item.mode === 'tokens') {
            return `${formatNumber(item.remaining_tokens, locale)} ${t('Tokens')}`
          }
          if (item.mode === 'time') {
            return `${formatNumber(item.remaining_seconds, locale)} ${t('seconds')}`
          }
          return formatQuota(item.remain_quota)
        },
      },
      {
        id: 'token',
        header: t('Token'),
        cell: ({ row }) =>
          row.original.token_id > 0 ? (
            <OrderTokenCell
              tokenId={row.original.token_id}
              masked={row.original.token_key_masked}
              tokenName={row.original.token_name}
            />
          ) : (
            <Button
              variant='link'
              nativeButton={false}
              render={<Link to='/wallet' search={{ tab: 'orders' }} />}
            >
              {t('My Orders')}
            </Button>
          ),
      },
    ],
    [t, locale]
  )
  const { table } = useDataTable({
    data: query.data?.items ?? [],
    columns,
    manualPagination: true,
    totalCount: query.data?.total ?? 0,
    pagination,
    onPaginationChange: setPagination,
    getRowId: (row) => `${row.source}:${row.source_id}`,
  })
  return (
    <SectionPageLayout fixedContent>
      <SectionPageLayout.Title>
        {t('Purchased entitlements')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {query.isError ? (
          <ErrorState
            description={t('Failed to load data')}
            onRetry={() => void query.refetch()}
          />
        ) : (
          <DataTablePage
            table={table}
            columns={columns}
            isLoading={query.isPending}
            emptyTitle={t('No purchased entitlements yet')}
            toolbarProps={null}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
