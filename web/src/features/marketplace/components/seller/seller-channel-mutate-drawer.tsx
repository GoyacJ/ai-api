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
import {
  ArrowLeft,
  ChevronDown,
  Copy,
  Eraser,
  FileText,
  Loader2,
  Server,
  Settings,
  Sparkles,
} from 'lucide-react'
import {
  type ComponentProps,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import {
  useForm,
  type Resolver,
  type SubmitErrorHandler,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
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
import { IconBadge } from '@/components/ui/icon-badge'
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
import { getAllModels } from '@/features/channels/api'
import { ChannelTypeLogo } from '@/features/channels/components/channel-type-badge'
import { ConfigureModelsDialog } from '@/features/channels/components/dialogs/configure-models-dialog'
import { FetchModelsDialog } from '@/features/channels/components/dialogs/fetch-models-dialog'
import { ChannelProviderPicker } from '@/features/channels/components/drawers/channel-provider-picker'
import {
  ChannelKeyField,
  ChannelModelsField,
  ChannelNameField,
} from '@/features/channels/components/drawers/fields/channel-shared-fields'
import {
  ChannelBasicSection,
  ChannelModelsSection,
} from '@/features/channels/components/drawers/sections'
import {
  CHANNEL_TYPE_OPTIONS,
  CHANNEL_TYPE_TASK_PLUGIN,
  FIELD_DESCRIPTIONS,
  FIELD_PLACEHOLDERS,
} from '@/features/channels/constants'
import { getKeyPromptForType } from '@/features/channels/lib'
import type { ChannelProviderTarget } from '@/features/channels/lib/channel-configuration'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { handleServerError } from '@/lib/handle-server-error'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  createSellerChannel,
  fetchSellerChannelDraftModels,
  fetchSellerChannelModels,
  updateSellerChannel,
} from '../../api'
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
  /** Models the platform knows about, used for the multi-select options. */
  modelOptions: string[]
}

/**
 * Create/update a seller channel.
 *
 * The seller API accepts `upstream_mode` and `base_url` for custom channels on
 * create; mode and base URL remain immutable on update. Model mapping,
 * overrides, setting and status-code mapping remain forbidden (D9), so the form
 * renders nothing those APIs reject.
 * the admin-only parts of the administrator drawer — base URL, groups, model
 * mapping, overrides, multi-key, batch actions and the admin connectivity test
 * — are absent rather than disabled, so a seller can never submit a field the
 * API refuses. Sellers test a channel from the channel list row instead
 * (`/api/user/marketplace/channels/:id/test`).
 *
 * Interaction matches the administrator drawer: the drawer opens on the shared
 * provider picker restricted to the operator whitelist, the chosen provider is
 * shown in the header with a "Change provider" affordance, and the
 * configuration step reuses the same sections and field components. The
 * channel type is immutable on update because the seller API accepts no `type`
 * on update, so the type control is shown read-only with the reason.
 *
 * On update the key is optional: the response only ever carries a masked key,
 * so a blank field means "keep the stored secret".
 */
