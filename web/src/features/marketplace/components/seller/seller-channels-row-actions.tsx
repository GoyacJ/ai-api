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
import { Link } from '@tanstack/react-router'
import {
  Activity,
  ArrowUpRight,
  Check,
  Circle,
  LoaderCircle,
  Pencil,
  RotateCcw,
  Trash2,
  X,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { handleServerError } from '@/lib/handle-server-error'

import { testSellerChannel } from '../../api'
import type { SellerChannel } from '../../types'
import { useSellerChannels } from './seller-channels-provider'

export function SellerChannelsRowActions(props: {
  row: { original: SellerChannel }
}) {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useSellerChannels()
  const channel = props.row.original

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      <SellerChannelTestDialog channel={channel} />
      {channel.listing_id > 0 && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                render={<Link to='/wallet' search={{ tab: 'listings' }} />}
                aria-label={t('Manage listing')}
              />
            }
          >
            <ArrowUpRight />
          </TooltipTrigger>
          <TooltipContent>{t('Manage listing')}</TooltipContent>
        </Tooltip>
      )}
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              onClick={() => {
                setCurrentRow(channel)
                setOpen('update')
              }}
              aria-label={t('Edit')}
            />
          }
        >
          <Pencil />
        </TooltipTrigger>
        <TooltipContent>{t('Edit')}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              className='text-destructive hover:text-destructive'
              onClick={() => {
                setCurrentRow(channel)
                setOpen('delete')
              }}
              aria-label={t('Delete')}
            />
          }
        >
          <Trash2 />
        </TooltipTrigger>
        <TooltipContent>{t('Delete')}</TooltipContent>
      </Tooltip>
    </div>
  )
}

