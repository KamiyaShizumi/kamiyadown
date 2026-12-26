// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed payload.zip
var payloadZip []byte

const (
	appName      = "kamiyadown"
	appAuthor    = "KamiyaShizumi"
	appVersion   = "2.4.0"
	runRegKey        = `Software\Microsoft\Windows\CurrentVersion\Run`
	uninstRegKey     = `Software\Microsoft\Windows\CurrentVersion\Uninstall\kamiyadown`
	manifestFileName = "install-manifest.json"
)

type installManifest struct {
	AppName        string   `json:"appName"`
	Version        string   `json:"version"`
	InstallDir     string   `json:"installDir"`
	Files          []string `json:"files"`
	Dirs           []string `json:"dirs"`
	PathOwned      bool     `json:"pathOwned"`
	PathOwnedEntry string   `json:"pathOwnedEntry,omitempty"`
}

func manifestPath(installDir string) string {
	return filepath.Join(installDir, manifestFileName)
}

func readInstallManifest(installDir string) (*installManifest, error) {
	b, err := os.ReadFile(manifestPath(installDir))
	if err != nil {
		return nil, err
	}
	var m installManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m.AppName != appName {
		return nil, fmt.Errorf("manifest app mismatch: %q", m.AppName)
	}
	return &m, nil
}

func writeInstallManifest(installDir string, m installManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath(installDir), append(b, '\n'), 0644)
}

func validateInstallDir(destDir string) error {
	clean := filepath.Clean(strings.TrimSpace(destDir))
	if clean == "" || clean == "." {
		return fmt.Errorf("安装目录不能为空")
	}
	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("安装路径不是目录：%s", clean)
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if _, merr := readInstallManifest(clean); merr == nil {
		return nil
	}
	return fmt.Errorf("拒绝覆盖非空且未由 kamiyadown 管理的目录：%s。请选择空目录或新建 kamiyadown 子目录。", clean)
}

type regInstallState struct {
	InstallLocation string
	PathOwned       bool
	PathOwnedEntry  string
}

func readRegInstallState(uninstKey string) regInstallState {
	var st regInstallState
	uk, err := registry.OpenKey(registry.CURRENT_USER, uninstKey, registry.QUERY_VALUE)
	if err != nil {
		return st
	}
	defer uk.Close()
	if loc, _, err := uk.GetStringValue("InstallLocation"); err == nil {
		st.InstallLocation = loc
	}
	if owned, _, err := uk.GetIntegerValue("PathOwned"); err == nil && owned == 1 {
		st.PathOwned = true
	}
	if entry, _, err := uk.GetStringValue("PathOwnedEntry"); err == nil {
		st.PathOwnedEntry = entry
	}
	return st
}

type installOptions struct {
	InstallDir    string
	DesktopDir    string
	CreateDesktop bool
	EnableStartup bool
	AddToPath     bool
	LaunchAfter   bool
	WriteRegistry bool
	TestRegRoot   string
	Silent        bool
	Uninstall     bool
}

func (o installOptions) regKeys() (envKey, runKey, uninstKey string) {
	if root := strings.TrimSpace(o.TestRegRoot); root != "" {
		return root + `\Environment`, root + `\Run`, root + `\Uninstall\kamiyadown`
	}
	return defaultEnvRegKey, runRegKey, uninstRegKey
}

func defaultInstallDir() string {
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return filepath.Join(local, "Programs", appName)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "AppData", "Local", "Programs", appName)
	}
	return `C:\kamiyadown`
}

func defaultDesktopDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Desktop")
	}
	return ""
}

func startMenuShortcutPath() string {
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		return filepath.Join(appdata, "Microsoft", "Windows", "Start Menu", "Programs", "kamiyadown.lnk")
	}
	return ""
}

