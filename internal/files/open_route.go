package files

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"block/internal/model"
)

// OpenRoute says where a clicked local file opens.
type OpenRoute uint8

const (
	RouteBlock      OpenRoute = iota // a Block tab
	RouteBrowser                     // the default web browser
	RouteDefaultApp                  // the OS default app
	RouteReveal                      // only shown in its folder, never launched
)

// RouteOpen is the single policy for clicked local files: web pages go to the
// browser, formats Block can show open in Block, and the rest go to the default
// app. Programs, scripts, and system shortcuts are never launched from a link.
// classify runs only when the extension alone does not decide.
func RouteOpen(path string, info os.FileInfo, classify func() (model.ClassifiedFile, error)) (OpenRoute, model.ClassifiedFile, error) {
	if IsWebPagePath(path) {
		return RouteBrowser, model.ClassifiedFile{}, nil
	}
	if classify != nil && (IsRegisteredPath(path) || !textEncodedForeignExts[extOf(path)]) {
		cf, err := classify()
		if err != nil {
			return RouteReveal, cf, err
		}
		switch cf.Kind {
		case model.OpenKindMarkdown, model.OpenKindSource, model.OpenKindPreview:
			return RouteBlock, cf, nil
		}
	}
	if IsLaunchable(path, info) {
		return RouteReveal, model.ClassifiedFile{}, nil
	}
	return RouteDefaultApp, model.ClassifiedFile{}, nil
}

// IsWebPagePath reports whether path is a page meant for a web browser.
func IsWebPagePath(path string) bool {
	switch extOf(path) {
	case "shtml", "mht", "mhtml":
		return true
	}
	return IsHTMLPath(path)
}

// textEncodedForeignExts may decode as text, but Block would show raw markup
// instead of the document.
var textEncodedForeignExts = map[string]bool{
	"rtf": true, "doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true,
	"odt": true, "ods": true, "odp": true, "fodt": true, "fods": true, "fodp": true,
	"pages": true, "numbers": true, "epub": true, "zip": true,
	"eps": true, "ps": true, "ics": true, "vcf": true,
}

// documentExts open by extension alone, so a stray executable bit (common on
// exFAT, NTFS, and network drives) does not turn them into programs.
var documentExts = map[string]bool{
	"key": true, "heic": true, "heif": true, "tif": true, "tiff": true, "psd": true,
	"7z": true, "rar": true, "gz": true, "tar": true, "djvu": true, "xps": true,
	"wmv": true, "flv": true, "wma": true, "aiff": true,
}

var launchableExts = map[string]bool{
	// Programs, libraries, and installers
	"exe": true, "com": true, "scr": true, "pif": true, "cpl": true, "msi": true, "msp": true, "mst": true,
	"msix": true, "appx": true, "msixbundle": true, "appxbundle": true, "application": true, "gadget": true,
	"jar": true, "class": true, "jnlp": true, "appimage": true, "run": true, "bin": true, "out": true,
	"dll": true, "so": true, "dylib": true, "sys": true, "ocx": true, "xll": true,
	"dmg": true, "pkg": true, "mpkg": true, "deb": true, "rpm": true,
	"iso": true, "img": true, "vhd": true, "vhdx": true,
	// Scripts
	"sh": true, "command": true, "tool": true, "csh": true, "zsh": true, "bash": true, "ksh": true, "fish": true,
	"bat": true, "cmd": true, "ps1": true, "psm1": true, "psd1": true, "ps1xml": true,
	"msh": true, "msh1": true, "msh2": true, "mshxml": true, "msh1xml": true, "msh2xml": true,
	"vb": true, "vbs": true, "vbe": true, "js": true, "jse": true, "mjs": true, "cjs": true,
	"wsf": true, "wsh": true, "wsc": true, "sct": true, "hta": true,
	"py": true, "pyw": true, "pyc": true, "pyz": true, "pl": true, "rb": true, "php": true,
	"scpt": true, "scptd": true, "applescript": true, "workflow": true, "action": true, "terminal": true,
	// Shortcuts and system configuration
	"lnk": true, "url": true, "webloc": true, "inetloc": true, "fileloc": true, "desktop": true,
	"scf": true, "library-ms": true, "search-ms": true, "settingcontent-ms": true, "appref-ms": true,
	"msc": true, "reg": true, "inf": true, "ins": true, "isp": true, "chm": true, "diagcab": true,
	"rdp": true, "theme": true, "themepack": true, "mobileconfig": true, "configprofile": true,
}

// IsLaunchable reports whether handing path to the OS could run code or change
// system settings rather than show a document.
func IsLaunchable(path string, info os.FileInfo) bool {
	ext := extOf(path)
	if info == nil || ext == "" || launchableExts[ext] || IsPackageBundlePath(path) {
		return true
	}
	if runtime.GOOS == "windows" || info.Mode().Perm()&0o111 == 0 {
		return false
	}
	return !documentExts[ext] && !textEncodedForeignExts[ext] && !IsRegisteredPath(path)
}

// IsPackageBundlePath reports whether path names a macOS directory that the
// system launches or installs when opened.
func IsPackageBundlePath(path string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".app", ".appex", ".bundle", ".framework", ".pkg", ".mpkg", ".kext", ".plugin", ".prefpane",
		".xpc", ".xcodeproj", ".xcworkspace", ".workflow", ".action", ".scptd", ".saver",
		".qlgenerator", ".mdimporter", ".component":
		return true
	}
	return false
}