/** Test entry point with independently retryable model probes. */
function SellerChannelTestDialog(props: { channel: SellerChannel }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [isTesting, setIsTesting] = useState(false)
  const [results, setResults] = useState<
    Record<
      string,
      { status: 'pending' | 'testing' | 'success' | 'failed'; message?: string }
    >
  >({})
  const models = useMemo(
    () =>
      [
        ...new Set(
          props.channel.models.split(',').map((model) => model.trim())
        ),
      ].filter(Boolean),
    [props.channel.models]
  )
  const completedCount = Object.values(results).filter(
    (result) => result.status === 'success' || result.status === 'failed'
  ).length
  const hasResults = completedCount > 0
  const progress = models.length ? (completedCount / models.length) * 100 : 0

  const testModel = async (model: string) => {
    setResults((previous) => ({
      ...previous,
      [model]: { status: 'testing' },
    }))
    try {
      const response = await testSellerChannel(props.channel.id, model)
      if (!response.success || !response.data) {
        handleServerError(response, t('Channel test failed'))
        setResults((previous) => ({
          ...previous,
          [model]: { status: 'failed', message: t('Channel test failed') },
        }))
        return false
      }

      const message = response.data.results[model] ?? ''
      const passed = response.data.success_all && message === 'ok'
      setResults((previous) => ({
        ...previous,
        [model]: {
          status: passed ? 'success' : 'failed',
          message: passed ? undefined : message || t('Channel test failed'),
        },
      }))
      return passed
    } catch (error) {
      handleServerError(error, t('Channel test failed'))
      setResults((previous) => ({
        ...previous,
        [model]: { status: 'failed', message: t('Channel test failed') },
      }))
      return false
    }
  }

  const testModels = async (modelsToTest: string[]) => {
    setIsTesting(true)
    try {
      for (const model of modelsToTest) await testModel(model)
    } finally {
      setIsTesting(false)
    }
  }

  const handleTest = async () => {
    setResults(
      Object.fromEntries(models.map((model) => [model, { status: 'pending' }]))
    )
    await testModels(models)
  }

  const handleRetryFailed = async () => {
    const failedModels = Object.entries(results)
      .filter(([, result]) => result.status === 'failed')
      .map(([model]) => model)
    await testModels(failedModels)
  }

  const handleTestOne = async (model: string) => {
    setIsTesting(true)
    try {
      await testModel(model)
    } finally {
      setIsTesting(false)
    }
  }

  return (
    <>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              onClick={() => setOpen(true)}
              aria-label={t('Test')}
            />
          }
        >
          <Activity />
        </TooltipTrigger>
        <TooltipContent>{t('Test')}</TooltipContent>
      </Tooltip>

      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={t('Test channel')}
        description={t(
          'Every model on the channel is probed; publishing requires all of them to pass.'
        )}
        footer={
          <>
            {hasResults &&
              Object.values(results).some(
                (result) => result.status === 'failed'
              ) && (
                <Button
                  variant='outline'
                  onClick={handleRetryFailed}
                  disabled={isTesting}
                >
                  <RotateCcw data-icon='inline-start' />
                  {t('Retry failed models')}
                </Button>
              )}
            <Button variant='outline' onClick={() => setOpen(false)}>
              {t('Close')}
            </Button>
            <Button
              onClick={handleTest}
              disabled={isTesting || models.length === 0}
            >
              {isTesting ? <LoaderCircle className='animate-spin' /> : null}
              {t('Run test')}
            </Button>
          </>
        }
      >
        <div className='space-y-4'>
          <p className='text-sm font-medium'>
            {t('Channel name')}:{' '}
            <span className='font-normal'>{props.channel.name}</span>
          </p>
          {models.length === 0 ? (
            <p className='text-muted-foreground text-sm'>
              {t('No models configured for this channel.')}
            </p>
          ) : (
            <>
              {(hasResults || isTesting) && (
                <div className='space-y-2'>
                  <div className='flex items-center justify-between gap-2 text-sm'>
                    <span>{t('Channel test progress')}</span>
                    <span
                      aria-live='polite'
                      className='text-muted-foreground tabular-nums'
                    >
                      {t('Testing {{completed}} of {{total}} models', {
                        completed: completedCount,
                        total: models.length,
                      })}
                    </span>
                  </div>
                  <Progress
                    value={progress}
                    aria-label={t('Channel test progress')}
                  />
                </div>
              )}
              <ul className='space-y-2'>
                {models.map((model) => {
                  const result = results[model] ?? {
                    status: 'pending' as const,
                  }
                  let statusLabel = t('Not tested')
                  let StatusIcon = Circle
                  let statusColor = 'text-muted-foreground'
                  let badgeVariant: 'destructive' | 'secondary' | 'outline' =
                    'outline'
                  if (result.status === 'testing') {
                    statusLabel = t('Pending')
                    StatusIcon = LoaderCircle
                  } else if (result.status === 'success') {
                    statusLabel = t('Success')
                    StatusIcon = Check
                    statusColor = 'text-success'
                    badgeVariant = 'secondary'
                  } else if (result.status === 'failed') {
                    statusLabel = t('Failed')
                    StatusIcon = X
                    statusColor = 'text-destructive'
                    badgeVariant = 'destructive'
                  }

                  return (
                    <li
                      key={model}
                      className='flex min-w-0 items-center justify-between gap-3 rounded-md border px-3 py-2'
                    >
                      <div className='min-w-0 space-y-1'>
                        <div className='flex min-w-0 items-center gap-2'>
                          <StatusIcon
                            aria-hidden='true'
                            className={`size-4 shrink-0 ${statusColor} ${
                              result.status === 'testing' ? 'animate-spin' : ''
                            }`}
                          />
                          <span className='truncate font-mono text-xs'>
                            {model}
                          </span>
                          <Badge variant={badgeVariant}>{statusLabel}</Badge>
                        </div>
                        {result.message && result.status === 'failed' && (
                          <p className='text-destructive pl-6 text-xs break-all'>
                            {result.message}
                          </p>
                        )}
                      </div>
                      <Button
                        size='sm'
                        variant='ghost'
                        onClick={() => void handleTestOne(model)}
                        disabled={isTesting}
                        aria-label={`${result.status === 'failed' ? t('Retry') : t('Test model')} ${model}`}
                      >
                        {result.status === 'failed' ? (
                          <RotateCcw />
                        ) : (
                          <Activity />
                        )}
                        {result.status === 'failed'
                          ? t('Retry')
                          : t('Test model')}
                      </Button>
                    </li>
                  )
                })}
              </ul>
            </>
          )}
        </div>
      </Dialog>
    </>
  )
}
