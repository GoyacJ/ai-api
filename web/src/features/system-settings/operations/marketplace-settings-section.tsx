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
import { zodResolver } from '@hookform/resolvers/zod'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { Accordion } from '@/components/ui/accordion'
import { Alert, AlertDescription } from '@/components/ui/alert'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { getCurrencyLabel } from '@/lib/currency'
import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import { SettingsAccordion } from '../components/settings-accordion'
import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useResetForm } from '../hooks/use-reset-form'
import { useUpdateOption } from '../hooks/use-update-option'
import { safeNumberFieldProps } from '../utils/numeric-field'

/**
 * Operator settings for the token marketplace.
 *
 * Every field maps to one `marketplace_setting.<json_key>` option, which is the
 * same key the backend registers through `config.GlobalConfig` and reads back
 * with `GET /api/option/`. Values are therefore written one option at a time
 * with the shared {@link useUpdateOption} mutation, exactly like the other
 * operations sections — the marketplace-specific admin endpoint is no longer
 * used by the UI.
 *
 * Custom upstream options are enforced by the marketplace and are grouped in a
 * collapsed section to keep the main settings concise.
 */

const nonNegative = z.number().min(0)
const positive = z.number().min(1)

/**
 * The schema mirrors the option keys as a nested object so that
 * react-hook-form resolves each dotted field path to its real value type.
 * Declaring the literal `'marketplace_setting.enabled'` keys flat makes RHF
 * read them as nested paths and type every value as `never`.
 */
const marketplaceSettingsSchema = z.object({
  marketplace_setting: z.object({
    enabled: z.boolean(),
    purchases_enabled: z.boolean(),
    fee_rate: z.number().min(0).max(1),
    pause_refund_after_seconds: nonNegative,
    max_listings_per_seller: positive,
    max_package_duration_seconds: positive,
    max_package_quota: positive,
    max_package_tokens: positive,
    max_package_requests_per_minute: positive,
    max_package_max_concurrency: positive,
    custom_enabled: z.boolean(),
    custom_hold_seconds: nonNegative,
    custom_require_review: z.boolean(),
    custom_seller_require_email: z.boolean(),
    custom_seller_min_account_age_seconds: nonNegative,
    custom_probe_interval_seconds: nonNegative,
    custom_channel_usage_deviation_threshold: z.number().min(0).max(1),
    custom_channel_qps_limit: nonNegative,
    custom_channel_concurrency_limit: nonNegative,
    custom_channel_daily_request_alert: nonNegative,
  }),
})

type MarketplaceSettingsFormValues = z.infer<typeof marketplaceSettingsSchema>

/** Flat option key/value pairs, the shape `/api/option/` reads and writes. */
type FlatMarketplaceSettings = {
  'marketplace_setting.enabled': boolean
  'marketplace_setting.purchases_enabled': boolean
  'marketplace_setting.fee_rate': number
  'marketplace_setting.pause_refund_after_seconds': number
  'marketplace_setting.max_listings_per_seller': number
  'marketplace_setting.max_package_duration_seconds': number
  'marketplace_setting.max_package_quota': number
  'marketplace_setting.max_package_tokens': number
  'marketplace_setting.max_package_requests_per_minute': number
  'marketplace_setting.max_package_max_concurrency': number
  'marketplace_setting.custom_enabled': boolean
  'marketplace_setting.custom_hold_seconds': number
  'marketplace_setting.custom_require_review': boolean
  'marketplace_setting.custom_seller_require_email': boolean
  'marketplace_setting.custom_seller_min_account_age_seconds': number
  'marketplace_setting.custom_probe_interval_seconds': number
  'marketplace_setting.custom_channel_usage_deviation_threshold': number
  'marketplace_setting.custom_channel_qps_limit': number
  'marketplace_setting.custom_channel_concurrency_limit': number
  'marketplace_setting.custom_channel_daily_request_alert': number
}

