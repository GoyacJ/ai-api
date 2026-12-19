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
import { ArrowUpRight } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'

import { deleteSellerChannel } from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import { useSellerChannels } from './seller-channels-provider'

export function SellerChannelDeleteDialog() {
  const { t } = useTranslation()
  const { open, setOpen, currentRow, triggerRefresh } = useSellerChannels()
  const [isDeleting, setIsDeleting] = useState(false)

  const handleDelete = async () => {
    if (!currentRow) return
    setIsDeleting(true)
    try {
      const res = await deleteSellerChannel(currentRow.id)
      if (res.success) {
        toast.success(t(SUCCESS_MESSAGES.CHANNEL_DELETED))
        setOpen(null)
        triggerRefresh()
      } else {
        // The API refuses while a listing still references the channel.
        handleServerError(res, t(ERROR_MESSAGES.CHANNEL_DELETE_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.CHANNEL_DELETE_FAILED))
    } finally {
      setIsDeleting(false)
    }
  }

  return (
    <ConfirmDialog
      open={open === 'delete'}
      onOpenChange={(next) => !next && setOpen(null)}
      title={t('Delete this channel?')}
      desc={t(
        'The channel and its stored key are removed. A channel that still has a listing cannot be deleted.'
      )}
      confirmText={t('Delete')}
      destructive
      isLoading={isDeleting}
      handleConfirm={handleDelete}
    >
      {currentRow && (
        <div className='space-y-2'>
          <p className='text-muted-foreground text-sm'>{currentRow.name}</p>
          {currentRow.listing_id > 0 && (
            <div className='space-y-2'>
              <p className='text-sm'>
                {t('Remove the listing before deleting this channel.')}
              </p>
              <Button
                variant='outline'
                size='sm'
                render={<Link to='/wallet' search={{ tab: 'listings' }} />}
              >
                {t('Manage listing')}
                <ArrowUpRight data-icon='inline-end' />
              </Button>
            </div>
          )}
        </div>
      )}
    </ConfirmDialog>
  )
}
