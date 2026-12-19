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
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  approveAdminListing,
  banAdminListing,
  refundAdminOrder,
  resolveAdminDispute,
} from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import {
  formatOrderQuantity,
  orderUsage,
  quantityUnitLabel,
} from '../../lib/format'
import { marketplaceQueryKeys } from '../../query-keys'
import { PackageModeBadge } from '../package-summary'
import { useAdminMarketplace } from './admin-marketplace-provider'

/**
 * Ban and force-refund confirmations.
 *
 * Banning a listing also refunds every open order on it, so the dialog states
 * that consequence explicitly.
 */
export function AdminMarketplaceDialogs() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const {
    open,
    setOpen,
    currentListing,
    currentOrder,
    currentDispute,
    triggerRefresh,
  } = useAdminMarketplace()
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [refundRate, setRefundRate] = useState('1')
  const [resolution, setResolution] = useState('')

  const invalidateListings = async () => {
    await queryClient.invalidateQueries({
      queryKey: marketplaceQueryKeys.adminListings(),
    })
  }

  const invalidateOrders = async () => {
    await queryClient.invalidateQueries({
      queryKey: marketplaceQueryKeys.adminOrders(),
    })
  }

  const handleApprove = async () => {
    if (!currentListing) return
    setIsSubmitting(true)
    try {
      const res = await approveAdminListing(currentListing.id)
      if (res.success) {
        toast.success(t('Listing approved'))
        setOpen(null)
        triggerRefresh()
        await invalidateListings()
      } else {
        handleServerError(res, t('Failed to approve listing'))
      }
    } catch (error) {
      handleServerError(error, t('Failed to approve listing'))
    } finally {
      setIsSubmitting(false)
    }
  }

  const handleBan = async () => {
    if (!currentListing) return
    setIsSubmitting(true)
    try {
      const res = await banAdminListing(currentListing.id)
      if (res.success) {
        toast.success(t(SUCCESS_MESSAGES.LISTING_BANNED))
        setOpen(null)
        triggerRefresh()
        await invalidateListings()
        await invalidateOrders()
      } else {
        handleServerError(res, t(ERROR_MESSAGES.LISTING_BAN_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.LISTING_BAN_FAILED))
    } finally {
      setIsSubmitting(false)
    }
  }

  const handleResolve = async (reject: boolean) => {
    if (!currentDispute) return
    setIsSubmitting(true)
    try {
      const res = await resolveAdminDispute(currentDispute.id, {
        reject,
        refund_rate: reject
          ? 0
          : Math.min(1, Math.max(0, Number(refundRate) || 0)),
        resolution: resolution.trim(),
      })
      if (res.success) {
        toast.success(t('Complaint resolved'))
        setOpen(null)
        setResolution('')
        setRefundRate('1')
        triggerRefresh()
        await queryClient.invalidateQueries({
          queryKey: marketplaceQueryKeys.adminDisputes(),
        })
        await invalidateOrders()
        await invalidateListings()
      } else {
        handleServerError(res, t('Failed to resolve complaint'))
      }
    } catch (error) {
      handleServerError(error, t('Failed to resolve complaint'))
    } finally {
      setIsSubmitting(false)
    }
  }

  const handleRefund = async () => {
    if (!currentOrder) return
    setIsSubmitting(true)
    try {
      const res = await refundAdminOrder(currentOrder.id)
      if (res.success) {
        toast.success(
          t('{{amount}} refunded', {
            amount: formatQuota(res.data?.refund_quota ?? 0),
          })
        )
        if ((res.data?.seller_debt ?? 0) > 0) {
          toast.warning(
            t(
              'The seller balance is now negative; the platform must settle the difference.'
            )
          )
        }
        setOpen(null)
        triggerRefresh()
        await invalidateOrders()
        await invalidateListings()
      } else {
        handleServerError(res, t(ERROR_MESSAGES.REFUND_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.REFUND_FAILED))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <>
      <ConfirmDialog
        open={open === 'approve-listing'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Approve this listing?')}
        desc={t('The reviewed listing will be activated for buyers.')}
        confirmText={t('Approve')}
        isLoading={isSubmitting}
        handleConfirm={() => void handleApprove()}
      >
        {currentListing && (
          <p className='text-muted-foreground text-sm'>
            {currentListing.title}
          </p>
        )}
      </ConfirmDialog>

      <ConfirmDialog
        open={open === 'ban-listing'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Ban this listing?')}
        desc={t(
          'The listing is blocked and every open order on it is refunded immediately. This cannot be undone from the console.'
        )}
        confirmText={t('Ban')}
        destructive
        isLoading={isSubmitting}
        handleConfirm={handleBan}
      >
        {currentListing && (
          <p className='text-muted-foreground text-sm'>
            {currentListing.title}
          </p>
        )}
      </ConfirmDialog>

      <ConfirmDialog
        open={open === 'resolve-dispute'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Resolve complaint')}
        desc={t('Choose a refund rate and record the resolution.')}
        confirmText={t('Resolve')}
        isLoading={isSubmitting}
        disabled={resolution.trim() === ''}
        handleConfirm={() => void handleResolve(false)}
      >
        <div className='space-y-3'>
          <div className='space-y-1'>
            <Label htmlFor='marketplace-refund-rate'>{t('Refund rate')}</Label>
            <Input
              id='marketplace-refund-rate'
              type='number'
              min={0}
              max={1}
              step={0.01}
              value={refundRate}
              onChange={(event) => setRefundRate(event.target.value)}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='marketplace-resolution'>{t('Resolution')}</Label>
            <Input
              id='marketplace-resolution'
              value={resolution}
              onChange={(event) => setResolution(event.target.value)}
            />
          </div>
          <Button
            variant='outline'
            disabled={isSubmitting || resolution.trim() === ''}
            onClick={() => void handleResolve(true)}
          >
            {t('Reject complaint')}
          </Button>
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={open === 'refund-order'}
        onOpenChange={(next) => !next && setOpen(null)}
        title={t('Force refund this order?')}
        desc={t(
          'The unused quota is returned to the buyer and the seller ledger is reversed, even while the listing is still serving.'
        )}
        confirmText={t('Refund')}
        destructive
        isLoading={isSubmitting}
        handleConfirm={handleRefund}
      >
        {currentOrder && (
          <dl className='space-y-1 text-sm'>
            <div className='flex items-center justify-between gap-3'>
              <dt className='text-muted-foreground'>{t('Package type')}</dt>
              <dd>
                <PackageModeBadge mode={currentOrder.mode} />
              </dd>
            </div>
            <div className='flex items-center justify-between gap-3'>
              <dt className='text-muted-foreground'>{t('Order ID')}</dt>
              <dd className='tabular-nums'>{currentOrder.id}</dd>
            </div>
            <div className='flex items-center justify-between gap-3'>
              <dt className='text-muted-foreground'>
                {t('Remaining {{unit}}', {
                  unit: t(quantityUnitLabel(orderUsage(currentOrder).unit)),
                })}
              </dt>
              <dd className='tabular-nums'>
                {formatOrderQuantity(
                  orderUsage(currentOrder).remain,
                  orderUsage(currentOrder).unit,
                  t,
                  locale
                )}
              </dd>
            </div>
          </dl>
        )}
      </ConfirmDialog>
    </>
  )
}
