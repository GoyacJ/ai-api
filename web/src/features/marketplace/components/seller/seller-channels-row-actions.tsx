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
import { Activity, Pencil, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/dialog'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { handleServerError } from '@/lib/handle-server-error'

import { testSellerChannel } from '../../api'
import type { SellerChannel } from '../../types'
import { useSellerChannels } from './seller-channels-provider'

export function SellerChannelsRowActions(props: { row: { original: SellerChannel } }) {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useSellerChannels()
  const channel = props.row.original

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      <SellerChannelTestDialog channel={channel} />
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

/**
 * Test entry point.
 *
 * The endpoint probes every model on the channel and returns a per-model
 * message, so the result is shown as a list instead of a toast.
 */
function SellerChannelTestDialog(props: { channel: SellerChannel }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [isTesting, setIsTesting] = useState(false)
  const [results, setResults] = useState<Record<string, string> | null>(null)
  const [allOk, setAllOk] = useState(false)

  const handleTest = async () => {
    setIsTesting(true)
    setResults(null)
    try {
      const res = await testSellerChannel(props.channel.id)
      if (res.success && res.data) {
        setResults(res.data.results)
        setAllOk(res.data.success_all)
        if (res.data.success_all) {
          toast.success(t('All models passed the connectivity test'))
        } else {
          toast.error(t('Some models failed the connectivity test'))
        }
      } else {
        handleServerError(res, t('Channel test failed'))
      }
    } catch (error) {
      handleServerError(error, t('Channel test failed'))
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
            <Button variant='outline' onClick={() => setOpen(false)}>
              {t('Close')}
            </Button>
            <Button onClick={handleTest} disabled={isTesting}>
              {t('Run test')}
            </Button>
          </>
        }
      >
        {results ? (
          <ul className='space-y-1 text-sm'>
            {Object.entries(results).map(([model, message]) => (
              <li key={model} className='flex items-start justify-between gap-3'>
                <span className='min-w-0 truncate font-mono text-xs'>
                  {model}
                </span>
                <span
                  className={
                    allOk
                      ? 'text-success shrink-0 text-xs'
                      : 'text-destructive shrink-0 text-xs'
                  }
                >
                  {message}
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t('Run the test to see the result for each model.')}
          </p>
        )}
      </Dialog>
    </>
  )
}
