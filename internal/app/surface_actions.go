package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// PageMenuStat represents one key-value metadata row at the top of the titlebar page menu.
type PageMenuStat struct {
	ID     string
	Label  string
	Value  string
	Badges []string
}

// PageMenuStats builds metadata rows for non-Markdown tabs shown at the top of the page menu.
func (s *TabSurface) PageMenuStats() []PageMenuStat {
	if s == nil {
		return nil
	}
	switch s.TitlebarSurface() {
	case SurfaceImagePreview:
		var stats []PageMenuStat
		s.imgMu.Lock()
		imgSrc := s.ImgSrc
		s.imgMu.Unlock()
		if imgSrc != nil {
			if iw, ih := ui.ImageSize(imgSrc); iw > 0 && ih > 0 {
				stats = append(stats, PageMenuStat{
					ID:    "page-stat-dimensions",
					Label: theme.Tr("尺寸", "Dimensions"),
					Value: fmt.Sprintf("%d × %d", int(iw+0.5), int(ih+0.5)),
				})
			}
		}
		if s.FileSize > 0 {
			stats = append(stats, PageMenuStat{
				ID:    "page-stat-size",
				Label: theme.Tr("大小", "Size"),
				Value: formatFileBytes(s.FileSize),
			})
		}
		if ext := upperFileExt(s.Path); ext != "" {
			stats = append(stats, PageMenuStat{
				ID:     "page-stat-format",
				Label:  theme.Tr("格式", "Format"),
				Badges: []string{ext},
			})
		}
		return stats

	case SurfaceBlocked:
		var stats []PageMenuStat
		if s.FileSize > 0 {
			stats = append(stats, PageMenuStat{
				ID:    "page-stat-size",
				Label: theme.Tr("大小", "Size"),
				Value: formatFileBytes(s.FileSize),
			})
		}
		fmtVal := upperFileExt(s.Path)
		if fmtVal == "" {
			fmtVal = theme.Tr("二进制", "Binary")
		}
		stats = append(stats, PageMenuStat{
			ID:     "page-stat-format",
			Label:  theme.Tr("格式", "Format"),
			Badges: []string{fmtVal},
		})
		return stats

	case SurfaceSVG:
		var stats []PageMenuStat
		if s.SVGSrc != nil {
			if iw, ih := ui.ImageSize(s.SVGSrc); iw > 0 && ih > 0 {
				stats = append(stats, PageMenuStat{
					ID:    "page-stat-dimensions",
					Label: theme.Tr("尺寸", "Dimensions"),
					Value: fmt.Sprintf("%d × %d", int(iw+0.5), int(ih+0.5)),
				})
			}
		}
		if text := s.CurrentText(); text != "" || s.HasSource {
			stats = append(stats,
				PageMenuStat{
					ID:    "page-stat-lines",
					Label: theme.Tr("行数", "Lines"),
					Value: strconv.Itoa(countTextLines(text)),
				},
				PageMenuStat{
					ID:    "page-stat-characters",
					Label: theme.Tr("字符数", "Characters"),
					Value: strconv.Itoa(utf8.RuneCountInString(text)),
				},
			)
		}
		badges := []string{"SVG", theme.Tr("只读", "Read-only")}
		if s.HasSource {
			badges = s.sourceFormatBadges()
		}
		stats = append(stats, PageMenuStat{
			ID:     "page-stat-format",
			Label:  theme.Tr("格式", "Format"),
			Badges: badges,
		})
		return stats

	case SurfaceMediaPreview:
		var stats []PageMenuStat
		if s.IsPDF {
			stats = append(stats, s.pdfMenuStats()...)
		}
		if s.FileSize > 0 {
			stats = append(stats, PageMenuStat{
				ID:    "page-stat-size",
				Label: theme.Tr("大小", "Size"),
				Value: formatFileBytes(s.FileSize),
			})
		}
		if ext := upperFileExt(s.Path); ext != "" {
			stats = append(stats, PageMenuStat{
				ID:     "page-stat-format",
				Label:  theme.Tr("格式", "Format"),
				Badges: []string{ext},
			})
		}
		return stats

	default: // SurfaceCode, SurfaceHTML
		if s.IsHTML && !s.HasSource {
			var stats []PageMenuStat
			if s.FileSize > 0 {
				stats = append(stats, PageMenuStat{
					ID:    "page-stat-size",
					Label: theme.Tr("大小", "Size"),
					Value: formatFileBytes(s.FileSize),
				})
			}
			stats = append(stats, PageMenuStat{
				ID:     "page-stat-format",
				Label:  theme.Tr("格式", "Format"),
				Badges: []string{"HTML", theme.Tr("只读", "Read-only")},
			})
			return stats
		}
		lines, characters := s.sourceTextStats()
		return []PageMenuStat{
			{
				ID:    "page-stat-lines",
				Label: theme.Tr("行数", "Lines"),
				Value: strconv.Itoa(lines),
			},
			{
				ID:    "page-stat-characters",
				Label: theme.Tr("字符数", "Characters"),
				Value: strconv.Itoa(characters),
			},
			{
				ID:     "page-stat-format",
				Label:  theme.Tr("格式", "Format"),
				Badges: s.sourceFormatBadges(),
			},
		}
	}
}

