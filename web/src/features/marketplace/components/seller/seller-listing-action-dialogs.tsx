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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import {
  deleteSellerListing,
  pauseSellerListing,
  publishSellerListing,
} from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import { useSellerListings } from './seller-listings-provider'

type ListingAction = 'publish' | 'pause' | 'delete'

const SUCCESS_BY_ACTION: Record<ListingAction, string> = {
  publish: SUCCESS_MESSAGES.LISTING_PUBLISHED,
  pause: SUCCESS_MESSAGES.LISTING_PAUSED,
  delete: SUCCESS_MESSAGES.LISTING_DELETED,
}

const ERROR_BY_ACTION: Record<ListingAction, string> = {
  publish: ERROR_MESSAGES.LISTING_PUBLISH_FAILED,
  pause: ERROR_MESSAGES.LISTING_PAUSE_FAILED,
  delete: ERROR_MESSAGES.LISTING_DELETE_FAILED,
}

async function runListingAction(
  action: ListingAction,
  id: number
): Promise<void> {
  if (action === 'publish') {
    const res = await publishSellerListing(id)
    if (!res.success) throw createServerError(res)
    return
  }
  if (action === 'pause') {
    const res = await pauseSellerListing(id)
    if (!res.success) throw createServerError(res)
    return
  }
  const res = await deleteSellerListing(id)
  if (!res.success) throw createServerError(res)
}

/**
 * Publish, pause and delete confirmations for one listing.
 *
 * Publishing probes every listed model before it is accepted, so the dialog
 * explains that publishing can take a while and may fail when a model does not
 * answer.
 */
export function SellerListingActionDialogs() {
  const { t } = useTranslation()
  const { open, setOpen, currentRow, triggerRefresh } = useSellerListings()
  const [isSubmitting, setIsSubmitting] = useState(false)

  const run = async (action: ListingAction): Promise<void> => {
    if (!currentRow) return
    setIsSubmitting(true)
    try {
      await runListingAction(action, currentRow.id)
      toast.success(t(SUCCESS_BY_ACTION[action]))
      setOpen(null)
      triggerRefresh()
    } catch (error) {
      handleServerError(error, t(ERROR_BY_ACTION[action]))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <>
      <ConfirmDialog
        open={open === 'publish'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Publish this listing?')}
        desc={t(
          'Every model is tested before the listing goes live; publishing fails if a model does not answer.'
        )}
        confirmText={t('Publish')}
        isLoading={isSubmitting}
        handleConfirm={() => void run('publish')}
      />
      <ConfirmDialog
        open={open === 'pause'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Pause this listing?')}
        desc={t(
          'Pausing stops new purchases. Buyers of active orders can request a refund while the listing stays paused.'
        )}
        confirmText={t('Pause')}
        destructive
        isLoading={isSubmitting}
        handleConfirm={() => void run('pause')}
      />
      <ConfirmDialog
        open={open === 'delete'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Delete this listing?')}
        desc={t(
          'The listing is removed permanently. A listing with unfinished orders cannot be deleted.'
        )}
        confirmText={t('Delete')}
        destructive
        isLoading={isSubmitting}
        handleConfirm={() => void run('delete')}
      />
    </>
  )
}
