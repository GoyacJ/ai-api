import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { isMarketplaceDisabledError } from '@/features/marketplace/api'
import { MarketplaceUnavailableState } from '@/features/marketplace/components/marketplace-unavailable'
import { getLobeIcon } from '@/lib/lobe-icon'
import { useAuthStore } from '@/stores/auth-store'

import { getPackagePlan, getPackagePlans, packageQueryKeys } from '../api'
import { useModelIcons } from '../hooks/use-model-icons'
import type { PackagePlan } from '../types'
import { PlanPurchase } from './plan-purchase'
import { PlanSummary } from './plan-summary'

export function PackagePlanCard(props: { plan: PackagePlan }) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [purchasing, setPurchasing] = useState(false)
  return (
    <article className='flex min-w-0 flex-col gap-4 rounded-xl border p-5'>
      <PlanCover plan={props.plan} />
      <h2 className='text-lg font-semibold break-words'>{props.plan.title}</h2>
      <p className='text-muted-foreground text-sm break-words'>
        {props.plan.description}
      </p>
      <PlanSummary plan={props.plan} />
      {props.plan.risk_label === 'custom_upstream_risk' && (
        <p className='text-destructive text-sm'>
          {t('Risk warning')}: {t('Custom upstream')}
        </p>
      )}
      {userId ? (
        <Button onClick={() => setPurchasing(true)}>{t('Purchase')}</Button>
      ) : (
        <Button nativeButton={false} render={<Link to='/sign-in' />}>
          {t('Sign in')}
        </Button>
      )}
      {purchasing && (
        <PlanPurchase plan={props.plan} onClose={() => setPurchasing(false)} />
      )}
    </article>
  )
}

/**
 * A package's display image, or a mosaic of its models' icons when the seller
 * uploaded none. The fallback is the reason the cover is optional: a package
 * whose models are obvious still reads at a glance.
 */
function PlanCover(props: { plan: PackagePlan }) {
  const { t } = useTranslation()
  const modelIcons = useModelIcons()
  if (props.plan.has_cover) {
    return (
      <img
        src={`/api/marketplace/plans/${props.plan.id}/cover`}
        alt=''
        className='aspect-video w-full rounded-lg border object-cover'
      />
    )
  }
  const icons = props.plan.models
    .map((model) => modelIcons[model])
    .filter(Boolean)
    .slice(0, 6)
  return (
    <div
      className='bg-muted/40 flex aspect-video w-full items-center justify-center gap-3 rounded-lg border'
      aria-label={t('Model icons')}
    >
      {icons.length > 0 ? (
        [...new Set(icons)].map((icon) => (
          <span key={icon} className='shrink-0'>
            {getLobeIcon(icon, 32)}
          </span>
        ))
      ) : (
        <span className='text-muted-foreground text-sm'>
          {props.plan.models.length > 0
            ? props.plan.models.slice(0, 3).join(' · ')
            : t('No models available')}
        </span>
      )}
    </div>
  )
}

export function PackageMarketplace() {
  const { t } = useTranslation()
  const [model, setModel] = useState(
    () => new URLSearchParams(window.location.search).get('model') ?? ''
  )
  const [page, setPage] = useState(1)
  const params = { model, p: page, size: 12 }
  const query = useQuery({
    queryKey: packageQueryKeys.public(params),
    queryFn: () => getPackagePlans(params),
  })
  return (
    <PublicLayout>
      <main className='mx-auto max-w-6xl space-y-6 py-8'>
        <h1 className='text-3xl font-semibold'>{t('Package marketplace')}</h1>
        <Input
          aria-label={t('Search model or service')}
          placeholder={t('Search model or service')}
          value={model}
          onChange={(event) => {
            setModel(event.target.value)
            setPage(1)
          }}
        />
        <PackageDiscoveryResults query={query} />
        <div className='flex justify-center gap-3'>
          <Button
            variant='outline'
            disabled={page === 1 || query.isFetching}
            onClick={() => setPage((value) => value - 1)}
          >
            {t('Previous')}
          </Button>
          <Button
            variant='outline'
            disabled={query.isFetching || page * 12 >= (query.data?.total ?? 0)}
            onClick={() => setPage((value) => value + 1)}
          >
            {t('Next')}
          </Button>
        </div>
      </main>
    </PublicLayout>
  )
}

function PackageDiscoveryResults(props: {
  query: ReturnType<
    typeof useQuery<Awaited<ReturnType<typeof getPackagePlans>>>
  >
}) {
  const { t } = useTranslation()
  if (props.query.isError && isMarketplaceDisabledError(props.query.error)) {
    return <MarketplaceUnavailableState />
  }
  if (props.query.isError) {
    return (
      <ErrorState
        description={t('Failed to load data')}
        onRetry={() => void props.query.refetch()}
      />
    )
  }
  if (props.query.isPending) return <LoadingState message={t('Loading...')} />
  if (!props.query.data?.items.length) {
    return <EmptyState title={t('No subscription plans yet')} />
  }
  return (
    <div className='grid gap-4 md:grid-cols-2 lg:grid-cols-3'>
      {props.query.data.items.map((plan) => (
        <PackagePlanCard key={plan.id} plan={plan} />
      ))}
    </div>
  )
}

export function PackagePlanDetail(props: { id: number }) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: packageQueryKeys.detail(props.id),
    queryFn: () => getPackagePlan(props.id),
    enabled: Number.isSafeInteger(props.id) && props.id > 0,
  })
  return (
    <PublicLayout>
      <main className='mx-auto max-w-3xl py-8'>
        {query.isError ? (
          <ErrorState
            description={t('Failed to load data')}
            onRetry={() => void query.refetch()}
          />
        ) : (
          <>
            {query.isPending && <LoadingState message={t('Loading...')} />}
            {query.data && <PackagePlanCard plan={query.data} />}
          </>
        )}
      </main>
    </PublicLayout>
  )
}