export function SellerChannelMutateDrawer(
  props: SellerChannelMutateDrawerProps
) {
  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard({
    successMessage: t('Copied!'),
    errorMessage: t('Failed to copy'),
  })
  const { open, setOpen, currentRow, triggerRefresh } = useSellerChannels()
  const isEdit = Boolean(currentRow)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [choosingProvider, setChoosingProvider] = useState(true)
  const [providerTarget, setProviderTarget] =
    useState<ChannelProviderTarget | null>(null)
  const [modelsDialogOpen, setModelsDialogOpen] = useState(false)
  const [fetchModelsDialogOpen, setFetchModelsDialogOpen] = useState(false)
  const [keyForModelFetch, setKeyForModelFetch] = useState('')
  const providerControlRef = useRef<HTMLButtonElement>(null)
  const wasChoosingProvider = useRef(false)

  // Every channel type is uploadable; the platform no longer restricts sellers
  // to an operator-managed whitelist of provider types. The plugin type and the
  // legacy providers the shared picker hides on creation stay out, and an
  // existing channel always keeps its own type.
  const channelTypeOptions = useMemo(
    () =>
      CHANNEL_TYPE_OPTIONS.filter(
        (option) =>
          option.value !== CHANNEL_TYPE_TASK_PLUGIN &&
          (!isEdit ? option.value !== 7 && option.value !== 16 : true)
      ),
    [isEdit]
  )

  const allowedTypeValues = useMemo(
    () => channelTypeOptions.map((option) => option.value),
    [channelTypeOptions]
  )

  const schema = useMemo(
    () => getChannelFormSchema(t, allowedTypeValues, !isEdit),
    [t, allowedTypeValues, isEdit]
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
    if (!open) {
      form.reset(CHANNEL_FORM_DEFAULTS)
      setFetchModelsDialogOpen(false)
      return
    }
    if (currentRow) {
      form.reset(channelToFormValues(currentRow))
      setProviderTarget({ kind: 'builtin', type: currentRow.type })
      setChoosingProvider(false)
      return
    }
    form.reset(CHANNEL_FORM_DEFAULTS)
    setProviderTarget(null)
    setChoosingProvider(true)
  }, [open, currentRow, form])

  const currentType = form.watch('type')
  const currentModels = form.watch('models')

  // The provider picker is the administrator drawer's first step. Sellers may
  // never change an existing channel's type, so editing skips the picker and
  // lands directly on the configuration.
  const showProviderPicker = !isEdit && choosingProvider
  const providerLabel = useMemo(() => {
    const known = CHANNEL_TYPE_OPTIONS.find(
      (option) => option.value === currentType
    )?.label
    if (known) return t(known)
    return channelTypeOptions.find((option) => option.value === currentType)?.label ?? `#${currentType}`
  }, [currentType, channelTypeOptions, t])

  useEffect(() => {
    if (open && wasChoosingProvider.current && !showProviderPicker) {
      providerControlRef.current?.focus({ preventScroll: true })
    }
    wasChoosingProvider.current = showProviderPicker
  }, [open, showProviderPicker])

  // The picker offers the platform catalogue plus whatever the page already
  // resolved; anything already selected stays visible through the form value.
  const pickerOptions = useMemo(() => {
    const names = new Set<string>([
      ...(catalogue?.data?.map((model) => model.id).filter(Boolean) ?? []),
      ...props.modelOptions,
      ...currentModels,
    ])
    return [...names].map((name) => ({ label: name, value: name }))
  }, [catalogue, props.modelOptions, currentModels])

  const selectProvider = (target: ChannelProviderTarget) => {
    if (target.kind !== 'builtin') return
    if (!allowedTypeValues.includes(target.type)) return
    form.setValue('type', target.type, { shouldDirty: true })
    if (!form.getValues('name').trim()) {
      const label = CHANNEL_TYPE_OPTIONS.find(
        (option) => option.value === target.type
      )?.label
      form.setValue('name', label ? t(label) : `#${target.type}`)
    }
    setProviderTarget(target)
    setChoosingProvider(false)
  }

  // Quick actions mirror the administrator drawer's model shortcuts, limited to
  // the ones the seller API can honour: presets come from the platform
  // catalogue the page already resolved, upstream discovery reads the saved
  // channel through the seller endpoint, and copy/clear only touch the draft.
  // Model remapping stays absent because the seller API rejects it (D9).
  const handleFillRelatedModels = () => {
    if (props.modelOptions.length === 0) {
      toast.info(t('No related models available for this channel type'))
      return
    }
    form.setValue('models', [...props.modelOptions], { shouldDirty: true })
    toast.success(
      t('Filled {{count}} related model(s)', {
        count: props.modelOptions.length,
      })
    )
  }

  const handleClearModels = () => {
    form.setValue('models', [], { shouldDirty: true })
    toast.success(t('Cleared all models'))
  }

  const handleCopyModels = async () => {
    if (currentModels.length === 0) {
      toast.info(t('No models to copy'))
      return
    }
    await copyToClipboard(currentModels.join(','))
  }

  // Stable identity: the shared dialog refetches whenever `customFetcher`
  // changes, so an inline arrow would re-run discovery on every re-render.
  const currentRowId = currentRow?.id
  const fetchCurrentRowModels = useCallback(async (): Promise<string[]> => {
    if (currentRowId !== undefined) {
      const response = await fetchSellerChannelModels(currentRowId)
      if (!response.success) {
        throw createServerError(response, t('Failed to fetch models'))
      }
      return Array.isArray(response.data) ? response.data : []
    }
    const values = form.getValues()
    const response = await fetchSellerChannelDraftModels({
      type: values.type,
      key: keyForModelFetch || values.key,
      upstream_mode: values.upstream_mode,
      ...(values.upstream_mode === 'custom'
        ? { base_url: values.base_url.trim() }
        : {}),
    })
    if (!response.success) {
      throw createServerError(response, t('Failed to fetch models'))
    }
    return Array.isArray(response.data) ? response.data : []
  }, [currentRowId, form, keyForModelFetch, t])

  // Field-level errors are rendered by the shared `FormMessage` and the shared
  // `Form` focuses the first invalid control; this only reports the failure the
  // same way the administrator drawer does.
  const onInvalid: SubmitErrorHandler<ChannelFormValues> = () => {
    toast.error(t('Please fix the highlighted fields before saving'))
  }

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
              ...(values.upstream_mode === 'custom'
                ? {
                    upstream_mode: values.upstream_mode,
                    base_url: values.base_url.trim(),
                  }
                : {}),
            })
      if (res.success) {
        const impact = res.data?.listing_impact
        if (impact && impact.removed_models.length > 0) {
          toast.warning(
            t(
              'Listing models were removed after the channel model update: {{models}}',
              {
                models: impact.removed_models.join(', '),
              }
            )
          )
          if (impact.auto_paused) {
            toast.warning(
              t(
                'The listing was automatically paused because no priced models remain.'
              )
            )
          }
        } else {
          toast.success(
            t(
              isEdit
                ? SUCCESS_MESSAGES.CHANNEL_UPDATED
                : SUCCESS_MESSAGES.CHANNEL_CREATED
            )
          )
        }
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

  // Escape on the picker returns to the draft instead of discarding it, which
  // is what the administrator drawer does once a provider has been chosen.
  const handleOpenChange: NonNullable<
    ComponentProps<typeof Sheet>['onOpenChange']
  > = (nextOpen, details) => {
    if (!nextOpen && isSubmitting) return
    if (
      !nextOpen &&
      showProviderPicker &&
      providerTarget &&
      details.reason === 'escape-key'
    ) {
      details.cancel()
      setChoosingProvider(false)
      return
    }
    props.onOpenChange(nextOpen)
  }

  let description = t('Choose a provider to configure your channel.')
  if (showProviderPicker && providerTarget) {
    description = `${t('Current:')} ${providerLabel}`
  } else if (isEdit) {
    description = t(
      "Update channel configuration and click save when you're done."
    )
  }

  return (
    <>
      <Sheet open={props.open} onOpenChange={handleOpenChange}>
        <SheetContent className={sideDrawerContentClassName('sm:max-w-7xl')}>
          <SheetHeader className={sideDrawerHeaderClassName('pr-12 sm:pr-14')}>
            <div className='flex flex-col gap-2'>
              <div className='flex min-w-0 flex-col gap-3 sm:flex-row sm:items-center'>
                <SheetTitle className='flex shrink-0 items-center gap-2 sm:gap-3'>
                  <IconBadge tone='info' size='title'>
                    <Server className='size-5' />
                  </IconBadge>
                  <span>
                    {isEdit ? t('Edit Channel') : t('Create Channel')}
                  </span>
                </SheetTitle>
                {!isEdit && !showProviderPicker && (
                  <Button
                    ref={providerControlRef}
                    type='button'
                    variant='outline'
                    aria-label={t('Change provider')}
                    aria-description={providerLabel}
                    title={providerLabel}
                    className='min-w-0 shrink gap-2 sm:max-w-md'
                    disabled={isSubmitting}
                    onClick={() => setChoosingProvider(true)}
                  >
                    <ChannelTypeLogo type={currentType} size={18} />
                    <span className='min-w-0 truncate'>{providerLabel}</span>
                    <span className='hidden shrink-0 sm:inline'>
                      {t('Change provider')}
                    </span>
                    <ChevronDown className='size-4' aria-hidden='true' />
                  </Button>
                )}
                {showProviderPicker && providerTarget && (
                  <Button
                    type='button'
                    variant='outline'
                    disabled={isSubmitting}
                    onClick={() => setChoosingProvider(false)}
                  >
                    <ArrowLeft className='size-4' aria-hidden='true' />
                    <span className='shrink-0 sm:hidden'>{t('Back')}</span>
                    <span className='hidden shrink-0 sm:inline'>
                      {t('Back to configuration')}
                    </span>
                  </Button>
                )}
              </div>
              <SheetDescription
                className='truncate'
                title={
                  showProviderPicker && providerTarget ? description : undefined
                }
              >
                {description}
              </SheetDescription>
            </div>
          </SheetHeader>

          {showProviderPicker && (
            <ChannelProviderPicker
              isCreating
              plugins={[]}
              currentProvider={providerTarget}
              canBindPlugin={false}
              loading={false}
              failed={false}
              disabled={isSubmitting}
              allowedTypes={allowedTypeValues}
              // Required by the shared picker; the plugin source it retries is
              // never offered without task-plugin binding permission.
              onRetry={() => undefined}
              onSelect={selectProvider}
            />
          )}

          <Form {...form}>
            <form
              id='seller-channel-form'
              onSubmit={form.handleSubmit(onSubmit, onInvalid)}
              className={sideDrawerFormClassName('gap-5')}
              hidden={showProviderPicker}
            >
              {providerTarget ? (
                <div className='grid min-w-0 items-start gap-6 lg:grid-cols-2'>
                  <ChannelBasicSection>
                    <ChannelNameField
                      form={form}
                      placeholder={FIELD_PLACEHOLDERS.NAME}
                    />

                    <FormField
                      control={form.control}
                      name='upstream_mode'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel required>{t('Upstream mode')}</FormLabel>
                          <Select
                            value={field.value}
                            onValueChange={field.onChange}
                            disabled={isEdit}
                            items={[
                              {
                                value: 'official',
                                label: t('Official upstream'),
                              },
                              { value: 'custom', label: t('Custom upstream') },
                            ]}
                          >
                            <FormControl>
                              <SelectTrigger className='w-full'>
                                <SelectValue />
                              </SelectTrigger>
                            </FormControl>
                            <SelectContent alignItemWithTrigger={false}>
                              <SelectGroup>
                                <SelectItem value='official'>
                                  {t('Official upstream')}
                                </SelectItem>
                                <SelectItem value='custom'>
                                  {t('Custom upstream')}
                                </SelectItem>
                              </SelectGroup>
                            </SelectContent>
                          </Select>
                          <FormDescription>
                            {isEdit
                              ? t(
                                  'The upstream mode cannot be changed after creation.'
                                )
                              : t(
                                  'Custom upstreams require HTTPS and operator approval.'
                                )}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    {form.watch('upstream_mode') === 'custom' && (
                      <FormField
                        control={form.control}
                        name='base_url'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel required>{t('Base URL')}</FormLabel>
                            <FormControl>
                              <Input
                                {...field}
                                disabled={isEdit}
                                placeholder='https://api.example.com'
                                type='url'
                              />
                            </FormControl>
                            <FormDescription>
                              {t(
                                'Use an HTTPS base URL on port 443 without credentials or query parameters'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    )}

                    {isEdit && (
                      <FormField
                        control={form.control}
                        name='type'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel required>{t('Channel type')}</FormLabel>
                            <FormControl>
                              <MultiSelect
                                options={channelTypeOptions.map((option) => ({
                                  label: t(option.label),
                                  value: String(option.value),
                                }))}
                                selected={[String(field.value)]}
                                onChange={() => undefined}
                                disabled
                                placeholder={t('Select channel types')}
                              />
                            </FormControl>
                            <FormDescription>
                              {t(
                                'The channel type cannot be changed after creation.'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    )}

                    <ChannelKeyField
                      form={form}
                      isEditing={isEdit}
                      label='API Key'
                      required
                      placeholder={
                        isEdit
                          ? t('Leave empty to keep existing key')
                          : t(getKeyPromptForType(currentType))
                      }
                      description={
                        isEdit
                          ? t(
                              'Enter new key to update, or leave empty to keep current key'
                            )
                          : t(FIELD_DESCRIPTIONS.KEY)
                      }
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
                    <div className='border-border/60 bg-muted/10 rounded-lg border p-4'>
                      <div className='space-y-3'>
                        <div>
                          <p className='text-sm font-medium'>
                            {t('Quick actions')}
                          </p>
                          <p className='text-muted-foreground text-xs'>
                            {t(
                              'Use presets or upstream discovery to populate the model list faster.'
                            )}
                          </p>
                        </div>
                        <div className='flex flex-wrap gap-2'>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            disabled={props.modelOptions.length === 0}
                            onClick={handleFillRelatedModels}
                          >
                            <FileText
                              className='mr-2 h-4 w-4'
                              aria-hidden='true'
                            />
                            {t('Fill Related Models')}
                          </Button>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            disabled={isSubmitting || !isEdit}
                            onClick={() => {
                              const values = form.getValues()
                              const key = values.key.trim()
                              if (!isEdit && !key) {
                                form.setError('key', {
                                  type: 'manual',
                                  message: t('Please enter the channel key'),
                                })
                                return
                              }
                              setKeyForModelFetch(
                                key || currentRow?.key_masked || ''
                              )
                              setFetchModelsDialogOpen(true)
                            }}
                          >
                            <Sparkles
                              className='mr-2 h-4 w-4'
                              aria-hidden='true'
                            />
                            {t('Fetch from Upstream')}
                          </Button>
                          {currentModels.length > 0 && (
                            <Button
                              type='button'
                              variant='outline'
                              size='sm'
                              onClick={handleCopyModels}
                            >
                              <Copy
                                className='mr-2 size-3.5'
                                aria-hidden='true'
                              />
                              {t('Copy All')}
                            </Button>
                          )}
                          <Button
                            type='button'
                            variant='ghost'
                            size='sm'
                            disabled={currentModels.length === 0}
                            onClick={handleClearModels}
                          >
                            <Eraser
                              className='mr-2 h-4 w-4'
                              aria-hidden='true'
                            />
                            {t('Clear All')}
                          </Button>
                        </div>
                      </div>
                    </div>

                    <div className='border-border/60 bg-muted/10 rounded-lg border p-4'>
                      <ChannelModelsField
                        selection={currentModels}
                        onChange={(values) => form.setValue('models', values)}
                        options={pickerOptions}
                        allowCreate
                        createLabel='Add custom model "{{value}}"'
                        maxVisibleChips={8}
                        copyChipOnClick
                        required
                        placeholder='Select models or add custom ones'
                        description={t(FIELD_DESCRIPTIONS.MODELS)}
                        header={
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            disabled={currentModels.length === 0}
                            onClick={() => setModelsDialogOpen(true)}
                          >
                            <Settings
                              className='mr-2 h-4 w-4'
                              aria-hidden='true'
                            />
                            {t('Configure Models')}
                          </Button>
                        }
                        after={
                          <p className='text-muted-foreground text-xs'>
                            {t(
                              'Every model listed here must pass a connectivity test before publishing.'
                            )}
                          </p>
                        }
                      />
                    </div>
                  </ChannelModelsSection>
                </div>
              ) : null}
            </form>
          </Form>

          <SheetFooter className={sideDrawerFooterClassName()}>
            {showProviderPicker && providerTarget ? (
              <Button
                type='button'
                variant='outline'
                disabled={isSubmitting}
                onClick={() => setChoosingProvider(false)}
              >
                {t('Cancel')}
              </Button>
            ) : (
              <SheetClose
                render={<Button variant='outline' disabled={isSubmitting} />}
              >
                {t('Cancel')}
              </SheetClose>
            )}
            {!showProviderPicker && (
              <Button
                type='submit'
                form='seller-channel-form'
                disabled={isSubmitting}
              >
                {isSubmitting && (
                  <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                )}
                {isEdit ? t('Update Channel') : t('Create Channel')}
              </Button>
            )}
          </SheetFooter>
        </SheetContent>
      </Sheet>

      {modelsDialogOpen && (
        <ConfigureModelsDialog
          open
          models={currentModels}
          onOpenChange={(nextOpen) => {
            if (!nextOpen) setModelsDialogOpen(false)
          }}
          onApply={(values) => form.setValue('models', values)}
        />
      )}

      {/* The seller tree has no `ChannelsProvider`, so the shared dialog is
          driven by `customFetcher` instead of `currentRow`. Saved channels use
          their protected endpoint; unsaved drafts are validated server-side. */}
      {fetchModelsDialogOpen && (
        <FetchModelsDialog
          open
          onOpenChange={(nextOpen) => {
            if (!nextOpen) setFetchModelsDialogOpen(false)
          }}
          onModelsSelected={(values) =>
            form.setValue('models', values, { shouldDirty: true })
          }
          existingModelsOverride={currentModels}
          channelName={isEdit ? currentRow?.name : form.getValues('name')}
          customFetcher={fetchCurrentRowModels}
        />
      )}
    </>
  )
}
