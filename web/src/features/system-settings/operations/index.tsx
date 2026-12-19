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
import { useStatus } from '@/hooks/use-status'

import { SettingsPage } from '../components/settings-page'
import type { OperationsSettings } from '../types'
import {
  OPERATIONS_DEFAULT_SECTION,
  getOperationsSectionContent,
  getOperationsSectionMeta,
} from './section-registry.tsx'

const defaultOperationsSettings: OperationsSettings = {
  DefaultCollapseSidebar: false,
  DemoSiteEnabled: false,
  SelfUseModeEnabled: false,
  QuotaRemindThreshold: '',
  SMTPServer: '',
  SMTPPort: '',
  SMTPAccount: '',
  SMTPFrom: '',
  SMTPToken: '',
  SMTPSSLEnabled: false,
  SMTPStartTLSEnabled: false,
  SMTPInsecureSkipVerify: false,
  SMTPForceAuthLogin: false,
  WorkerUrl: '',
  WorkerValidKey: '',
  WorkerAllowHttpImageRequestEnabled: false,
  LogConsumeEnabled: false,
  'log_setting.user_export_enabled': true,
  'log_setting.max_range_days': 365,
  'performance_setting.disk_cache_enabled': false,
  'performance_setting.disk_cache_threshold_mb': 10,
  'performance_setting.disk_cache_max_size_mb': 1024,
  'performance_setting.disk_cache_path': '',
  'performance_setting.monitor_enabled': false,
  'performance_setting.monitor_cpu_threshold': 90,
  'performance_setting.monitor_memory_threshold': 90,
  'performance_setting.monitor_disk_threshold': 95,
  'perf_metrics_setting.enabled': true,
  'perf_metrics_setting.flush_interval': 5,
  'perf_metrics_setting.bucket_time': 'hour',
  'perf_metrics_setting.retention_days': 0,
  // Defaults mirror setting/marketplace_setting/marketplace_setting.go.
  'marketplace_setting.enabled': false,
  'marketplace_setting.purchases_enabled': true,
  'marketplace_setting.fee_rate': 0.1,
  'marketplace_setting.pause_refund_after_seconds': 86400,
  'marketplace_setting.max_listings_per_seller': 10,
  'marketplace_setting.max_package_duration_seconds': 7776000,
  'marketplace_setting.max_package_quota': 500000000000,
  'marketplace_setting.max_package_tokens': 10000000000,
  'marketplace_setting.max_package_requests_per_minute': 6000,
  'marketplace_setting.max_package_max_concurrency': 1000,
  'marketplace_setting.custom_enabled': false,
  'marketplace_setting.custom_hold_seconds': 604800,
  'marketplace_setting.custom_require_review': true,
  'marketplace_setting.custom_seller_require_email': true,
  'marketplace_setting.custom_seller_min_account_age_seconds': 604800,
  'marketplace_setting.custom_probe_interval_seconds': 3600,
  'marketplace_setting.custom_channel_usage_deviation_threshold': 0.5,
  'marketplace_setting.custom_channel_qps_limit': 0,
  'marketplace_setting.custom_channel_concurrency_limit': 0,
  'marketplace_setting.custom_channel_daily_request_alert': 0,
}

export function OperationsSettings() {
  const { status } = useStatus()

  return (
    <SettingsPage
      routePath='/_authenticated/system-settings/operations/$section'
      defaultSettings={defaultOperationsSettings}
      defaultSection={OPERATIONS_DEFAULT_SECTION}
      getSectionContent={getOperationsSectionContent}
      getSectionMeta={getOperationsSectionMeta}
      extraArgs={[
        status?.version as string | undefined,
        status?.start_time as number | null | undefined,
      ]}
      loadingMessage='Loading maintenance settings...'
    />
  )
}
