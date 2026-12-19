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
import { CheckCircle2, Package as PackageIcon } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Separator } from '@/components/ui/separator'
import { useChatPresets } from '@/features/chat/hooks/use-chat-presets'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { purchaseOrder } from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  formatDurationSeconds,
  formatOrderQuantity,
  formatPackageQuantity,
  orderUsage,
  packageQuantityUnit,
  quantityUnitLabel,
} from '../lib/format'
import {
  clearMarketplacePurchaseIntent,
  getMarketplacePurchaseIntent,
  restoreMarketplacePurchaseIntent,
} from '../lib/purchase-intent'
import type {
  MarketplaceOrder,
  MarketplacePackage,
  PublicListing,
} from '../types'
import { OrderTokenCell } from './buyer/order-token-cell'
import { PackageModeBadge, PackageTerms } from './package-summary'

type PurchaseStep = 'select' | 'confirm' | 'success'

export interface PurchaseDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  listing: Pick<
    PublicListing,
    'id' | 'title' | 'packages' | 'upstream_mode' | 'risk_label'
  >
  /** Called after a successful purchase so the list can refresh balances. */
  onPurchased?: (order: MarketplaceOrder) => void
}

/**
 * Buy flow: pick a package, confirm the wallet charge, then show the minted
 * token. The wallet is charged in quota units, so the price renders through the
 * quota formatter rather than the USD billing formatter.
 */
export function PurchaseDialog(props: PurchaseDialogProps) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const packages = props.listing.packages
  const [step, setStep] = useState<PurchaseStep>('select')
  const [selectedId, setSelectedId] = useState<string>(
    () => packages.at(0)?.id ?? ''
  )
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [consent, setConsent] = useState(false)
  const [order, setOrder] = useState<MarketplaceOrder | null>(null)
  const isCustom = props.listing.upstream_mode === 'custom'

  useEffect(() => {
    if (!props.open) return
    const intent = restoreMarketplacePurchaseIntent(userId, props.listing.id)
    if (intent && packages.some((item) => item.id === intent.packageId)) {
      setSelectedId(intent.packageId)
    }
  }, [packages, props.listing.id, props.open, userId])

  const selected = useMemo(
    () => packages.find((item) => item.id === selectedId) ?? null,
    [packages, selectedId]
  )

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setStep('select')
      setConsent(false)
      setOrder(null)
    }
    props.onOpenChange(next)
  }

  const handlePurchase = async () => {
    if (!selected) return
    const intent = getMarketplacePurchaseIntent(
      userId,
      props.listing.id,
      selected.id
    )
    setIsSubmitting(true)
    try {
      const res = await purchaseOrder({
        listing_id: props.listing.id,
        package_id: selected.id,
        idempotency_key: intent.key,
        ...(isCustom
          ? { consent: true, consent_time: Math.floor(Date.now() / 1000) }
          : {}),
      })
      if (res.success && res.data) {
        clearMarketplacePurchaseIntent(intent)
        setOrder(res.data)
        setStep('success')
        toast.success(t(SUCCESS_MESSAGES.ORDER_CREATED))
        props.onPurchased?.(res.data)
      } else {
        handleServerError(res, t(ERROR_MESSAGES.PURCHASE_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.PURCHASE_FAILED))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleOpenChange}
      title={t('Purchase')}
      description={props.listing.title}
      footer={
        <PurchaseFooter
          step={step}
          disabled={!selected || isSubmitting}
          isSubmitting={isSubmitting}
          onCancel={() => handleOpenChange(false)}
          onContinue={() => setStep('confirm')}
          onConfirm={handlePurchase}
          isCustom={isCustom}
          consent={consent}
          onClose={() => handleOpenChange(false)}
        />
      }
    >
      {step === 'select' && (
        <PackageSelection
          packages={packages}
          selectedId={selectedId}
          onSelect={setSelectedId}
        />
      )}
      {step === 'confirm' && selected && (
        <PurchaseConfirmation
          listingTitle={props.listing.title}
          pkg={selected}
          isCustom={isCustom}
          consent={consent}
          onConsentChange={setConsent}
        />
      )}
      {step === 'success' && <PurchaseSuccess order={order} />}
    </Dialog>
  )
}

