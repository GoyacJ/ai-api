import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTablePage, useDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  changePackagePublication,
  getOwnedPackageChannels,
  getPackagePlans,
  packageQueryKeys,
} from '../api'
import { useModelIcons } from '../hooks/use-model-icons'
import type { PackagePlan } from '../types'
import { PlanEditor } from './plan-editor'
import { PlanSummary } from './plan-summary'

export function PackagePlanManagement() {
  const { t } = useTranslation()
  return (
    <SectionPageLayout fixedContent>
      <SectionPageLayout.Title>{t('Personal plans')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <OwnedPlanManagement />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

export function OwnedPlanManagement() {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return <OwnedPlans key={userId} userId={userId} />
}

function OwnedPlans(props: { userId: number | undefined }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const modelIcons = useModelIcons()
  const [editing, setEditing] = useState<PackagePlan | 'new' | null>(null)
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 10 })
  const [action, setAction] = useState<{
    plan: PackagePlan
    type:
      | 'publish'
      | 'unpublish'
      | 'archive'
      | 'stop'
      | 'resume'
      | 'submit_review'
  } | null>(null)
  const plans = useQuery({
    queryKey: [...packageQueryKeys.owned(props.userId), pagination],
    queryFn: () =>
      getPackagePlans(
        { p: pagination.pageIndex + 1, size: pagination.pageSize },
        true
      ),
    enabled: !!props.userId,
  })
  const channels = useQuery({
    queryKey: packageQueryKeys.channels(props.userId),
    queryFn: getOwnedPackageChannels,
    enabled: !!props.userId,
  })
  const mutation = useMutation({
    mutationFn: (value: NonNullable<typeof action>) =>
      changePackagePublication(value.plan.id, value.type, value.plan.version),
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
          <div className='max-w-md space-y-2'>
            <p className='font-medium break-words'>{row.original.title}</p>
            <PlanSummary plan={row.original} />
          </div>
        ),
      },
      {
        accessorKey: 'publication_status',
        header: t('Status'),
        cell: ({ row }) => (
          <div>
            <p>{t(row.original.publication_status)}</p>
            <p>{t(row.original.fulfillment_status)}</p>
            <p>{t(row.original.review_status)}</p>
            {row.original.review_status === 'pending' && (
              <p>{t('Review pending. Approval does not publish this plan.')}</p>
            )}
            {row.original.fulfillment_suspension_reason && (
              <p className='text-muted-foreground'>
                {t(row.original.fulfillment_suspension_reason)}
              </p>
            )}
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
              onClick={() => setEditing(row.original)}
              disabled={row.original.publication_status === 'archived'}
            >
              {t('Edit')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() =>
                setAction({
                  plan: row.original,
                  type:
                    row.original.publication_status === 'published'
                      ? 'unpublish'
                      : 'publish',
                })
              }
              disabled={
                row.original.publication_status === 'archived' ||
                row.original.review_status === 'pending'
              }
            >
              {row.original.publication_status === 'published'
                ? t('Unpublish')
                : t('Publish')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setAction({ plan: row.original, type: 'archive' })}
              disabled={row.original.publication_status === 'archived'}
            >
              {t('Archive')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={
                row.original.publication_status === 'archived' ||
                row.original.review_status === 'pending'
              }
              onClick={() =>
                setAction({ plan: row.original, type: 'submit_review' })
              }
            >
              {t('Submit for review')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={
                row.original.fulfillment_status !== 'active' &&
                row.original.can_resume !== true &&
                row.original.fulfillment_suspension_reason !== 'seller'
              }
              onClick={() =>
                setAction({
                  plan: row.original,
                  type:
                    row.original.fulfillment_status === 'active'
                      ? 'stop'
                      : 'resume',
                })
              }
            >
              {row.original.fulfillment_status === 'active'
                ? t('Stop service')
                : t('Resume service')}
            </Button>
          </div>
        ),
      },
    ],
    [t]
  )
  const { table } = useDataTable({
    data: plans.data?.items ?? [],
    columns,
    manualPagination: true,
    totalCount: plans.data?.total ?? 0,
    pagination,
    onPaginationChange: setPagination,
  })
  if (plans.isError || channels.isError) {
    return (
      <ErrorState
        description={t('Failed to load data')}
        onRetry={() => {
          void plans.refetch()
          void channels.refetch()
        }}
      />
    )
  }
  return (
    <div className='flex h-full min-h-0 flex-col gap-4'>
      <div>
        <Button
          onClick={() => setEditing('new')}
          disabled={channels.isPending || (channels.data?.length ?? 0) === 0}
        >
          {t('Create Plan')}
        </Button>
        {channels.data?.length === 0 && (
          <p className='text-muted-foreground mt-2 text-sm'>
            {t('Create a personal channel before creating a plan.')}
          </p>
        )}
      </div>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={plans.isPending}
        emptyTitle={t('No subscription plans yet')}
        toolbarProps={null}
      />
      {editing && (
        <PlanEditor
          plan={editing === 'new' ? undefined : editing}
          channels={channels.data ?? []}
          modelIcons={modelIcons}
          onClose={() => setEditing(null)}
        />
      )}
      <ConfirmDialog
        open={action !== null}
        onOpenChange={(open) => {
          if (!open && !mutation.isPending) setAction(null)
        }}
        title={action?.plan.title ?? t('Personal plans')}
        desc={
          <div>
            {action?.type === 'stop' &&
              t(
                'Stopping service blocks existing entitlements and applies the refund rules. This is different from unpublishing.'
              )}
            {action?.type === 'submit_review' &&
              t(
                'Approval does not publish a plan. The owner must publish it separately.'
              )}
            {action?.type !== 'stop' &&
              action?.type !== 'submit_review' &&
              t(
                'Unpublishing or archiving stops new purchases, not existing entitlements.'
              )}
          </div>
        }
        destructive={action?.type === 'stop'}
        confirmText={t('Confirm')}
        handleConfirm={() => {
          if (action) mutation.mutate(action)
        }}
        isLoading={mutation.isPending}
      />
    </div>
  )
}
