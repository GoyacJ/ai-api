import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { PackageModeBadge } from '@/features/marketplace/components/package-summary'
import { formatDurationSeconds } from '@/features/marketplace/lib/format'
import {
  modelPricingDisplay,
  type PricingValues,
} from '@/features/model-pricing/pricing'
import { ModelPriceCell } from '@/features/pricing/components/model-price-cell'
import type { BillingUsageSchema } from '@/features/pricing/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatNumber, formatQuota } from '@/lib/format'

import type { PackageOffer, PackagePlan } from '../types'

export function PlanSummary(props: {
  plan: PackagePlan
  offer?: PackageOffer
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const offer = props.offer
  const plan: PackagePlan = offer
    ? {
        ...props.plan,
        id: offer.plan_id,
        title: offer.title,
        description: offer.description,
        version: offer.plan_version,
        price_amount: offer.price_amount,
        currency: offer.currency,
        mode: offer.mode,
        total_amount: offer.total_amount,
        total_tokens: offer.total_tokens,
        custom_seconds: offer.duration_seconds,
        max_requests_per_minute: offer.max_requests_per_minute,
        max_concurrency: offer.max_concurrency,
        billing_multiplier: offer.billing_multiplier,
        models: offer.models,
        endpoints: offer.endpoints,
        risk_label: offer.risk_label,
        seller_name: offer.seller_name,
        seller_id: offer.seller_id,
        service_start_time: offer.service_start_time,
        service_end_time: offer.service_end_time,
        quantity: offer.quantity,
      }
    : props.plan
  let quantity = formatQuota(plan.total_amount)
  if (plan.mode === 'time') {
    quantity = formatDurationSeconds(plan.custom_seconds, t)
  }
  const formatMoment = (seconds: number) =>
    seconds > 0
      ? new Intl.DateTimeFormat(locale, {
          dateStyle: 'medium',
          timeStyle: 'short',
        }).format(new Date(seconds * 1000))
      : '—'
  const windowsSet = plan.service_start_time > 0 && plan.service_end_time > 0
  let riskLabel: string | undefined
  if (offer?.risk_label === 'custom_upstream_risk') {
    riskLabel = t('Custom upstream')
  } else if (offer) {
    riskLabel = t('Official upstream')
  }

  return (
    <div className='space-y-3 text-sm'>
      <div className='flex flex-wrap items-center gap-2'>
        <PackageModeBadge
          mode={plan.mode}
          labelKey={plan.mode === 'quota' ? 'Quota package' : undefined}
        />
        <Badge variant='outline'>
          {t(
            plan.service_scope === 'platform' ? 'Platform' : 'Personal channel'
          )}
        </Badge>
        <span>{quantity}</span>
        {riskLabel && <Badge variant='outline'>{riskLabel}</Badge>}
      </div>
      {offer?.seller_name && (
        <p>
          {t('Seller')}: {offer.seller_name}
        </p>
      )}
      {offer?.description && (
        <p className='text-muted-foreground whitespace-pre-wrap'>
          {offer.description}
        </p>
      )}
      <p>
        {t('Price')}:{' '}
        {formatBillingCurrencyFromUSD(plan.price_amount, { locale })}
      </p>
      {offer && (
        <>
          <p>
            {t('Sale price source')}:{' '}
            {t(
              offer.sale_price_source === 'legacy_wallet_quota'
                ? 'Frozen wallet quota'
                : 'Package price'
            )}
          </p>
          <p>
            {t('Plan version')}: {formatNumber(offer.plan_version, locale)}
          </p>
          <p>
            {t('Quote version')}: <code>{offer.quote_version}</code>
          </p>
          <p>
            {t('Quote valid until')}:{' '}
            {new Intl.DateTimeFormat(locale, {
              dateStyle: 'medium',
              timeStyle: 'short',
            }).format(new Date(offer.expires_at * 1000))}
          </p>
        </>
      )}
      {windowsSet ? (
        <p>
          {t('Service window')}: {formatMoment(plan.service_start_time)} –{' '}
          {formatMoment(plan.service_end_time)}
        </p>
      ) : (
        <p>
          {t('Validity')}: {formatDurationSeconds(plan.custom_seconds, t)}
        </p>
      )}
      {plan.mode === 'quota' && (
        <p>
          {t('Billing multiplier')}:{' '}
          {formatNumber(plan.billing_multiplier, locale)}
        </p>
      )}
      <p>
        {t('Request limits')}:{' '}
        {plan.max_requests_per_minute > 0
          ? formatNumber(plan.max_requests_per_minute, locale)
          : t('Unlimited')}{' '}
        /{' '}
        {plan.max_concurrency > 0
          ? formatNumber(plan.max_concurrency, locale)
          : t('Unlimited')}
      </p>
      <p>
        {t('Quantity for sale')}:{' '}
        {plan.quantity > 0
          ? t('{{sold}} of {{total}} sold', {
              sold: formatNumber(Math.min(plan.sold_count, plan.quantity), locale),
              total: formatNumber(plan.quantity, locale),
            })
          : t('Unlimited')}
      </p>
      {plan.model_prices.length > 0 && (
        <div className='overflow-hidden rounded-md border'>
          <table className='w-full text-xs'>
            <thead className='bg-muted/40 text-muted-foreground'>
              <tr>
                <th scope='col' className='px-2 py-1 text-left font-medium'>
                  {t('Model')}
                </th>
                <th scope='col' className='px-2 py-1 text-right font-medium'>
                  {t('Input')}
                </th>
                <th scope='col' className='px-2 py-1 text-right font-medium'>
                  {t('Output')}
                </th>
              </tr>
            </thead>
            <tbody>
              {plan.model_prices.map((price) => (
                <tr key={price.model} className='border-t'>
                  <th
                    scope='row'
                    className='max-w-[14rem] truncate px-2 py-1 text-left font-mono font-normal'
                  >
                    {price.model}
                  </th>
                  <td className='px-2 py-1 text-right tabular-nums'>
                    {formatBillingCurrencyFromUSD(price.input_price, {
                      locale,
                      digitsLarge: 4,
                      digitsSmall: 6,
                      abbreviate: false,
                    })}
                  </td>
                  <td className='px-2 py-1 text-right tabular-nums'>
                    {formatBillingCurrencyFromUSD(price.output_price, {
                      locale,
                      digitsLarge: 4,
                      digitsSmall: 6,
                      abbreviate: false,
                    })}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <p className='text-muted-foreground border-t px-2 py-1'>
            {t('USD per 1M tokens')}
          </p>
        </div>
      )}
      <p className='text-muted-foreground break-words'>
        {plan.models.join(', ')}
      </p>
      <p className='text-muted-foreground break-words'>
        {plan.endpoints.join(', ')}
      </p>
      {offer && <OfferPricing offer={offer} locale={locale} />}
    </div>
  )
}

function OfferPricing(props: {
  offer: PackageOffer
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const { offer } = props
  let sourceLabel = t('Included in entitlement')
  if (offer.pricing_source === 'legacy_model_rates') {
    sourceLabel = t('Legacy model rates')
  } else if (offer.pricing_source === 'plan_model_prices') {
    sourceLabel = t('Package model prices')
  } else if (offer.pricing_source === 'personal_model_pricing') {
    sourceLabel = t('Personal model pricing')
  }

  return (
    <section className='space-y-2 border-t pt-3'>
      <p className='font-medium'>
        {t('Pricing source')}: {sourceLabel}
      </p>
      {offer.mode === 'quota' && (
        <p className='text-muted-foreground'>
          {t('Pricing rule version')}:{' '}
          {formatNumber(offer.pricing_rule_version, props.locale)}
        </p>
      )}
      {offer.pricing_source === 'included_in_entitlement' ? (
        <p className='text-muted-foreground'>
          {t('Model usage is included in the purchased time entitlement.')}
        </p>
      ) : (
        // Several providers can execute one client model; the price is per
        // model, so the first entry per model is the contract the buyer read.
        [...new Map(offer.pricing_models.map((entry) => [entry.model, entry])).values()].map(
          (entry) => (
            <div className='rounded-md border p-3' key={entry.model}>
              <p className='mb-2 font-medium'>
                {entry.model}
                {entry.provider_key ? ` · ${entry.provider_key}` : ''}
              </p>
              <PlanPricingEntry
                entry={entry}
                multiplier={offer.billing_multiplier}
                locale={props.locale}
                rates={
                  offer.pricing_source === 'plan_model_prices' ||
                  offer.pricing_source === 'legacy_model_rates'
                    ? 'model'
                    : 'personal'
                }
              />
            </div>
          )
        )
      )}
    </section>
  )
}

/** One model's contract inside the offer: frozen unit rates or a pricing table. */
function PlanPricingEntry(props: {
  entry: PackageOffer['pricing_models'][number]
  multiplier: number
  locale: string | undefined
  rates: 'model' | 'personal'
}) {
  const { t } = useTranslation()
  if (props.rates === 'model') {
    return (
      <LegacyRates
        entry={props.entry}
        multiplier={props.multiplier}
        locale={props.locale}
      />
    )
  }
  if (!props.entry.effective) {
    return <p className='text-muted-foreground'>{t('Not configured')}</p>
  }
  return (
    <PersonalRates
      entry={props.entry}
      multiplier={props.multiplier}
      locale={props.locale}
    />
  )
}

function LegacyRates(props: {
  entry: PackageOffer['pricing_models'][number]
  multiplier: number
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const input = props.entry.legacy_input_price ?? 0
  const output = props.entry.legacy_output_price ?? 0
  return (
    <div className='space-y-2'>
      <p className='text-muted-foreground'>{t('Base pricing')}</p>
      <div className='grid grid-cols-2 gap-3'>
        <Rate label={t('Input')} value={input} locale={props.locale} />
        <Rate label={t('Output')} value={output} locale={props.locale} />
      </div>
      <details className='rounded-md border p-2'>
        <summary className='cursor-pointer font-medium'>
          {t('View complete pricing rule')}
        </summary>
        <pre className='mt-2 overflow-x-auto text-xs break-all whitespace-pre-wrap'>
          {JSON.stringify(
            {
              input_price: input,
              output_price: output,
              multiplier: props.multiplier,
              effective_input_price: input * props.multiplier,
              effective_output_price: output * props.multiplier,
            },
            null,
            2
          )}
        </pre>
      </details>
      <p className='text-muted-foreground'>
        {t('Pricing after package multiplier')}:{' '}
        {formatNumber(props.multiplier, props.locale)}
      </p>
      <div className='grid grid-cols-2 gap-3'>
        <Rate
          label={t('Input')}
          value={input * props.multiplier}
          locale={props.locale}
        />
        <Rate
          label={t('Output')}
          value={output * props.multiplier}
          locale={props.locale}
        />
      </div>
    </div>
  )
}

function Rate(props: {
  label: string
  value: number
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const currency = formatBillingCurrencyFromUSD(1, { locale: props.locale })
  return (
    <p>
      <span className='text-muted-foreground'>{props.label}: </span>
      <span className='font-mono'>
        {formatBillingCurrencyFromUSD(props.value, { locale: props.locale })}
      </span>{' '}
      <span className='text-muted-foreground'>
        {t('{{currency}} / {{unit}} tokens', { currency, unit: '1M' })}
      </span>
    </p>
  )
}

function PersonalRates(props: {
  entry: PackageOffer['pricing_models'][number]
  multiplier: number
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const pricing = props.entry.effective
  if (!pricing) return null
  const displayEntry = {
    model_name: props.entry.model,
    effective: pricing as PricingValues,
    configured: pricing as PricingValues,
    cache_write_mode: props.entry.cache_write_mode,
    usage_schema: props.entry.usage_schema as BillingUsageSchema | undefined,
  }
  const model = modelPricingDisplay(displayEntry)
  return (
    <div className='space-y-2'>
      <p className='text-muted-foreground'>{t('Base pricing')}</p>
      <ModelPriceCell
        model={model}
        options={{ tokenUnit: 'M' }}
        showExpression
      />
      <p className='text-muted-foreground'>
        {t('Pricing after package multiplier')}:{' '}
        {formatNumber(props.multiplier, props.locale)}
      </p>
      <ModelPriceCell
        model={model}
        options={{ tokenUnit: 'M', priceRate: props.multiplier }}
        showExpression
      />
      <details className='rounded-md border p-2'>
        <summary className='cursor-pointer font-medium'>
          {t('View complete pricing rule')}
        </summary>
        <pre className='mt-2 overflow-x-auto text-xs break-all whitespace-pre-wrap'>
          {JSON.stringify(
            {
              effective: props.entry.effective,
              billing_details: props.entry.billing_details,
              usage_schema: props.entry.usage_schema,
              multiplier: props.multiplier,
            },
            null,
            2
          )}
        </pre>
      </details>
    </div>
  )
}