function PackageSelection(props: {
  packages: MarketplacePackage[]
  selectedId: string
  onSelect: (id: string) => void
}) {
  const { t, i18n } = useTranslation()
  if (props.packages.length === 0) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('This listing has no packages yet')}
      </p>
    )
  }
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <RadioGroup
      value={props.selectedId}
      onValueChange={props.onSelect}
      className='grid gap-2'
      aria-label={t('Packages')}
    >
      {props.packages.map((pkg) => (
        <Label
          key={pkg.id}
          htmlFor={`package-${pkg.id}`}
          className='bg-card has-data-[checked]:border-primary has-data-[checked]:ring-primary/20 flex cursor-pointer items-center gap-3 rounded-lg border p-3 font-normal transition-all has-data-[checked]:ring-2'
        >
          <RadioGroupItem id={`package-${pkg.id}`} value={pkg.id} />
          <PackageIcon
            className='text-muted-foreground size-4 shrink-0'
            aria-hidden='true'
          />
          <span className='min-w-0 flex-1'>
            <span className='flex items-center gap-2'>
              <span className='block text-sm font-medium'>
                {formatPackageQuantity(pkg, t, locale)}
              </span>
              <PackageModeBadge mode={pkg.mode} />
            </span>
            <PackageTerms pkg={pkg} />
          </span>
          <span className='shrink-0 text-sm font-semibold'>
            {formatQuota(pkg.price)}
          </span>
        </Label>
      ))}
    </RadioGroup>
  )
}

function PurchaseConfirmation(props: {
  listingTitle: string
  pkg: MarketplacePackage
  isCustom: boolean
  consent: boolean
  onConsentChange: (checked: boolean) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const unit = packageQuantityUnit(props.pkg)
  return (
    <div className='space-y-3 text-sm'>
      <dl className='space-y-2'>
        <div className='flex items-center justify-between gap-4'>
          <dt className='text-muted-foreground'>{t('Listing')}</dt>
          <dd className='min-w-0 truncate font-medium'>{props.listingTitle}</dd>
        </div>
        <div className='flex items-center justify-between gap-4'>
          <dt className='text-muted-foreground'>{t('Package type')}</dt>
          <dd>
            <PackageModeBadge mode={props.pkg.mode} />
          </dd>
        </div>
        <div className='flex items-center justify-between gap-4'>
          <dt className='text-muted-foreground'>
            {t(quantityUnitLabel(unit))}
          </dt>
          <dd className='tabular-nums'>
            {formatPackageQuantity(props.pkg, t, locale)}
          </dd>
        </div>
        {unit !== 'time' && (
          <div className='flex items-center justify-between gap-4'>
            <dt className='text-muted-foreground'>{t('Validity')}</dt>
            <dd className='tabular-nums'>
              {formatDurationSeconds(props.pkg.duration_seconds, t)}
            </dd>
          </div>
        )}
        {unit === 'time' && (
          <div className='flex items-center justify-between gap-4'>
            <dt className='text-muted-foreground'>{t('Request limits')}</dt>
            <dd className='tabular-nums'>
              {t('{{rate}} requests/min, {{concurrency}} concurrent', {
                rate:
                  props.pkg.max_requests_per_minute > 0
                    ? props.pkg.max_requests_per_minute
                    : t('Unlimited'),
                concurrency:
                  props.pkg.max_concurrency > 0
                    ? props.pkg.max_concurrency
                    : t('Unlimited'),
              })}
            </dd>
          </div>
        )}
      </dl>
      <Separator />
      <div className='flex items-center justify-between gap-4 text-base font-semibold'>
        <span>{t('Total')}</span>
        <span className='tabular-nums'>{formatQuota(props.pkg.price)}</span>
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'The amount is deducted from your wallet balance and refunded when the listing stops serving.'
        )}
      </p>
      {props.isCustom && (
        <label className='flex items-start gap-2 text-sm'>
          <Checkbox
            checked={props.consent}
            onCheckedChange={(checked) =>
              props.onConsentChange(checked === true)
            }
            aria-label={t('I understand the custom upstream risks')}
          />
          <span>{t('I understand the custom upstream risks')}</span>
        </label>
      )}
    </div>
  )
}