func extractPayload(zipBytes []byte, destDir string, onProgress func(int, string)) ([]string, []string, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, nil, fmt.Errorf("安装包数据损坏: %w", err)
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, nil, err
	}
	total := len(zr.File)
	if total == 0 {
		return nil, nil, fmt.Errorf("安装包内容为空")
	}
	cleanDest := filepath.Clean(destDir)
	fileSet := make(map[string]struct{})
	dirSet := make(map[string]struct{})
	recordDirs := func(relFile string) {
		d := filepath.ToSlash(filepath.Dir(relFile))
		for d != "." && d != "/" && d != "" {
			dirSet[d] = struct{}{}
			next := filepath.ToSlash(filepath.Dir(d))
			if next == d {
				break
			}
			d = next
		}
	}
	for i, f := range zr.File {
		normName := strings.ReplaceAll(f.Name, `\`, "/")
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(normName, "/")
		rel := filepath.FromSlash(strings.TrimSuffix(normName, "/"))
		if rel == "" || rel == "." {
			continue
		}
		target := filepath.Join(cleanDest, rel)
		if !strings.HasPrefix(target, cleanDest+string(filepath.Separator)) && target != cleanDest {
			return nil, nil, fmt.Errorf("非法路径: %s", f.Name)
		}
		if isDir {
			if err := os.MkdirAll(target, 0755); err != nil {
				return nil, nil, err
			}
			relSlash := strings.TrimSuffix(filepath.ToSlash(rel), "/")
			if relSlash != "" && relSlash != "." {
				dirSet[relSlash] = struct{}{}
				recordDirs(relSlash + "/_")
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return nil, nil, err
		}
		rc, err := f.Open()
		if err != nil {
			return nil, nil, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		if err != nil {
			rc.Close()
			return nil, nil, err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return nil, nil, copyErr
		}
		if closeErr != nil {
			return nil, nil, closeErr
		}
		relSlash := filepath.ToSlash(rel)
		fileSet[relSlash] = struct{}{}
		recordDirs(relSlash)
		if onProgress != nil {
			pct := 10 + (i+1)*70/total
			onProgress(pct, "正在展开组件："+filepath.Base(target))
		}
	}
	files := make([]string, 0, len(fileSet))
	for f := range fileSet {
		files = append(files, f)
	}
	sort.Strings(files)
	dirs := make([]string, 0, len(dirSet))
	for d := range dirSet {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return files, dirs, nil
}

func stopRunningApp(installDir string) {
	// Stop any running kamiyadown.exe so binary replacement succeeds cleanly.
	exePath := strings.ReplaceAll(filepath.Join(installDir, "kamiyadown.exe"), "'", "''")
	script := fmt.Sprintf("Get-Process -Name kamiyadown -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq '%s' } | Stop-Process -Force -ErrorAction SilentlyContinue", exePath)
	cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

func createShortcut(lnkPath, targetExe, workDir, desc string) error {
	if lnkPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(lnkPath), 0755); err != nil {
		return err
	}
	esc := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	ps := fmt.Sprintf(`$s=(New-Object -COM WScript.Shell).CreateShortcut('%s');$s.TargetPath='%s';$s.WorkingDirectory='%s';$s.IconLocation='%s,0';$s.Description='%s';$s.Save()`,
		esc(lnkPath), esc(targetExe), esc(workDir), esc(targetExe), esc(desc))
	cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("创建快捷方式失败: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func startupCommand(exePath string) string {
	return `"` + exePath + `" --background`
}

func registerStartupAndUninstall(opts installOptions, exePath, uninstPath string) (bool, string, error) {
	envKey, runKey, uninstKey := opts.regKeys()
	prev := readRegInstallState(uninstKey)
	sameDir := prev.InstallLocation != "" && normalizePathEntry(prev.InstallLocation) == normalizePathEntry(opts.InstallDir)

	// If switching install directories, clean up only our previously owned PATH entry.
	if !sameDir && prev.PathOwned && prev.PathOwnedEntry != "" {
		_, _, _ = removeOwnedUserPathEntry(envKey, prev.PathOwnedEntry)
	}

	if opts.EnableStartup {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
		if err != nil {
			return false, "", fmt.Errorf("写入开机自启注册表失败: %w", err)
		}
		err = k.SetStringValue(appName, startupCommand(exePath))
		k.Close()
		if err != nil {
			return false, "", fmt.Errorf("设置开机自启值失败: %w", err)
		}
	}

	pathOwned := false
	pathOwnedEntry := ""
	if opts.AddToPath {
		if sameDir && prev.PathOwned && prev.PathOwnedEntry != "" {
			// Retain ownership only if our previous entry is still present.
			if cur, _, exists, rerr := readUserPathKey(envKey); rerr == nil && exists && pathContainsEquivalent(cur, prev.PathOwnedEntry) {
				pathOwned = true
				pathOwnedEntry = prev.PathOwnedEntry
			} else {
				added, raw, err := ensureUserPathEntry(envKey, opts.InstallDir)
				if err != nil {
					return false, "", err
				}
				pathOwned = added
				pathOwnedEntry = raw
			}
		} else {
			added, raw, err := ensureUserPathEntry(envKey, opts.InstallDir)
			if err != nil {
				return false, "", err
			}
			pathOwned = added
			pathOwnedEntry = raw
		}
	} else if sameDir && prev.PathOwned && prev.PathOwnedEntry != "" {
		// User explicitly unchecked PATH on reinstall; remove only our previously owned entry.
		_, _, _ = removeOwnedUserPathEntry(envKey, prev.PathOwnedEntry)
	}

	uk, _, err := registry.CreateKey(registry.CURRENT_USER, uninstKey, registry.SET_VALUE)
	if err != nil {
		return pathOwned, pathOwnedEntry, fmt.Errorf("写入卸载信息失败: %w", err)
	}
	defer uk.Close()
	_ = uk.SetStringValue("DisplayName", appName)
	_ = uk.SetStringValue("DisplayVersion", appVersion)
	_ = uk.SetStringValue("Publisher", appAuthor)
	_ = uk.SetStringValue("InstallLocation", opts.InstallDir)
	_ = uk.SetStringValue("DisplayIcon", exePath+",0")
	_ = uk.SetStringValue("UninstallString", `"`+uninstPath+`" --uninstall`)
	_ = uk.SetDWordValue("NoModify", 1)
	_ = uk.SetDWordValue("NoRepair", 1)
	if pathOwned && pathOwnedEntry != "" {
		_ = uk.SetDWordValue("PathOwned", 1)
		_ = uk.SetStringValue("PathOwnedEntry", pathOwnedEntry)
	} else {
		_ = uk.SetDWordValue("PathOwned", 0)
		_ = uk.DeleteValue("PathOwnedEntry")
	}
	return pathOwned, pathOwnedEntry, nil
}

func runInstall(opts installOptions, onProgress func(int, string)) error {
	if onProgress != nil {
		onProgress(5, "正在准备安装目录…")
	}
	if err := validateInstallDir(opts.InstallDir); err != nil {
		return err
	}
	stopRunningApp(opts.InstallDir)
	files, dirs, err := extractPayload(payloadZip, opts.InstallDir, onProgress)
	if err != nil {
		return err
	}
	exePath := filepath.Join(opts.InstallDir, "kamiyadown.exe")
	uninstPath := filepath.Join(opts.InstallDir, "uninstall.exe")

	if onProgress != nil {
		onProgress(82, "正在安装卸载程序…")
	}
	if selfExe, err := os.Executable(); err == nil && !strings.EqualFold(selfExe, uninstPath) {
		if data, rerr := os.ReadFile(selfExe); rerr == nil {
			_ = os.WriteFile(uninstPath, data, 0755)
			files = append(files, "uninstall.exe")
		}
	}

	if opts.CreateDesktop && opts.DesktopDir != "" {
		if onProgress != nil {
			onProgress(88, "正在创建桌面快捷方式…")
		}
		if err := createShortcut(filepath.Join(opts.DesktopDir, "kamiyadown.lnk"), exePath, opts.InstallDir, "kamiyadown 视频解析下载工具"); err != nil {
			return err
		}
	}

	pathOwned := false
	pathOwnedEntry := ""
	if opts.WriteRegistry || strings.TrimSpace(opts.TestRegRoot) != "" {
		if opts.WriteRegistry && strings.TrimSpace(opts.TestRegRoot) == "" {
			if sm := startMenuShortcutPath(); sm != "" {
				if err := createShortcut(sm, exePath, opts.InstallDir, "kamiyadown 视频解析下载工具"); err != nil {
					return err
				}
			}
		}
		if onProgress != nil {
			onProgress(94, "正在配置用户 PATH 与系统注册…")
		}
		pathOwned, pathOwnedEntry, err = registerStartupAndUninstall(opts, exePath, uninstPath)
		if err != nil {
			return err
		}
	}

	// Merge any prior manifest files/dirs so upgrades never orphan previously owned files.
	fileSet := make(map[string]struct{}, len(files))
	dirSet := make(map[string]struct{}, len(dirs))
	if prior, perr := readInstallManifest(opts.InstallDir); perr == nil {
		for _, f := range prior.Files {
			fileSet[filepath.ToSlash(f)] = struct{}{}
		}
		for _, d := range prior.Dirs {
			dirSet[filepath.ToSlash(d)] = struct{}{}
		}
	}
	for _, f := range files {
		fileSet[filepath.ToSlash(f)] = struct{}{}
	}
	for _, d := range dirs {
		dirSet[filepath.ToSlash(d)] = struct{}{}
	}
	dedupFiles := make([]string, 0, len(fileSet))
	for f := range fileSet {
		dedupFiles = append(dedupFiles, f)
	}
	sort.Strings(dedupFiles)
	dedupDirs := make([]string, 0, len(dirSet))
	for d := range dirSet {
		dedupDirs = append(dedupDirs, d)
	}
	sort.Strings(dedupDirs)

	manifest := installManifest{
		AppName:        appName,
		Version:        appVersion,
		InstallDir:     filepath.Clean(opts.InstallDir),
		Files:          dedupFiles,
		Dirs:           dedupDirs,
		PathOwned:      pathOwned,
		PathOwnedEntry: pathOwnedEntry,
	}
	if err := writeInstallManifest(opts.InstallDir, manifest); err != nil {
		return fmt.Errorf("写入安装清单失败: %w", err)
	}

	if onProgress != nil {
		onProgress(100, "安装完成！")
	}
	if opts.LaunchAfter {
		cmd := exec.Command(exePath)
		cmd.Dir = opts.InstallDir
		_ = cmd.Start()
	}
	return nil
}

func runUninstall(opts installOptions) error {
	installDir := opts.InstallDir
	if installDir == "" {
		if selfExe, err := os.Executable(); err == nil {
			installDir = filepath.Dir(selfExe)
		}
	}
	cleanDir := filepath.Clean(installDir)
	stopRunningApp(cleanDir)
	if opts.DesktopDir != "" {
		_ = os.Remove(filepath.Join(opts.DesktopDir, "kamiyadown.lnk"))
	}

	manifest, manifestErr := readInstallManifest(cleanDir)
	pathOwned := false
	pathOwnedEntry := ""
	if manifestErr == nil && manifest.PathOwned && manifest.PathOwnedEntry != "" {
		pathOwned = true
		pathOwnedEntry = manifest.PathOwnedEntry
	}

	if opts.WriteRegistry || strings.TrimSpace(opts.TestRegRoot) != "" {
		envKey, runKey, uninstKey := opts.regKeys()
		regState := readRegInstallState(uninstKey)
		if regState.PathOwned && regState.PathOwnedEntry != "" {
			pathOwned = true
			pathOwnedEntry = regState.PathOwnedEntry
		} else if regState.InstallLocation != "" {
			// Registry record exists and explicitly says PathOwned == false.
			pathOwned = false
			pathOwnedEntry = ""
		}
		if opts.WriteRegistry && strings.TrimSpace(opts.TestRegRoot) == "" {
			if sm := startMenuShortcutPath(); sm != "" {
				_ = os.Remove(sm)
			}
		}
		if pathOwned && pathOwnedEntry != "" {
			_, _, _ = removeOwnedUserPathEntry(envKey, pathOwnedEntry)
		}
		if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
			_ = k.DeleteValue(appName)
			k.Close()
		}
		_ = registry.DeleteKey(registry.CURRENT_USER, uninstKey)
	}

	if manifestErr == nil {
		for _, rel := range manifest.Files {
			target := filepath.Join(cleanDir, filepath.FromSlash(rel))
			if !strings.HasPrefix(target, cleanDir+string(filepath.Separator)) {
				continue
			}
			_ = os.Remove(target)
		}
		_ = os.Remove(manifestPath(cleanDir))
		// Remove empty managed directories deepest-first; non-empty dirs are preserved.
		dirs := append([]string(nil), manifest.Dirs...)
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
		for _, rel := range dirs {
			target := filepath.Join(cleanDir, filepath.FromSlash(rel))
			if !strings.HasPrefix(target, cleanDir+string(filepath.Separator)) {
				continue
			}
			_ = os.Remove(target)
		}
		// Remove installDir only if completely empty.
		_ = os.Remove(cleanDir)
	}
	return nil
}

// --- Native Win32 GUI Wizard ---
var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClassExW     = user32.NewProc("RegisterClassExW")
	pCreateWindowExW      = user32.NewProc("CreateWindowExW")
	pDefWindowProcW       = user32.NewProc("DefWindowProcW")
	pGetMessageW          = user32.NewProc("GetMessageW")
	pTranslateMessage     = user32.NewProc("TranslateMessage")
	pDispatchMessageW     = user32.NewProc("DispatchMessageW")
	pPostQuitMessage      = user32.NewProc("PostQuitMessage")
	pSendMessageW         = user32.NewProc("SendMessageW")
	pSetWindowTextW       = user32.NewProc("SetWindowTextW")
	pGetWindowTextW       = user32.NewProc("GetWindowTextW")
	pEnableWindow         = user32.NewProc("EnableWindow")
	pMessageBoxW          = user32.NewProc("MessageBoxW")
	pShowWindow           = user32.NewProc("ShowWindow")
	pUpdateWindow         = user32.NewProc("UpdateWindow")
	pPostMessageW         = user32.NewProc("PostMessageW")
	pLoadIconW            = user32.NewProc("LoadIconW")
	pLoadCursorW          = user32.NewProc("LoadCursorW")
	pGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	pCreateFontW          = gdi32.NewProc("CreateFontW")
	pInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
	pSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
	pGetModuleHandleW     = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsVisible     = 0x10000000
	wsChild       = 0x40000000
	wsTabStop     = 0x00010000
	wsBorder      = 0x00800000
	esAutoHScroll = 0x0080
	bsAutoCheck   = 0x0003
	bsDefPushBtn  = 0x0001
	wmCreate      = 0x0001
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmSetFont     = 0x0030
	wmAppProgress = 0x8001
	wmAppDone     = 0x8002
	pbmSetPos     = 0x0402
	bmGetCheck    = 0x00F0
	bmSetCheck    = 0x00F1
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type point struct{ x, y int32 }
type msg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

var (
	hMain, hEditDir, hBtnBrowse, hChkPath, hChkDesktop, hChkStartup, hChkLaunch, hProgress, hStatus, hBtnInstall, hBtnClose windows.Handle
	hFontTitle, hFontBody                                                                                                   windows.Handle
	guiOpts                                                                                                                 installOptions
	installDone                                                                                                             bool
	lastStatus                                                                                                              string
)

func utf16Ptr(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func setFont(h, f windows.Handle) { pSendMessageW.Call(uintptr(h), wmSetFont, uintptr(f), 1) }

func createCtrl(cls, text string, style uint32, x, y, w, h int32, id uintptr) windows.Handle {
	r, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16Ptr(cls))), uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(wsChild|wsVisible|style), uintptr(x), uintptr(y), uintptr(w), uintptr(h), uintptr(hMain), id, 0, 0)
	ctrl := windows.Handle(r)
	setFont(ctrl, hFontBody)
	return ctrl
}

func wndProc(hwnd windows.Handle, m uint32, wParam, lParam uintptr) uintptr {
	switch m {
	case wmCommand:
		id := wParam & 0xFFFF
		switch id {
		case 101: // Browse
			type browseInfoW struct {
				hwndOwner      windows.Handle
				pidlRoot       uintptr
				pszDisplayName *uint16
				lpszTitle      *uint16
				ulFlags        uint32
				lpfn           uintptr
				lParam         uintptr
				iImage         int32
			}
			var buf [260]uint16
			bi := browseInfoW{hwndOwner: hwnd, pszDisplayName: &buf[0], lpszTitle: utf16Ptr("选择 kamiyadown 安装目录"), ulFlags: 0x0041}
			pidl, _, _ := pSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
			if pidl != 0 {
				var pathBuf [260]uint16
				ok, _, _ := pSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&pathBuf[0])))
				if ok != 0 {
					chosen := windows.UTF16ToString(pathBuf[:])
					if !strings.EqualFold(filepath.Base(chosen), appName) {
						chosen = filepath.Join(chosen, appName)
					}
					pSetWindowTextW.Call(uintptr(hEditDir), uintptr(unsafe.Pointer(utf16Ptr(chosen))))
				}
			}
		case 105: // Install / Finish
			if installDone {
				pPostQuitMessage.Call(0)
				return 0
			}
			var dirBuf [512]uint16
			pGetWindowTextW.Call(uintptr(hEditDir), uintptr(unsafe.Pointer(&dirBuf[0])), 512)
			guiOpts.InstallDir = strings.TrimSpace(windows.UTF16ToString(dirBuf[:]))
			if guiOpts.InstallDir == "" {
				guiOpts.InstallDir = defaultInstallDir()
			}
			r0, _, _ := pSendMessageW.Call(uintptr(hChkPath), bmGetCheck, 0, 0)
			r1, _, _ := pSendMessageW.Call(uintptr(hChkDesktop), bmGetCheck, 0, 0)
			r2, _, _ := pSendMessageW.Call(uintptr(hChkStartup), bmGetCheck, 0, 0)
			r3, _, _ := pSendMessageW.Call(uintptr(hChkLaunch), bmGetCheck, 0, 0)
			guiOpts.AddToPath = r0 == 1
			guiOpts.CreateDesktop = r1 == 1
			guiOpts.EnableStartup = r2 == 1
			guiOpts.LaunchAfter = r3 == 1
			for _, h := range []windows.Handle{hEditDir, hBtnBrowse, hChkPath, hChkDesktop, hChkStartup, hChkLaunch, hBtnInstall, hBtnClose} {
				pEnableWindow.Call(uintptr(h), 0)
			}
			go func() {
				err := runInstall(guiOpts, func(pct int, status string) {
					lastStatus = status
					pPostMessageW.Call(uintptr(hwnd), wmAppProgress, uintptr(pct), 0)
				})
				if err != nil {
					lastStatus = err.Error()
					pPostMessageW.Call(uintptr(hwnd), wmAppDone, 1, 0)
				} else {
					pPostMessageW.Call(uintptr(hwnd), wmAppDone, 0, 0)
				}
			}()
		case 106: // Cancel / Close
			pPostQuitMessage.Call(0)
		}
	case wmAppProgress:
		pSendMessageW.Call(uintptr(hProgress), pbmSetPos, wParam, 0)
		pSetWindowTextW.Call(uintptr(hStatus), uintptr(unsafe.Pointer(utf16Ptr(lastStatus))))
	case wmAppDone:
		pEnableWindow.Call(uintptr(hBtnInstall), 1)
		pEnableWindow.Call(uintptr(hBtnClose), 1)
		if wParam == 0 {
			installDone = true
			pSendMessageW.Call(uintptr(hProgress), pbmSetPos, 100, 0)
			pSetWindowTextW.Call(uintptr(hStatus), uintptr(unsafe.Pointer(utf16Ptr("已安装全部组件、创建桌面快捷方式并配置开机自启。"))))
			pSetWindowTextW.Call(uintptr(hBtnInstall), uintptr(unsafe.Pointer(utf16Ptr("完成"))))
			pSetWindowTextW.Call(uintptr(hBtnClose), uintptr(unsafe.Pointer(utf16Ptr("退出"))))
		} else {
			pSetWindowTextW.Call(uintptr(hStatus), uintptr(unsafe.Pointer(utf16Ptr("安装失败：" + lastStatus))))
			pMessageBoxW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(utf16Ptr(lastStatus))), uintptr(unsafe.Pointer(utf16Ptr("安装失败"))), 0x10)
		}
	case wmDestroy:
		pPostQuitMessage.Call(0)
	}
	ret, _, _ := pDefWindowProcW.Call(uintptr(hwnd), uintptr(m), wParam, lParam)
	return ret
}

func runGUI(opts installOptions) {
	runtime.LockOSThread()
	guiOpts = opts
	type initCC struct{ dwSize, dwICC uint32 }
	cc := initCC{dwSize: 8, dwICC: 0x00000020}
	pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&cc)))

	hInstR, _, _ := pGetModuleHandleW.Call(0)
	hInst := windows.Handle(hInstR)
	fTitle, _, _ := pCreateFontW.Call(24, 0, 0, 0, 700, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei UI"))))
	fBody, _, _ := pCreateFontW.Call(16, 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei UI"))))
	hFontTitle, hFontBody = windows.Handle(fTitle), windows.Handle(fBody)

	iconR, _, _ := pLoadIconW.Call(uintptr(hInst), 1)
	curR, _, _ := pLoadCursorW.Call(0, 32512)
	cls := utf16Ptr("kamiyadownSetupWnd")
	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInst,
		hIcon:         windows.Handle(iconR),
		hCursor:       windows.Handle(curR),
		hbrBackground: windows.Handle(6), // COLOR_WINDOW+1
		lpszClassName: cls,
	}
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	w, h := int32(560), int32(430)
	x, y := (int32(sw)-w)/2, (int32(sh)-h)/2
	hw, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(utf16Ptr("kamiyadown Setup — KamiyaShizumi"))),
		uintptr(wsOverlapped|wsCaption|wsSysMenu|wsMinimizeBox), uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, uintptr(hInst), 0)
	hMain = windows.Handle(hw)

	hTitle := createCtrl("STATIC", "安装 kamiyadown "+appVersion+" ("+appAuthor+")", 0, 28, 22, 500, 30, 0)
	setFont(hTitle, hFontTitle)
	createCtrl("STATIC", "统一包含 kamiyadown 桌面工作台与 kdown 命令行（需外部 FFmpeg，不内置）。", 0, 28, 58, 500, 24, 0)
	createCtrl("STATIC", "安装目录：", 0, 28, 98, 120, 22, 0)
	hEditDir = createCtrl("EDIT", opts.InstallDir, wsBorder|wsTabStop|esAutoHScroll, 28, 124, 406, 28, 100)
	hBtnBrowse = createCtrl("BUTTON", "浏览…", wsTabStop, 442, 123, 86, 30, 101)

	hChkPath = createCtrl("BUTTON", "将 kdown 命令行加入用户 PATH（推荐）", bsAutoCheck|wsTabStop, 28, 168, 360, 24, 109)
	hChkDesktop = createCtrl("BUTTON", "创建桌面快捷方式", bsAutoCheck|wsTabStop, 28, 196, 260, 24, 102)
	hChkStartup = createCtrl("BUTTON", "登录后自动启动（默认关闭，静默驻留托盘）", bsAutoCheck|wsTabStop, 28, 224, 360, 24, 103)
	hChkLaunch = createCtrl("BUTTON", "安装完成后立即启动 kamiyadown", bsAutoCheck|wsTabStop, 28, 252, 280, 24, 104)
	pSendMessageW.Call(uintptr(hChkPath), bmSetCheck, 1, 0)
	pSendMessageW.Call(uintptr(hChkDesktop), bmSetCheck, 1, 0)
	pSendMessageW.Call(uintptr(hChkStartup), bmSetCheck, 0, 0)
	pSendMessageW.Call(uintptr(hChkLaunch), bmSetCheck, 1, 0)

	hProgress = createCtrl("msctls_progress32", "", 0, 28, 294, 500, 18, 107)
	hStatus = createCtrl("STATIC", "准备就绪，点击「立即安装」开始展开组件。", 0, 28, 320, 500, 22, 108)
	hBtnInstall = createCtrl("BUTTON", "立即安装", bsDefPushBtn|wsTabStop, 336, 352, 96, 32, 105)
	hBtnClose = createCtrl("BUTTON", "取消", wsTabStop, 440, 352, 88, 32, 106)

	pShowWindow.Call(uintptr(hMain), 5)
	pUpdateWindow.Call(uintptr(hMain))

	var message msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}
}

func main() {
	opts := installOptions{}
	defaultUninstall := strings.EqualFold(filepath.Base(os.Args[0]), "uninstall.exe")
	flag.StringVar(&opts.InstallDir, "dir", defaultInstallDir(), "安装目录")
	flag.StringVar(&opts.DesktopDir, "desktop-dir", defaultDesktopDir(), "桌面目录")
	flag.BoolVar(&opts.CreateDesktop, "desktop", true, "创建桌面快捷方式")
	flag.BoolVar(&opts.EnableStartup, "startup", false, "注册登录后自动启动（默认关闭）")
	addToPath := flag.Bool("add-to-path", true, "将 kdown 命令行加入用户 PATH（推荐）")
	noAddToPath := flag.Bool("no-add-to-path", false, "不修改用户 PATH")
	noLaunch := flag.Bool("no-launch", false, "安装后不自动启动")
	noRegistry := flag.Bool("no-registry", false, "跳过写入系统注册表（用于测试）")
	flag.StringVar(&opts.TestRegRoot, "test-reg-root", "", "仅用于隔离测试：将注册表读写重定向到 HKCU\\<prefix>")
	flag.BoolVar(&opts.Silent, "silent", false, "静默执行安装或卸载")
	flag.BoolVar(&opts.Uninstall, "uninstall", defaultUninstall, "卸载 kamiyadown")
	flag.Parse()

	dirExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "dir" {
			dirExplicit = true
		}
	})

	opts.AddToPath = *addToPath && !*noAddToPath
	opts.LaunchAfter = !*noLaunch
	opts.WriteRegistry = !*noRegistry

	if opts.Uninstall {
		if !dirExplicit {
			resolvedDir := ""
			if selfExe, err := os.Executable(); err == nil {
				selfDir := filepath.Dir(selfExe)
				if _, merr := readInstallManifest(selfDir); merr == nil {
					resolvedDir = selfDir
				}
			}
			if resolvedDir == "" && (opts.WriteRegistry || strings.TrimSpace(opts.TestRegRoot) != "") {
				_, _, uninstKey := opts.regKeys()
				if st := readRegInstallState(uninstKey); strings.TrimSpace(st.InstallLocation) != "" {
					resolvedDir = st.InstallLocation
				}
			}
			if resolvedDir != "" {
				opts.InstallDir = resolvedDir
			}
		}
		err := runUninstall(opts)
		if !opts.Silent {
			if err != nil {
				pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16Ptr(err.Error()))), uintptr(unsafe.Pointer(utf16Ptr("卸载失败"))), 0x10)
			} else {
				pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("kamiyadown 已成功卸载。已保留您的下载文件和记录。"))), uintptr(unsafe.Pointer(utf16Ptr("卸载完成"))), 0x40)
			}
		}
		if err != nil {
			os.Exit(1)
		}
		return
	}

	if opts.Silent {
		if err := runInstall(opts, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	runGUI(opts)
}
