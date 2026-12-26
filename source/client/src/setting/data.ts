// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import { Fields } from '.'
import { ResJSON } from '../mixin'

export type StartupStatus = {
    supported: boolean
    enabled: boolean
    otherCopy: boolean
    scope?: string
    mechanism?: string
    scopeNote?: string
    message?: string
}
export type FFmpegStatus = {
    available: boolean
    path?: string
    configuredPath?: string
    guidance?: string
}
export type HealthStatus = {
    version?: string
    managed?: boolean
    ffmpeg?: FFmpegStatus
}
async function request<T>(path: string, options?: RequestInit): Promise<ResJSON<T>> {
    const response = await fetch(path, { ...options, signal: AbortSignal.timeout(10000) })
    if (!response.ok) throw new Error(`请求失败（${response.status}），请重试`)
    const result = await response.json() as ResJSON<T>
    if (!result.success) throw new Error(result.message || '操作失败，请重试')
    return result
}
export const getFields = async (): Promise<Fields> => (await request<Fields>('/api/getFields')).data
export const saveFields = async (fields: [string, string][]) => (await request('/api/saveFields', {
    method: 'POST', body: JSON.stringify(fields), headers: { 'Content-Type': 'application/json' },
})).message
export const getHealth = async (): Promise<HealthStatus> => (await request<HealthStatus>('/api/health')).data
export const getStartup = async () => (await request<StartupStatus>('/api/getStartup')).data
export const setStartup = async (enabled: boolean) => (await request<StartupStatus>('/api/setStartup', {
    method: 'POST', body: JSON.stringify({ enabled }), headers: { 'Content-Type': 'application/json' },
})).data
