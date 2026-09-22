/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
*/
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { disputeBuyerOrder } from '../../api'
import { marketplaceQueryKeys } from '../../query-keys'
import { useMarketplaceOrders } from './buyer-orders-provider'

export function BuyerOrderDisputeDialog() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { open, setOpen, currentRow, triggerRefresh } = useMarketplaceOrders()
  const [reason, setReason] = useState('')
  const [isSubmitting, setIsSubmitting] = useState(false)

  const close = () => {
    setReason('')
    setOpen(null)
  }

  const handleSubmit = async () => {
    if (!currentRow || reason.trim() === '') return
    setIsSubmitting(true)
    try {
      const res = await disputeBuyerOrder(currentRow.id, reason.trim())
      if (!res.success) {
        handleServerError(res, t('Failed to submit complaint'))
        return
      }
      toast.success(t('Complaint submitted'))
      close()
      triggerRefresh()
      await queryClient.invalidateQueries({ queryKey: marketplaceQueryKeys.buyerOrders() })
    } catch (error) {
      handleServerError(error, t('Failed to submit complaint'))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <Dialog
      open={open === 'dispute'}
      onOpenChange={(next) => !next && close()}
      title={t('Submit complaint')}
      description={t('Explain the problem with this marketplace order.')}
      footer={
        <>
          <Button variant='outline' onClick={close} disabled={isSubmitting}>
            {t('Cancel')}
          </Button>
          <Button
            onClick={() => void handleSubmit()}
            disabled={isSubmitting || reason.trim() === ''}
          >
            {t('Submit complaint')}
          </Button>
        </>
      }
    >
      <div className='space-y-2'>
        <Label htmlFor='marketplace-dispute-reason'>{t('Complaint reason')}</Label>
        <Textarea
          id='marketplace-dispute-reason'
          value={reason}
          maxLength={512}
          onChange={(event) => setReason(event.target.value)}
          placeholder={t('Describe what happened')}
        />
      </div>
    </Dialog>
  )
}
