package markdown

import (
	"fmt"
	"strings"

	"block/internal/model"
)

func init() {
	registerHTMLThemeDeco(model.ExportThemeTerminal, htmlThemeDeco{
		CSS:   terminalHTMLCSS,
		Top:   terminalHTMLTop,
		Block: terminalHTMLBlock,
		End:   terminalHTMLEnd,
	})
}

func terminalHTMLFileName(c *htmlDecoCtx) string {
	fileName := ""
	if c.Vars.r != nil {
		fileName = strings.TrimSpace(c.Vars.r.Replace("{file}"))
	}
	if fileName == "" {
		fileName = "note.md"
	}
	return fileName
}

func terminalHTMLCSS(c *htmlDecoCtx) string {
	mono := htmlFontStack(fontMono)
	monoCJK := htmlFontStack(fontMonoCJK)
	return fmt.Sprintf(`
.paper{padding-top:0;padding-bottom:0;overflow:hidden}
.doc-footer{display:none!important}
.dk-term-vimbar+div{display:none!important}
.dk-term-titlebar{position:relative;display:flex;align-items:center;justify-content:center;height:34px;margin:0 -28px;padding:0 70px;background:#0b1a0d;border-bottom:1px solid #3f8a47;font-family:%s;font-size:12px;color:#5fb067}
.dk-term-dots{position:absolute;left:13px;top:50%%;transform:translateY(-50%%);display:flex;align-items:center;gap:7px}
.dk-term-dot{width:10px;height:10px;border-radius:50%%;display:inline-block}
.dk-term-dot-r{background:#ff5f56}
.dk-term-dot-y{background:#ffbd2e}
.dk-term-dot-g{background:#27c93f}
.dk-term-title{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.dk-term-prompt{margin:14px 0 12px;font-family:%s;font-size:13.5px;line-height:1.4}
.dk-term-path{color:#b5f5bb;font-weight:700}
.dk-term-dollar{color:#5fb067;font-weight:700;white-space:pre}
.dk-term-cmd{color:#d4fcd7}
.dk-term-code{margin:0 0 16px;padding:8px 12px 8px 0;background:#0b1a0d;border:1px dashed #3f8a47;border-radius:2px;font-family:%s;font-size:14px;line-height:1.7;color:#b5f5bb;overflow-x:auto}
.dk-term-code-fence{display:block;padding-left:12px;color:#5fb067;font-size:13px;line-height:1.5;user-select:none}
.dk-term-code-body{display:table;width:100%%;border-collapse:collapse;white-space:normal;font:inherit}
.dk-term-code-row{display:table-row}
.dk-term-ln::before{content:attr(data-line)}
.dk-term-ln{display:table-cell;width:38px;min-width:38px;padding:0 6px 0 2px;text-align:right;vertical-align:top;color:#3a7a42;font-family:%s;font-size:12px;line-height:1.98;border-right:1px solid rgba(63,138,71,0.45);user-select:none}
.dk-term-lc{display:table-cell;padding-left:10px;white-space:pre-wrap;tab-size:4;word-break:break-word}
.dk-term-imgbox{margin:18px 0;background:#0a170c;border:1px solid #3f8a47;border-radius:2px;overflow:hidden}
.dk-term-imgbar{display:flex;align-items:center;justify-content:space-between;height:24px;padding:0 8px;background:#0d2410;border-bottom:1px solid #3f8a47;font-family:%s;font-size:11.5px;color:#5fb067}
.dk-term-imgtitle{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.dk-term-imgbody{padding:6px}
.dk-term-imgbody figure{margin:0 auto!important}
.dk-term-imgbox:has(.file-card){background:none;border:0;margin:0}
.dk-term-imgbox:has(.file-card)>.dk-term-imgbar{display:none}
.dk-term-imgbox:has(.file-card)>.dk-term-imgbody{padding:0}
.paper table{border-collapse:collapse;border:1px solid #3f8a47}
.paper th,.paper td{border:1px solid #3f8a47}
.paper thead th{border-bottom:3px double #7ee787}
.dk-term-endprompt{display:flex;align-items:center;margin:14px 0 18px;font-family:%s;font-size:13.5px;line-height:1.4;font-weight:700}
.dk-term-cursor{display:inline-block;width:9px;height:15px;margin-left:2px;background:#7ee787;box-shadow:0 0 8px rgba(126,231,135,0.65)}
.dk-term-vimbar{display:flex;align-items:center;justify-content:space-between;height:28px;margin:0 -28px;background:#0d2410;border-top:1px solid #3f8a47;font-family:%s;font-size:11.5px;line-height:1.2}
.dk-term-vim-left{display:flex;align-items:center;min-width:0;height:100%%}
.dk-term-vim-mode{display:flex;align-items:center;justify-content:center;width:72px;height:100%%;background:#7ee787;color:#071008;font-family:%s;font-weight:700;flex-shrink:0}
.dk-term-vim-file{padding:0 12px;color:#b5f5bb;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.dk-term-vim-right{display:flex;align-items:center;height:100%%;flex-shrink:0}
.dk-term-vim-info{padding:0 12px;color:#5fb067;white-space:nowrap}
.dk-term-vim-pct{display:flex;align-items:center;justify-content:center;width:48px;height:100%%;background:#183d1d;color:#b5f5bb;font-family:%s;font-weight:700}
`, monoCJK, monoCJK, mono, mono, monoCJK, monoCJK, monoCJK, mono, mono)
}