const MARKETPLACE_SETTING_KEYS = [
  'enabled',
  'purchases_enabled',
  'fee_rate',
  'pause_refund_after_seconds',
  'max_listings_per_seller',
  'max_package_duration_seconds',
  'max_package_quota',
  'max_package_tokens',
  'max_package_requests_per_minute',
  'max_package_max_concurrency',
  'custom_enabled',
  'custom_hold_seconds',
  'custom_require_review',
  'custom_seller_require_email',
  'custom_seller_min_account_age_seconds',
  'custom_probe_interval_seconds',
  'custom_channel_usage_deviation_threshold',
  'custom_channel_qps_limit',
  'custom_channel_concurrency_limit',
  'custom_channel_daily_request_alert',
] as const satisfies readonly (keyof MarketplaceSettingsFormValues['marketplace_setting'])[]

const toFlatSettings = (
  values: MarketplaceSettingsFormValues
): FlatMarketplaceSettings => {
  const flat = {} as Record<string, unknown>
  for (const key of MARKETPLACE_SETTING_KEYS) {
    flat[`marketplace_setting.${key}`] = values.marketplace_setting[key]
  }
  return flat as FlatMarketplaceSettings
}

type MarketplaceSettingsSectionProps = {
  defaultValues: FlatMarketplaceSettings
}

const buildFormDefaults = (
  defaults: MarketplaceSettingsSectionProps['defaultValues']
): MarketplaceSettingsFormValues => ({
  marketplace_setting: {
    enabled: defaults['marketplace_setting.enabled'],
    purchases_enabled: defaults['marketplace_setting.purchases_enabled'],
    fee_rate: defaults['marketplace_setting.fee_rate'],
    pause_refund_after_seconds:
      defaults['marketplace_setting.pause_refund_after_seconds'],
    max_listings_per_seller:
      defaults['marketplace_setting.max_listings_per_seller'],
    max_package_duration_seconds:
      defaults['marketplace_setting.max_package_duration_seconds'],
    max_package_quota: defaults['marketplace_setting.max_package_quota'],
    max_package_tokens: defaults['marketplace_setting.max_package_tokens'],
    max_package_requests_per_minute:
      defaults['marketplace_setting.max_package_requests_per_minute'],
    max_package_max_concurrency:
      defaults['marketplace_setting.max_package_max_concurrency'],
    custom_enabled: defaults['marketplace_setting.custom_enabled'],
    custom_hold_seconds: defaults['marketplace_setting.custom_hold_seconds'],
    custom_require_review:
      defaults['marketplace_setting.custom_require_review'],
    custom_seller_require_email:
      defaults['marketplace_setting.custom_seller_require_email'],
    custom_seller_min_account_age_seconds:
      defaults['marketplace_setting.custom_seller_min_account_age_seconds'],
    custom_probe_interval_seconds:
      defaults['marketplace_setting.custom_probe_interval_seconds'],
    custom_channel_usage_deviation_threshold:
      defaults[
        'marketplace_setting.custom_channel_usage_deviation_threshold'
      ],
    custom_channel_qps_limit:
      defaults['marketplace_setting.custom_channel_qps_limit'],
    custom_channel_concurrency_limit:
      defaults['marketplace_setting.custom_channel_concurrency_limit'],
    custom_channel_daily_request_alert:
      defaults['marketplace_setting.custom_channel_daily_request_alert'],
  },
})

