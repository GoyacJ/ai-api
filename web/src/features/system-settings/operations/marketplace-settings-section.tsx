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

import { MultiSelect } from '@/components/multi-select'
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
import { CHANNEL_TYPE_OPTIONS } from '@/features/channels/constants'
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
 * Phase two (`custom_*`) is not enforced by the running marketplace yet, so it
 * is grouped into a collapsed accordion that says so. An operator must not
 * believe a value there takes effect.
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
    fee_rate: z.number().min(0).max(1),
    allowed_channel_types: z.array(z.number()).min(1),
    pause_refund_after_seconds: nonNegative,
    max_listings_per_seller: positive,
    max_package_duration_seconds: positive,
    max_package_quota: positive,
    custom_enabled: z.boolean(),
    custom_hold_seconds: nonNegative,
    custom_require_review: z.boolean(),
    custom_seller_min_account_age_seconds: nonNegative,
    custom_probe_interval_seconds: nonNegative,
  }),
})

type MarketplaceSettingsFormValues = z.infer<typeof marketplaceSettingsSchema>

/** Flat option key/value pairs, the shape `/api/option/` reads and writes. */
type FlatMarketplaceSettings = {
  'marketplace_setting.enabled': boolean
  'marketplace_setting.fee_rate': number
  'marketplace_setting.allowed_channel_types': number[]
  'marketplace_setting.pause_refund_after_seconds': number
  'marketplace_setting.max_listings_per_seller': number
  'marketplace_setting.max_package_duration_seconds': number
  'marketplace_setting.max_package_quota': number
  'marketplace_setting.custom_enabled': boolean
  'marketplace_setting.custom_hold_seconds': number
  'marketplace_setting.custom_require_review': boolean
  'marketplace_setting.custom_seller_min_account_age_seconds': number
  'marketplace_setting.custom_probe_interval_seconds': number
}

const MARKETPLACE_SETTING_KEYS = [
  'enabled',
  'fee_rate',
  'allowed_channel_types',
  'pause_refund_after_seconds',
  'max_listings_per_seller',
  'max_package_duration_seconds',
  'max_package_quota',
  'custom_enabled',
  'custom_hold_seconds',
  'custom_require_review',
  'custom_seller_min_account_age_seconds',
  'custom_probe_interval_seconds',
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
    fee_rate: defaults['marketplace_setting.fee_rate'],
    allowed_channel_types:
      defaults['marketplace_setting.allowed_channel_types'],
    pause_refund_after_seconds:
      defaults['marketplace_setting.pause_refund_after_seconds'],
    max_listings_per_seller:
      defaults['marketplace_setting.max_listings_per_seller'],
    max_package_duration_seconds:
      defaults['marketplace_setting.max_package_duration_seconds'],
    max_package_quota: defaults['marketplace_setting.max_package_quota'],
    custom_enabled: defaults['marketplace_setting.custom_enabled'],
    custom_hold_seconds: defaults['marketplace_setting.custom_hold_seconds'],
    custom_require_review:
      defaults['marketplace_setting.custom_require_review'],
    custom_seller_min_account_age_seconds:
      defaults['marketplace_setting.custom_seller_min_account_age_seconds'],
    custom_probe_interval_seconds:
      defaults['marketplace_setting.custom_probe_interval_seconds'],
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
            name='marketplace_setting.allowed_channel_types'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Allowed channel types')}</FormLabel>
                <FormControl>
                  <MultiSelect
                    options={CHANNEL_TYPE_OPTIONS.map((option) => ({
                      label: t(option.label),
                      value: String(option.value),
                    }))}
                    selected={field.value.map(String)}
                    onChange={(values) => field.onChange(values.map(Number))}
                    placeholder={t('Select channel types')}
                  />
                </FormControl>
                <FormDescription>
                  {t('Sellers may only upload channels of the selected types.')}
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

          <div data-settings-form-span='full' className='min-w-0'>
            <Accordion>
              <SettingsAccordion
                value='phase-two'
                title={t('Phase two settings (not yet enforced)')}
              >
                <Alert className='mb-4'>
                  <AlertDescription>
                    {t(
                      'These values are stored but nothing reads them yet. They take effect when the phase-two custom-channel flow ships.'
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
                            {t('Reserved for phase two.')}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                            disabled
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
                            {t('Reserved for phase two.')}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                            disabled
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
                            disabled
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Reserved for phase two.')}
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
                            disabled
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Reserved for phase two.')}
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
                            disabled
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Reserved for phase two.')}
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
