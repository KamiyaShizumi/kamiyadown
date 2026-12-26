// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import { ResJSON } from '../mixin'

/** 获取新的二维码信息，包含二维码 Base64 数据和二维码 Key */
export const getQRInfo = async () => {
    const res = await fetch('/api/getQRInfo', { signal: AbortSignal.timeout(15000) }).then(res => res.json()) as ResJSON<{ image: string, key: string }>
    if (!res.success) throw new Error(res.message)
    return res.data
}

/** 根据二维码 Key 获取二维码状态 */
export const getQRStatus = async (key: string) => {
    return await fetch('/api/getQRStatus?key=' + encodeURIComponent(key), { signal: AbortSignal.timeout(10000) }).then(res => res.json()) as ResJSON
}