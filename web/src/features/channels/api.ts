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
import type { getGroups as getUserGroups } from '@/features/users/api'
import { api as baseApi, type ApiRequestConfig } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { InferenceStatus } from './lib/inference-status'
import type {
  AddChannelRequest,
  BatchDeleteParams,
  BatchSetTagParams,
  Channel,
  ChannelBalanceResponse,
  ChannelOpsResponse,
  ChannelTestResponse,
  CopyChannelParams,
  CopyChannelResponse,
  FetchModelsResponse,
  GetChannelResponse,
  GetChannelsParams,
  GetChannelsResponse,
  MultiKeyManageParams,
  MultiKeyStatusResponse,
  SearchChannelsParams,
  SearchChannelsResponse,
  TagOperationParams,
} from './types'

const channelActionConfig = (
  config: ApiRequestConfig = {}
): ApiRequestConfig => ({
  ...config,
  skipBusinessError: true,
  skipErrorHandler: true,
})

export type TaskPluginOption = {
  sortPriority?: number
  website?: string
  key: string
  name: string
  description?: Record<string, string> | null
  icon?: string
  hasIcon?: boolean
  baseUrl?: string
  models: string[]
  channelTypes?: number[] | null
  upstreams?: string[] | null
}

export type CodexUsageResponse = {
  success: boolean
  message?: string
  upstream_status?: number
  data?: Record<string, unknown>
}

export type CodexResetCreditsResponse = CodexUsageResponse

export type CodexUsageResetResponse = CodexUsageResponse

export type CodexCredentialRefreshResponse = {
  success: boolean
  message?: string
  data?: {
    expires_at?: string
    last_refresh?: string
    account_id?: string
    email?: string
    channel_id?: number
    channel_type?: number
    channel_name?: string
  }
}

