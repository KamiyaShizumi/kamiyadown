import type { MultiTrackSpec, PlayInfo, TrackSpec } from './type'
import { getAudioLabel, getFormatLabel } from './media'

export type MultiTrackOption = TrackSpec & {
    displayTitle: string
    displayMeta: string
}

export type MultiTrackCatalog = {
    videos: MultiTrackOption[]
    audios: MultiTrackOption[]
    subtitles: MultiTrackOption[]
    subtitleStatus: 'ok' | 'empty' | 'unavailable'
    subtitleNote: string
}

export function extractMultiTrackCatalog(info: PlayInfo): MultiTrackCatalog {
    const videos: MultiTrackOption[] = []
    const seenVideo = new Set<string>()
    for (const v of info.dash?.video || []) {
        if (!v?.baseUrl) continue
        const key = `v:${v.id}:${v.codecid}:${v.width}x${v.height}:${v.codecs || ''}`
        if (seenVideo.has(key)) continue
        seenVideo.add(key)
        const fmtLabel = getFormatLabel(info, v.id)
        const codecShort = (v.codecs || '').split('.')[0] || 'video'
        const res = v.width > 0 && v.height > 0 ? `${v.width}×${v.height}` : ''
        const title = [fmtLabel, res, codecShort].filter(Boolean).join(' ')
        videos.push({
            key,
            kind: 'video',
            url: v.baseUrl,
            backupUrls: v.backupUrl || [],
            format: v.id,
            codec: v.codecs || '',
            label: fmtLabel,
            title,
            width: v.width || 0,
            height: v.height || 0,
            bandwidth: v.bandwidth || 0,
            displayTitle: title,
            displayMeta: [
                v.frameRate ? `${Math.round(Number.parseFloat(v.frameRate))}fps` : '',
                v.bandwidth > 0 ? `${Math.round(v.bandwidth / 1000)} kbps` : '',
                v.backupUrl?.length ? `含 ${v.backupUrl.length} 个候选镜像` : '',
            ].filter(Boolean).join(' · '),
        })
    }
    videos.sort((a, b) => (b.height || 0) - (a.height || 0) || (b.bandwidth || 0) - (a.bandwidth || 0))

    const audios: MultiTrackOption[] = []
    const seenAudio = new Set<string>()
    const pushAudio = (a: NonNullable<PlayInfo['dash']['audio']>[number], kindTag: string) => {
        if (!a?.baseUrl) return
        const rawLang = ((a as { lang?: string }).lang || '').trim()
        const key = `a:${a.id}:${a.codecs || ''}:${rawLang}`
        if (seenAudio.has(key)) return
        seenAudio.add(key)
        const label = getAudioLabel(a)
        const codecShort = (a.codecs || '').split('.')[0] || kindTag
        const langNote = rawLang ? `语言 ${rawLang}` : '语言未知'
        const title = [label, codecShort, rawLang].filter(Boolean).join(' ')
        audios.push({
            key,
            kind: 'audio',
            url: a.baseUrl,
            backupUrls: a.backupUrl || [],
            format: a.id,
            codec: a.codecs || '',
            label,
            language: rawLang || 'und',
            title,
            bandwidth: a.bandwidth || 0,
            displayTitle: [label, codecShort].filter(Boolean).join(' · '),
            displayMeta: [
                langNote,
                a.bandwidth > 0 ? `${Math.round(a.bandwidth / 1000)} kbps` : '',
                a.backupUrl?.length ? `含 ${a.backupUrl.length} 个候选镜像` : '',
            ].filter(Boolean).join(' · '),
        })
    }
    if (info.dash?.flac?.audio) pushAudio(info.dash.flac.audio, 'FLAC')
    for (const d of info.dash?.dolby?.audio || []) pushAudio(d, 'Dolby')
    for (const a of info.dash?.audio || []) pushAudio(a, 'AAC')

    const subtitles: MultiTrackOption[] = []
    const seenSub = new Set<string>()
    for (const s of info.subtitles || []) {
        if (!s?.subtitle_url) continue
        const key = `s:${s.lan || 'und'}:${s.subtitle_url}`
        if (seenSub.has(key)) continue
        seenSub.add(key)
        const title = (s.lan_doc || s.lan || '未标注语言字幕').trim()
        const low = s.subtitle_url.toLowerCase()
        const subFormat = low.includes('.ass')
            ? 'ass'
            : low.includes('.vtt')
                ? 'vtt'
                : low.includes('.srt')
                    ? 'srt'
                    : 'bcc'
        subtitles.push({
            key,
            kind: 'subtitle',
            url: s.subtitle_url,
            language: s.lan || 'und',
            label: title,
            title,
            subFormat,
            displayTitle: s.is_ai ? `${title}（AI 字幕）` : title,
            displayMeta: `${s.lan || '语言未知'} · ${subFormat.toUpperCase()}`,
        })
    }

    const subtitleStatus: 'ok' | 'empty' | 'unavailable' = subtitles.length > 0
        ? 'ok'
        : info.subtitle_status === 'unavailable'
            ? 'unavailable'
            : 'empty'
    const subtitleNote = subtitleStatus === 'ok'
        ? `检测到 ${subtitles.length} 条可封装字幕轨（与弹幕 ASS 独立列出）。`
        : subtitleStatus === 'unavailable'
            ? '当前无法获取普通字幕列表（受权限、接口或网络限制），未伪造字幕轨。'
            : '源站未提供可封装的普通语言字幕；如需弹幕请单独勾选「包含弹幕」。'

    return { videos, audios, subtitles, subtitleStatus, subtitleNote }
}

export function buildMultiTrackSpec(
    catalog: MultiTrackCatalog,
    selectedVideoKeys: Set<string>,
    selectedAudioKeys: Set<string>,
    selectedSubKeys: Set<string>,
    defaultVideoKey: string,
    defaultAudioKey: string,
    defaultSubKey: string, // '' = default off
): MultiTrackSpec {
    const tracks: TrackSpec[] = []
    for (const v of catalog.videos) {
        if (!selectedVideoKeys.has(v.key)) continue
        tracks.push({
            key: v.key,
            kind: 'video',
            url: v.url,
            backupUrls: v.backupUrls,
            format: v.format,
            codec: v.codec,
            label: v.label,
            title: v.title,
            width: v.width,
            height: v.height,
            bandwidth: v.bandwidth,
            default: v.key === defaultVideoKey,
        })
    }
    for (const a of catalog.audios) {
        if (!selectedAudioKeys.has(a.key)) continue
        tracks.push({
            key: a.key,
            kind: 'audio',
            url: a.url,
            backupUrls: a.backupUrls,
            format: a.format,
            codec: a.codec,
            label: a.label,
            language: a.language,
            title: a.title,
            bandwidth: a.bandwidth,
            default: a.key === defaultAudioKey,
        })
    }
    for (const s of catalog.subtitles) {
        if (!selectedSubKeys.has(s.key)) continue
        tracks.push({
            key: s.key,
            kind: 'subtitle',
            url: s.url,
            language: s.language,
            label: s.label,
            title: s.title,
            subFormat: s.subFormat,
            default: Boolean(defaultSubKey) && s.key === defaultSubKey,
        })
    }
    return { tracks }
}
