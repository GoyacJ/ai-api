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
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import { refundBuyerOrder } from '../../api'
import { ERROR_MESSAGES } from '../../constants'
import {
  formatOrderQuantity,
  orderUsage,
  quantityUnitLabel,
} from '../../lib/format'
import { marketplaceQueryKeys } from '../../query-keys'
import { useMarketplaceOrders } from './buyer-orders-provider'

export function BuyerOrderRefundDialog() {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const { open, setOpen, currentRow, triggerRefresh } = useMarketplaceOrders()
  const [isRefunding, setIsRefunding] = useState(false)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const usage = currentRow ? orderUsage(currentRow) : null

  const handleRefund = async () => {
    if (!currentRow) return
    setIsRefunding(true)
    try {
      const res = await refundBuyerOrder(currentRow.id)
      if (res.success) {
        const refunded = res.data?.refund_quota ?? 0
        toast.success(
          t('{{amount}} refunded', { amount: formatQuota(refunded) })
        )
        setOpen(null)
        triggerRefresh()
        await queryClient.invalidateQueries({
          queryKey: marketplaceQueryKeys.buyerOrders(),
        })
        await queryClient.invalidateQueries({
          queryKey: marketplaceQueryKeys.buyerOrder(currentRow.id),
        })
        // The refund also changes wallet quota and the linked token row.
        await queryClient.invalidateQueries({ queryKey: ['keys'] })
      } else {
        handleServerError(res, t(ERROR_MESSAGES.REFUND_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.REFUND_FAILED))
    } finally {
      setIsRefunding(false)
    }
  }

  return (
    <ConfirmDialog
      open={open === 'refund'}
      onOpenChange={(next) => !next && setOpen(null)}
      title={t('Refund this order?')}
      desc={t(
        'The unused quota is returned to your wallet balance. The marketplace token is disabled and the seller earnings are reversed.'
      )}
      confirmText={t('Refund')}
      handleConfirm={handleRefund}
      isLoading={isRefunding}
    >
      {currentRow && (
        <dl className='space-y-1 text-sm'>
          <div className='flex items-center justify-between gap-3'>
            <dt className='text-muted-foreground'>{t('Order ID')}</dt>
            <dd className='tabular-nums'>{currentRow.id}</dd>
          </div>
          <div className='flex items-center justify-between gap-3'>
            <dt className='text-muted-foreground'>
              {usage
                ? t('Remaining {{unit}}', {
                    unit: t(quantityUnitLabel(usage.unit)),
                  })
                : t('Remaining')}
            </dt>
            <dd className='tabular-nums'>
              {usage
                ? formatOrderQuantity(usage.remain, usage.unit, t, locale)
                : '-'}
            </dd>
          </div>
        </dl>
      )}
    </ConfirmDialog>
  )
}