func terminalHTMLTop(c *htmlDecoCtx) string {
	fileName := terminalHTMLFileName(c)
	escFile := escapeHTMLText(fileName)
	return fmt.Sprintf(`<div class="dk-term-titlebar"><div class="dk-term-dots"><span class="dk-term-dot dk-term-dot-r"></span><span class="dk-term-dot dk-term-dot-y"></span><span class="dk-term-dot dk-term-dot-g"></span></div><span class="dk-term-title">%s — zsh</span></div>`+
		`<div class="dk-term-prompt"><span class="dk-term-path">~/notes</span><span class="dk-term-dollar"> $ </span><span class="dk-term-cmd">cat %s</span></div>`+"\n",
		escFile, escFile)
}

func terminalHTMLBlock(c *htmlDecoCtx, b *model.Block, idx int, st *htmlRenderState) (string, string, bool) {
	switch b.Kind {
	case model.BlockCode, model.BlockRawHTML:
		if isMindMapCodeBlock(b) {
			return "", "", false
		}
		return renderTerminalHTMLCodeBlock(b), "", true

	case model.BlockImage:
		// Embedded files (video, PDF, …) render as shared file cards, not images.
		if kind, _ := classifyFileCard(b.ImageSrc); kind != fileKindImage {
			return "", "", false
		}
		imgName := terminalImageName(b.ImageSrc, b.ImageAlt)
		before := fmt.Sprintf(`<div class="dk-term-imgbox"><div class="dk-term-imgbar"><span class="dk-term-imgtitle">[img] %s</span></div><div class="dk-term-imgbody">`,
			escapeHTMLText(imgName))
		return before, "</div></div>\n", false
	}
	return "", "", false
}

func renderTerminalHTMLCodeBlock(b *model.Block) string {
	lang := strings.TrimSpace(b.Language)
	if b.Kind == model.BlockRawHTML && lang == "" {
		lang = "html"
	}
	var sb strings.Builder
	sb.WriteString(`<pre class="dk-term-code">`)
	if lang != "yaml-frontmatter" {
		sb.WriteString(`<span class="dk-term-code-fence">`)
		sb.WriteString("```")
		sb.WriteString(escapeHTMLText(lang))
		sb.WriteString(`</span>`)
	}
	// Keep the text of <code> copyable verbatim. Line numbers are
	// decorative and empty rows contain no placeholder characters.
	sb.WriteString(`<code class="dk-term-code-body"`)
	if lang != "" && lang != "yaml-frontmatter" {
		fmt.Fprintf(&sb, ` data-language="%s"`, escapeAttrValue(lang))
	}
	sb.WriteByte('>')
	for i, ln := range strings.Split(b.Code, "\n") {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, `<span class="dk-term-code-row"><span class="dk-term-ln" data-line="%d"></span><span class="dk-term-lc">%s</span></span>`, i+1, escapeHTMLText(ln))
	}
	sb.WriteString(`</code>`)
	if lang != "yaml-frontmatter" {
		sb.WriteString(`<span class="dk-term-code-fence">` + "```" + `</span>`)
	}
	sb.WriteString("</pre>\n")
	return sb.String()
}

func terminalHTMLEnd(c *htmlDecoCtx) string {
	fileName := terminalHTMLFileName(c)
	words := countDocStats(c.Blocks).words
	info := exportWordCountLabel(words) + "  utf-8"
	if c.Watermark {
		if wm := c.Vars.expand("{watermark}"); wm != "" {
			info = fmt.Sprintf("%s · %s", escapeHTMLText(wm), info)
		}
	}
	return fmt.Sprintf(`<div class="dk-term-endprompt"><span class="dk-term-path">~/notes</span><span class="dk-term-dollar"> $ </span><span class="dk-term-cursor"></span></div>`+
		`<div class="dk-term-vimbar"><div class="dk-term-vim-left"><span class="dk-term-vim-mode">NORMAL</span><span class="dk-term-vim-file">%s</span></div><div class="dk-term-vim-right"><span class="dk-term-vim-info">%s</span><span class="dk-term-vim-pct">100%%</span></div></div>`+"\n",
		escapeHTMLText(fileName), info)
}
