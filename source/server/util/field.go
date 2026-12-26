// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package util

type FieldUtil struct{}

func (f FieldUtil) AllowSelect() []string {
	return []string{
		"download_folder",
		"max_concurrent_downloads",
		"download_threads",
		"danmaku_opacity",
		"danmaku_area",
		"danmaku_font_scale",
		"danmaku_overlap",
		"ffmpeg_path",
	}
}

func (f FieldUtil) AllowUpdate() []string {
	return []string{
		"download_folder",
		"max_concurrent_downloads",
		"download_threads",
		"danmaku_opacity",
		"danmaku_area",
		"danmaku_font_scale",
		"danmaku_overlap",
		"ffmpeg_path",
	}
}

func (f FieldUtil) IsAllow(allFields []string, names ...string) bool {
	allowedFields := make(map[string]struct{})
	for _, field := range allFields {
		allowedFields[field] = struct{}{}
	}
	for _, name := range names {
		if _, exists := allowedFields[name]; !exists {
			return false
		}
	}
	return true
}

func (f FieldUtil) IsAllowSelect(names ...string) bool {
	return f.IsAllow(f.AllowSelect(), names...)
}

func (f FieldUtil) IsAllowUpdate(names ...string) bool {
	return f.IsAllow(f.AllowUpdate(), names...)
}
