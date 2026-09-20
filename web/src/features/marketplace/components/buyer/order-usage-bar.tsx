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
import { formatQuota } from '@/lib/format'

/** Usage bar for one order: consumed quota against the purchased total. */
export function OrderUsageBar(props: {
  total: number
  remain: number
  used: number
}) {
  const percent =
    props.total > 0
      ? Math.min(100, Math.max(0, Math.round((props.used / props.total) * 100)))
      : 0
  return (
    <div className='space-y-1'>
      <div className='flex items-center justify-between gap-3 text-xs'>
        <span className='tabular-nums'>{formatQuota(props.remain)}</span>
        <span className='text-muted-foreground tabular-nums'>
          {formatQuota(props.used)} / {formatQuota(props.total)}
        </span>
      </div>
      <div
        role='progressbar'
        aria-valuenow={percent}
        aria-valuemin={0}
        aria-valuemax={100}
        className='bg-muted h-1.5 w-full overflow-hidden rounded-full'
      >
        <div
          className='bg-primary h-full rounded-full transition-all'
          style={{ width: `${percent}%` }}
        />
      </div>
    </div>
  )
}
