import { test, expect } from '@playwright/test'
import { formatBitrate, formatBytes, formatDuration, formatSpeed, transferPhase } from '../src/task/transfer'

test('速度单位及极小和非法值保持可读', () => {
    expect(formatSpeed(0)).toBe('0 B/s')
    expect(formatSpeed(.5)).toBe('1 B/s')
    expect(formatSpeed(1024)).toBe('1.0 KB/s')
    expect(formatSpeed(1024 ** 2 * 2.5)).toBe('2.5 MB/s')
    expect(formatSpeed(-1)).toBe('0 B/s')
    expect(formatSpeed(Infinity)).toBe('0 B/s')
    expect(formatBytes(NaN)).toBe('0 B')
    expect(formatDuration(85)).toBe('1分25秒')
    expect(formatBitrate(12400000)).toBe('12.4 Mbps')
    expect(formatBitrate(320000)).toBe('320 kbps')
})
test('仅视频任务从视频进度读取状态', () => {
    expect(transferPhase({ downloadType: 'video', audioProgress: 0, videoProgress: 0, mergeProgress: 0 })).toBe('video')
})
