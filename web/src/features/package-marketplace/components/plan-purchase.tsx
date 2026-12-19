import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Checkbox } from '@/components/ui/checkbox'
import { OrderTokenCell } from '@/features/marketplace/components/buyer/order-token-cell'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorSources } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  packageQueryKeys,
  purchasePackagePlan,
  quotePackagePlan,
  type PackagePurchaseRequest,
} from '../api'
import type { PackageOffer, PackagePlan } from '../types'
import { PlanSummary } from './plan-summary'

// In-memory recovery contains no credential. Retrying a lost response must reuse
// both version and key, even after the offer expires or the dialog is reopened.
const pendingPurchases = new Map<
  string,
  { request: PackagePurchaseRequest; offer: PackageOffer }
>()

export function PlanPurchase(props: {
  plan: PackagePlan
  onClose: () => void
}) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return (
    <PurchaseConfirmation
      key={`${userId}:${props.plan.id}`}
      {...props}
      userId={userId}
    />
  )
}

function PurchaseConfirmation(props: {
  plan: PackagePlan
  onClose: () => void
  userId: number | undefined
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const identity = `${props.userId}:${props.plan.id}`
  const pending = pendingPurchases.get(identity)
  const attempt = useRef<PackagePurchaseRequest | undefined>(pending?.request)
  const [attemptOffer, setAttemptOffer] = useState<PackageOffer | undefined>(
    pending?.offer
  )
  const inFlight = useRef(false)
  const [consent, setConsent] = useState(false)
  const [refreshNotice, setRefreshNotice] = useState(false)
  const quote = useQuery({
    queryKey: packageQueryKeys.quote(props.userId, props.plan.id),
    queryFn: () => quotePackagePlan(props.plan.id),
    enabled: !!props.userId,
    staleTime: 0,
    refetchOnWindowFocus: false,
  })
  const mutation = useMutation({
    mutationFn: purchasePackagePlan,
    retry: false,
    onSuccess: async () => {
      pendingPurchases.delete(identity)
      attempt.current = undefined
      setAttemptOffer(undefined)
      await Promise.all([
        client.invalidateQueries({
          queryKey: packageQueryKeys.entitlements(props.userId),
        }),
        client.invalidateQueries({ queryKey: ['marketplace', 'buyer-orders'] }),
        client.invalidateQueries({ queryKey: ['api-keys'] }),
      ])
    },
    onError: async (error) => {
      const stale = getServerErrorSources(error).some(
        (source) =>
          source.status === 409 ||
          source.code === 'QUOTE_EXPIRED' ||
          source.code === 'QUOTE_VERSION_CONFLICT' ||
          source.code === 'quote_version_conflict' ||
          source.message ===
            'Package quote changed or expired; request a new quote'
      )
      if (stale) {
        pendingPurchases.delete(identity)
        attempt.current = undefined
        setAttemptOffer(undefined)
        setConsent(false)
        setRefreshNotice(true)
        await quote.refetch()
      }
      handleServerError(error)
    },
  })
  const confirm = async () => {
    if (inFlight.current || !props.userId) return
    if (!attempt.current) {
      const currentQuote = quote.data
      if (!currentQuote?.offer) return
      if (
        quote.isFetching ||
        quote.isError ||
        currentQuote.expires_at <= Date.now() / 1000
      ) {
        setConsent(false)
        setRefreshNotice(true)
        await quote.refetch()
        return
      }
      const offer = currentQuote.offer
      attempt.current = {
        plan_id: props.plan.id,
        quote_version: currentQuote.quote_version,
        idempotency_key: crypto.randomUUID(),
        consent,
      }
      setAttemptOffer(offer)
      pendingPurchases.set(identity, { request: attempt.current, offer })
    }
    inFlight.current = true
    try {
      await mutation.mutateAsync(attempt.current)
    } catch {
      /* Mutation owns the error and keeps the retry request. */
    } finally {
      inFlight.current = false
    }
  }
  const activeOffer = attempt.current ? attemptOffer : quote.data?.offer
  const needsConsent =
    activeOffer?.risk_label === 'custom_upstream_risk' ||
    (!activeOffer &&
      (props.plan.upstream_mode === 'custom' ||
        props.plan.risk_label === 'custom_upstream_risk'))
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.onClose()
      }}
      title={
        mutation.isSuccess ? t('Purchase completed') : t('Confirm purchase')
      }
      desc={activeOffer?.title ?? t('Loading...')}
      confirmText={mutation.isSuccess ? t('Done') : t('Confirm purchase')}
      handleConfirm={() => {
        if (mutation.isSuccess) props.onClose()
        else void confirm()
      }}
      disabled={
        !mutation.isSuccess &&
        (attempt.current
          ? !attemptOffer
          : !quote.data?.offer ||
            quote.isFetching ||
            quote.isError ||
            (needsConsent && !consent))
      }
      isLoading={mutation.isPending}
    >
      {mutation.isSuccess ? (
        <div className='space-y-3'>
          <p>
            {t(
              'The marketplace token is ready; find it in API Keys and in My Orders.'
            )}
          </p>
          <OrderTokenCell
            tokenId={mutation.data.token_id}
            masked={mutation.data.token_key_masked}
            tokenName={mutation.data.token_name}
          />
        </div>
      ) : (
        <div className='space-y-4'>
          {(!activeOffer || (quote.isFetching && !attempt.current)) && (
            <LoadingState message={t('Loading...')} />
          )}
          {quote.isError && !attempt.current && (
            <ErrorState
              description={t('Failed to load data')}
              onRetry={() => void quote.refetch()}
            />
          )}
          {activeOffer && !(quote.isFetching && !attempt.current) && (
            <PlanSummary plan={props.plan} offer={activeOffer} />
          )}
          {activeOffer && (
            <p className='font-medium'>
              {t('Wallet charge')}: {formatQuota(activeOffer.paid_quota)}
            </p>
          )}
          {refreshNotice && (
            <p role='status'>
              {t(
                'The quote changed or expired. Review the refreshed quote and confirm again.'
              )}
            </p>
          )}
          {mutation.isError && (
            <p role='alert'>
              {t(
                'Purchase failed. Retry uses the same request to avoid a duplicate charge.'
              )}
            </p>
          )}
          {needsConsent && activeOffer && (
            <div className='flex items-start gap-2'>
              <Checkbox
                id='package-risk-consent'
                checked={attempt.current ? attempt.current.consent : consent}
                disabled={!!attempt.current}
                onCheckedChange={(value) => {
                  if (!attempt.current) setConsent(value === true)
                }}
              />
              <label htmlFor='package-risk-consent'>
                {t('I understand the custom upstream risks')}
              </label>
            </div>
          )}
        </div>
      )}
    </ConfirmDialog>
  )
}
