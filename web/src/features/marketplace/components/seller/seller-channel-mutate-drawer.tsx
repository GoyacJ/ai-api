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
import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'
import { useForm, type Resolver } from 'react-hook-form'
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
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { getAllModels } from '@/features/channels/api'
import {
  ChannelKeyField,
  ChannelModelsField,
  ChannelNameField,
} from '@/features/channels/components/drawers/fields/channel-shared-fields'
import {
  ChannelBasicSection,
  ChannelModelsSection,
} from '@/features/channels/components/drawers/sections'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { createSellerChannel, updateSellerChannel } from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import {
  channelToFormValues,
  CHANNEL_FORM_DEFAULTS,
  getChannelFormSchema,
  type ChannelFormValues,
} from '../../lib'
import { useSellerChannels } from './seller-channels-provider'

export interface SellerChannelMutateDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Operator whitelist from the marketplace settings. */
  allowedChannelTypes: { value: number; label: string }[]
  /** Models the platform knows about, used for the multi-select options. */
  modelOptions: string[]
}

/**
 * Create/update a seller channel.
 *
 * The seller API (`/api/user/marketplace/channels`) accepts only `type`, `key`,
 * `models` and `name` on create, and only `key`, `models` and `name` on update.
 * `base_url` is rejected in phase one, and `model_mapping`, `param_override`,
 * `header_override`, `setting` and `status_code_mapping` are forbidden outright
 * (decision D9). The form therefore renders nothing the API would reject: it
 * reuses the admin drawer's shared field components for the controls both
 * paths need, and the admin-only sections of that drawer — provider picker,
 * base URL, groups, model mapping, overrides, multi-key and batch controls —
 * are simply absent on the seller path rather than disabled, so a seller can
 * never submit a field the API refuses.
 *
 * On update the key is optional: the response only ever carries a masked key,
 * so a blank field means "keep the stored secret".
 */
export function SellerChannelMutateDrawer(
  props: SellerChannelMutateDrawerProps
) {
  const { t } = useTranslation()
  const { open, setOpen, currentRow, triggerRefresh } = useSellerChannels()
  const isEdit = Boolean(currentRow)
  const [isSubmitting, setIsSubmitting] = useState(false)

  const schema = useMemo(
    () =>
      getChannelFormSchema(
        t,
        props.allowedChannelTypes.map((option) => option.value),
        !isEdit
      ),
    [t, props.allowedChannelTypes, isEdit]
  )

  const form = useForm<ChannelFormValues>({
    resolver: zodResolver(schema) as unknown as Resolver<ChannelFormValues>,
    defaultValues: CHANNEL_FORM_DEFAULTS,
  })

  // Same catalogue query the admin drawer uses, so both pickers list identical
  // upstream model names. The endpoint is readable by every authenticated user.
  const { data: catalogue } = useQuery({
    queryKey: ['channel_models'],
    queryFn: async () => requireServerSuccess(await getAllModels()),
    enabled: props.open,
    meta: { errorToast: false },
    staleTime: 5 * 60 * 1000,
  })

  useEffect(() => {
    if (!open) return
    if (currentRow) {
      form.reset(channelToFormValues(currentRow))
      return
    }
    const firstType = props.allowedChannelTypes.at(0)?.value ?? 0
    form.reset({ ...CHANNEL_FORM_DEFAULTS, type: firstType })
  }, [open, currentRow, form, props.allowedChannelTypes])

  // The picker offers the platform catalogue plus whatever the page already
  // resolved; anything already selected stays visible through the form value.
  const pickerOptions = useMemo(() => {
    const names = new Set<string>([
      ...(catalogue?.data?.map((model) => model.id).filter(Boolean) ?? []),
      ...props.modelOptions,
    ])
    return [...names].map((name) => ({ label: name, value: name }))
  }, [catalogue, props.modelOptions])

  const onSubmit = async (values: ChannelFormValues) => {
    setIsSubmitting(true)
    try {
      const models = values.models.join(',')
      const res =
        isEdit && currentRow
          ? await updateSellerChannel(currentRow.id, {
              name: values.name,
              models,
              ...(values.key.trim() !== '' ? { key: values.key } : {}),
            })
          : await createSellerChannel({
              type: values.type,
              key: values.key,
              models,
              name: values.name,
            })
      if (res.success) {
        toast.success(
          t(
            isEdit
              ? SUCCESS_MESSAGES.CHANNEL_UPDATED
              : SUCCESS_MESSAGES.CHANNEL_CREATED
          )
        )
        setOpen(null)
        triggerRefresh()
      } else {
        handleServerError(res, t(ERROR_MESSAGES.CHANNEL_SAVE_FAILED))
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.CHANNEL_SAVE_FAILED))
    } finally {
      setIsSubmitting(false)
    }
  }

  const currentType = form.watch('type')
  const currentModels = form.watch('models')

  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent className='flex h-dvh w-full flex-col gap-0 overflow-hidden p-0 sm:max-w-lg'>
        <SheetHeader className='border-b px-4 py-3 text-start sm:px-6 sm:py-4'>
          <SheetTitle>
            {isEdit ? t('Edit channel') : t('Add channel')}
          </SheetTitle>
          <SheetDescription>
            {t(
              'Channels are tested before a listing can be published, and the key is stored by the platform.'
            )}
          </SheetDescription>
        </SheetHeader>

        <Form {...form}>
          <form
            id='seller-channel-form'
            onSubmit={form.handleSubmit(onSubmit)}
            className='flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 py-4 sm:px-6'
          >
            <ChannelBasicSection>
              <FormField
                control={form.control}
                name='type'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Channel type')}</FormLabel>
                    <FormControl>
                      <MultiSelect
                        options={props.allowedChannelTypes.map((option) => ({
                          label: option.label,
                          value: String(option.value),
                        }))}
                        selected={[String(field.value)]}
                        onChange={(values) => {
                          const next = Number(values.at(-1))
                          if (Number.isFinite(next)) field.onChange(next)
                        }}
                        disabled={isEdit}
                        placeholder={t('Select channel types')}
                      />
                    </FormControl>
                    {isEdit ? (
                      <FormDescription>
                        {t(
                          'The channel type cannot be changed after creation.'
                        )}
                      </FormDescription>
                    ) : (
                      <FormDescription>
                        {t(
                          'Only channel types enabled by the operator are listed.'
                        )}
                      </FormDescription>
                    )}
                    <FormMessage />
                  </FormItem>
                )}
              />

              <ChannelNameField
                form={form}
                placeholder='Channel name'
                label='Name'
              />

              <ChannelKeyField
                form={form}
                isEditing={isEdit}
                descriptionActions={
                  isEdit && currentRow ? (
                    <span className='text-muted-foreground'>
                      {t('Current key: {{key}}', {
                        key: currentRow.key_masked || '-',
                      })}
                    </span>
                  ) : undefined
                }
              />
            </ChannelBasicSection>

            <ChannelModelsSection>
              <ChannelModelsField
                selection={currentModels}
                onChange={(values) => form.setValue('models', values)}
                options={pickerOptions}
                allowCreate
                required
                placeholder='Select models or add custom ones'
                description={t(
                  'Every model listed here must pass a connectivity test before publishing.'
                )}
              />
            </ChannelModelsSection>

            <p className='text-muted-foreground text-xs'>
              {t('Current:')}{' '}
              {props.allowedChannelTypes.find(
                (option) => option.value === currentType
              )?.label ?? `#${currentType}`}
            </p>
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
            form='seller-channel-form'
            disabled={isSubmitting}
          >
            {t('Save')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
