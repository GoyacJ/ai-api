import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTablePage, useDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  getAdminPackagePlans,
  governPackagePlan,
  packageQueryKeys,
} from '../api'
import type { PackagePlan } from '../types'
import { PlanSummary } from './plan-summary'

export function PlanGovernance() {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return <GovernanceTable key={userId} userId={userId} />
}
function GovernanceTable(props: { userId: number | undefined }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [action, setAction] = useState<{
    plan: PackagePlan
    type: 'approve' | 'reject' | 'ban' | 'resume'
  } | null>(null)
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 10 })
  const query = useQuery({
    queryKey: ['package-marketplace', 'governance', props.userId, pagination],
    queryFn: () =>
      getAdminPackagePlans({
        p: pagination.pageIndex + 1,
        size: pagination.pageSize,
      }),
    enabled: !!props.userId,
  })
  const mutation = useMutation({
    mutationFn: (value: NonNullable<typeof action>) =>
      governPackagePlan(value.plan.id, value.type, value.plan.version),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: packageQueryKeys.all })
      setAction(null)
    },
    onError: (error) => handleServerError(error),
  })
  const columns = useMemo<ColumnDef<PackagePlan>[]>(
    () => [
      {
        accessorKey: 'title',
        header: t('Title'),
        cell: ({ row }) => (
          <div className='max-w-md space-y-3'>
            <p className='font-medium break-words'>{row.original.title}</p>
            <PlanSummary plan={row.original} />
          </div>
        ),
      },
      {
        accessorKey: 'review_status',
        header: t('Status'),
        cell: ({ row }) => (
          <div>
            <p>{t(row.original.review_status)}</p>
            <p>{t(row.original.publication_status)}</p>
            <p>{t(row.original.fulfillment_status)}</p>
          </div>
        ),
      },
      {
        id: 'actions',
        header: t('Actions'),
        cell: ({ row }) => (
          <div className='flex flex-wrap gap-2'>
            <Button
              size='sm'
              variant='outline'
              disabled={row.original.review_status !== 'pending'}
              onClick={() => setAction({ plan: row.original, type: 'approve' })}
            >
              {t('Approve')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={row.original.review_status !== 'pending'}
              onClick={() => setAction({ plan: row.original, type: 'reject' })}
            >
              {t('Reject')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={row.original.fulfillment_status === 'banned'}
              onClick={() => setAction({ plan: row.original, type: 'ban' })}
            >
              {t('Ban')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={row.original.fulfillment_status === 'active'}
              onClick={() => setAction({ plan: row.original, type: 'resume' })}
            >
              {t('Resume service')}
            </Button>
          </div>
        ),
      },
    ],
    [t]
  )
  const { table } = useDataTable({
    columns,
    data: query.data?.items ?? [],
    manualPagination: true,
    totalCount: query.data?.total ?? 0,
    pagination,
    onPaginationChange: setPagination,
  })
  if (query.isError) {
    return (
      <ErrorState
        description={t('Failed to load data')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return (
    <div className='flex h-full min-h-0 flex-col gap-4'>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={query.isPending}
        toolbarProps={null}
        emptyTitle={t('No subscription plans yet')}
      />
      <ConfirmDialog
        open={action !== null}
        title={action?.plan.title ?? t('Plan governance')}
        desc={
          <div>
            {action?.type === 'reject' && t('Reject')}
            {action?.type === 'ban' &&
              t(
                'Stopping service blocks existing entitlements and applies the refund rules. This is different from unpublishing.'
              )}
            {action?.type !== 'reject' &&
              action?.type !== 'ban' &&
              t(
                'Approval does not publish a plan. The owner must publish it separately.'
              )}
          </div>
        }
        destructive={action?.type === 'ban' || action?.type === 'reject'}
        onOpenChange={(open) => {
          if (!open && !mutation.isPending) setAction(null)
        }}
        confirmText={t('Confirm')}
        handleConfirm={() => {
          if (action) mutation.mutate(action)
        }}
        isLoading={mutation.isPending}
      />
    </div>
  )
}
