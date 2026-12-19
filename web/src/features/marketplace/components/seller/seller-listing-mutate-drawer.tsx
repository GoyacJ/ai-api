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
import { Boxes, Plus, Trash2 } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import {
  useFieldArray,
  useForm,
  type Resolver,
  type UseFormReturn,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { MultiSelect } from '@/components/multi-select'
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
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyLabel } from '@/lib/currency'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import { createSellerListing, updateSellerListing } from '../../api'
import {
  endpointLabel,
  ERROR_MESSAGES,
  PACKAGE_MODE,
  PACKAGE_MODE_CONFIG,
  PACKAGE_MODE_OPTIONS,
  resolvePackageMode,
  SUCCESS_MESSAGES,
} from '../../constants'
import { useSellableEndpoints } from '../../hooks/use-sellable-endpoints'
import {
  DURATION_UNIT_OPTIONS,
  EMPTY_LISTING_FORM_VALUES,
  emptyPackageFormValues,
  formatPackageQuantity,
  formValuesToListingInput,
  formValuesToPackage,
  getListingFormSchema,
  listingToFormValues,
  PACKAGE_FORM_MODE_FIELDS,
  parseModelList,
  type ListingFormValues,
  type ListingLimits,
} from '../../lib'
import type {
  MarketplacePackageMode,
  SellerChannel,
  SellerListing,
} from '../../types'
import { ListingEndpointEligibility } from '../listing-endpoint-eligibility'
import { PackageModeBadge } from '../package-summary'
import { useSellerListings } from './seller-listings-provider'

export interface SellerListingMutateDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: SellerListing
  channels: SellerChannel[]
  limits: ListingLimits
}

/**
 * Create/edit a listing: channel, title, per-model prices and packages.
 *
 * Prices are USD per 1M tokens; package quota and price are entered as the
 * configured display amount and converted back to quota units on submit.
 */
