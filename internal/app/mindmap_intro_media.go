package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"block/internal/model"
	"block/internal/updater"
)

type introSource uint8

const (
	introSite introSource = iota
	introMirror
	introRepository
)

type introFilm struct {
	file   string
	bytes  int64
	digest string
}

func localizedIntroFilm(lang model.LanguageMode, compatibility bool) introFilm {
	if !compatibility {
		if lang == model.LangEn {
			return introFilm{"mindmap-v2-en.mp4", 29484132, "d24577067e661205c4abe8e0a5be19c38382f800640bdc97dd86d5e713387e0e"}
		}
		return introFilm{"mindmap-v2-zh.mp4", 29503819, "c5b8de5f67a5a60752dbb9b00bb08b64d0c815ed3ead01c47e4af65db0c8bcd4"}
	}
	if lang == model.LangEn {
		return introFilm{"mindmap-v1-en.mp4", 9719528, "e7c8394f2b7e59802beb9f35a0dcd8261bf7c1bd36d781c3009363c9e7e45bba"}
	}
	return introFilm{"mindmap-v1-zh.mp4", 9735783, "d28b14f2db9016b3407e092d0d77cd85e970f57e752f36d1606128518baa0c42"}
}

func (f introFilm) valid(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.bytes {
		return false
	}
	in, err := os.Open(path)
	if err != nil {
		return false
	}
	defer in.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(in, f.bytes+1))
	return err == nil && n == f.bytes && fmt.Sprintf("%x", h.Sum(nil)) == f.digest
}

// Keep partial downloads across quits. Only a complete pinned file can enter
// the native player, irrespective of which server sent the last byte.
func (f introFilm) prepare(ctx context.Context, dir string, compatibility bool) string {
	path := filepath.Join(dir, f.file)
	if f.valid(path) {
		return path
	}
	if ctx.Err() != nil || os.MkdirAll(dir, 0o700) != nil {
		return ""
	}
	part := path + ".part"
	sources := []introSource{introSite, introRepository}
	// Only the H.264 edition fits the COS mirror's single-file budget.
	if compatibility {
		sources = []introSource{introSite, introMirror, introRepository}
	}
	for _, source := range sources {
		if ctx.Err() != nil {
			return ""
		}
		if f.valid(part) || f.fetch(ctx, part, source) == nil && f.valid(part) {
			if ctx.Err() == nil && os.Rename(part, path) == nil {
				return path
			}
			return ""
		}
		if info, err := os.Lstat(part); err == nil && info.Size() >= f.bytes {
			_ = os.Remove(part)
		}
	}
	return ""
}

func (f introFilm) fetch(ctx context.Context, part string, source introSource) error {
	var offset int64
	if info, err := os.Lstat(part); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("invalid intro cache")
		}
		if info.Size() < f.bytes {
			offset = info.Size()
		}
	}
	asset := "block-" + f.file
	url := "https://block.cooool.top/assets/" + asset
	if source == introRepository {
		// The mirror ticket also needs the site. If that hostname is unreachable,
		// this last path is independent of it. assets/remote is never embedded.
		url = "https://api.github.com/repos/" + updater.PublicRepo + "/contents/assets/remote/" + f.file + "?ref=main"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	timeout := 2 * time.Minute
	switch source {
	case introSite:
		timeout = 90 * time.Second
	case introRepository:
		req.Header.Set("Accept", "application/vnd.github.raw+json")
	case introMirror:
		// The site admits only mainland requests with available COS budget.
		req.Header.Set("X-Block-Fallback", "cos")
	}
	// Limit dead routes without penalizing downloads that are already moving.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 6 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 6 * time.Second
	tr.ResponseHeaderTimeout = 8 * time.Second
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		u := next.URL
		if source != introMirror || len(via) != 1 || u.Scheme != "https" || u.User != nil ||
			u.Host != "block-store-1257312034.cos.ap-guangzhou.myqcloud.com" ||
			u.Path != "/api/store/desktop/stable/intro/"+asset {
			return http.ErrUseLastResponse
		}
		next.Header.Del("X-Block-Fallback")
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		offset = 0
	case http.StatusPartialContent:
		if res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, f.bytes-1, f.bytes) {
			return errors.New("incorrect intro range")
		}
	default:
		return fmt.Errorf("intro HTTP %d", res.StatusCode)
	}
	remaining := f.bytes - offset
	if res.ContentLength >= 0 && res.ContentLength != remaining {
		return errors.New("incorrect intro size")
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if offset > 0 {
		flags = os.O_WRONLY | os.O_APPEND
	}
	out, err := os.OpenFile(part, flags, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(res.Body, remaining+1))
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if n != remaining {
		return errors.New("incomplete intro download")
	}
	return closeErr
}
