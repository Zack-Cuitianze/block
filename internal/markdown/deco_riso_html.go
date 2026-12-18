package markdown

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"block/internal/model"
)

func init() {
	registerHTMLThemeDeco(model.ExportThemeRiso, htmlThemeDeco{
		CSS:   risoHTMLCSS,
		Page:  risoHTMLPage,
		Top:   risoHTMLTop,
		Block: risoHTMLBlock,
	})
}

func risoHTMLCSS(c *htmlDecoCtx) string {
	return `
.dk-riso-reg{position:absolute;width:22px;height:22px;pointer-events:none;z-index:5}
.dk-riso-reg-tl{left:11px;top:11px}
.dk-riso-reg-tr{right:11px;top:11px}
.dk-riso-reg-bl{left:11px;bottom:11px}
.dk-riso-reg-br{right:11px;bottom:11px}
.dk-riso-under{position:absolute;inset:0;pointer-events:none;overflow:hidden;z-index:0}
.paper>.dk-riso-under~*:not(.dk-riso-burst){position:relative;z-index:1}
.dk-riso-ht-tr{position:absolute;right:-80px;top:-78px;width:192px;height:192px;pointer-events:none}
.dk-riso-ht-ml{position:absolute;left:-50px;top:58%;transform:translateY(-50%);width:116px;height:116px;pointer-events:none}
.doc-title{text-shadow:3px 3px 0 rgba(255,90,168,0.85)}
.dk-riso-burst{position:absolute;right:40px;top:38px;width:72px;height:72px;pointer-events:none;z-index:4}
@media (max-width:520px){.dk-riso-burst{display:none}}
.dk-riso-img figure{margin-bottom:26px !important}
.dk-riso-img figure>div>span{display:none !important}
.dk-riso-img figure>div>div{border:2px solid #1d3fa8}
.dk-riso-img-pink figure>div>div{box-shadow:8px 8px 0 #ff5aa8}
.dk-riso-img-blue figure>div>div{box-shadow:8px 8px 0 #1d3fa8}
.dk-riso-quote>div>div:first-child{border:none !important;background:#1d3fa8 !important;left:7px !important;top:7px !important;right:-7px !important;bottom:-7px !important}
.dk-riso-callout{position:relative;margin-bottom:19px}
.dk-riso-callout::before{content:"";position:absolute;left:5px;top:5px;right:-5px;bottom:-5px;border:1.5px solid #ff5aa8;pointer-events:none;z-index:0}
.dk-riso-callout-blue::before{border-color:#1d3fa8}
.dk-riso-callout>.callout-row{position:relative;z-index:1;margin-bottom:0 !important}
.dk-riso-hr{position:relative;height:16px;margin:20px 0}
.dk-riso-hr-blue{position:absolute;left:0;right:4px;top:5.5px;height:2px;background:#1d3fa8}
.dk-riso-hr-pink{position:absolute;left:4px;right:0;top:9.5px;height:2px;background:#ff5aa8}
.dk-riso-hr-dots{position:absolute;left:50%;top:4px;transform:translateX(-50%);display:flex;gap:7.5px}
.dk-riso-hr-dots span{display:block;width:7px;height:7px}
`
}

func risoHTMLPage(c *htmlDecoCtx) string {
	regSVG := func(cls, col string) string {
		return fmt.Sprintf(`<svg class="dk-riso-reg %s" viewBox="0 0 22 22" fill="none" aria-hidden="true"><circle cx="11" cy="11" r="5.5" stroke="%s" stroke-width="1.1"/><line x1="1" y1="11" x2="21" y2="11" stroke="%s" stroke-width="1.1"/><line x1="11" y1="1" x2="11" y2="21" stroke="%s" stroke-width="1.1"/></svg>`,
			cls, col, col, col)
	}
	return regSVG("dk-riso-reg-tl", "#1d3fa8") +
		regSVG("dk-riso-reg-tr", "#ff5aa8") +
		regSVG("dk-riso-reg-bl", "#ff5aa8") +
		regSVG("dk-riso-reg-br", "#1d3fa8")
}

func risoHTMLTop(c *htmlDecoCtx) string {
	var b strings.Builder
	b.WriteString(`<div class="dk-riso-under" aria-hidden="true">`)
	b.WriteString(risoHalftoneSVG("dk-riso-ht-tr", 96, 9, 2.5, 0.55, "rgba(255,90,168,0.42)"))
	if len(c.Blocks) >= 6 {
		b.WriteString(risoHalftoneSVG("dk-riso-ht-ml", 58, 8.5, 2.1, 0.5, "rgba(29,63,168,0.28)"))
	}
	b.WriteString(`</div>`)

	if c.ShowTitle {
		if burst := risoStarburstHTML(c); burst != "" {
			b.WriteString(burst)
		}
	}
	return b.String()
}