export type ChannelManagementScope = 'admin' | 'owned'
export function channelManagementPath(
  url: string,
  scope: ChannelManagementScope
) {
  if (scope === 'admin') return url
  const prefix = '/api/user/marketplace/channel'
  if (url === '/api/channel') return `${prefix}/`
  if (url.startsWith('/api/channel')) {
    return prefix + url.slice('/api/channel'.length)
  }
  if (url === '/api/group/') return `${prefix}/groups`
  if (url === '/api/task_plugin_options') return `${prefix}/task_plugin_options`
  if (url === '/api/prefill_group') return `${prefix}/prefill_group`
  return url
}
export function createChannelApi(scope: ChannelManagementScope = 'admin') {
  const api: Pick<typeof baseApi, 'get' | 'post' | 'put' | 'delete'> =
    scope === 'admin'
      ? baseApi
      : {
          get: (url, config) =>
            config === undefined
              ? baseApi.get(channelManagementPath(url, scope))
              : baseApi.get(channelManagementPath(url, scope), config),
          post: (url, data, config) =>
            baseApi.post(channelManagementPath(url, scope), data, config),
          put: (url, data, config) =>
            baseApi.put(channelManagementPath(url, scope), data, config),
          delete: (url, config) =>
            baseApi.delete(channelManagementPath(url, scope), config),
        }
  async function getInferenceStatus(
    channelId: number,
    provider: 'vllm' | 'sglang',
    signal?: AbortSignal
  ): Promise<InferenceStatus> {
    const response = await api.get<{ success: boolean; data: InferenceStatus }>(
      `/api/channel/${channelId}/${provider}/status`,
      { signal, disableDuplicate: true }
    )
    return requireServerSuccess(response.data).data
  }
  async function getTaskPluginOptions(): Promise<TaskPluginOption[]> {
    const response = await api.get<{
      success: boolean
      data: TaskPluginOption[]
    }>('/api/task_plugin_options')
    return requireServerSuccess(response.data).data
  }
  async function getChannels(
    params: GetChannelsParams = {}
  ): Promise<GetChannelsResponse> {
    const res = await api.get('/api/channel', { params })
    return res.data
  }
  async function searchChannels(
    params: SearchChannelsParams
  ): Promise<SearchChannelsResponse> {
    const res = await api.get('/api/channel/search', { params })
    return res.data
  }
  async function getChannel(id: number): Promise<GetChannelResponse> {
    const res = await api.get(`/api/channel/${id}`)
    return res.data
  }
  async function getChannelOps(autoBan?: boolean): Promise<ChannelOpsResponse> {
    const res = await api.get('/api/channel/ops', {
      ...channelActionConfig(),
      params: autoBan === undefined ? undefined : { auto_ban: autoBan },
    })
    return res.data
  }
  async function getChannelDefaultBaseURLs(): Promise<
    Partial<Record<number, string>>
  > {
    const response = await api.get<{
      success: boolean
      data: Partial<Record<number, string>>
    }>('/api/channel/default_base_urls')
    return requireServerSuccess(response.data).data
  }
  async function createChannel(
    data: AddChannelRequest
  ): Promise<{ success: boolean; message?: string }> {
    const res = await api.post('/api/channel', data, channelActionConfig())
    return res.data
  }
  async function updateChannel(
    id: number,
    data: Partial<Channel>
  ): Promise<{ success: boolean; message?: string; data?: Channel }> {
    const res = await api.put(
      '/api/channel/',
      { id, ...data },
      channelActionConfig()
    )
    return res.data
  }
  async function updateChannelStatus(
    id: number,
    status: number
  ): Promise<{ success: boolean; message?: string; data?: boolean }> {
    const res = await api.post(
      `/api/channel/${id}/status`,
      { status },
      channelActionConfig()
    )
    return res.data
  }
  async function batchUpdateChannelStatus(
    ids: number[],
    status: number
  ): Promise<{ success: boolean; message?: string; data?: number }> {
    const res = await api.post(
      '/api/channel/status/batch',
      { ids, status },
      channelActionConfig()
    )
    return res.data
  }
  async function deleteChannel(
    id: number
  ): Promise<{ success: boolean; message?: string }> {
    const res = await api.delete(`/api/channel/${id}`, channelActionConfig())
    return res.data
  }
  async function batchDeleteChannels(
    data: BatchDeleteParams
  ): Promise<{ success: boolean; message?: string; data?: number }> {
    const res = await api.post(
      '/api/channel/batch',
      data,
      channelActionConfig()
    )
    return res.data
  }
  async function batchSetChannelTag(
    data: BatchSetTagParams
  ): Promise<{ success: boolean; message?: string; data?: number }> {
    const res = await api.post(
      '/api/channel/batch/tag',
      data,
      channelActionConfig()
    )
    return res.data
  }
  async function testChannel(
    id: number,
    params?: { model?: string; endpoint_type?: string; stream?: boolean }
  ): Promise<ChannelTestResponse> {
    const res = await api.get(
      `/api/channel/test/${id}`,
      channelActionConfig({ params })
    )
    return res.data
  }
  async function updateChannelBalance(
    id: number
  ): Promise<ChannelBalanceResponse> {
    const res = await api.get(
      `/api/channel/update_balance/${id}`,
      channelActionConfig()
    )
    return res.data
  }
  async function fetchUpstreamModels(id: number): Promise<FetchModelsResponse> {
    const res = await api.get(
      `/api/channel/fetch_models/${id}`,
      channelActionConfig()
    )
    return res.data
  }
  async function copyChannel(
    id: number,
    params: CopyChannelParams = {}
  ): Promise<CopyChannelResponse> {
    const res = await api.post(
      `/api/channel/copy/${id}`,
      null,
      channelActionConfig({ params })
    )
    return res.data
  }
  async function fixChannelAbilities(): Promise<{
    success: boolean
    message?: string
    data?: { success: number; fails: number }
  }> {
    const res = await api.post(
      '/api/channel/fix',
      undefined,
      channelActionConfig()
    )
    return res.data
  }
  async function deleteDisabledChannels(): Promise<{
    success: boolean
    message?: string
    data?: number
  }> {
    const res = await api.delete('/api/channel/disabled', channelActionConfig())
    return res.data
  }
  async function getChannelKey(
    id: number,
    proofToken: string,
    signal?: AbortSignal
  ): Promise<{ success: boolean; message?: string; data?: { key: string } }> {
    const res = await api.post(
      `/api/channel/${id}/key`,
      undefined,
      channelActionConfig({
        headers: { 'X-Security-Proof': proofToken },
        signal,
      })
    )
    return res.data
  }
  async function refreshCodexCredential(
    channelId: number
  ): Promise<CodexCredentialRefreshResponse> {
    const res = await api.post(
      `/api/channel/${channelId}/codex/refresh`,
      {},
      channelActionConfig()
    )
    return res.data
  }
  async function getCodexUsage(channelId: number): Promise<CodexUsageResponse> {
    const res = await api.get(
      `/api/channel/${channelId}/codex/usage`,
      channelActionConfig({ disableDuplicate: true })
    )
    return res.data
  }
  async function getCodexResetCredits(
    channelId: number
  ): Promise<CodexResetCreditsResponse> {
    const res = await api.get(
      `/api/channel/${channelId}/codex/usage/reset-credits`,
      channelActionConfig({ disableDuplicate: true })
    )
    return res.data
  }
  async function resetCodexUsage(
    channelId: number
  ): Promise<CodexUsageResetResponse> {
    const res = await api.post(
      `/api/channel/${channelId}/codex/usage/reset`,
      {},
      channelActionConfig({ disableDuplicate: true })
    )
    return res.data
  }
  async function manageMultiKeys(
    params: MultiKeyManageParams
  ): Promise<MultiKeyStatusResponse | { success: boolean; message?: string }> {
    const res = await api.post(
      '/api/channel/multi_key/manage',
      params,
      channelActionConfig()
    )
    return res.data
  }
  async function getMultiKeyStatus(
    channelId: number,
    page = 1,
    pageSize = 50,
    status?: number
  ): Promise<MultiKeyStatusResponse> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'get_key_status',
      page,
      page_size: pageSize,
      status,
    }) as Promise<MultiKeyStatusResponse>
  }
  async function enableMultiKey(
    channelId: number,
    keyIndex: number
  ): Promise<{ success: boolean; message?: string }> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'enable_key',
      key_index: keyIndex,
    }) as Promise<{ success: boolean; message?: string }>
  }
  async function disableMultiKey(
    channelId: number,
    keyIndex: number
  ): Promise<{ success: boolean; message?: string }> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'disable_key',
      key_index: keyIndex,
    }) as Promise<{ success: boolean; message?: string }>
  }
  async function deleteMultiKey(
    channelId: number,
    keyIndex: number
  ): Promise<{ success: boolean; message?: string }> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'delete_key',
      key_index: keyIndex,
    }) as Promise<{ success: boolean; message?: string }>
  }
  async function enableAllMultiKeys(
    channelId: number
  ): Promise<{ success: boolean; message?: string }> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'enable_all_keys',
    }) as Promise<{ success: boolean; message?: string }>
  }
  async function disableAllMultiKeys(
    channelId: number
  ): Promise<{ success: boolean; message?: string }> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'disable_all_keys',
    }) as Promise<{ success: boolean; message?: string }>
  }
  async function deleteDisabledMultiKeys(
    channelId: number
  ): Promise<{ success: boolean; message?: string; data?: number }> {
    return manageMultiKeys({
      channel_id: channelId,
      action: 'delete_disabled_keys',
    }) as Promise<{ success: boolean; message?: string; data?: number }>
  }
  async function enableTagChannels(
    tag: string
  ): Promise<{ success: boolean; message?: string }> {
    const res = await api.post(
      '/api/channel/tag/enabled',
      { tag },
      channelActionConfig()
    )
    return res.data
  }
  async function disableTagChannels(
    tag: string
  ): Promise<{ success: boolean; message?: string }> {
    const res = await api.post(
      '/api/channel/tag/disabled',
      { tag },
      channelActionConfig()
    )
    return res.data
  }
  async function editTagChannels(
    params: TagOperationParams
  ): Promise<{ success: boolean; message?: string }> {
    const res = await api.put('/api/channel/tag', params, channelActionConfig())
    return res.data
  }
  async function getTagModels(
    tag: string
  ): Promise<{ success: boolean; message?: string; data?: string }> {
    const res = await api.get('/api/channel/tag/models', { params: { tag } })
    return res.data
  }
  async function fetchModels(data: {
    base_url: string
    type: number
    key?: string
    channel_id?: number
    advanced_custom?: string
    header_override?: string
    proxy?: string
  }): Promise<FetchModelsResponse> {
    const res = await api.post(
      '/api/channel/fetch_models',
      data,
      channelActionConfig()
    )
    return res.data
  }
  async function deleteOllamaModel(params: {
    channel_id: number
    model_name: string
  }): Promise<{ success: boolean; message?: string }> {
    const res = await api.delete(
      '/api/channel/ollama/delete',
      channelActionConfig({ data: params })
    )
    return res.data
  }
  async function testAllChannels(): Promise<{
    success: boolean
    message?: string
  }> {
    const res = await api.get('/api/channel/test', channelActionConfig())
    return res.data
  }
  async function updateAllChannelsBalance(): Promise<{
    success: boolean
    message?: string
  }> {
    const res = await api.get(
      '/api/channel/update_balance',
      channelActionConfig()
    )
    return res.data
  }
  async function getAllModels(): Promise<{
    success: boolean
    message?: string
    data?: Array<{ id: string; [key: string]: unknown }>
  }> {
    const res = await api.get('/api/channel/models')
    return res.data
  }
  async function getEnabledModels(): Promise<{
    success: boolean
    message?: string
    data?: string[]
  }> {
    const res = await api.get('/api/channel/models_enabled')
    return res.data
  }
  async function getOllamaVersion(channelId: number): Promise<{
    success: boolean
    message?: string
    data?: { version: string }
  }> {
    const res = await api.get(`/api/channel/ollama/version/${channelId}`)
    return res.data
  }
  async function getPrefillGroups(type: 'model' | 'group' = 'model'): Promise<{
    success: boolean
    message?: string
    data?: Array<{ id: number; name: string; items: string | string[] }>
  }> {
    const res = await api.get('/api/prefill_group', { params: { type } })
    return res.data
  }
  const getGroups = async (): ReturnType<typeof getUserGroups> => {
    const response = await api.get('/api/group/')
    return response.data
  }
  return {
    getInferenceStatus,
    getTaskPluginOptions,
    getChannels,
    searchChannels,
    getChannel,
    getChannelOps,
    getChannelDefaultBaseURLs,
    createChannel,
    updateChannel,
    updateChannelStatus,
    batchUpdateChannelStatus,
    deleteChannel,
    batchDeleteChannels,
    batchSetChannelTag,
    testChannel,
    updateChannelBalance,
    fetchUpstreamModels,
    copyChannel,
    fixChannelAbilities,
    deleteDisabledChannels,
    getChannelKey,
    refreshCodexCredential,
    getCodexUsage,
    getCodexResetCredits,
    resetCodexUsage,
    manageMultiKeys,
    getMultiKeyStatus,
    enableMultiKey,
    disableMultiKey,
    deleteMultiKey,
    enableAllMultiKeys,
    disableAllMultiKeys,
    deleteDisabledMultiKeys,
    enableTagChannels,
    disableTagChannels,
    editTagChannels,
    getTagModels,
    fetchModels,
    deleteOllamaModel,
    testAllChannels,
    updateAllChannelsBalance,
    getAllModels,
    getEnabledModels,
    getOllamaVersion,
    getPrefillGroups,
    getGroups,
  }
}

export const {
  getInferenceStatus,
  getTaskPluginOptions,
  getChannels,
  searchChannels,
  getChannel,
  getChannelOps,
  getChannelDefaultBaseURLs,
  createChannel,
  updateChannel,
  updateChannelStatus,
  batchUpdateChannelStatus,
  deleteChannel,
  batchDeleteChannels,
  batchSetChannelTag,
  testChannel,
  updateChannelBalance,
  fetchUpstreamModels,
  copyChannel,
  fixChannelAbilities,
  deleteDisabledChannels,
  getChannelKey,
  refreshCodexCredential,
  getCodexUsage,
  getCodexResetCredits,
  resetCodexUsage,
  manageMultiKeys,
  getMultiKeyStatus,
  enableMultiKey,
  disableMultiKey,
  deleteMultiKey,
  enableAllMultiKeys,
  disableAllMultiKeys,
  deleteDisabledMultiKeys,
  enableTagChannels,
  disableTagChannels,
  editTagChannels,
  getTagModels,
  fetchModels,
  deleteOllamaModel,
  testAllChannels,
  updateAllChannelsBalance,
  getAllModels,
  getEnabledModels,
  getOllamaVersion,
  getPrefillGroups,
  getGroups,
} = createChannelApi()