function MarketplaceSettingsSection(props: MarketplaceSettingsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const form = useForm<MarketplaceSettingsFormValues>({
    resolver: zodResolver(marketplaceSettingsSchema),
    defaultValues: buildFormDefaults(props.defaultValues),
  })

  useResetForm(form, buildFormDefaults(props.defaultValues))

  const onSubmit = async (values: MarketplaceSettingsFormValues) => {
    const flat = toFlatSettings(values)
    const changed = (
      Object.keys(flat) as Array<keyof FlatMarketplaceSettings>
    ).filter(
      (key) =>
        JSON.stringify(flat[key]) !== JSON.stringify(props.defaultValues[key])
    )

    if (changed.length === 0) {
      toast.info(t('No changes to save'))
      return
    }

    for (const key of changed) {
      const value = flat[key]
      await updateOption.mutateAsync({
        key,
        value: Array.isArray(value) ? JSON.stringify(value) : value,
      })
    }
  }

  return (
    <SettingsSection title={t('Token Marketplace')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
            saveLabel='Save marketplace settings'
          />

          <FormField
            control={form.control}
            name='marketplace_setting.enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable the token marketplace')}</FormLabel>
                  <FormDescription>
                    {t(
                      'When off, every marketplace route returns 404 and the marketplace entries stay hidden.'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.purchases_enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Allow new marketplace purchases')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Stops new purchases while existing orders remain available for service and refunds. Other gateway instances apply this change on their next settings sync.'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.fee_rate'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Platform fee rate')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={0}
                    max={1}
                    step='0.01'
                    value={field.value}
                    onChange={(event) =>
                      field.onChange(Number.parseFloat(event.target.value) || 0)
                    }
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Share of each order kept by the platform, between 0 and 1.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.max_listings_per_seller'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Max listings per seller')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormDescription>
                  {t('How many listings one seller may publish.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.pause_refund_after_seconds'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Auto refund after pause (seconds)')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={0}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Buyers are refunded automatically this long after a listing is paused.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.max_package_duration_seconds'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Max package validity (seconds)')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormDescription>
                  {t('Longest package validity a seller may offer.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.max_package_quota'
            render={({ field }) => (
              <FormItem>
                <FormLabel>
                  {t('Max package quota ({{currency}})', {
                    currency: getCurrencyLabel(),
                  })}
                </FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={0}
                    step='0.01'
                    value={quotaUnitsToDollars(Number(field.value ?? 0))}
                    onChange={(event) =>
                      field.onChange(
                        parseQuotaFromDollars(
                          Number.parseFloat(event.target.value) || 0
                        )
                      )
                    }
                  />
                </FormControl>
                <FormDescription>
                  {t('Largest package a seller may offer.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.max_package_tokens'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Max package tokens')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Largest token balance a legacy listing package may offer. Personal packages no longer sell tokens, so this only bounds packages carried over from the listing marketplace.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.max_package_requests_per_minute'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Max requests per minute')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Highest per-minute request limit a seller may attach to a package. A package promising more is refused.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='marketplace_setting.max_package_max_concurrency'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Max concurrency')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Highest concurrency limit a seller may attach to a package. A package promising more is refused.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <div data-settings-form-span='full' className='min-w-0'>
            <Accordion>
              <SettingsAccordion
                value='custom-upstream'
                title={t('Custom upstream settings')}
              >
                <Alert className='mb-4'>
                  <AlertDescription>
                    {t(
                      'These settings apply to custom upstream channels and marketplace packages.'
                    )}
                  </AlertDescription>
                </Alert>

                <div className='grid gap-4 lg:grid-cols-2'>
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_enabled'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>{t('Enable custom channels')}</FormLabel>
                          <FormDescription>
                            {t(
                              'Allow sellers to create channels that use a custom upstream URL.'
                            )}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </SettingsSwitchItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_require_review'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>
                            {t('Require review for custom channels')}
                          </FormLabel>
                          <FormDescription>
                            {t(
                              'Require platform review before custom upstream packages can be published.'
                            )}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </SettingsSwitchItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_seller_require_email'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>
                            {t('Require email binding for custom sellers')}
                          </FormLabel>
                          <FormDescription>
                            {t(
                              'Sellers must bind an email before publishing custom upstream packages. The email is how an operator reaches a seller during a dispute.'
                            )}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </SettingsSwitchItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_hold_seconds'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Custom hold (seconds)')}</FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Hold seller earnings from custom upstream orders for this many seconds.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_seller_min_account_age_seconds'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Minimum seller account age (seconds)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Minimum age of a seller account before it can create custom upstream channels or packages.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_probe_interval_seconds'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Custom probe interval (seconds)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Minimum interval between health probes for each custom upstream listing.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_channel_usage_deviation_threshold'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Usage deviation threshold')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            max={1}
                            step='0.01'
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Warn when a custom upstream reports usage that differs from the local count by more than this ratio. Buyers are always charged the local count; 0 disables the warning.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_channel_qps_limit'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Custom channel QPS limit')}</FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Requests per second allowed for one custom seller channel. 0 disables the limit.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_channel_concurrency_limit'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Custom channel concurrency limit')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'In-flight requests allowed for one custom seller channel. 0 disables the limit.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='marketplace_setting.custom_channel_daily_request_alert'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Custom channel daily request alert')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Warn once per day after one custom seller channel passes this many requests. 0 disables the warning.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </div>
              </SettingsAccordion>
            </Accordion>
          </div>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}

export { MarketplaceSettingsSection }