func risoHalftoneSVG(cls string, radius, step, maxDot, minDot float64, fill string) string {
	size := int(math.Ceil(radius * 2))
	cx, cy := radius, radius
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(`<svg class="%s" viewBox="0 0 %d %d" fill="%s">`, cls, size, size, fill))
	for dy := -radius; dy <= radius; dy += step {
		for dx := -radius; dx <= radius; dx += step {
			dist := math.Hypot(dx, dy)
			if dist > radius {
				continue
			}
			t := 1 - dist/radius
			r := minDot + (maxDot-minDot)*t
			if r < 0.4 {
				continue
			}
			sb.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="%.2f"/>`, cx+dx, cy+dy, r))
		}
	}
	sb.WriteString(`</svg>`)
	return sb.String()
}

func risoStarburstHTML(c *htmlDecoCtx) string {
	stats := countDocStats(c.Blocks)
	label := ""
	if c.AI != nil && strings.TrimSpace(c.AI.Sticker) != "" {
		label = strings.TrimSpace(c.AI.Sticker)
	} else if stats.images > 0 {
		label = fmt.Sprintf("No.%02d", stats.images)
	} else if d := c.Vars.expand("{date}"); len(d) >= 5 {
		label = d[len(d)-5:]
	}
	if label == "" {
		return ""
	}
	// Only show if estimated title width won't collide with the starburst on the right.
	contentW := float64(c.Width) - float64(c.Pal.PadLeft) - float64(c.Pal.PadRight)
	estTitleW := risoEstimateTitleWidth(c.Title, float64(c.Pal.TitleSize))
	if estTitleW > contentW-92 {
		return ""
	}

	const spikes = 16
	const r = 34.0
	const inner = r * 0.78
	const cx, cy = 36.0, 36.0
	var pts strings.Builder
	for i := 0; i < spikes*2; i++ {
		ang := float64(i)*math.Pi/float64(spikes) - math.Pi/2
		rad := r
		if i%2 == 1 {
			rad = inner
		}
		px := cx + math.Cos(ang)*rad
		py := cy + math.Sin(ang)*rad
		if i > 0 {
			pts.WriteByte(' ')
		}
		pts.WriteString(fmt.Sprintf("%.1f,%.1f", px, py))
	}
	return fmt.Sprintf(`<svg class="dk-riso-burst" viewBox="0 0 72 72" aria-hidden="true"><g transform="rotate(10 36 36)"><polygon points="%s" fill="#ffd23f" stroke="#1d3fa8" stroke-width="1.5"/><text x="36" y="40" text-anchor="middle" fill="#1d3fa8" font-family="'JetBrains Mono',monospace" font-size="12" font-weight="800">%s</text></g></svg>`,
		pts.String(), htmlAttr(label))
}

func risoEstimateTitleWidth(title string, size float64) float64 {
	if size <= 0 {
		size = 34
	}
	var w float64
	for _, r := range strings.TrimSpace(title) {
		switch {
		case unicode.Is(unicode.Han, r) || r > 0x2e80:
			w += size * 1.02
		case unicode.IsSpace(r):
			w += size * 0.35
		default:
			w += size * 0.62
		}
	}
	return w
}

func risoHTMLBlock(c *htmlDecoCtx, b *model.Block, _ int, st *htmlRenderState) (string, string, bool) {
	switch b.Kind {
	case model.BlockImage:
		cls := "dk-riso-img dk-riso-img-pink"
		if st.imageOrd%2 == 1 {
			cls = "dk-riso-img dk-riso-img-blue"
		}
		return `<div class="` + cls + `">`, `</div>`, false

	case model.BlockQuote:
		return `<div class="dk-riso-quote">`, `</div>`, false

	case model.BlockCallout:
		tone, _ := c.Pal.resolveCallout(b.Callout, false)
		cls := "dk-riso-callout"
		if tone.BG.R == 0xff && tone.BG.G == 0x5a && tone.BG.B == 0xa8 {
			cls = "dk-riso-callout dk-riso-callout-blue"
		}
		return `<div class="` + cls + `">`, `</div>`, false

	case model.BlockDivider:
		hr := `<div class="dk-riso-hr" role="separator" aria-hidden="true">` +
			`<div class="dk-riso-hr-blue"></div>` +
			`<div class="dk-riso-hr-pink"></div>` +
			`<div class="dk-riso-hr-dots"><span style="background:#ff5aa8"></span><span style="background:#1d3fa8"></span><span style="background:#ff5aa8"></span></div>` +
			`</div>` + "\n"
		return hr, "", true
	}
	return "", "", false
}