// The menu is drawn every frame. Count logical lines and characters once per
// buffer version without materializing a possibly very long single line.
func (s *TabSurface) sourceTextStats() (int, int) {
	if !s.Source.Lightweight || s.code == nil || s.code.Buffer == nil {
		text := s.CurrentText()
		return countTextLines(text), utf8.RuneCountInString(text)
	}
	buf := s.code.Buffer
	if s.statVersion != buf.Version() || s.statLines == 0 && buf.Len() > 0 {
		snap := buf.Snapshot()
		lines, chars := snap.LineCount(), 0
		if snap.LineStart(lines-1) == snap.Len() {
			lines--
		}
		snap.Chunks(0, snap.Len(), func(piece string) bool {
			chars += utf8.RuneCountInString(piece)
			return true
		})
		s.statVersion, s.statLines, s.statCharacters = buf.Version(), lines, chars
	}
	return s.statLines, s.statCharacters
}

// CurrentText returns the latest in-memory text for a text-backed surface.
func (s *TabSurface) CurrentText() string {
	if s == nil {
		return ""
	}
	if s.code != nil && s.code.Buffer != nil && !s.Source.ReadOnly {
		var sb strings.Builder
		_, _ = s.code.Buffer.WriteTo(&sb)
		return sb.String()
	}
	return s.Source.Text
}

// HasCopyableText reports whether this surface has text content that can be copied.
func (s *TabSurface) HasCopyableText() bool {
	if s == nil {
		return false
	}
	if !s.HasSource && !s.IsSVG {
		return false
	}
	// Asked every frame: never export the whole buffer just to test emptiness.
	if s.code != nil && s.code.Buffer != nil {
		return s.code.Buffer.Len() > 0
	}
	return s.Source.Text != ""
}

// CanFormatJSON reports whether this surface edits a JSON file.
func (s *TabSurface) CanFormatJSON() bool {
	if !s.IsEditableSource() || !s.ShowsSource() {
		return false
	}
	return strings.EqualFold(filepath.Ext(s.Path), ".json")
}

// FormatJSON pretty-prints a JSON source surface in place with undo support and saves it.
func (s *TabSurface) FormatJSON() (changed bool, err error) {
	if !s.CanFormatJSON() {
		return false, errors.New(theme.Tr("当前文件不支持 JSON 格式化", "Current file is not an editable JSON file"))
	}
	raw := s.CurrentText()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, nil
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err != nil {
		return false, err
	}
	formatted := buf.String()
	if strings.HasSuffix(raw, "\r\n") {
		formatted = strings.ReplaceAll(formatted, "\n", "\r\n") + "\r\n"
	} else if strings.HasSuffix(raw, "\n") {
		formatted += "\n"
	}
	if formatted == raw {
		return false, nil
	}
	st := s.ensureCodeState()
	st.Buffer.Set(formatted)
	s.codeVersion = st.Buffer.Version()
	s.Source.Text = formatted
	if err := s.saveSource(); err != nil {
		return true, err
	}
	return true, nil
}

func (s *TabSurface) sourceFormatBadges() []string {
	lang := strings.ToUpper(strings.TrimSpace(s.Source.Language))
	if s.IsSVG {
		lang = "SVG"
	} else if lang == "" {
		if ext := upperFileExt(s.Path); ext != "" {
			lang = ext
		} else {
			lang = "TEXT"
		}
	}
	enc := sourceEncodingLabel(s.Source.Encoding)
	if s.Source.BinaryPlist {
		enc = theme.Tr("二进制 Plist", "Binary plist")
	} else if s.Source.BOM {
		enc += " BOM"
	}
	return []string{lang, enc}
}

func sourceEncodingLabel(enc model.TextEncoding) string {
	switch enc {
	case model.TextEncodingUTF16LE:
		return "UTF-16 LE"
	case model.TextEncodingUTF16BE:
		return "UTF-16 BE"
	case model.TextEncodingGBK:
		return "GBK"
	default:
		return "UTF-8"
	}
}

func countTextLines(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n") + 1
	if strings.HasSuffix(text, "\n") && n > 1 {
		n--
	}
	return n
}

func upperFileExt(path string) string {
	return strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), "."))
}

func formatFileBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}

// copyImageFileToClipboard encodes path as PNG (passing PNG files through verbatim)
// and writes it to the system clipboard.
func copyImageFileToClipboard(path string, svc ui.Services) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	pngBytes := raw
	if !bytes.HasPrefix(raw, pngSignature) {
		var img image.Image
		if isICO(raw) {
			img, err = decodeICO(raw)
		} else {
			img, _, err = image.Decode(bytes.NewReader(raw))
		}
		if err != nil {
			return err
		}
		var out bytes.Buffer
		if encErr := png.Encode(&out, img); encErr != nil {
			return encErr
		}
		pngBytes = out.Bytes()
	}
	data := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes)))
	if mygo.App.IsReady() {
		return mygo.Clipboard.Write(data)
	}
	svc.WriteClipboardData(data)
	return nil
}
