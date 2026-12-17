import type { Media, PlayInfo, VideoFormat } from './type'

export type AudioPreference = 'hires' | 'dolby' | 'aac'
export type ContainerMode = 'auto' | 'mp4' | 'mkv'

export const VIDEO_FORMAT_LABELS: Record<number, string> = {
    129: 'HDR Vivid',
    127: '超高清 8K',
    126: '杜比视界',
    125: '真彩 HDR',
    120: '超清 4K',
    116: '高清 1080P60',
    112: '高清 1080P+',
    100: '智能修复',
    80: '高清 1080P',
    74: '高清 720P60',
    64: '高清 720P',
    32: '清晰 480P',
    16: '流畅 360P',
    6: '极速 240P',
}

export const AUDIO_TRACK_LABELS: Record<number, string> = {
    30251: 'Hi-Res 无损',
    30250: '杜比全景声',
    30255: '杜比音效',
    30257: '高规格音频',
    30280: '192K 高音质',
    30232: '132K 标准',
    30216: '64K 流畅',
}

export function getFormatLabel(info: PlayInfo | null | undefined, id: number): string {
    if (VIDEO_FORMAT_LABELS[id]) return VIDEO_FORMAT_LABELS[id]
    const matched = info?.support_formats?.find(f => f.quality === id)
    if (matched?.new_description) return matched.new_description
    if (matched?.display_desc) return matched.display_desc
    return `画质 ${id}`
}

export function getAudioLabel(item: Media<'audio'>): string {
    if (AUDIO_TRACK_LABELS[item.id]) return AUDIO_TRACK_LABELS[item.id]
    const c = (item.codecs || '').toLowerCase()
    if (c.includes('flac')) return 'Hi-Res 无损'
    if (c.includes('ec-3') || c.includes('ac-3')) return '杜比全景声'
    return `音质 ${item.id}`
}

export type AudioTrackOption = {
    id: number
    label: string
    codecs: string
    bandwidth: number
    baseUrl: string
    backupUrls: string[]
    kind: 'flac' | 'dolby' | 'aac'
}

export function getAvailableBadges(info: PlayInfo | null | undefined): string[] {
    if (!info?.dash) return []
    let has8k = false, hasDV = false, hasHDR = false, has4k = false, has120 = false, hasAV1 = false
    for (const v of info.dash.video || []) {
        if (v.id === 127) has8k = true
        if (v.id === 126) {
            hasDV = true
        } else if (v.codecs) {
            const c = v.codecs.toLowerCase()
            if (c.startsWith('dvh1') || c.startsWith('dvhe')) hasDV = true
        }
        if (v.id === 125 || v.id === 129) hasHDR = true
        if (v.id === 120) has4k = true
        if (!has120 && v.frameRate && Number.parseFloat(v.frameRate) >= 100) has120 = true
        if (v.codecid === 13) hasAV1 = true
    }
    const badges: string[] = []
    if (has8k) badges.push('8K 超高清')
    if (hasDV) badges.push('杜比视界')
    if (hasHDR) badges.push('HDR')
    if (has4k) badges.push('4K')
    if (has120) badges.push('120帧')
    if (hasAV1) badges.push('AV1')
    if (info.dash.flac?.audio?.baseUrl) badges.push('Hi-Res 无损')
    if (info.dash.dolby?.audio?.some(a => a.baseUrl)) badges.push('杜比全景声')
    return badges
}

const standardAudioCache = new WeakMap<PlayInfo['dash']['audio'], { len: number; tracks: AudioTrackOption[] }>()

function getSortedStandardAudio(rawAudio: PlayInfo['dash']['audio'] | undefined): AudioTrackOption[] {
    if (!rawAudio?.length) return []
    const cached = standardAudioCache.get(rawAudio)
    if (cached && cached.len === rawAudio.length) {
        return cached.tracks
    }
    const standard = rawAudio.filter(a => a?.baseUrl).sort((a, b) => b.id - a.id)
    const tracks: AudioTrackOption[] = new Array(standard.length)
    for (let i = 0; i < standard.length; i++) {
        const a = standard[i]
        tracks[i] = {
            id: a.id,
            label: getAudioLabel(a),
            codecs: a.codecs || 'mp4a.40.2',
            bandwidth: a.bandwidth || 0,
            baseUrl: a.baseUrl,
            backupUrls: a.backupUrl || [],
            kind: 'aac',
        }
    }
    standardAudioCache.set(rawAudio, { len: rawAudio.length, tracks })
    return tracks
}

