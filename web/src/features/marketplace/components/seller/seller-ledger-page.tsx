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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Wallet } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { formatQuota, parseQuotaFromDollars } from '@/lib/format'
import { getCurrencyLabel } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getSellerLedger,
  getSellerLedgerSummary,
  isMarketplaceDisabledError,
  withdrawSellerBalance,
} from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import { marketplaceQueryKeys } from '../../query-keys'
import { LedgerTypeBadge } from '../marketplace-status-badges'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'

const PAGE_SIZE = 20

/**
 * The withdrawal input is a display amount (currency or tokens) while the API
 * takes quota units, so it round-trips through the shared quota conversion.
 */
function parseAmountToQuota(amount: string): number {
  const parsed = Number.parseFloat(amount)
  if (!Number.isFinite(parsed) || parsed <= 0) return 0
  return parseQuotaFromDollars(parsed)
}

export function SellerLedgerPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [page, setPage] = useState(1)
  const [withdrawOpen, setWithdrawOpen] = useState(false)
  const [amount, setAmount] = useState('')
  const [isWithdrawing, setIsWithdrawing] = useState(false)

  const summaryQuery = useQuery({
    queryKey: marketplaceQueryKeys.ledgerSummary(),
    queryFn: async () =>
      requireServerSuccess(await getSellerLedgerSummary()),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const ledgerQuery = useQuery({
    queryKey: marketplaceQueryKeys.ledger({ page, size: PAGE_SIZE }),
    queryFn: async () =>
      requireServerSuccess(
        await getSellerLedger({ p: page, size: PAGE_SIZE })
      ),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const summary = summaryQuery.data?.data
  const entries = ledgerQuery.data?.data?.items ?? []
  const total = ledgerQuery.data?.data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))

  const disabled =
    (summaryQuery.isError && isMarketplaceDisabledError(summaryQuery.error)) ||
    (ledgerQuery.isError && isMarketplaceDisabledError(ledgerQuery.error))

  const handleWithdraw = async () => {
    const units = parseAmountToQuota(amount)
    if (units <= 0) {
      toast.error(t('Withdrawal amount must be greater than 0'))
      return
    }
    setIsWithdrawing(true)
    try {
      const res = await withdrawSellerBalance(units)
      if (res.success) {
        toast.success(t(SUCCESS_MESSAGES.WITHDRAW_SUCCEEDED))
        setWithdrawOpen(false)
        setAmount('')
        await queryClient.invalidateQueries({
          queryKey: marketplaceQueryKeys.ledgerSummary(),
        })
        await queryClient.invalidateQueries({
          queryKey: marketplaceQueryKeys.ledger(),
        })
        // The withdrawal credits the platform wallet as well.
        await queryClient.invalidateQueries({ queryKey: ['user-self'] })
      } else {
        handleServerError(res, t(ERROR_MESSAGES.WITHDRAW_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.WITHDRAW_FAILED))
    } finally {
      setIsWithdrawing(false)
    }
  }

  const withdrawable = summary?.withdrawable ?? 0
  const requestedQuota = parseAmountToQuota(amount)
  const withdrawDisabled =
    requestedQuota <= 0 || requestedQuota > withdrawable

  if (disabled) {
    return (
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Earnings')}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <MarketplaceUnavailableState />
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Earnings')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            size='sm'
            disabled={!summary || summary.withdrawable <= 0}
            onClick={() => setWithdrawOpen(true)}
          >
            <Wallet className='size-4' aria-hidden='true' />
            {t('Withdraw')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='space-y-4'>
            <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
              <SummaryCard
                label={t('Pending release')}
                value={summary ? formatQuota(summary.pending) : '-'}
                description={t('Held until the dispute window closes.')}
              />
              <SummaryCard
                label={t('Held')}
                value={summary ? formatQuota(summary.held) : '-'}
                description={t('Reserved for orders that are still open.')}
              />
              <SummaryCard
                label={t('Available')}
                value={summary ? formatQuota(summary.available) : '-'}
                description={t('Released earnings ready to withdraw.')}
              />
              <SummaryCard
                label={t('Withdrawable')}
                value={summary ? formatQuota(summary.withdrawable) : '-'}
                description={t('Refunds can push this below zero.')}
              />
            </div>

            <div className='overflow-hidden rounded-lg border'>
              <table className='w-full text-sm'>
                <caption className='sr-only'>{t('Ledger')}</caption>
                <thead className='bg-muted/40 text-muted-foreground text-xs'>
                  <tr>
                    <th scope='col' className='px-3 py-2 text-left font-medium'>
                      {t('Type')}
                    </th>
                    <th scope='col' className='px-3 py-2 text-right font-medium'>
                      {t('Amount')}
                    </th>
                    <th scope='col' className='px-3 py-2 text-right font-medium'>
                      {t('Pending')}
                    </th>
                    <th scope='col' className='px-3 py-2 text-right font-medium'>
                      {t('Available')}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {entries.map((entry) => (
                    <tr key={entry.id} className='border-t'>
                      <th
                        scope='row'
                        className='px-3 py-2 text-left font-normal'
                      >
                        <LedgerTypeBadge type={entry.type} />
                      </th>
                      <td className='px-3 py-2 text-right tabular-nums'>
                        {formatQuota(entry.amount)}
                      </td>
                      <td className='text-muted-foreground px-3 py-2 text-right tabular-nums'>
                        {formatQuota(entry.balance_pending)}
                      </td>
                      <td className='text-muted-foreground px-3 py-2 text-right tabular-nums'>
                        {formatQuota(entry.balance_available)}
                      </td>
                    </tr>
                  ))}
                  {entries.length === 0 && !ledgerQuery.isLoading && (
                    <tr className='border-t'>
                      <td
                        colSpan={4}
                        className='text-muted-foreground px-3 py-6 text-center'
                      >
                        {t('No ledger entries yet')}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>

            {totalPages > 1 && (
              <nav
                aria-label={t('Page')}
                className='flex items-center justify-between gap-3 text-sm'
              >
                <span className='text-muted-foreground'>
                  {t('Total:')} {total}
                </span>
                <div className='flex items-center gap-2'>
                  <Button
                    variant='outline'
                    size='sm'
                    disabled={page <= 1}
                    onClick={() => setPage((current) => current - 1)}
                  >
                    {t('Previous')}
                  </Button>
                  <span className='tabular-nums'>
                    {page} / {totalPages}
                  </span>
                  <Button
                    variant='outline'
                    size='sm'
                    disabled={page >= totalPages}
                    onClick={() => setPage((current) => current + 1)}
                  >
                    {t('Next')}
                  </Button>
                </div>
              </nav>
            )}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <ConfirmDialog
        open={withdrawOpen}
        onOpenChange={setWithdrawOpen}
        title={t('Withdraw earnings?')}
        desc={t(
          'The amount is moved from your marketplace balance into your platform wallet.'
        )}
        confirmText={t('Withdraw')}
        isLoading={isWithdrawing}
        disabled={withdrawDisabled}
        handleConfirm={handleWithdraw}
      >
        <div className='space-y-2'>
          <Label htmlFor='marketplace-withdraw-amount'>
            {t('Amount ({{currency}})', { currency: getCurrencyLabel() })}
          </Label>
          <Input
            id='marketplace-withdraw-amount'
            type='number'
            min={0}
            step='0.01'
            value={amount}
            onChange={(event) => setAmount(event.target.value)}
          />
          {summary && (
            <p className='text-muted-foreground text-xs'>
              {t('Withdrawable: {{amount}}', {
                amount: formatQuota(summary.withdrawable),
              })}
            </p>
          )}
        </div>
      </ConfirmDialog>
    </>
  )
}

function SummaryCard(props: {
  label: string
  value: string
  description: string
}) {
  return (
    <Card>
      <CardHeader className='pb-2'>
        <CardTitle className='text-muted-foreground text-xs font-medium'>
          {props.label}
        </CardTitle>
      </CardHeader>
      <CardContent className='space-y-1'>
        <p className='text-xl font-semibold tabular-nums'>{props.value}</p>
        <p className='text-muted-foreground text-xs'>{props.description}</p>
      </CardContent>
    </Card>
  )
}
