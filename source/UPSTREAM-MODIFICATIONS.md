# Upstream modification and attribution record

Upstream: [iuroc/bilidown](https://github.com/iuroc/bilidown) v2.1.1, commit feeba0d1aa0e831bdb31d9ae6f201e5117e4e657. The exact recovered tree was verified against the public mirror of that commit. Original [Apache License 2.0](LICENSE), copyright 2025 iuroc, is retained byte-for-byte.

Files below were modified or replaced by kamiyadown contributors relative to the recovered tree. Source comments or adjacent .NOTICE files identify the modified files. New kamiyadown files, including the CLI, are documented in the project change history. Original upstream copyright and licenses remain applicable to the upstream portions. See [root license](../LICENSE) and [change history](../MODIFICATIONS.md).

| Upstream path (relative to repository root) | Status in candidate |
| --- | --- |
| source/.gitignore | modified/replaced; in-file or adjacent notice |
| source/.vscode/settings.json | original bytes retained |
| source/LICENSE | original bytes retained |
| source/README.md | modified/replaced; in-file or adjacent notice |
| source/client/index.html | modified/replaced; in-file or adjacent notice |
| source/client/package.json | modified/replaced; in-file or adjacent notice |
| source/client/pnpm-lock.yaml | removed from source layout; replaced by npm lockfile |
| source/client/public/favicon-32x32.png | modified/replaced; in-file or adjacent notice |
| source/client/public/favicon.ico | modified/replaced; in-file or adjacent notice |
| source/client/src/error/index.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/header.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/index.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/login/data.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/login/index.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/mixin.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/scss/index.scss | modified/replaced; in-file or adjacent notice |
| source/client/src/setting/data.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/setting/index.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/setting/view.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/task/data.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/task/index.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/task/playerModal.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/view.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/data.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/index.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/mixin.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/type.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/view/inputBox.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/view/parseModal.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/view/videoInfoCard.ts | modified/replaced; in-file or adjacent notice |
| source/client/src/work/view/videoItemList.ts | modified/replaced; in-file or adjacent notice |
| source/client/tsconfig.json | modified/replaced; in-file or adjacent notice |
| source/client/vite.config.ts | modified/replaced; in-file or adjacent notice |
| source/docs/2024-11-05_090604.png | original bytes retained; historical upstream screenshot |
| source/server/.air.toml | modified/replaced; in-file or adjacent notice |
| source/server/.goreleaser.yaml | modified/replaced; in-file or adjacent notice |
| source/server/bilibili/bilibili_test.go | modified/replaced; in-file or adjacent notice |
| source/server/bilibili/client.go | modified/replaced; in-file or adjacent notice |
| source/server/bilibili/type.go | modified/replaced; in-file or adjacent notice |
| source/server/bilibili/video.go | modified/replaced; in-file or adjacent notice |
| source/server/bilibili/wbi.go | modified/replaced; in-file or adjacent notice |
| source/server/bilibili/wbi_test.go | modified/replaced; in-file or adjacent notice |
| source/server/common/common.go | modified/replaced; in-file or adjacent notice |
| source/server/go.mod | modified/replaced; in-file or adjacent notice |
| source/server/go.sum | modified/replaced; in-file or adjacent notice |
| source/server/main.go | modified/replaced; in-file or adjacent notice |
| source/server/router/login.go | modified/replaced; in-file or adjacent notice |
| source/server/router/router.go | modified/replaced; in-file or adjacent notice |
| source/server/router/task.go | modified/replaced; in-file or adjacent notice |
| source/server/router/video.go | modified/replaced; in-file or adjacent notice |
| source/server/task/task.go | modified/replaced; in-file or adjacent notice |
| source/server/task/task_test.go | modified/replaced; in-file or adjacent notice |
| source/server/util/db.go | modified/replaced; in-file or adjacent notice |
| source/server/util/field.go | modified/replaced; in-file or adjacent notice |
| source/server/util/res_error/res_error.go | modified/replaced; in-file or adjacent notice |
| source/server/util/response.go | modified/replaced; in-file or adjacent notice |
| source/server/util/semaphore.go | modified/replaced; in-file or adjacent notice |
| source/server/util/util.go | modified/replaced; in-file or adjacent notice |
| source/server/util/util_test.go | modified/replaced; in-file or adjacent notice |

Actual project history records contributions by KamiyaShizumi / original maintainers, Gemini Code Assist and Codex. This file preserves the established attribution without adding invented authors or republishing email addresses. The original local Git history remains intact.

## v2.4.0 (R73) Summary

- Unified GUI + `kdown` CLI product; standalone CLI ZIPs removed.
- Complete removal of LAN hosting, claim codes, staging, direct transfer, and LAN session UI/API/CLI code (historical DB rows preserved read-only as `legacy_removed`).
- Strict loopback-only server & managed on-demand CLI auto-start (`--managed-local --idle-timeout 120s`).
- External FFmpeg discovery & custom path configuration (`ffmpeg_path` / `kdown config set --ffmpeg`).
- Cross-mirror `If-Range` pinning for concurrent HTTP Range downloads on multi-CDN origins.
- Unified cross-platform packaging (Windows x64 Setup + Portable ZIP, Linux `amd64` `.deb`, macOS `arm64` `.pkg` stage `PENDING_NATIVE_MACOS`) built with `go1.27.3`.
