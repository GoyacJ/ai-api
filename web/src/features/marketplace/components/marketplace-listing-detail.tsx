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
import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { ArrowLeft, Store } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { PageTransition } from '@/components/page-transition'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Separator } from '@/components/ui/separator'
import { formatNumber, formatQuota } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getPublicListing, isMarketplaceDisabledError } from '../api'
import { ListingModelPriceTable } from '../components/listing-model-price-table'
import { MarketplaceUnavailableState } from '../components/marketplace-unavailable'
import {
  PackageModeBadge,
  PackageQuantity,
  PackageTerms,
} from '../components/package-summary'
import { PurchaseDialog } from '../components/purchase-dialog'
import { isListingPurchasable } from '../lib'
import { marketplaceQueryKeys } from '../query-keys'
import { ListingEndpointEligibility } from './listing-endpoint-eligibility'

export function MarketplaceListingDetail(props: { listingId: number }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [purchaseOpen, setPurchaseOpen] = useState(false)
  const isAuthenticated = useAuthStore((state) => Boolean(state.auth.user))

  const query = useQuery({
    queryKey: marketplaceQueryKeys.publicListing(props.listingId),
    queryFn: async () =>
      requireServerSuccess(await getPublicListing(props.listingId)),
    meta: { errorToast: false },
    enabled: Number.isFinite(props.listingId) && props.listingId > 0,
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const listing = query.data?.data

  const handlePurchaseClick = () => {
    if (!isAuthenticated) {
      // Unauthenticated visitors must sign in before the wallet can be charged.
      void navigate({
        to: '/sign-in',
        search: { redirect: `/marketplace/listings/${props.listingId}` },
      })
      return
    }
    setPurchaseOpen(true)
  }

  return (
    <PublicLayout>
      <PageTransition className='mx-auto w-full max-w-4xl space-y-6'>
        <Button
          variant='ghost'
          size='sm'
          nativeButton={false}
          render={<Link to='/marketplace' />}
        >
          <ArrowLeft className='size-4' aria-hidden='true' />
          {t('Back to marketplace')}
        </Button>

        {query.isError && isMarketplaceDisabledError(query.error) && (
          <MarketplaceUnavailableState />
        )}
        {query.isError && !isMarketplaceDisabledError(query.error) && (
          <ErrorState
            description={t('Failed to load data')}
            onRetry={() => void query.refetch()}
          />
        )}
        {query.isLoading && <LoadingState message={t('Loading...')} />}
        {!query.isLoading && !query.isError && !listing && (
          <ErrorState
            icon={Store}
            title={t('Listing not found')}
            description={t(
              'This listing is no longer available. It may have been paused or removed.'
            )}
            action={
              <Button
                variant='outline'
                size='sm'
                nativeButton={false}
                render={<Link to='/marketplace' />}
              >
                {t('Back to marketplace')}
              </Button>
            }
          />
        )}

        {listing && (
          <div className='space-y-6'>
            <header className='space-y-2'>
              <h1 className='text-2xl font-bold tracking-tight'>
                {listing.title}
              </h1>
              {listing.description && (
                <p className='text-muted-foreground text-sm'>
                  {listing.description}
                </p>
              )}
              <div className='flex flex-wrap gap-2'>
                <Badge
                  variant={
                    listing.upstream_mode === 'custom'
                      ? 'destructive'
                      : 'secondary'
                  }
                >
                  {listing.upstream_mode === 'custom'
                    ? t('Custom upstream')
                    : t('Official upstream')}
                </Badge>
                {listing.risk_label === 'custom_upstream_risk' && (
                  <Badge variant='destructive'>{t('Risk warning')}</Badge>
                )}
              </div>
            </header>

            <Card>
              <CardHeader>
                <CardTitle className='text-base'>{t('Reputation')}</CardTitle>
              </CardHeader>
              <CardContent>
                <dl className='grid gap-3 text-sm sm:grid-cols-3'>
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('Completed orders')}
                    </dt>
                    <dd className='font-semibold tabular-nums'>
                      {listing.stats.completed_orders}
                    </dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('Refund rate')}
                    </dt>
                    <dd className='font-semibold tabular-nums'>
                      {formatNumber(listing.stats.refund_rate * 100)}%
                    </dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('Probe success rate')}
                    </dt>
                    <dd className='font-semibold tabular-nums'>
                      {formatNumber(listing.stats.probe_success_rate * 100)}%
                    </dd>
                  </div>
                </dl>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle className='text-base'>
                  {t('Model pricing')}
                </CardTitle>
              </CardHeader>
              <CardContent>
                <ListingModelPriceTable models={listing.models} />
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle className='text-base'>{t('Packages')}</CardTitle>
              </CardHeader>
              <CardContent className='space-y-2'>
                {listing.endpoints && listing.endpoints.length > 0 ? (
                  <ListingEndpointEligibility endpoints={listing.endpoints} />
                ) : null}
                {listing.packages.length === 0 ? (
                  <p className='text-muted-foreground text-sm'>
                    {t('This listing has no packages yet')}
                  </p>
                ) : (
                  listing.packages.map((pkg) => (
                    <div
                      key={pkg.id}
                      className='flex items-center justify-between gap-4 rounded-lg border p-3'
                    >
                      <div className='min-w-0'>
                        <div className='flex flex-wrap items-center gap-2'>
                          <PackageQuantity
                            pkg={pkg}
                            className='text-sm font-medium'
                          />
                          <PackageModeBadge mode={pkg.mode} />
                        </div>
                        <PackageTerms pkg={pkg} />
                      </div>
                      <span className='shrink-0 font-semibold tabular-nums'>
                        {formatQuota(pkg.price)}
                      </span>
                    </div>
                  ))
                )}
                <Separator />
                <Button
                  className='w-full'
                  onClick={handlePurchaseClick}
                  disabled={!isListingPurchasable(listing.status)}
                >
                  {isAuthenticated ? t('Purchase') : t('Sign in to purchase')}
                </Button>
                {!isListingPurchasable(listing.status) && (
                  <p className='text-muted-foreground text-center text-xs'>
                    {t('This listing is not accepting purchases right now.')}
                  </p>
                )}
              </CardContent>
            </Card>
          </div>
        )}
      </PageTransition>

      {listing && (
        <PurchaseDialog
          open={purchaseOpen}
          onOpenChange={setPurchaseOpen}
          listing={listing}
        />
      )}
    </PublicLayout>
  )
}