export function SellerListingMutateDrawer(
  props: SellerListingMutateDrawerProps
) {
  const { t } = useTranslation()
  const { triggerRefresh } = useSellerListings()
  const isEdit = Boolean(props.currentRow)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const currencyLabel = getCurrencyLabel()
  // The seller needs to see which endpoints a token package cannot sell before
  // building one; the same component warns the buyer on the listing detail page.
  const { endpoints: sellableEndpoints } = useSellableEndpoints()

  const schema = useMemo(
    () => getListingFormSchema(t, props.limits),
    [t, props.limits]
  )
  const form = useForm<ListingFormValues>({
    resolver: zodResolver(schema) as unknown as Resolver<ListingFormValues>,
    defaultValues: EMPTY_LISTING_FORM_VALUES,
  })

  const modelFields = useFieldArray({ control: form.control, name: 'models' })
  const packageFields = useFieldArray({
    control: form.control,
    name: 'packages',
  })

  const selectedChannelId = form.watch('channel_id')
  const selectedChannel = props.channels.find(
    (channel) => channel.id === selectedChannelId
  )
  const channelModelOptions = useMemo(
    () => parseModelList(selectedChannel?.models),
    [selectedChannel]
  )

  useEffect(() => {
    if (!props.open) return
    if (props.currentRow) {
      form.reset(listingToFormValues(props.currentRow))
      return
    }
    form.reset({
      ...EMPTY_LISTING_FORM_VALUES,
      channel_id: props.channels.at(0)?.id ?? 0,
    })
  }, [props.open, props.currentRow, props.channels, form])

  const onSubmit = async (values: ListingFormValues) => {
    setIsSubmitting(true)
    try {
      const payload = formValuesToListingInput(values)
      const res =
        isEdit && props.currentRow
          ? await updateSellerListing(props.currentRow.id, payload)
          : await createSellerListing(payload)
      if (res.success) {
        toast.success(
          t(
            isEdit
              ? SUCCESS_MESSAGES.LISTING_UPDATED
              : SUCCESS_MESSAGES.LISTING_CREATED
          )
        )
        props.onOpenChange(false)
        triggerRefresh()
      } else {
        handleServerError(res, t(ERROR_MESSAGES.LISTING_SAVE_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.LISTING_SAVE_FAILED))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent className='flex h-dvh w-full flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl'>
        <SheetHeader className='border-b px-4 py-3 text-start sm:px-6 sm:py-4'>
          <SheetTitle>
            {isEdit ? t('Edit listing') : t('Create listing')}
          </SheetTitle>
          <SheetDescription>
            {t(
              'Prices are USD per 1M tokens. Package quota and price use the configured display currency.'
            )}
          </SheetDescription>
        </SheetHeader>

        <Form {...form}>
          <form
            id='seller-listing-form'
            onSubmit={form.handleSubmit(onSubmit)}
            className='flex min-h-0 flex-1 flex-col gap-6 overflow-y-auto px-4 py-4 sm:px-6'
          >
            <FormField
              control={form.control}
              name='channel_id'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Channel')}</FormLabel>
                  <Select
                    items={props.channels.map((channel) => ({
                      value: String(channel.id),
                      label: channel.name,
                    }))}
                    value={String(field.value || '')}
                    onValueChange={(value) => field.onChange(Number(value))}
                    disabled={isEdit}
                  >
                    <FormControl>
                      <SelectTrigger className='w-full'>
                        <SelectValue placeholder={t('Select a channel')} />
                      </SelectTrigger>
                    </FormControl>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectGroup>
                        {props.channels.map((channel) => (
                          <SelectItem
                            key={channel.id}
                            value={String(channel.id)}
                          >
                            {channel.name}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                  <FormDescription>
                    {t(
                      'A channel can only be attached to one listing. Editing prices is allowed for any status.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='title'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Title')}</FormLabel>
                  <FormControl>
                    <Input {...field} placeholder={t('Listing title')} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='description'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Description')}</FormLabel>
                  <FormControl>
                    <Textarea
                      {...field}
                      rows={3}
                      placeholder={t('Describe what the buyer gets')}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />

            <section className='space-y-3'>
              <header className='flex items-center justify-between gap-3'>
                <div className='min-w-0'>
                  <h3 className='flex items-center gap-1.5 text-sm font-semibold'>
                    <Boxes className='size-4' aria-hidden='true' />
                    {t('Model pricing')}
                  </h3>
                  <p className='text-muted-foreground text-xs'>
                    {t('Prices are USD per 1M tokens.')}
                  </p>
                </div>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() =>
                    modelFields.append({
                      model: '',
                      input_price: 0,
                      output_price: 0,
                    })
                  }
                >
                  <Plus className='size-4' aria-hidden='true' />
                  {t('Add model')}
                </Button>
              </header>

              {modelFields.fields.map((row, index) => (
                <div
                  key={row.id}
                  className='grid gap-2 rounded-lg border p-3 sm:grid-cols-[1fr_auto]'
                >
                  <div className='grid gap-2 sm:grid-cols-3'>
                    <FormField
                      control={form.control}
                      name={`models.${index}.model`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Model')}
                          </FormLabel>
                          <FormControl>
                            {channelModelOptions.length > 0 ? (
                              <Select
                                items={channelModelOptions.map((model) => ({
                                  value: model,
                                  label: model,
                                }))}
                                value={field.value}
                                onValueChange={field.onChange}
                              >
                                <SelectTrigger className='w-full'>
                                  <SelectValue
                                    placeholder={t('Select model')}
                                  />
                                </SelectTrigger>
                                <SelectContent alignItemWithTrigger={false}>
                                  <SelectGroup>
                                    {channelModelOptions.map((model) => (
                                      <SelectItem key={model} value={model}>
                                        {model}
                                      </SelectItem>
                                    ))}
                                  </SelectGroup>
                                </SelectContent>
                              </Select>
                            ) : (
                              <Input
                                {...field}
                                placeholder={t('Model name')}
                                className='font-mono text-xs'
                              />
                            )}
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    <FormField
                      control={form.control}
                      name={`models.${index}.input_price`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Input price')}
                          </FormLabel>
                          <FormControl>
                            <Input
                              {...field}
                              type='number'
                              min={0}
                              step='0.0001'
                              onChange={(event) =>
                                field.onChange(
                                  Number.parseFloat(event.target.value) || 0
                                )
                              }
                            />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    <FormField
                      control={form.control}
                      name={`models.${index}.output_price`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Output price')}
                          </FormLabel>
                          <FormControl>
                            <Input
                              {...field}
                              type='number'
                              min={0}
                              step='0.0001'
                              onChange={(event) =>
                                field.onChange(
                                  Number.parseFloat(event.target.value) || 0
                                )
                              }
                            />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                  </div>
                  <div className='flex items-end justify-end'>
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon-sm'
                      className='text-destructive hover:text-destructive'
                      aria-label={t('Remove model')}
                      disabled={modelFields.fields.length <= 1}
                      onClick={() => modelFields.remove(index)}
                    >
                      <Trash2 />
                    </Button>
                  </div>
                </div>
              ))}
              {form.formState.errors.models?.root?.message && (
                <p className='text-destructive text-xs' role='alert'>
                  {form.formState.errors.models.root.message}
                </p>
              )}
            </section>

            <section className='space-y-3'>
              <header className='flex items-center justify-between gap-3'>
                <div className='min-w-0'>
                  <h3 className='text-sm font-semibold'>{t('Packages')}</h3>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Pick a mode per package: a legacy quota allowance, a fixed token total with no expiry, or a validity period with unlimited tokens. Only the price is entered in {{currency}}.',
                      { currency: currencyLabel }
                    )}
                  </p>
                </div>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() =>
                    packageFields.append(
                      emptyPackageFormValues(
                        'quota',
                        packageFields.fields.length + 1
                      )
                    )
                  }
                >
                  <Plus className='size-4' aria-hidden='true' />
                  {t('Add package')}
                </Button>
              </header>

              {packageFields.fields.map((row, index) => (
                <PackageFields
                  key={row.id}
                  form={form}
                  index={index}
                  currencyLabel={currencyLabel}
                  canRemove={packageFields.fields.length > 1}
                  onRemove={() => packageFields.remove(index)}
                />
              ))}
              <FormField
                control={form.control}
                name='endpoints'
                render={({ field }) => {
                  // Only endpoints that can actually be verified before sale are
                  // offered: an unverifiable endpoint cannot be published, so
                  // listing it in the selector would only produce a refusal.
                  const options = sellableEndpoints
                    .filter((entry) => entry.modes.length > 0)
                    .map((entry) => ({
                      value: entry.endpoint,
                      label: t(endpointLabel(entry.endpoint)),
                    }))
                  return (
                    <FormItem>
                      <FormLabel>{t('Endpoints for sale')}</FormLabel>
                      <FormControl>
                        <MultiSelect
                          options={options}
                          selected={field.value ?? []}
                          onChange={(values) => field.onChange(values)}
                          placeholder={t('Select endpoints')}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Publish tests each selected endpoint against your channel. Leave empty to sell the default text endpoints.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )
                }}
              />
              <ListingEndpointEligibility endpoints={sellableEndpoints} />
              {form.formState.errors.packages?.root?.message && (
                <p className='text-destructive text-xs' role='alert'>
                  {form.formState.errors.packages.root.message}
                </p>
              )}
            </section>
          </form>
        </Form>

        <SheetFooter className='border-t px-4 py-3 sm:px-6 sm:py-4'>
          <SheetClose
            render={<Button variant='outline' disabled={isSubmitting} />}
          >
            {t('Cancel')}
          </SheetClose>
          <Button
            type='submit'
            form='seller-listing-form'
            disabled={isSubmitting}
          >
            {t('Save')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}

/**
 * One package, restricted to the fields of its mode.
 *
 * Switching the mode also clears the fields of the mode being left, so a
 * package can never submit a quota and a token total at the same time. Token
 * totals and validity seconds are counts, not money, and are entered verbatim;
 * only the legacy quota, the price and the currency-labelled fields go through
 * the display-amount conversion.
 */
function PackageFields(props: {
  form: UseFormReturn<ListingFormValues>
  index: number
  currencyLabel: string
  canRemove: boolean
  onRemove: () => void
}) {
  const { t, i18n } = useTranslation()
  const control = props.form.control
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const mode = props.form.watch(`packages.${props.index}.mode`)
  const activeMode = resolvePackageMode(mode)

  /**
   * Switching mode resets the package to that mode's blank shape: the previous
   * mode's quantities must not survive, or the server would receive a package
   * that sets two units at once.
   */
  const handleModeChange = (next: MarketplacePackageMode) => {
    const blank = emptyPackageFormValues(next, props.index + 1)
    for (const key of PACKAGE_FORM_MODE_FIELDS) {
      props.form.setValue(`packages.${props.index}.${key}`, blank[key], {
        shouldValidate: false,
      })
    }
  }

  // Live preview of what the buyer will see, in the unit this mode sells.
  const draft = formValuesToPackage(props.form.watch(`packages.${props.index}`))
  const previewQuantity = formatPackageQuantity(draft, t, locale)
  const previewPrice = formatQuota(draft.price)

  return (
    <div className='space-y-2 rounded-lg border p-3'>
      <div className='grid gap-2 sm:grid-cols-[1fr_1fr_auto]'>
        <FormField
          control={control}
          name={`packages.${props.index}.id`}
          render={({ field }) => (
            <FormItem>
              <FormLabel className='text-xs'>{t('Package ID')}</FormLabel>
              <FormControl>
                <Input {...field} className='font-mono text-xs' />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={control}
          name={`packages.${props.index}.mode`}
          render={({ field }) => (
            <FormItem>
              <FormLabel className='text-xs'>{t('Package type')}</FormLabel>
              <Select
                items={PACKAGE_MODE_OPTIONS.map((option) => ({
                  value: option.value,
                  label: t(option.label),
                }))}
                value={field.value}
                onValueChange={(value) => {
                  const next = resolvePackageMode(String(value))
                  field.onChange(next)
                  handleModeChange(next)
                }}
              >
                <FormControl>
                  <SelectTrigger className='w-full'>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {PACKAGE_MODE_OPTIONS.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {t(option.label)}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FormMessage />
            </FormItem>
          )}
        />
        <div className='flex items-end justify-end'>
          <Button
            type='button'
            variant='ghost'
            size='icon-sm'
            className='text-destructive hover:text-destructive'
            aria-label={t('Remove package')}
            disabled={!props.canRemove}
            onClick={props.onRemove}
          >
            <Trash2 />
          </Button>
        </div>
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(PACKAGE_MODE_CONFIG[activeMode].description)}
      </p>

      <div className='grid gap-2 sm:grid-cols-[1fr_1fr_auto]'>
        {activeMode === PACKAGE_MODE.QUOTA && (
          <FormField
            control={control}
            name={`packages.${props.index}.quota`}
            render={({ field }) => (
              <FormItem>
                <FormLabel className='text-xs'>
                  {t('Quota ({{currency}})', { currency: props.currencyLabel })}
                </FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    min={0}
                    step='0.01'
                    onChange={(event) =>
                      field.onChange(Number.parseFloat(event.target.value) || 0)
                    }
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        )}
        {activeMode === PACKAGE_MODE.TOKENS && (
          <FormField
            control={control}
            name={`packages.${props.index}.total_tokens`}
            render={({ field }) => (
              <FormItem>
                <FormLabel className='text-xs'>{t('Total tokens')}</FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    min={1}
                    step={1}
                    onChange={(event) =>
                      field.onChange(
                        Number.parseInt(event.target.value, 10) || 0
                      )
                    }
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        )}
        {activeMode === PACKAGE_MODE.TIME && (
          <>
            <FormField
              control={control}
              name={`packages.${props.index}.max_requests_per_minute`}
              render={({ field }) => (
                <FormItem>
                  <FormLabel className='text-xs'>
                    {t('Max requests per minute')}
                  </FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      type='number'
                      min={0}
                      step={1}
                      onChange={(event) =>
                        field.onChange(
                          Number.parseInt(event.target.value, 10) || 0
                        )
                      }
                    />
                  </FormControl>
                  <FormDescription>
                    {t('0 means no per-order limit.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={control}
              name={`packages.${props.index}.max_concurrency`}
              render={({ field }) => (
                <FormItem>
                  <FormLabel className='text-xs'>
                    {t('Max concurrency')}
                  </FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      type='number'
                      min={0}
                      step={1}
                      onChange={(event) =>
                        field.onChange(
                          Number.parseInt(event.target.value, 10) || 0
                        )
                      }
                    />
                  </FormControl>
                  <FormDescription>
                    {t('0 means no per-order limit.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </>
        )}
      </div>

      {activeMode !== PACKAGE_MODE.TOKENS && (
        <div className='grid gap-2 sm:grid-cols-[1fr_1fr]'>
          <FormField
            control={control}
            name={`packages.${props.index}.duration_value`}
            render={({ field }) => (
              <FormItem>
                <FormLabel className='text-xs'>{t('Validity')}</FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    min={1}
                    onChange={(event) =>
                      field.onChange(
                        Number.parseInt(event.target.value, 10) || 0
                      )
                    }
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={control}
            name={`packages.${props.index}.duration_unit`}
            render={({ field }) => (
              <FormItem>
                <FormLabel className='text-xs'>{t('Unit')}</FormLabel>
                <Select
                  items={DURATION_UNIT_OPTIONS.map((option) => ({
                    value: option.value,
                    label: t(option.label),
                  }))}
                  value={field.value}
                  onValueChange={field.onChange}
                >
                  <FormControl>
                    <SelectTrigger className='w-full'>
                      <SelectValue />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      {DURATION_UNIT_OPTIONS.map((option) => (
                        <SelectItem key={option.value} value={option.value}>
                          {t(option.label)}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormMessage />
              </FormItem>
            )}
          />
        </div>
      )}

      <FormField
        control={control}
        name={`packages.${props.index}.price`}
        render={({ field }) => (
          <FormItem>
            <FormLabel className='text-xs'>
              {t('Price ({{currency}})', { currency: props.currencyLabel })}
            </FormLabel>
            <FormControl>
              <Input
                {...field}
                type='number'
                min={0}
                step='0.01'
                onChange={(event) =>
                  field.onChange(Number.parseFloat(event.target.value) || 0)
                }
              />
            </FormControl>
            <FormDescription>
              {t(
                'Charged once from the buyer wallet when the package is purchased.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <div className='bg-muted/40 rounded-md border px-3 py-2'>
        <p className='text-muted-foreground text-xs'>{t('Buyer sees')}</p>
        <p className='flex flex-wrap items-center gap-2 text-sm'>
          <PackageModeBadge mode={activeMode} />
          <span className='font-medium tabular-nums'>{previewQuantity}</span>
          <span className='text-muted-foreground'>·</span>
          <span className='font-semibold tabular-nums'>{previewPrice}</span>
        </p>
      </div>
    </div>
  )
}

/**
 * Show which endpoints each package mode can serve, straight from the server.
 *
 * A tokens package is metered in normalized tokens, so endpoints without a token
 * count are refused per request. Rendering the server's own list keeps the seller
 * form and the runtime gate in step, instead of letting a seller build a package
 * that fails on the buyer's first call.
 */
