package ui

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// 单行文字放不下时，尾部渐隐，代替「…」。名称类的文字（文件夹、笔记本、笔记名、标签、菜单项）用它；
// 中间截断的路径、多行正文、报错说明仍用 SingleLine().Ellipsis("…")。

const (
	fadeTextLines    float32 = 1.4 // 渐隐带宽度是行高的几倍，字大就跟着宽
	fadeTextMaxShare float32 = 0.3 // 渐隐带最多占盒子宽度的多少，窄盒子里不至于整段发虚
	fadeTextRetries          = 3
)

type fadeTextKey struct{}

// fadeTextState 记下上一帧画出来的宽度：这一帧搭界面时据此决定要不要渐隐。
type fadeTextState struct {
	boxW, boxH  float32
	textW       float32
	retries     int
	accelerated bool
}

// FadeText 是一行放不下时尾部渐隐的文字，用法和 ui.Text 一样：字号、颜色、字重、行高和宽度规则
// （Grow / Shrink / MaxWidth）都链在返回值上。不要再加 SingleLine、Ellipsis，也不要给它加内边距。
func FadeText(c *ui.Context, text string) ui.Element {
	return fadeLine(c, false, func() ui.Element { return ui.Text(c, text) })
}

// LiveFadeText keeps the same edge fade in lists that resize continuously.
// On the GPU, fade just the text layer rather than rebuilding a clip mask
// in window coordinates whenever the row moves or changes width.
func LiveFadeText(c *ui.Context, text string) ui.Element {
	return fadeLine(c, true, func() ui.Element { return ui.Text(c, text) })
}

var liveFade = func() shader.Effect {
	s := shader.MustCompile(`package main
var Lines, MaxShare float
func ColorEffect(pos vec2, color vec4) vec4 {
	size := rectSize()
	edge := min(size.y*Lines, size.x*MaxShare)
	return color * clamp((size.x-pos.x)/edge, 0, 1)
}`)
	values := s.NewValues().Float(s.Uniform("Lines"), fadeTextLines).Float(s.Uniform("MaxShare"), fadeTextMaxShare)
	return s.Effect(shader.Options{Values: values})
}()

// FadeRichText 是 FadeText 的多段版本，用于带高亮的文字。
func FadeRichText(c *ui.Context, spans ...ui.Span) ui.Element {
	return fadeLine(c, false, func() ui.Element { return ui.RichText(c, spans...) })
}

// HighlightedFadeText 是带搜索高亮、放不下时尾部渐隐的单行文字。
func HighlightedFadeText(c *ui.Context, text string, marks [][2]int, size float32, weight int, fg, hlBG ui.Color) ui.Element {
	var el ui.Element
	if len(marks) == 0 {
		el = FadeText(c, text)
	} else {
		el = FadeRichText(c, BuildHighlightSpans(text, marks, hlBG)...)
	}
	el.FontSize(size).TextColor(fg)
	if weight > 0 {
		el.FontWeight(weight)
	}
	return el
}

func fadeLine(c *ui.Context, live bool, build func() ui.Element) ui.Element {
	box := ui.Row(c).MinWidth(0).MaxWidthPercent(100).Shrink(1)
	var text ui.Element
	box.Children(func() {
		text = build().NoWrap().Shrink(0)
	})
	st := ui.Local(box, fadeTextKey{}, func() fadeTextState { return fadeTextState{} })
	// 这一帧按上一帧画出来的尺寸决定：文字比盒子宽才渐隐，渐隐带也按那个尺寸算。
	w, h := st.boxW, st.boxH
	masked := w > 0 && st.textW > w+0.5
	if masked || w <= 0 {
		// 放得下就不裁：字形边缘常比排版盒子宽出不到一个像素，裁了会缺一丝笔画。
		box.Clip()
	}
	if masked && live && st.accelerated {
		box.Effect(liveFade)
	} else if masked {
		fade := min(h*fadeTextLines, w*fadeTextMaxShare)
		if mask, ok := theme.ScrollEdgeMaskX(false, true, w, fade); ok {
			box.MaskLinearGradient(mask)
		}
	}
	// 尺寸要等排版后才知道：画的时候记下来，和上面用的对不上就再排一帧。
	svc := c.Services()
	text.Draw(func(_ *ui.Painter, r ui.Rect) { st.textW = r.W })
	box.DrawOver(func(p *ui.Painter, r ui.Rect) {
		st.accelerated = live && p.Accelerated()
		st.boxW, st.boxH = r.W, r.H
		now := st.textW > r.W+0.5
		if now == masked && (!now || st.accelerated || (r.W == w && r.H == h)) {
			st.retries = 0
			return
		}
		if st.retries < fadeTextRetries {
			st.retries++
			svc.Invalidate()
		}
	})
	return box
}
