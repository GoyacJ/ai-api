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
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'

import {
  LEDGER_TYPE_CONFIG,
  LISTING_STATUS_CONFIG,
  ORDER_STATUS_CONFIG,
  SELLER_CHANNEL_STATUS_CONFIG,
} from '../constants'

export function ListingStatusBadge(props: {
  status: string
  className?: string
}) {
  const { t } = useTranslation()
  const config = LISTING_STATUS_CONFIG[props.status]
  if (!config) {
    return (
      <StatusBadge
        label={t('Unknown')}
        variant='neutral'
        copyable={false}
        className={props.className}
      />
    )
  }
  return (
    <StatusBadge
      label={t(config.label)}
      variant={config.variant}
      copyable={false}
      className={props.className}
    />
  )
}

export function OrderStatusBadge(props: {
  status: string
  className?: string
}) {
  const { t } = useTranslation()
  const config = ORDER_STATUS_CONFIG[props.status]
  if (!config) {
    return (
      <StatusBadge
        label={t('Unknown')}
        variant='neutral'
        copyable={false}
        className={props.className}
      />
    )
  }
  return (
    <StatusBadge
      label={t(config.label)}
      variant={config.variant}
      copyable={false}
      className={props.className}
    />
  )
}

export function LedgerTypeBadge(props: {
  type: string
  className?: string
}) {
  const { t } = useTranslation()
  const config = LEDGER_TYPE_CONFIG[props.type]
  if (!config) {
    return (
      <StatusBadge
        label={props.type}
        variant='neutral'
        copyable={false}
        className={props.className}
      />
    )
  }
  return (
    <StatusBadge
      label={t(config.label)}
      variant={config.variant}
      copyable={false}
      className={props.className}
    />
  )
}

export function SellerChannelStatusBadge(props: {
  status: number
  className?: string
}) {
  const { t } = useTranslation()
  const config = SELLER_CHANNEL_STATUS_CONFIG[props.status]
  if (!config) {
    return (
      <StatusBadge
        label={t('Unknown')}
        variant='neutral'
        copyable={false}
        className={props.className}
      />
    )
  }
  return (
    <StatusBadge
      label={t(config.label)}
      variant={config.variant}
      copyable={false}
      className={props.className}
    />
  )
}
