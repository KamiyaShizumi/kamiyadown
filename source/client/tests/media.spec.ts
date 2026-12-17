import { test, expect } from '@playwright/test'
import { getAvailableBadges, resolveOutputExt, selectAudio, selectAudioURL, selectVideo } from '../src/work/media'
import type { PlayInfo } from '../src/work/type'

const fixture = () => ({ dash: {
    audio: [{ id: 30216, baseUrl: 'low' }, { id: 30280, baseUrl: 'high' }, { id: 30232, baseUrl: 'medium' }],
    video: [12, 7, 13].map(codecid => ({ id: 80, codecid, baseUrl: String(codecid), width: 1920, height: 1080 })),
    dolby: { type: 2, audio: [{ id: 30250, baseUrl: 'dolby', codecs: 'ec-3', bandwidth: 1024000 }] },
    flac: { display: true, audio: { id: 30251, baseUrl: 'flac', codecs: 'fLaC', bandwidth: 1400000 } },
} } as unknown as PlayInfo)

test('音频选择保留原始顺序，并遵循 Hi-Res 与杜比偏好', () => {
    const info = fixture()
    const original = [...info.dash.audio]
    expect(selectAudioURL(info)).toBe('flac')
    expect(selectAudioURL(info, false)).toBe('high')
    expect(selectAudio(info, 'dolby').audio).toBe('dolby')
    expect(selectAudio(info, 'aac').audio).toBe('high')
    expect(info.dash.audio).toEqual(original)
})

test('音频列表为空时使用可用格式，完全缺失时返回明确错误', () => {
    const info = fixture()
    info.dash.audio = []
    expect(selectAudioURL(info, false)).toBe('flac')
    info.dash.flac = { display: false, audio: null }
    expect(selectAudioURL(info)).toBe('dolby')
    info.dash.dolby = null
    expect(() => selectAudioURL(info)).toThrow('未找到可用的音频')
})

test('视频选择遵循编码偏好，并在指定编码缺失或未知编码时回退', () => {
    const info = fixture()
    expect(selectVideo(info, 80, 7).video).toBe('7')
    expect(selectVideo(info, 80, 13).video).toBe('13')
    info.dash.video = info.dash.video.filter(item => item.codecid !== 13)
    expect(selectVideo(info, 80, 13).video).toBe('12')
    info.dash.video = [{ id: 126, codecid: 99, baseUrl: 'dv-custom', width: 3840, height: 2160, codecs: 'dvh1.08.08' } as any]
    expect(selectVideo(info, 126).video).toBe('dv-custom')
    expect(() => selectVideo(info, 64)).toThrow('未找到所选画质的视频')
})

test('高规格流徽章与输出容器解析准确', () => {
    const info = fixture()
    info.dash.video.push({ id: 126, codecid: 12, baseUrl: 'dv', codecs: 'dvh1.08.08', width: 3840, height: 2160, frameRate: '120' } as any)
    info.dash.video.push({ id: 125, codecid: 12, baseUrl: 'hdr', codecs: 'hev1', width: 3840, height: 2160, frameRate: '60' } as any)
    const badges = getAvailableBadges(info)
    expect(badges).toContain('杜比视界')
    expect(badges).toContain('HDR')
    expect(badges).toContain('120帧')
    expect(badges).toContain('Hi-Res 无损')
    expect(badges).toContain('杜比全景声')
    expect(resolveOutputExt('audio', 'auto', 'fLaC')).toBe('.flac')
    expect(resolveOutputExt('audio', 'auto', 'mp4a.40.2')).toBe('.m4a')
    expect(resolveOutputExt('audio', 'mkv', 'fLaC')).toBe('.mkv')
    expect(resolveOutputExt('merge', 'mkv', 'ec-3')).toBe('.mkv')
    expect(resolveOutputExt('merge', 'auto', 'mp4a.40.2', true)).toBe('.mkv')
    expect(resolveOutputExt('merge', 'mp4', 'mp4a.40.2', true)).toBe('.mp4')
    expect(resolveOutputExt('audio', 'auto', 'mp4a.40.2', true)).toBe('.m4a')
})
