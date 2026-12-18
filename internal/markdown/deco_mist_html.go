package markdown

import (
	"fmt"
	"strings"

	"block/internal/model"
)

func init() {
	registerHTMLThemeDeco(model.ExportThemeMist, htmlThemeDeco{
		CSS:   mistHTMLCSS,
		Page:  mistHTMLPage,
		Top:   mistHTMLTop,
		Block: mistHTMLBlock,
	})
}

func mistHTMLCSS(c *htmlDecoCtx) string {
	return `
.dk-mist-glow{position:absolute;top:0;right:0;width:380px;height:320px;pointer-events:none;z-index:0;background:radial-gradient(circle 190px at 310px 70px,rgba(185,200,222,0.35) 0%,rgba(185,200,222,0) 72%)}
.dk-mist-rings{position:absolute;top:0;right:0;width:320px;height:260px;pointer-events:none;z-index:0}
.page>.paper-section,.page>.doc-footer{position:relative;z-index:1}
.dk-mist-header-row{display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:8px;margin-bottom:14px}
.dk-mist-pills{display:flex;flex-wrap:wrap;gap:8px}
.dk-mist-pill{display:inline-flex;align-items:center;height:22px;padding:0 10px;border-radius:11px;background:#eaf0f8;color:#3b5b8c;font-size:12px;font-weight:500;line-height:1.2}
.dk-mist-date{display:inline-flex;align-items:center;gap:6px;color:#5f6b7d;font-size:12px;font-weight:400;line-height:1.2}
header>div:last-child{position:relative;width:36px !important}
header>div:last-child::after{content:"";position:absolute;left:42px;top:0;width:14px;height:4px;border-radius:2px;background:#b9c8de}
.dk-mist-notitle-bar{display:flex;align-items:center;gap:6px;margin-bottom:16px}
.dk-mist-notitle-bar span:first-child{display:block;width:32px;height:3.5px;border-radius:1.75px;background:#3b5b8c}
.dk-mist-notitle-bar span:last-child{display:block;width:10px;height:3.5px;border-radius:1.75px;background:#b9c8de}
.dk-mist-h2{display:flex;align-items:center;gap:12px;margin:18px 0 8px}
.dk-mist-h2-badge{display:inline-flex;align-items:center;justify-content:center;width:30px;height:28px;border-radius:9px;background:#eaf0f8;color:#3b5b8c;font-size:13px;font-weight:700;line-height:1;flex-shrink:0}
.dk-mist-h2 h2{margin:0 !important}
.dk-mist-callout{position:relative}
.dk-mist-callout-icon{position:absolute;left:16px;top:14px;width:20px;height:20px;pointer-events:none;z-index:2}
.dk-mist-callout>.callout-row{padding-left:44px !important}
`
}

func mistHTMLPage(c *htmlDecoCtx) string {
	return `<div class="dk-mist-glow" aria-hidden="true"></div>` +
		`<svg class="dk-mist-rings" viewBox="0 0 320 260" fill="none" aria-hidden="true">` +
		`<circle cx="250" cy="70" r="130" stroke="rgba(59,91,140,0.10)" stroke-width="1"/>` +
		`<circle cx="250" cy="70" r="90" stroke="rgba(59,91,140,0.07)" stroke-width="1"/>` +
		`</svg>`
}

func mistHTMLTop(c *htmlDecoCtx) string {
	if !c.ShowTitle {
		return `<div class="dk-mist-notitle-bar" aria-hidden="true"><span></span><span></span></div>`
	}

	var labels []string
	file := strings.TrimSuffix(c.Vars.expand("{file}"), ".md")
	if file != "" && file != "untitled" {
		labels = append(labels, file)
	}
	stats := countDocStats(c.Blocks)
	if stats.words > 0 {
		labels = append(labels, exportWordCountLabel(stats.words))
	}
	dateStr := c.Vars.expand("{date}")
	if len(labels) == 0 && dateStr == "" {
		return ""
	}

	var sb strings.Builder
	sb.WriteString(`<div class="dk-mist-header-row"><div class="dk-mist-pills">`)
	for _, text := range labels {
		sb.WriteString(`<span class="dk-mist-pill">` + escapeHTMLText(text) + `</span>`)
	}
	sb.WriteString(`</div>`)
	if dateStr != "" {
		sb.WriteString(`<span class="dk-mist-date">`)
		sb.WriteString(`<svg width="14" height="14" viewBox="0 0 14 14" fill="none" stroke="#5f6b7d" aria-hidden="true">` +
			`<rect x="1" y="2.5" width="12" height="10.5" rx="2.5" stroke-width="1.3"/>` +
			`<line x1="1" y1="6" x2="13" y2="6" stroke-width="1.2"/>` +
			`<line x1="4.2" y1="0.8" x2="4.2" y2="3.6" stroke-width="1.3"/>` +
			`<line x1="9.8" y1="0.8" x2="9.8" y2="3.6" stroke-width="1.3"/>` +
			`</svg>`)
		sb.WriteString(`<span>` + escapeHTMLText(dateStr) + `</span></span>`)
	}
	sb.WriteString(`</div>`)
	return sb.String()
}

func mistHTMLBlock(c *htmlDecoCtx, b *model.Block, _ int, st *htmlRenderState) (string, string, bool) {
	switch b.Kind {
	case model.BlockHeading2:
		num := fmt.Sprintf("%02d", st.h2Count+1)
		return `<div class="dk-mist-h2"><span class="dk-mist-h2-badge">` + num + `</span>`, `</div>`, false

	case model.BlockCallout:
		tone, _ := c.Pal.resolveCallout(b.Callout, false)
		col := uiColorCSS(tone.Label)
		icon := mistCalloutIconSVG(b.Callout, col)
		return `<div class="dk-mist-callout"><span class="dk-mist-callout-icon" aria-hidden="true">` + icon + `</span>`, `</div>`, false
	}
	return "", "", false
}

func mistCalloutIconSVG(kind model.CalloutKind, col string) string {
	var inner string
	switch kind {
	case model.CalloutTip:
		inner = fmt.Sprintf(`<path d="M6.4 10.2 L9.0 12.8 L13.8 7.4" fill="none" stroke="%s" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`, col)
	case model.CalloutImportant:
		inner = fmt.Sprintf(`<polygon points="10,5.8 11.6,8.8 14.2,10 11.6,11.2 10,14.2 8.4,11.2 5.8,10 8.4,8.8" fill="%s"/>`, col)
	case model.CalloutWarning:
		inner = fmt.Sprintf(`<line x1="10" y1="6.0" x2="10" y2="10.8" stroke="%s" stroke-width="1.7"/><circle cx="10" cy="13.6" r="1" fill="%s"/>`, col, col)
	case model.CalloutCaution:
		inner = fmt.Sprintf(`<line x1="6.8" y1="6.8" x2="13.2" y2="13.2" stroke="%s" stroke-width="1.6" stroke-linecap="round"/><line x1="13.2" y1="6.8" x2="6.8" y2="13.2" stroke="%s" stroke-width="1.6" stroke-linecap="round"/>`, col, col)
	default: // CalloutNote
		inner = fmt.Sprintf(`<circle cx="10" cy="6.8" r="1" fill="%s"/><line x1="10" y1="9.2" x2="10" y2="14.0" stroke="%s" stroke-width="1.6"/>`, col, col)
	}
	return fmt.Sprintf(`<svg width="20" height="20" viewBox="0 0 20 20" fill="none"><circle cx="10" cy="10" r="8.5" stroke="%s" stroke-width="1.5"/>%s</svg>`, col, inner)
}
