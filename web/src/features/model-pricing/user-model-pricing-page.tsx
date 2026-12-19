import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { getOwnedPackageChannels } from '@/features/package-marketplace/api'
import { ModelPriceCell } from '@/features/pricing/components/model-price-cell'
import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
} from '@/features/system-settings/models/model-pricing-sheet'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { modelPricingDisplay, pricingFromDraft, pricingRow } from './pricing'
import {
  createUserPricingEditorApi,
  getPlatformPricingTemplate,
  getUserPricing,
  saveUserPricing,
  userPricingQueryKey,
  type PlatformPricingTemplate,
  type UserPricingEntry,
} from './user-pricing-api'

export function UserModelPricingPage() {
  const owner = useAuthStore((state) => state.auth.user?.id ?? 0)
  // A keyed scope prevents drafts and editor state surviving an account switch.
  return <UserPricingWorkspace key={owner} owner={owner} />
}

function UserPricingWorkspace(props: { owner: number }) {
  const { t } = useTranslation()
  const [selection, setSelection] = useState('')
  const channels = useQuery({
    queryKey: ['personal-pricing-channels', props.owner],
    queryFn: getOwnedPackageChannels,
    enabled: props.owner > 0,
  })
  const names = useMemo(
    () =>
      [
        ...new Set(
          (channels.data ?? []).flatMap((channel) =>
            channel.models
              .split(',')
              .map((name) => name.trim())
              .filter(Boolean)
          )
        ),
      ].sort(),
    [channels.data]
  )
  const pricing = useQuery({
    queryKey: [...userPricingQueryKey(props.owner), names],
    queryFn: () => getUserPricing(names),
    enabled: props.owner > 0 && channels.isSuccess,
    refetchOnWindowFocus: false,
  })
  if (channels.isError || pricing.isError) {
    return (
      <ErrorState
        description={(channels.error ?? pricing.error)?.message}
        onRetry={() => {
          void channels.refetch()
          void pricing.refetch()
        }}
      />
    )
  }
  if (!channels.isSuccess || !pricing.isSuccess) return <LoadingState />
  const entries = pricing.data.entries
  const selected =
    entries.find(
      (entry) =>
        JSON.stringify([entry.model_name, entry.provider_key]) === selection
    ) ?? entries[0]
  return (
    <div className='flex h-full min-h-0 flex-col gap-4 p-4 md:p-6'>
      <header className='space-y-2'>
        <h1 className='text-xl font-semibold'>{t('My model pricing')}</h1>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Personal prices are independent of platform pricing. Purchased packages keep their original pricing snapshot.'
          )}
        </p>
      </header>
      {selected ? (
        <>
          <Select
            value={JSON.stringify([selected.model_name, selected.provider_key])}
            onValueChange={(value) => {
              if (value) setSelection(value)
            }}
          >
            <SelectTrigger
              className='w-full sm:max-w-lg'
              aria-label={t('Model pricing')}
            >
              <SelectValue>
                {selected.model_name}
                {selected.provider_key ? ` · ${selected.provider_key}` : ''}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {entries.map((entry) => (
                <SelectItem
                  key={JSON.stringify([entry.model_name, entry.provider_key])}
                  value={JSON.stringify([entry.model_name, entry.provider_key])}
                >
                  {entry.model_name} ·{' '}
                  {entry.provider_key || t('Default provider')}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <UserPricingEditor
            key={JSON.stringify([
              props.owner,
              selected.model_name,
              selected.provider_key,
            ])}
            owner={props.owner}
            initial={selected}
          />
        </>
      ) : (
        <EmptyState
          title={t('No model pricing')}
          description={t('Add a personal channel to configure model pricing.')}
        />
      )}
    </div>
  )
}

function UserPricingEditor(props: {
  owner: number
  initial: UserPricingEntry
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const editor = useRef<ModelPricingEditorPanelHandle>(null)
  const [entry, setEntry] = useState(props.initial)
  const [resetOpen, setResetOpen] = useState(false)
  const [templateOpen, setTemplateOpen] = useState(false)
  const [template, setTemplate] = useState<PlatformPricingTemplate>()
  const [draftDirty, setDraftDirty] = useState(false)
  const [generation, setGeneration] = useState(0)
  const pricingApi = useMemo(
    () => createUserPricingEditorApi(props.owner, entry.provider_key),
    [props.owner, entry.provider_key]
  )
  const editData = useMemo(() => {
    const values = entry.exists
      ? entry.configured
      : {
          'billing_setting.billing_mode': 'tiered_expr',
          'billing_setting.billing_expr': 'tier("base", p * 0 + c * 0)',
        }
    return pricingRow(entry.model_name, values)
  }, [entry])
  const save = useMutation({
    mutationFn: saveUserPricing,
    meta: { errorToast: false },
    onSuccess: async (snapshot) => {
      const loaded = snapshot.entries.find(
        (item) =>
          item.model_name === entry.model_name &&
          item.provider_key === entry.provider_key
      )
      if (loaded) {
        setEntry(loaded)
        setGeneration((value) => value + 1)
      }
      setResetOpen(false)
      await client.invalidateQueries({
        queryKey: userPricingQueryKey(props.owner),
      })
      toast.success(t('Model pricing saved'))
    },
  })
  const platformTemplate = useMutation({
    mutationFn: () =>
      getPlatformPricingTemplate(entry.model_name, entry.provider_key),
    meta: { errorToast: false },
    onSuccess: (result) => {
      setTemplate(result)
      setTemplateOpen(true)
    },
    onError: (error) =>
      handleServerError(
        error,
        t('Failed to load the platform pricing template')
      ),
  })
  const templateModel = useMemo(() => {
    if (!template) return undefined
    return modelPricingDisplay({
      model_name: template.model_name,
      effective: template.effective,
      configured: template.pricing,
      cache_write_mode: template.cache_write_mode,
      usage_schema: template.usage_schema,
    })
  }, [template])
  const persist = async (reset = false) => {
    try {
      const draft = reset ? null : await editor.current?.commitDraft()
      if (!reset && !draft) return
      await save.mutateAsync([
        {
          model_name: entry.model_name,
          provider_key: entry.provider_key,
          expected_version: entry.version,
          pricing: draft ? pricingFromDraft(draft) : {},
          reset,
        },
      ])
    } catch (error) {
      handleServerError(error)
    }
  }
  const reload = async () => {
    try {
      const snapshot = await getUserPricing([entry.model_name])
      const loaded = snapshot.entries.find(
        (item) =>
          item.model_name === entry.model_name &&
          item.provider_key === entry.provider_key
      )
      if (loaded) {
        setEntry(loaded)
        setGeneration((value) => value + 1)
        save.reset()
      }
    } catch (error) {
      handleServerError(error)
    }
  }
  return (
    <>
      <ModelPricingEditorPanel
        key={generation}
        ref={editor}
        editData={editData}
        usageSchema={entry.usage_schema}
        pricingApi={pricingApi}
        onSave={() => persist()}
        onDirtyChange={setDraftDirty}
        isSaving={save.isPending}
        className='min-h-0 flex-1'
        scrollHeader={
          <div className='space-y-3'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <p className='text-muted-foreground text-sm'>
                {entry.exists
                  ? t('Stored personal pricing')
                  : t('No personal price configured')}
              </p>
              <div className='flex flex-wrap gap-2'>
                <Button
                  variant='outline'
                  size='sm'
                  disabled={save.isPending || platformTemplate.isPending}
                  onClick={() => platformTemplate.mutate()}
                >
                  {platformTemplate.isPending
                    ? t('Loading...')
                    : t('Copy platform price')}
                </Button>
                <Button
                  variant='outline'
                  size='sm'
                  disabled={
                    save.isPending ||
                    platformTemplate.isPending ||
                    !entry.exists
                  }
                  onClick={() => setResetOpen(true)}
                >
                  {t('Remove personal pricing')}
                </Button>
              </div>
            </div>
            {platformTemplate.isError && (
              <div role='alert' className='text-destructive text-sm'>
                {platformTemplate.error.message}
              </div>
            )}
            {entry.exists && entry.effective && (
              <ModelPriceCell
                model={modelPricingDisplay({
                  ...entry,
                  effective: entry.effective,
                })}
                options={{ tokenUnit: 'M' }}
              />
            )}
            {save.isError && (
              <div role='alert' className='space-y-2'>
                <p className='text-destructive text-sm'>{save.error.message}</p>
                <Button variant='outline' onClick={() => void reload()}>
                  {t('Reload pricing')}
                </Button>
              </div>
            )}
          </div>
        }
      />
      <ConfirmDialog
        open={templateOpen && !!template}
        onOpenChange={(open) => {
          setTemplateOpen(open)
          if (!open) setTemplate(undefined)
        }}
        title={t('Platform price preview')}
        desc={
          draftDirty
            ? t(
                'Copying this price replaces your unsaved draft. Confirm to continue.'
              )
            : t(
                'The platform price is a snapshot. Copy it into your draft, then save separately to keep it.'
              )
        }
        confirmText={t('Replace draft')}
        disabled={!template || !templateModel}
        handleConfirm={() => {
          if (!template || !editor.current) return
          editor.current.replaceDraft(
            pricingRow(entry.model_name, template.pricing)
          )
          setTemplateOpen(false)
          setTemplate(undefined)
          setDraftDirty(true)
        }}
      >
        {template && templateModel && (
          <div className='max-h-[55vh] space-y-3 overflow-y-auto text-sm'>
            <p className='font-medium'>
              {template.model_name}
              {template.provider_key ? ` · ${template.provider_key}` : ''}
            </p>
            <p className='text-muted-foreground break-all'>
              {t('Source version')}: {template.source_version}
            </p>
            <ModelPriceCell
              model={templateModel}
              options={{ tokenUnit: 'M' }}
              showExpression
            />
            <details className='rounded-md border p-3'>
              <summary className='cursor-pointer font-medium'>
                {t('View complete pricing rule')}
              </summary>
              <pre className='mt-2 overflow-x-auto text-xs break-all whitespace-pre-wrap'>
                {JSON.stringify(
                  {
                    pricing: template.pricing,
                    effective: template.effective,
                    billing_details: template.billing_details,
                    usage_schema: template.usage_schema,
                  },
                  null,
                  2
                )}
              </pre>
            </details>
          </div>
        )}
      </ConfirmDialog>
      <ConfirmDialog
        open={resetOpen}
        onOpenChange={setResetOpen}
        title={t('Remove personal pricing')}
        desc={t(
          'New purchases requiring this price will be unavailable. Existing purchases keep their original pricing.'
        )}
        confirmText={t('Remove')}
        isLoading={save.isPending}
        handleConfirm={() => void persist(true)}
      />
    </>
  )
}
