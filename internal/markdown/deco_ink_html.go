package markdown

import (
	"fmt"
	"strings"
	"unicode"

	"block/internal/model"
	"block/internal/theme"
)

func init() {
	registerHTMLThemeDeco(model.ExportThemeInk, htmlThemeDeco{
		CSS:         inkHTMLCSS,
		Page:        inkHTMLPage,
		Top:         inkHTMLTop,
		AfterHeader: inkHTMLAfterHeader,
		Block:       inkHTMLBlock,
	})
}

func inkHTMLCSS(c *htmlDecoCtx) string {
	return fmt.Sprintf(`
.dk-ink-frame-outer{position:absolute;inset:22px;border:1.1px solid rgba(200,166,106,.58);pointer-events:none;z-index:2}
.dk-ink-frame-inner{position:absolute;inset:29px;border:.6px solid rgba(200,166,106,.30);pointer-events:none;z-index:2}
.dk-ink-corner{position:absolute;width:36px;height:36px;pointer-events:none;z-index:3}
.dk-ink-corner-tl{top:16px;left:16px}
.dk-ink-corner-tr{top:16px;right:16px;transform:scaleX(-1)}
.dk-ink-corner-bl{bottom:16px;left:16px;transform:scaleY(-1)}
.dk-ink-corner-br{bottom:16px;right:16px;transform:scale(-1,-1)}
.dk-ink-title-rule{display:flex;align-items:center;justify-content:center;gap:10px;margin:-20px 0 26px}
.dk-ink-title-grad-l{width:76px;height:1px;background:linear-gradient(90deg,rgba(200,166,106,0),rgba(200,166,106,.85))}
.dk-ink-title-grad-r{width:76px;height:1px;background:linear-gradient(90deg,rgba(200,166,106,.85),rgba(200,166,106,0))}
.dk-ink-diamond{display:inline-block;width:6px;height:6px;background:#c8a66a;transform:rotate(45deg);flex-shrink:0}
.dk-ink-seal{position:absolute;width:34px;height:34px;border:1.6px solid #b8402e;border-radius:3px;background:rgba(184,64,46,.08);display:flex;align-items:center;justify-content:center;transform:rotate(-6deg);pointer-events:none;z-index:4;font-family:%s;font-weight:700;color:#d0533e;line-height:1.1}
.dk-ink-seal::after{content:"";position:absolute;inset:1.5px;border:.6px solid rgba(184,64,46,.45);border-radius:2px}
.dk-ink-seal-title{top:102px;right:150px}
.dk-ink-seal-notitle{top:41px;right:45px}
.dk-ink-h2{display:flex;align-items:center;justify-content:center;gap:14px;margin:20px 0 10px}
.dk-ink-h2 h2{margin:0!important;text-align:center}
.dk-ink-h2-wing{flex:1;min-width:20px;display:flex;align-items:center}
.dk-ink-h2-line{flex:1;height:.7px;background:rgba(200,166,106,.45)}
.dk-ink-h2-dm{width:4.8px;height:4.8px;background:rgba(200,166,106,.8);transform:rotate(45deg);flex-shrink:0}
.dk-ink-divider{display:flex;align-items:center;justify-content:center;gap:12px;margin:22px 0}
.dk-ink-divider-line{flex:1;max-width:160px;height:.7px;background:rgba(200,166,106,.45)}
`, htmlFontStack(fontSerif))
}

func inkHTMLPage(c *htmlDecoCtx) string {
	const cornerSVG = `<svg viewBox="0 0 36 36" width="36" height="36" aria-hidden="true"><path d="M4 28V4H28" fill="none" stroke="#c8a66a" stroke-width="1.5"/><path d="M10 18V10H18" fill="none" stroke="rgba(200,166,106,0.75)" stroke-width="0.8"/><polygon points="16,0.8 19.2,4 16,7.2 12.8,4" fill="#c8a66a"/><polygon points="4,12.8 7.2,16 4,19.2 0.8,16" fill="#c8a66a"/></svg>`
	var b strings.Builder
	b.WriteString(`<div class="dk-ink-frame-outer" aria-hidden="true"></div>`)
	b.WriteString(`<div class="dk-ink-frame-inner" aria-hidden="true"></div>`)
	b.WriteString(`<div class="dk-ink-corner dk-ink-corner-tl" aria-hidden="true">` + cornerSVG + `</div>`)
	b.WriteString(`<div class="dk-ink-corner dk-ink-corner-tr" aria-hidden="true">` + cornerSVG + `</div>`)
	b.WriteString(`<div class="dk-ink-corner dk-ink-corner-bl" aria-hidden="true">` + cornerSVG + `</div>`)
	b.WriteString(`<div class="dk-ink-corner dk-ink-corner-br" aria-hidden="true">` + cornerSVG + `</div>`)
	if !c.ShowTitle {
		b.WriteString(inkHTMLSeal(c, "dk-ink-seal-notitle"))
	}
	return b.String()
}

func inkHTMLTop(c *htmlDecoCtx) string {
	if !c.ShowTitle {
		return ""
	}
	return inkHTMLSeal(c, "dk-ink-seal-title")
}

func inkHTMLAfterHeader(c *htmlDecoCtx) string {
	if !c.ShowTitle {
		return ""
	}
	return `<div class="dk-ink-title-rule" aria-hidden="true"><span class="dk-ink-title-grad-l"></span><span class="dk-ink-diamond"></span><span class="dk-ink-title-grad-r"></span></div>`
}

func inkHTMLBlock(c *htmlDecoCtx, b *model.Block, idx int, st *htmlRenderState) (string, string, bool) {
	switch b.Kind {
	case model.BlockHeading2:
		before := `<div class="dk-ink-h2"><span class="dk-ink-h2-wing" aria-hidden="true"><span class="dk-ink-h2-dm"></span><span class="dk-ink-h2-line"></span></span>`
		after := `<span class="dk-ink-h2-wing" aria-hidden="true"><span class="dk-ink-h2-line"></span><span class="dk-ink-h2-dm"></span></span></div>`
		return before, after, false

	case model.BlockDivider:
		return `<div class="dk-ink-divider" role="separator" aria-hidden="true"><span class="dk-ink-divider-line"></span><span class="dk-ink-diamond"></span><span class="dk-ink-divider-line"></span></div>` + "\n", "", true
	}
	return "", "", false
}

func inkHTMLSeal(c *htmlDecoCtx, posClass string) string {
	txt := inkHTMLSealChar(c)
	if txt == "" {
		return ""
	}
	fs := 18
	if len([]rune(txt)) > 1 {
		fs = 13
	}
	return fmt.Sprintf(`<div class="dk-ink-seal %s" style="font-size:%dpx" aria-hidden="true">%s</div>`, posClass, fs, htmlAttr(txt))
}

func inkHTMLSealChar(c *htmlDecoCtx) string {
	if c.ShowTitle {
		title := strings.TrimSpace(c.Title)
		var lastRune rune
		for _, r := range title {
			if !unicode.IsSpace(r) && !unicode.IsPunct(r) {
				lastRune = r
			}
		}
		if lastRune != 0 {
			if lastRune < 128 {
				return strings.ToUpper(string(lastRune))
			}
			return string(lastRune)
		}
	}
	date := strings.TrimSpace(c.Vars.expand("{date}"))
	if len(date) >= 4 {
		return date[2:4]
	}
	return theme.Tr("印", "B")
}
