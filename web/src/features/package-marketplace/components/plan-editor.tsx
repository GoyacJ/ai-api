import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ImagePlus, Trash2 } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import { Dialog } from '@/components/dialog'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'
import { getLobeIcon } from '@/lib/lobe-icon'

import { packageQueryKeys, savePackagePlan } from '../api'
import {
  packagePlanDefaults,
  packagePlanFormSchema,
  packagePlanPayload,
  syncPlanModelPrices,
  type PackagePlanForm,
} from '../lib/plan-form'
import type { OwnedPackageChannel, PackagePlan } from '../types'

/** The backend rejects larger covers; refuse them before the request. */
const MAX_COVER_BYTES = 2 * 1024 * 1024

/**
 * Create or edit a personal package.
 *
 * The editor binds one personal channel and sells either an amount quota or a
 * service window. Models come from the channel itself, each selected model
 * carries its own input/output price, endpoints are derived server-side from
 * the channel, and the validity is a start/end window rather than a second
 * count.
 */
export function PlanEditor(props: {
  plan?: PackagePlan
  channels: OwnedPackageChannel[]
  modelIcons?: Record<string, string>
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const fileRef = useRef<HTMLInputElement>(null)
  const [coverChanged, setCoverChanged] = useState(false)
  const form = useForm<PackagePlanForm>({
    resolver: zodResolver(packagePlanFormSchema),
    defaultValues: packagePlanDefaults(props.plan),
  })
  const mode = form.watch('mode')
  const channelId = form.watch('channel_id')
  const models = form.watch('models')
  const modelPrices = form.watch('model_prices')
  const coverImage = form.watch('cover_image')
  const channel = props.channels.find((item) => item.id === channelId)
  const channelModels = useMemo(
    () =>
      (channel?.models ?? '')
        .split(',')
        .map((name) => name.trim())
        .filter(Boolean),
    [channel]
  )
  const planCoverUrl =
    props.plan?.has_cover && !coverChanged
      ? `/api/user/plans/${props.plan.id}/cover`
      : coverImage
  const mutation = useMutation({
    mutationFn: (values: PackagePlanForm) =>
      savePackagePlan(
        packagePlanPayload(values, props.plan?.version, coverChanged),
        props.plan?.id
      ),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: packageQueryKeys.all })
      props.onClose()
    },
    onError: (error) => handleServerError(error),
  })

  // A model must belong to the selected channel, so switching channels drops the
  // selections (and their price rows) the new channel cannot serve.
  useEffect(() => {
    if (!channel) return
    const current = form.getValues('models')
    const keep = current.filter((name) => channelModels.includes(name))
    if (keep.join('\u0000') === current.join('\u0000')) return
    form.setValue('models', keep, { shouldValidate: true })
    form.setValue(
      'model_prices',
      syncPlanModelPrices(form.getValues('model_prices'), keep),
      { shouldValidate: true }
    )
  }, [channel, channelModels, form])

  const selectModels = (values: string[]) => {
    form.setValue('models', values, { shouldValidate: true })
    form.setValue(
      'model_prices',
      syncPlanModelPrices(form.getValues('model_prices'), values),
      { shouldValidate: true }
    )
  }

  const handleCoverFile = (event: React.ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    event.target.value = ''
    if (!file) return
    if (!/^image\/(png|jpeg|webp|gif)$/.test(file.type)) {
      toast.error(t('Choose a PNG, JPEG, WebP or GIF image.'))
      return
    }
    if (file.size > MAX_COVER_BYTES) {
      toast.error(t('Image must not exceed 2 MB'))
      return
    }
    const reader = new FileReader()
    reader.addEventListener('load', () => {
      if (typeof reader.result !== 'string') return
      form.setValue('cover_image', reader.result, { shouldValidate: true })
      setCoverChanged(true)
    })
    reader.readAsDataURL(file)
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.onClose()
      }}
      title={props.plan ? t('Edit Plan') : t('Create Plan')}
      description={t(
        'One channel per plan. Published changes apply only to new purchases.'
      )}
      contentClassName='sm:max-w-3xl'
      footer={
        <>
          <Button
            variant='outline'
            disabled={mutation.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='submit'
            form='package-plan-form'
            disabled={mutation.isPending || props.channels.length === 0}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      <form
        id='package-plan-form'
        onSubmit={form.handleSubmit((values) => mutation.mutate(values))}
        className='grid gap-4'
      >
        <div className='grid gap-4 sm:grid-cols-[minmax(0,1fr)_12rem]'>
          <div className='space-y-2'>
            <Label htmlFor='plan-title'>{t('Title')}</Label>
            <Input
              id='plan-title'
              {...form.register('title')}
              aria-invalid={!!form.formState.errors.title}
            />
          </div>
          <div className='space-y-2'>
            <span className='text-sm leading-none font-medium'>
              {t('Cover image')}
            </span>
            <div className='flex items-center gap-2'>
              <div className='bg-muted flex h-16 w-24 shrink-0 items-center justify-center overflow-hidden rounded-md border'>
                {planCoverUrl ? (
                  <img
                    src={planCoverUrl}
                    alt=''
                    className='h-full w-full object-cover'
                  />
                ) : (
                  <span className='text-muted-foreground px-2 text-center text-xs'>
                    {t('Model icons')}
                  </span>
                )}
              </div>
              <input
                ref={fileRef}
                type='file'
                accept='image/png,image/jpeg,image/webp,image/gif'
                className='hidden'
                onChange={handleCoverFile}
              />
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => fileRef.current?.click()}
              >
                <ImagePlus aria-hidden='true' className='size-4' />
                {t('Upload')}
              </Button>
              {planCoverUrl && (
                <Button
                  type='button'
                  size='sm'
                  variant='ghost'
                  aria-label={t('Remove cover image')}
                  onClick={() => {
                    form.setValue('cover_image', '')
                    setCoverChanged(true)
                  }}
                >
                  <Trash2 aria-hidden='true' className='size-4' />
                </Button>
              )}
            </div>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Without a cover, the package shows the icons of its models.'
              )}
            </p>
          </div>
        </div>
        <div className='space-y-2'>
          <Label htmlFor='plan-description'>{t('Description')}</Label>
          <Textarea id='plan-description' {...form.register('description')} />
        </div>
        <div className='space-y-2'>
          <Label htmlFor='plan-channel'>{t('My Channels')}</Label>
          <NativeSelect
            id='plan-channel'
            {...form.register('channel_id', { valueAsNumber: true })}
            disabled={!!props.plan}
            aria-invalid={!!form.formState.errors.channel_id}
          >
            <NativeSelectOption value={0}>
              {t('Select channel')}
            </NativeSelectOption>
            {props.channels.map((item) => (
              <NativeSelectOption key={item.id} value={item.id}>
                {item.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        {props.channels.length === 0 && (
          <p role='status'>
            {t('Create a personal channel before creating a plan.')}
          </p>
        )}
        <div className='space-y-2'>
          <Label htmlFor='plan-models'>{t('Models')}</Label>
          <MultiSelect
            id='plan-models'
            options={channelModels.map((name) => ({
              label: name,
              value: name,
              icon: props.modelIcons?.[name]
                ? getLobeIcon(props.modelIcons[name], 16)
                : undefined,
            }))}
            selected={models}
            onChange={selectModels}
          />
        </div>
        {models.length > 0 && (
          <fieldset className='space-y-2'>
            <legend className='text-sm font-medium'>
              {mode === 'quota'
                ? t('Model prices (USD per 1M tokens)')
                : t('Models included in this package')}
            </legend>
            <div className='grid gap-2'>
              {models.map((name) => {
                const index = modelPrices.findIndex(
                  (item) => item.model === name
                )
                return (
                  <div
                    key={name}
                    className='flex flex-wrap items-center gap-2 rounded-md border p-2'
                  >
                    <span className='flex min-w-0 flex-1 items-center gap-2 text-sm'>
                      {props.modelIcons?.[name]
                        ? getLobeIcon(props.modelIcons[name], 18)
                        : getLobeIcon(name.split('/').at(-1) ?? name, 18)}
                      <span className='truncate'>{name}</span>
                    </span>
                    {mode === 'quota' && index >= 0 && (
                      <>
                        <span className='text-muted-foreground text-xs'>
                          {t('Input price')}
                        </span>
                        <Input
                          type='number'
                          min={0}
                          step='any'
                          className='w-24'
                          aria-label={t('{{model}} input price', {
                            model: name,
                          })}
                          {...form.register(
                            `model_prices.${index}.input_price`,
                            { valueAsNumber: true }
                          )}
                        />
                        <span className='text-muted-foreground text-xs'>
                          {t('Output price')}
                        </span>
                        <Input
                          type='number'
                          min={0}
                          step='any'
                          className='w-24'
                          aria-label={t('{{model}} output price', {
                            model: name,
                          })}
                          {...form.register(
                            `model_prices.${index}.output_price`,
                            { valueAsNumber: true }
                          )}
                        />
                      </>
                    )}
                  </div>
                )
              })}
            </div>
            {mode === 'quota' && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Input and output prices apply only to this plan and are frozen for every purchase.'
                )}
              </p>
            )}
            {form.formState.errors.model_prices && (
              <p role='alert' className='text-destructive text-sm'>
                {form.formState.errors.model_prices.message}
              </p>
            )}
          </fieldset>
        )}
        <div className='space-y-2'>
          <Label htmlFor='plan-mode'>{t('Package type')}</Label>
          <NativeSelect id='plan-mode' {...form.register('mode')}>
            <NativeSelectOption value='quota'>
              {t('Quota package')}
            </NativeSelectOption>
            <NativeSelectOption value='time'>
              {t('Time package')}
            </NativeSelectOption>
          </NativeSelect>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Token-quantity packages are no longer offered. Quota packages sell platform units, time packages sell the service window.'
            )}
          </p>
        </div>
        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='space-y-2'>
            <Label>{t('Start time')}</Label>
            <DateTimePicker
              value={
                form.watch('service_start_time') > 0
                  ? new Date(form.watch('service_start_time') * 1000)
                  : undefined
              }
              onChange={(date) =>
                form.setValue(
                  'service_start_time',
                  date ? Math.floor(date.getTime() / 1000) : 0,
                  { shouldValidate: true }
                )
              }
            />
            {form.formState.errors.service_start_time && (
              <p role='alert' className='text-destructive text-sm'>
                {form.formState.errors.service_start_time.message}
              </p>
            )}
          </div>
          <div className='space-y-2'>
            <Label>{t('End time')}</Label>
            <DateTimePicker
              value={
                form.watch('service_end_time') > 0
                  ? new Date(form.watch('service_end_time') * 1000)
                  : undefined
              }
              onChange={(date) =>
                form.setValue(
                  'service_end_time',
                  date ? Math.floor(date.getTime() / 1000) : 0,
                  { shouldValidate: true }
                )
              }
            />
            {form.formState.errors.service_end_time && (
              <p role='alert' className='text-destructive text-sm'>
                {form.formState.errors.service_end_time.message}
              </p>
            )}
          </div>
        </div>
        <div className='grid gap-4 sm:grid-cols-2'>
          {mode === 'quota' && (
            <>
              <div className='space-y-2'>
                <Label htmlFor='plan-total_amount'>
                  {t('Quota (platform units)')}
                </Label>
                <Input
                  id='plan-total_amount'
                  type='number'
                  step='1'
                  {...form.register('total_amount', { valueAsNumber: true })}
                  aria-invalid={!!form.formState.errors.total_amount}
                />
              </div>
              <div className='space-y-2'>
                <Label htmlFor='plan-billing_multiplier'>
                  {t('Billing multiplier')}
                </Label>
                <Input
                  id='plan-billing_multiplier'
                  type='number'
                  step='any'
                  {...form.register('billing_multiplier', {
                    valueAsNumber: true,
                  })}
                  aria-invalid={!!form.formState.errors.billing_multiplier}
                />
              </div>
            </>
          )}
          <div className='space-y-2'>
            <Label htmlFor='plan-quantity'>{t('Quantity for sale')}</Label>
            <Input
              id='plan-quantity'
              type='number'
              min={0}
              step='1'
              {...form.register('quantity', { valueAsNumber: true })}
              aria-invalid={!!form.formState.errors.quantity}
            />
            <p className='text-muted-foreground text-xs'>
              {t('How many buyers may purchase this package. 0 means no limit.')}
            </p>
          </div>
          <div className='space-y-2'>
            <Label htmlFor='plan-price_amount'>{t('Price (USD)')}</Label>
            <Input
              id='plan-price_amount'
              type='number'
              step='any'
              {...form.register('price_amount', { valueAsNumber: true })}
              aria-invalid={!!form.formState.errors.price_amount}
            />
          </div>
          <div className='space-y-2'>
            <Label htmlFor='plan-max_requests_per_minute'>
              {t('Requests per minute')}
            </Label>
            <Input
              id='plan-max_requests_per_minute'
              type='number'
              min={0}
              step='1'
              {...form.register('max_requests_per_minute', {
                valueAsNumber: true,
              })}
            />
          </div>
          <div className='space-y-2'>
            <Label htmlFor='plan-max_concurrency'>
              {t('Max concurrency')}
            </Label>
            <Input
              id='plan-max_concurrency'
              type='number'
              min={0}
              step='1'
              {...form.register('max_concurrency', { valueAsNumber: true })}
            />
          </div>
        </div>
        {Object.keys(form.formState.errors).length > 0 && (
          <p role='alert' className='text-destructive text-sm'>
            {t('Check the plan fields before saving.')}
          </p>
        )}
        {mutation.isError && (
          <p role='alert' className='text-destructive text-sm'>
            {t(
              'The plan was not saved. Your changes are kept; refresh the list if its version changed.'
            )}
          </p>
        )}
      </form>
    </Dialog>
  )
}
