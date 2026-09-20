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
import { Check, Copy, Loader2 } from 'lucide-react'
import { useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { fetchTokenKey } from '@/features/keys/api'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { handleServerError } from '@/lib/handle-server-error'

/**
 * Masked marketplace token with an on-demand copy.
 *
 * The order payload only carries the masked key; the full key is fetched from
 * the token endpoint the first time the buyer asks for it, so listing orders
 * never downloads every usable secret.
 */
export function OrderTokenCell(props: {
  tokenId: number
  masked: string
  tokenName: string
}) {
  const { t } = useTranslation()
  const [resolved, setResolved] = useState<string | null>(null)
  const [isLoading, setIsLoading] = useState(false)
  const [isCopied, setIsCopied] = useState(false)

  const handleCopy = useCallback(async () => {
    setIsLoading(true)
    try {
      let fullKey = resolved
      if (!fullKey) {
        const res = await fetchTokenKey(props.tokenId)
        if (!res.success || !res.data?.key) {
          handleServerError(res, t('Failed to load the token key'))
          return
        }
        fullKey = `sk-${res.data.key}`
        setResolved(fullKey)
      }
      if (await copyToClipboard(fullKey)) {
        setIsCopied(true)
        toast.success(t('Copied to clipboard'))
        window.setTimeout(() => setIsCopied(false), 2000)
      }
    } catch (error) {
      handleServerError(error, t('Failed to load the token key'))
    } finally {
      setIsLoading(false)
    }
  }, [resolved, props.tokenId, t])

  if (!props.masked) {
    return <span className='text-muted-foreground'>-</span>
  }

  let copyIcon = <Copy className='size-3.5' />
  let copyLabel = t('Copy Key')
  if (isLoading) {
    copyIcon = <Loader2 className='size-3.5 animate-spin' />
    copyLabel = t('Loading...')
  } else if (isCopied) {
    copyIcon = <Check className='size-3.5 text-green-600' />
    copyLabel = t('Copied')
  }

  return (
    <span className='flex max-w-full min-w-0 items-center gap-1'>
      <span
        className='max-w-36 min-w-0 truncate font-mono text-xs'
        title={props.tokenName}
      >
        {props.masked}
      </span>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon'
              className='size-7 shrink-0'
              onClick={handleCopy}
              disabled={isLoading}
              aria-label={copyLabel}
            />
          }
        >
          {copyIcon}
        </TooltipTrigger>
        <TooltipContent>{copyLabel}</TooltipContent>
      </Tooltip>
    </span>
  )
}
