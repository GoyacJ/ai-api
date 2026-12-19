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

import { useTokenOwnedChannels } from '../hooks/use-token-owned-channels'
import type { ApiKey } from '../types'

export function ApiKeyOwnedRouteCell(props: { apiKey: ApiKey }) {
  const { t } = useTranslation()
  const channelId = props.apiKey.owned_channel_id ?? 0
  const { data: channels } = useTokenOwnedChannels(channelId > 0)
  const channel = channels?.find((item) => item.id === channelId)

  return (
    <div className='min-w-0 space-y-0.5'>
      <div className='text-muted-foreground text-xs'>{t('My channels')}</div>
      <div className='text-sm break-words'>
        {channelId > 0
          ? channel?.name || t('Channel #{{id}}', { id: channelId })
          : t('Legacy group: {{group}}', {
              group: props.apiKey.owned_group || '',
            })}
      </div>
      {channelId > 0 && channel && (
        <div className='text-muted-foreground text-xs'>
          {t('Channel #{{id}}', { id: channelId })}
        </div>
      )}
    </div>
  )
}
