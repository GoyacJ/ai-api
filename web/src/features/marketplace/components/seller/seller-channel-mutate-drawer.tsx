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
import { KeyRound, ServerCog } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useForm, type Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { MultiSelect } from '@/components/multi-select'
import { TagInput } from '@/components/tag-input'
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
import { handleServerError } from '@/lib/handle-server-error'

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
 * The API only accepts `type`, `key`, `models` and `name`, so the form exposes
 * exactly those fields. On update the key is optional: the response only ever
 * carries a masked key, so a blank field means "keep the stored secret".
 */
export function SellerChannelMutateDrawer(props: SellerChannelMutateDrawerProps) {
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

  useEffect(() => {
    if (!open) return
    if (currentRow) {
      form.reset(channelToFormValues(currentRow))
      return
    }
    const firstType = props.allowedChannelTypes.at(0)?.value ?? 0
    form.reset({ ...CHANNEL_FORM_DEFAULTS, type: firstType })
  }, [open, currentRow, form, props.allowedChannelTypes])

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
            <FormField
              control={form.control}
              name='type'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Channel type')}</FormLabel>
                  <Select
                    items={props.allowedChannelTypes}
                    value={String(field.value)}
                    onValueChange={(value) => field.onChange(Number(value))}
                    disabled={isEdit}
                  >
                    <FormControl>
                      <SelectTrigger className='w-full'>
                        <SelectValue />
                      </SelectTrigger>
                    </FormControl>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectGroup>
                        {props.allowedChannelTypes.map((option) => (
                          <SelectItem
                            key={option.value}
                            value={String(option.value)}
                          >
                            {option.label}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                  <FormDescription>
                    {t('Only channel types enabled by the operator are listed.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='name'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Name')}</FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      placeholder={t('Channel name')}
                      autoComplete='off'
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='key'
              render={({ field }) => (
                <FormItem>
                  <FormLabel className='flex items-center gap-1.5'>
                    <KeyRound className='size-4' aria-hidden='true' />
                    {t('Channel key')}
                  </FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      type='password'
                      placeholder={
                        isEdit
                          ? t('Leave blank to keep the current key')
                          : t('Enter the upstream API key')
                      }
                      autoComplete='new-password'
                    />
                  </FormControl>
                  {isEdit && currentRow && (
                    <FormDescription>
                      {t('Current key: {{key}}', {
                        key: currentRow.key_masked || '-',
                      })}
                    </FormDescription>
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='models'
              render={({ field }) => (
                <FormItem>
                  <FormLabel className='flex items-center gap-1.5'>
                    <ServerCog className='size-4' aria-hidden='true' />
                    {t('Models')}
                  </FormLabel>
                  {props.modelOptions.length > 0 ? (
                    <FormControl>
                      <MultiSelect
                        options={props.modelOptions.map((model) => ({
                          label: model,
                          value: model,
                        }))}
                        selected={field.value}
                        onChange={field.onChange}
                        allowCreate
                        placeholder={t('Select models')}
                      />
                    </FormControl>
                  ) : (
                    // Without a fetched catalogue the seller still needs to
                    // enter the exact upstream model names.
                    <FormControl>
                      <TagInput
                        value={field.value}
                        onChange={field.onChange}
                        placeholder={t('One model per entry')}
                      />
                    </FormControl>
                  )}
                  <FormDescription>
                    {t(
                      'Every model listed here must pass a connectivity test before publishing.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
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