export function listAudioTracks(info: PlayInfo): AudioTrackOption[] {
    const tracks: AudioTrackOption[] = []
    const flac = info.dash?.flac?.audio
    if (flac?.baseUrl) {
        tracks.push({
            id: flac.id || 30251,
            label: getAudioLabel(flac),
            codecs: flac.codecs || 'fLaC',
            bandwidth: flac.bandwidth || 0,
            baseUrl: flac.baseUrl,
            backupUrls: flac.backupUrl || [],
            kind: 'flac',
        })
    }
    for (const d of info.dash?.dolby?.audio || []) {
        if (!d?.baseUrl) continue
        tracks.push({
            id: d.id || 30250,
            label: getAudioLabel(d),
            codecs: d.codecs || 'ec-3',
            bandwidth: d.bandwidth || 0,
            baseUrl: d.baseUrl,
            backupUrls: d.backupUrl || [],
            kind: 'dolby',
        })
    }
    const std = getSortedStandardAudio(info.dash?.audio)
    for (let i = 0; i < std.length; i++) {
        tracks.push(std[i])
    }
    return tracks
}

export function selectAudio(info: PlayInfo, preference: AudioPreference | boolean = 'hires') {
    const mode: AudioPreference = typeof preference === 'boolean' ? (preference ? 'hires' : 'aac') : preference
    const flacRaw = info.dash?.flac?.audio
    const dolbyList = info.dash?.dolby?.audio
    let firstDolby: Media<'audio'> | undefined
    if (dolbyList?.length) {
        for (let i = 0; i < dolbyList.length; i++) {
            if (dolbyList[i]?.baseUrl) { firstDolby = dolbyList[i]; break }
        }
    }
    const stdTracks = getSortedStandardAudio(info.dash?.audio)
    const firstStd = stdTracks[0]

    const pickFlac = () => flacRaw?.baseUrl ? {
        audio: flacRaw.baseUrl,
        backupUrls: flacRaw.backupUrl || [],
        id: flacRaw.id || 30251,
        codecs: flacRaw.codecs || 'fLaC',
        bandwidth: flacRaw.bandwidth || 0,
        label: getAudioLabel(flacRaw),
    } : null

    const pickDolby = () => firstDolby ? {
        audio: firstDolby.baseUrl,
        backupUrls: firstDolby.backupUrl || [],
        id: firstDolby.id || 30250,
        codecs: firstDolby.codecs || 'ec-3',
        bandwidth: firstDolby.bandwidth || 0,
        label: getAudioLabel(firstDolby),
    } : null

    const pickAAC = () => firstStd ? {
        audio: firstStd.baseUrl,
        backupUrls: firstStd.backupUrls,
        id: firstStd.id,
        codecs: firstStd.codecs,
        bandwidth: firstStd.bandwidth,
        label: firstStd.label,
    } : null

    let chosen = mode === 'hires'
        ? (pickFlac() || pickDolby() || pickAAC())
        : mode === 'dolby'
            ? (pickDolby() || pickFlac() || pickAAC())
            : (pickAAC() || pickFlac() || pickDolby())

    if (!chosen) throw new Error('未找到可用的音频，请选择仅视频或稍后重试。')
    return chosen
}

export function selectAudioURL(info: PlayInfo, preferHiRes = true): string {
    return selectAudio(info, preferHiRes ? 'hires' : 'aac').audio
}

export function selectVideo(info: PlayInfo, format: VideoFormat, preferredCodec = 12) {
    const codecOrder = [preferredCodec, 12, 7, 13]
    let best: PlayInfo['dash']['video'][number] | undefined
    let bestPriority = Infinity
    for (const item of info.dash?.video || []) {
        if (item.id !== format || !item.baseUrl) continue
        const priority = codecOrder.indexOf(item.codecid)
        if (priority >= 0 && priority < bestPriority) {
            best = item
            bestPriority = priority
        } else if (priority < 0 && !best) {
            best = item
        }
    }
    if (!best?.baseUrl) throw new Error('未找到所选画质的视频，请选择其他画质后重试。')
    return {
        video: best.baseUrl,
        backupUrls: best.backupUrl || [],
        width: best.width || 0,
        height: best.height || 0,
        codecs: best.codecs || '',
        frameRate: best.frameRate || '',
        bandwidth: best.bandwidth || 0,
        label: getFormatLabel(info, format),
    }
}

export function resolveOutputExt(downloadType: 'audio' | 'video' | 'merge', container: ContainerMode, audioCodec = '', includeDanmaku = false): string {
    if (downloadType === 'audio') {
        if (container === 'mp4') return '.m4a'
        if (container === 'mkv') return '.mkv'
        if (audioCodec.toLowerCase().includes('flac')) return '.flac'
        return '.m4a'
    }
    if (container === 'mkv') return '.mkv'
    if (container === 'auto' && includeDanmaku) return '.mkv'
    return '.mp4'
}

export function estimateSizeBytes(durationSec: number, videoBandwidth: number, audioBandwidth: number, outputExt = '.mp4'): number {
    if (!Number.isFinite(durationSec) || durationSec <= 0) return 0
    const overheadMap: Record<string, number> = {
        '.mp4': 1.008,
        '.mkv': 1.004,
        '.m4a': 1.006,
        '.flac': 1.002,
    }
    const factor = overheadMap[outputExt.toLowerCase()] ?? 1.006
    return Math.round(durationSec * ((videoBandwidth + audioBandwidth) / 8) * factor)
}
