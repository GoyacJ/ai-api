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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { Table } from '@tanstack/react-table'
import { Activity, LoaderCircle, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableBulkActions } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'

import { deleteSellerChannel, testSellerChannel } from '../../api'
import { marketplaceQueryKeys } from '../../query-keys'
import type { MarketplaceApiResponse, SellerChannel } from '../../types'

type ChannelTestSummary = {
  channel: SellerChannel
  passed: boolean
}

type ChannelDeleteSummary = {
  deletedCount: number
  firstError: unknown | null
}

export function SellerChannelsBulkActions(props: {
  table: Table<SellerChannel>
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const selectedChannels = props.table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  const deletableChannels = selectedChannels.filter(
    (channel) => channel.listing_id <= 0
  )
  const [testDialogOpen, setTestDialogOpen] = useState(false)
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false)
  const [testProgress, setTestProgress] = useState(0)
  const [testResults, setTestResults] = useState<ChannelTestSummary[]>([])

  const testMutation = useMutation({
    mutationFn: async (channels: SellerChannel[]) => {
      const results: ChannelTestSummary[] = []
      setTestProgress(0)
      for (const channel of channels) {
        try {
          const response = await testSellerChannel(channel.id)
          results.push({
            channel,
            passed: response.success && response.data?.success_all === true,
          })
        } catch {
          results.push({ channel, passed: false })
        }
        setTestProgress(results.length)
      }
      return results
    },
    onSuccess: (results) => {
      setTestResults(results)
      const passed = results.filter((result) => result.passed).length
      if (passed === results.length) {
        toast.success(
          t('{{passed}} passed, {{failed}} failed', {
            passed,
            failed: results.length - passed,
          })
        )
      } else {
        toast.error(
          t('{{passed}} passed, {{failed}} failed', {
            passed,
            failed: results.length - passed,
          })
        )
      }
    },
  })

  const deleteMutation = useMutation({
    mutationFn: async (channels: SellerChannel[]) => {
      let deletedCount = 0
      let firstError: unknown | null = null
      for (const channel of channels) {
        // The endpoint independently refuses to delete a channel with a listing;
        // re-check here too in case listing state changed after selection.
        if (channel.listing_id > 0) continue
        try {
          const response: MarketplaceApiResponse<{ id: number }> =
            await deleteSellerChannel(channel.id)
          if (response.success) {
            deletedCount += 1
          } else {
            firstError ??= response
          }
        } catch (error) {
          firstError ??= error
        }
      }
      return { deletedCount, firstError } satisfies ChannelDeleteSummary
    },
    onSuccess: (result) => {
      props.table.resetRowSelection()
      void queryClient.invalidateQueries({
        queryKey: marketplaceQueryKeys.sellerChannels(),
      })
      setDeleteDialogOpen(false)
      if (result.deletedCount > 0) {
        toast.success(
          t('{{count}} channels deleted', { count: result.deletedCount })
        )
      }
      if (result.firstError) {
        handleServerError(
          result.firstError,
          t('Some channels could not be deleted')
        )
      }
    },
  })

  const passedCount = testResults.filter((result) => result.passed).length
  const testProgressTotal = testMutation.variables?.length ?? selectedChannels.length

  return (
    <>
      <DataTableBulkActions table={props.table} entityName={t('Channel')}>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => setTestDialogOpen(true)}
          disabled={testMutation.isPending}
        >
          {testMutation.isPending ? (
            <LoaderCircle className='animate-spin' />
          ) : (
            <Activity />
          )}
          {t('Test selected channels')}
        </Button>
        <Button
          type='button'
          variant='destructive'
          size='sm'
          onClick={() => setDeleteDialogOpen(true)}
          disabled={deletableChannels.length === 0 || deleteMutation.isPending}
        >
          {deleteMutation.isPending ? (
            <LoaderCircle className='animate-spin' />
          ) : (
            <Trash2 />
          )}
          {t('Delete selected channels')}
        </Button>
      </DataTableBulkActions>

      <Dialog
        open={testDialogOpen}
        onOpenChange={(open) => {
          if (!testMutation.isPending) setTestDialogOpen(open)
        }}
        title={t('Test selected channels')}
        description={t(
          'Run the connectivity test for every selected channel. Tests run one at a time.'
        )}
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={testMutation.isPending}
              onClick={() => setTestDialogOpen(false)}
            >
              {t('Close')}
            </Button>
            <Button
              type='button'
              onClick={() => {
                setTestResults([])
                setTestProgress(0)
                testMutation.mutate(selectedChannels)
              }}
              disabled={selectedChannels.length === 0 || testMutation.isPending}
            >
              {testMutation.isPending && (
                <LoaderCircle className='animate-spin' />
              )}
              {t('Run tests')}
            </Button>
          </>
        }
      >
        {testMutation.isPending && (
          <p className='text-muted-foreground text-sm' aria-live='polite'>
            {t('Testing {{completed}} of {{total}} channels', {
              completed: testProgress,
              total: testProgressTotal,
            })}
          </p>
        )}
        {testResults.length > 0 ? (
          <ul className='space-y-1 text-sm' aria-label={t('Test results')}>
            {testResults.map((result) => (
              <li
                key={result.channel.id}
                className='flex items-start justify-between gap-3'
              >
                <span className='min-w-0 truncate'>{result.channel.name}</span>
                <span
                  className={
                    result.passed
                      ? 'text-success shrink-0'
                      : 'text-destructive shrink-0'
                  }
                >
                  {result.passed ? t('Passed') : t('Failed')}
                </span>
              </li>
            ))}
            <li className='text-muted-foreground border-t pt-2'>
              {t('{{passed}} passed, {{failed}} failed', {
                passed: passedCount,
                failed: testResults.length - passedCount,
              })}
            </li>
          </ul>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t(
              'Run the connectivity test for every selected channel. Tests run one at a time.'
            )}
          </p>
        )}
      </Dialog>

      <ConfirmDialog
        open={deleteDialogOpen}
        onOpenChange={(open) => {
          if (!deleteMutation.isPending) setDeleteDialogOpen(open)
        }}
        title={t('Delete selected channels?')}
        desc={t(
          'Only selected channels without a listing can be deleted. This action cannot be undone.'
        )}
        confirmText={t('Delete selected channels')}
        destructive
        isLoading={deleteMutation.isPending}
        disabled={deletableChannels.length === 0}
        handleConfirm={() => deleteMutation.mutate(deletableChannels)}
      >
        <ul className='text-muted-foreground max-h-32 space-y-1 overflow-y-auto text-sm'>
          {deletableChannels.map((channel) => (
            <li key={channel.id} className='truncate'>
              {channel.name}
            </li>
          ))}
        </ul>
      </ConfirmDialog>
    </>
  )
}