function PurchaseSuccess(props: { order: MarketplaceOrder | null }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const usage = props.order ? orderUsage(props.order) : null
  // The buyer needs a starting point they can actually paste into a client. The
  // address comes from the same source the API-keys page uses, so the two cannot
  // disagree about where the gateway lives.
  const { serverAddress } = useChatPresets()
  const exampleURL = serverAddress
    ? `${serverAddress.replace(/\/$/, '')}/v1/chat/completions`
    : ''
  return (
    <div className='space-y-4 text-sm'>
      <div className='flex items-start gap-3'>
        <CheckCircle2
          className='text-success mt-0.5 size-5 shrink-0'
          aria-hidden='true'
        />
        <div className='min-w-0 space-y-1'>
          <p className='font-medium'>{t('Purchase completed')}</p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'The marketplace token is ready; find it in API Keys and in My Orders.'
            )}
          </p>
          {exampleURL ? (
            <div className='flex min-w-0 items-center gap-1'>
              <code className='bg-muted min-w-0 truncate rounded px-1.5 py-0.5 font-mono text-xs'>
                {exampleURL}
              </code>
              <CopyButton
                value={exampleURL}
                aria-label={t('Copy the endpoint URL')}
              />
            </div>
          ) : null}
        </div>
      </div>
      <dl className='space-y-2'>
        <div className='flex items-center justify-between gap-4'>
          <dt className='text-muted-foreground'>{t('Token')}</dt>
          <dd className='flex min-w-0 items-center justify-end gap-1'>
            {props.order ? (
              <OrderTokenCell
                tokenId={props.order.token_id}
                masked={props.order.token_key_masked}
                tokenName={props.order.token_name}
              />
            ) : (
              <span className='text-muted-foreground'>-</span>
            )}
          </dd>
        </div>
        {props.order && usage && (
          <>
            <div className='flex items-center justify-between gap-4'>
              <dt className='text-muted-foreground'>{t('Package type')}</dt>
              <dd>
                <PackageModeBadge mode={props.order.mode} />
              </dd>
            </div>
            <div className='flex items-center justify-between gap-4'>
              <dt className='text-muted-foreground'>
                {t(quantityUnitLabel(usage.unit))}
              </dt>
              <dd className='tabular-nums'>
                {formatOrderQuantity(usage.total, usage.unit, t, locale)}
              </dd>
            </div>
          </>
        )}
      </dl>
    </div>
  )
}

interface PurchaseFooterProps {
  step: PurchaseStep
  disabled: boolean
  isSubmitting: boolean
  isCustom: boolean
  consent: boolean
  onCancel: () => void
  onContinue: () => void
  onConfirm: () => void
  onClose: () => void
}

function PurchaseFooter(props: PurchaseFooterProps) {
  const { t } = useTranslation()
  if (props.step === 'success') {
    return <Button onClick={props.onClose}>{t('Done')}</Button>
  }
  if (props.step === 'confirm') {
    return (
      <>
        <Button
          variant='outline'
          onClick={() => props.onCancel()}
          disabled={props.isSubmitting}
        >
          {t('Cancel')}
        </Button>
        <Button
          onClick={props.onConfirm}
          disabled={props.isSubmitting || (props.isCustom && !props.consent)}
        >
          {t('Confirm purchase')}
        </Button>
      </>
    )
  }
  return (
    <>
      <Button variant='outline' onClick={props.onCancel}>
        {t('Cancel')}
      </Button>
      <Button onClick={props.onContinue} disabled={props.disabled}>
        {t('Continue')}
      </Button>
    </>
  )
}
