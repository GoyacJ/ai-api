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
import { useFieldArray, useForm, type Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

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
import { getCurrencyLabel } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'

import { createSellerListing, updateSellerListing } from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import {
  DURATION_UNIT_OPTIONS,
  EMPTY_LISTING_FORM_VALUES,
  formValuesToListingInput,
  getListingFormSchema,
  listingToFormValues,
  parseModelList,
  type ListingFormValues,
  type ListingLimits,
} from '../../lib'
import type { SellerChannel, SellerListing } from '../../types'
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
export function SellerListingMutateDrawer(props: SellerListingMutateDrawerProps) {
  const { t } = useTranslation()
  const { triggerRefresh } = useSellerListings()
  const isEdit = Boolean(props.currentRow)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const currencyLabel = getCurrencyLabel()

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
                                  <SelectValue placeholder={t('Select model')} />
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
                    {t('Quota and price are entered in {{currency}}.', {
                      currency: currencyLabel,
                    })}
                  </p>
                </div>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() =>
                    packageFields.append({
                      id: `package-${packageFields.fields.length + 1}`,
                      quota: 0,
                      duration_value: 30,
                      duration_unit: 'days',
                      price: 0,
                    })
                  }
                >
                  <Plus className='size-4' aria-hidden='true' />
                  {t('Add package')}
                </Button>
              </header>

              {packageFields.fields.map((row, index) => (
                <div key={row.id} className='space-y-2 rounded-lg border p-3'>
                  <div className='grid gap-2 sm:grid-cols-2'>
                    <FormField
                      control={form.control}
                      name={`packages.${index}.id`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Package ID')}
                          </FormLabel>
                          <FormControl>
                            <Input {...field} className='font-mono text-xs' />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    <FormField
                      control={form.control}
                      name={`packages.${index}.quota`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Quota ({{currency}})', {
                              currency: currencyLabel,
                            })}
                          </FormLabel>
                          <FormControl>
                            <Input
                              {...field}
                              type='number'
                              min={0}
                              step='0.01'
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
                  <div className='grid gap-2 sm:grid-cols-[1fr_1fr_1fr_auto]'>
                    <FormField
                      control={form.control}
                      name={`packages.${index}.duration_value`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Validity')}
                          </FormLabel>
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
                      control={form.control}
                      name={`packages.${index}.duration_unit`}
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
                            <SelectTrigger className='w-full'>
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent alignItemWithTrigger={false}>
                              <SelectGroup>
                                {DURATION_UNIT_OPTIONS.map((option) => (
                                  <SelectItem
                                    key={option.value}
                                    value={option.value}
                                  >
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
                    <FormField
                      control={form.control}
                      name={`packages.${index}.price`}
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel className='text-xs'>
                            {t('Price ({{currency}})', {
                              currency: currencyLabel,
                            })}
                          </FormLabel>
                          <FormControl>
                            <Input
                              {...field}
                              type='number'
                              min={0}
                              step='0.01'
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
                    <div className='flex items-end justify-end'>
                      <Button
                        type='button'
                        variant='ghost'
                        size='icon-sm'
                        className='text-destructive hover:text-destructive'
                        aria-label={t('Remove package')}
                        disabled={packageFields.fields.length <= 1}
                        onClick={() => packageFields.remove(index)}
                      >
                        <Trash2 />
                      </Button>
                    </div>
                  </div>
                </div>
              ))}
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
