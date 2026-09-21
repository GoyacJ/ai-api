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
import type { ReactNode } from 'react'
import {
  useFormContext,
  type FieldValues,
  type Path,
  type UseFormReturn,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { MultiSelect, type Option } from '@/components/multi-select'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

/**
 * Field implementations shared by the administrator channel drawer and the
 * marketplace seller channel drawer.
 *
 * The two drawers post to different endpoints with different field
 * allow-lists, so they keep their own schema, queries and submit handler — but
 * the controls every channel needs are implemented once here, so the seller
 * form is the same experience as the admin one rather than a parallel copy.
 * The seller API accepts exactly `type`, `key`, `models` and `name` on create
 * (and `key`, `models`, `name` on update), which is why every field in this
 * file is safe on both paths. The `type` selector stays in each drawer because
 * the admin path also offers a provider picker that the seller path must not
 * expose.
 */

/** `name` — the only free-form identifier both APIs accept on create/update. */
export function ChannelNameField<TFieldValues extends FieldValues>(props: {
  form: UseFormReturn<TFieldValues>
  placeholder?: string
  description?: ReactNode
  disabled?: boolean
  label?: string
}) {
  const { t } = useTranslation()
  const name = 'name' as Path<TFieldValues>
  return (
    <FormField
      control={props.form.control}
      name={name}
      render={({ field }) => (
        <FormItem>
          <FormLabel required>{t(props.label ?? 'Name')}</FormLabel>
          <FormControl>
            <Input
              placeholder={props.placeholder ? t(props.placeholder) : undefined}
              disabled={props.disabled}
              {...field}
              value={field.value ?? ''}
            />
          </FormControl>
          {props.description ? (
            <FormDescription>{props.description}</FormDescription>
          ) : null}
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

/**
 * `key` — the upstream credential.
 *
 * On update a blank value means "keep the stored secret", because neither API
 * ever returns the original key. `extras` hosts the admin-only reveal control
 * and key-update mode, which the seller path has no endpoint for.
 */
export function ChannelKeyField<TFieldValues extends FieldValues>(props: {
  form: UseFormReturn<TFieldValues>
  isEditing: boolean
  disabled?: boolean
  label?: string
  placeholder?: string
  description?: ReactNode
  /** Rendered inside the description block, below the helper text. */
  descriptionActions?: ReactNode
  /** Rendered between the description and the validation message. */
  extras?: ReactNode
  /** Marks the label as required; defaults to "required when creating". */
  required?: boolean
}) {
  const { t } = useTranslation()
  const name = 'key' as Path<TFieldValues>
  const placeholder =
    props.placeholder ??
    (props.isEditing
      ? t('Leave blank to keep the current key')
      : t('Enter the upstream API key'))

  return (
    <FormField
      control={props.form.control}
      name={name}
      render={({ field }) => (
        <FormItem>
          <FormLabel required={props.required ?? !props.isEditing}>
            {t(props.label ?? 'Channel key')}
          </FormLabel>
          <FormControl>
            <Textarea
              rows={4}
              placeholder={placeholder}
              autoComplete='new-password'
              disabled={props.disabled}
              {...field}
              value={field.value ?? ''}
            />
          </FormControl>
          {(props.description ?? props.descriptionActions) != null && (
            <FormDescription>
              <span className='flex flex-col gap-2'>
                {props.description != null && <span>{props.description}</span>}
                {props.descriptionActions}
              </span>
            </FormDescription>
          )}
          {props.extras}
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

/**
 * The model picker, bound to a `models` field and wrapped in the label row,
 * `FormControl` and validation message both drawers need.
 *
 * `selection`/`onChange` keep the caller's own storage shape: the admin form
 * stores a comma-separated string, the marketplace form a string array. The
 * field is bound through `FormField` so `FormLabel`/`FormControl`/`FormMessage`
 * resolve the real field state and the validation message is displayed instead
 * of silently rendering nothing.
 */
export function ChannelModelsField(props: {
  selection: string[]
  onChange: (values: string[]) => void
  options: Option[]
  /** Form field the picker reports errors for; both drawers use `models`. */
  name?: string
  disabled?: boolean
  allowCreate?: boolean
  createLabel?: string
  placeholder: string
  maxVisibleChips?: number
  copyChipOnClick?: boolean
  required?: boolean
  description?: ReactNode
  /** Rendered on the right of the label row (e.g. a configure button). */
  header?: ReactNode
  /** Rendered under the control, inside the same `FormItem`. */
  after?: ReactNode
}) {
  const { t } = useTranslation()
  const { control } = useFormContext()
  return (
    <FormField
      control={control}
      name={(props.name ?? 'models') as Path<FieldValues>}
      render={() => (
        <FormItem role='group' aria-label={t('Models')} className='space-y-3'>
          <div className='flex items-start justify-between gap-3'>
            <div className='min-w-0 space-y-1'>
              <FormLabel required={props.required}>{t('Models')}</FormLabel>
              {props.description ? (
                <FormDescription>{props.description}</FormDescription>
              ) : null}
            </div>
            {props.header}
          </div>
          <FormControl>
            <MultiSelect
              options={props.options}
              selected={props.selection}
              onChange={props.onChange}
              allowCreate={props.allowCreate}
              createLabel={props.createLabel}
              disabled={props.disabled}
              placeholder={t(props.placeholder)}
              maxVisibleChips={props.maxVisibleChips}
              copyChipOnClick={props.copyChipOnClick}
            />
          </FormControl>
          {props.after}
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
