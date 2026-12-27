package office

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The built-in reader never starts another process. The richer conversion
// runs only after the user has chosen to make a formatted copy.
func LocalConverter() string {
	var candidates []string
	if custom := os.Getenv("BLOCK_LIBREOFFICE"); custom != "" {
		candidates = append(candidates, custom)
	}
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
			candidates = append(candidates, filepath.Join(dir, "LibreOffice.app/Contents/MacOS/soffice"))
		}
	case "windows":
		for _, key := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
			candidates = append(candidates, filepath.Join(os.Getenv(key), "LibreOffice", "program", "soffice.com"))
		}
	default:
		candidates = append(candidates, "/usr/bin/libreoffice", "/usr/bin/soffice", "/usr/local/bin/soffice", "/snap/bin/libreoffice")
	}
	for _, p := range candidates {
		if filepath.IsAbs(p) {
			if exe, err := exec.LookPath(p); err == nil {
				return exe
			}
		}
	}
	for _, name := range []string{"soffice", "libreoffice"} {
		if exe, err := exec.LookPath(name); err == nil && filepath.IsAbs(exe) {
			return exe
		}
	}
	return ""
}

var ErrConversion = errors.New("Office conversion failed")

// Never use a running user's profile. Disable macros and
// automatic link updates even when their normal settings allow them.
const localProfile = `<?xml version="1.0" encoding="UTF-8"?>
<oor:items xmlns:oor="http://openoffice.org/2001/registry">
<item oor:path="/org.openoffice.Office.Common/Security/Scripting">
<prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>true</value></prop>
<prop oor:name="BlockUntrustedRefererLinks" oor:op="fuse"><value>true</value></prop>
</item>
<item oor:path="/org.openoffice.Office.Writer/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>2</value></prop></item>
<item oor:path="/org.openoffice.Office.Calc/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>2</value></prop></item>
</oor:items>`

// ConvertFormatted works on a bounded snapshot under a fixed basename. No
// source directory, original path or caller-supplied command line is passed.
func ConvertFormatted(ctx context.Context, executable, ext string, data []byte, limit int64) ([]byte, error) {
	if (ext != ".doc" && ext != ".ppt" && ext != ".xls") || len(data) == 0 || int64(len(data)) > limit || !filepath.IsAbs(executable) {
		return nil, errInvalid
	}
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmp, "block-convert-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	profile := filepath.Join(dir, "profile")
	if err = os.MkdirAll(filepath.Join(profile, "user"), 0700); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(profile, "user", "registrymodifications.xcu"), []byte(localProfile), 0600); err != nil {
		return nil, err
	}
	input := filepath.Join(dir, "original"+ext)
	if err = os.WriteFile(input, data, 0600); err != nil {
		return nil, err
	}
	path := filepath.ToSlash(profile)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-env:UserInstallation="+uri.String(), "--headless", "--norestore", "--nodefault", "--nologo", "--nofirststartwizard", "--convert-to", ext[1:]+"x", "--outdir", dir, input)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "SAL_USE_VCLPLUGIN=svp", "TMPDIR="+dir, "TEMP="+dir, "TMP="+dir)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrConversion
	}
	output := input + "x"
	stat, err := os.Lstat(output)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 {
		return nil, ErrConversion
	}
	if stat.Size() > limit {
		return nil, errLimit
	}
	return os.ReadFile(output)
}
