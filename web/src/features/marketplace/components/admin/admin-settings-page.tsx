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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'
import { useForm, type Control, type Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { MultiSelect } from '@/components/multi-select'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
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
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getAdminSettings,
  isMarketplaceDisabledError,
  updateAdminSettings,
} from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import { getAdminSettingsSchema, type AdminSettingsFormValues } from '../../lib'
import { marketplaceQueryKeys } from '../../query-keys'
import { MarketplaceUnavailableState } from '../marketplace-unavailable'

export interface AdminSettingsPageProps {
  /** Channel types the operator may whitelist, labelled for display. */
  channelTypeOptions: { value: number; label: string }[]
}

const DEFAULTS: AdminSettingsFormValues = {
  enabled: false,
  fee_rate: 0,
  pause_refund_after_seconds: 0,
  max_listings_per_seller: 1,
  max_package_quota: 1,
  max_package_duration_seconds: 1,
  custom_enabled: false,
  custom_hold_seconds: 0,
  custom_require_review: true,
  custom_seller_min_account_age_seconds: 0,
  custom_probe_interval_seconds: 0,
}

export function AdminSettingsPage(props: AdminSettingsPageProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [allowedTypes, setAllowedTypes] = useState<number[]>([])
  const [isSubmitting, setIsSubmitting] = useState(false)

  const query = useQuery({
    queryKey: marketplaceQueryKeys.adminSettings(),
    queryFn: async () => requireServerSuccess(await getAdminSettings()),
    meta: { errorToast: false },
    retry: (failureCount, error) => {
      if (isMarketplaceDisabledError(error)) return false
      return failureCount < 2
    },
  })

  const schema = useMemo(() => getAdminSettingsSchema(t), [t])
  const form = useForm<AdminSettingsFormValues>({
    resolver: zodResolver(schema) as unknown as Resolver<AdminSettingsFormValues>,
    defaultValues: DEFAULTS,
  })

  useEffect(() => {
    const settings = query.data?.data
    if (!settings) return
    setAllowedTypes(settings.allowed_channel_types ?? [])
    form.reset({
      enabled: settings.enabled,
      fee_rate: settings.fee_rate,
      pause_refund_after_seconds: settings.pause_refund_after_seconds,
      max_listings_per_seller: settings.max_listings_per_seller,
      max_package_quota: settings.max_package_quota,
      max_package_duration_seconds: settings.max_package_duration_seconds,
      custom_enabled: settings.custom_enabled,
      custom_hold_seconds: settings.custom_hold_seconds,
      custom_require_review: settings.custom_require_review,
      custom_seller_min_account_age_seconds:
        settings.custom_seller_min_account_age_seconds,
      custom_probe_interval_seconds: settings.custom_probe_interval_seconds,
    })
  }, [query.data, form])

  const onSubmit = async (values: AdminSettingsFormValues) => {
    setIsSubmitting(true)
    try {
      const res = await updateAdminSettings({
        ...values,
        allowed_channel_types: allowedTypes,
      })
      if (res.success) {
        toast.success(t(SUCCESS_MESSAGES.SETTINGS_SAVED))
        await queryClient.invalidateQueries({
          queryKey: marketplaceQueryKeys.adminSettings(),
        })
        // The enable switch is also reported by /api/status.
        await queryClient.invalidateQueries({ queryKey: ['status'] })
      } else {
        handleServerError(res, t(ERROR_MESSAGES.SETTINGS_SAVE_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.SETTINGS_SAVE_FAILED))
    } finally {
      setIsSubmitting(false)
    }
  }

  if (query.isError && isMarketplaceDisabledError(query.error)) {
    return (
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {t('Marketplace settings')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <MarketplaceUnavailableState />
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Marketplace settings')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <Form {...form}>
          <form
            onSubmit={form.handleSubmit(onSubmit)}
            className='max-w-3xl space-y-6'
          >
            <FormField
              control={form.control}
              name='enabled'
              render={({ field }) => (
                <FormItem className='flex flex-row items-center justify-between gap-3 rounded-lg border p-3'>
                  <div className='space-y-1'>
                    <FormLabel>{t('Enable the marketplace')}</FormLabel>
                    <FormDescription>
                      {t(
                        'While disabled every marketplace route returns 404 and the navigation entries stay hidden.'
                      )}
                    </FormDescription>
                  </div>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='fee_rate'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Platform fee rate')}</FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      type='number'
                      min={0}
                      max={1}
                      step='0.01'
                      onChange={(event) =>
                        field.onChange(
                          Number.parseFloat(event.target.value) || 0
                        )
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

            <FormItem>
              <FormLabel>{t('Allowed channel types')}</FormLabel>
              <FormControl>
                <MultiSelect
                  options={props.channelTypeOptions.map((option) => ({
                    label: option.label,
                    value: String(option.value),
                  }))}
                  selected={allowedTypes.map(String)}
                  onChange={(values) => setAllowedTypes(values.map(Number))}
                  placeholder={t('Select channel types')}
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Sellers may only upload channels of the selected types.'
                )}
              </FormDescription>
            </FormItem>

            <div className='grid gap-4 sm:grid-cols-2'>
              <NumberField
                control={form.control}
                name='max_listings_per_seller'
                label={t('Max listings per seller')}
              />
              <NumberField
                control={form.control}
                name='pause_refund_after_seconds'
                label={t('Auto refund after pause (seconds)')}
              />
              <NumberField
                control={form.control}
                name='max_package_duration_seconds'
                label={t('Max package validity (seconds)')}
              />
              <QuotaField
                control={form.control}
                name='max_package_quota'
                label={t('Max package quota ({{currency}})', {
                  currency: getCurrencyLabel(),
                })}
              />
            </div>

            <Button type='submit' disabled={isSubmitting}>
              {t('Save')}
            </Button>
          </form>
        </Form>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

/** Numeric field for a plain (non-quota) integer setting. */
function NumberField(props: {
  control: Control<AdminSettingsFormValues>
  name:
    | 'max_listings_per_seller'
    | 'pause_refund_after_seconds'
    | 'max_package_duration_seconds'
    | 'custom_hold_seconds'
    | 'custom_seller_min_account_age_seconds'
    | 'custom_probe_interval_seconds'
  label: string
}) {
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{props.label}</FormLabel>
          <FormControl>
            <Input
              {...field}
              type='number'
              min={0}
              onChange={(event) =>
                field.onChange(Number.parseInt(event.target.value, 10) || 0)
              }
            />
          </FormControl>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

/**
 * Quota limit entered as the configured display amount.
 *
 * The API stores quota units; the shared conversion keeps the displayed number
 * consistent with every other quota field in the console.
 */
function QuotaField(props: {
  control: Control<AdminSettingsFormValues>
  name: 'max_package_quota'
  label: string
}) {
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{props.label}</FormLabel>
          <FormControl>
            <Input
              value={quotaUnitsToDollars(Number(field.value ?? 0))}
              type='number'
              min={0}
              step='0.01'
              onChange={(event) =>
                field.onChange(
                  parseQuotaFromDollars(
                    Number.parseFloat(event.target.value) || 0
                  )
                )
              }
            />
          </FormControl>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
