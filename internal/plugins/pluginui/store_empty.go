package pluginui

import (
	"fmt"
	"strings"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	pluginDevGuideURLZh = plugins.PluginDocsURLZh
	pluginDevGuideURLEn = plugins.PluginDocsURLEn
)

func pluginDevGuideURL() string {
	return theme.Tr(pluginDevGuideURLZh, pluginDevGuideURLEn)
}

// storeCategoryIcon returns the Duo icon representing an App Store category
// in empty states. Unknown categories fall back to the generic package glyph.
func storeCategoryIcon(cat plugins.Category) icons.Icon {
	switch cat {
	case plugins.CategoryEdit:
		return icons.Pencil
	case plugins.CategoryOrganize:
		return icons.Tag
	case plugins.CategoryAI:
		return icons.Sparkles
	case plugins.CategoryAppearance:
		return icons.TbPalette
	case plugins.CategoryTools:
		return icons.Wrench
	case plugins.CategoryLanguage:
		return icons.Code
	default:
		return icons.Package
	}
}

type storeEmptySpec struct {
	glyph            icons.Icon
	title            string
	body             string
	primaryID        string
	primaryLabel     string
	primaryIcon      icons.Icon
	onPrimary        func()
	secondaryID      string
	secondaryLabel   string
	secondaryTooltip string
	secondaryIcon    icons.Icon
	secondaryStyle   bui.ActionButtonStyle
	onSecondary      func()
	showGuide        bool
}

func resolveStoreEmptySpec(
	c *ui.Context,
	ctrl *Controller,
	selectedCat plugins.Category,
	locale string,
) storeEmptySpec {
	query := strings.TrimSpace(ctrl.storeQuery)
	if query != "" {
		body := theme.Tr("换个关键词，或用 AI 直接做一个。", "Try another keyword, or build one with AI.")
		if selectedCat != "" || ctrl.storeSource != "" {
			body = theme.Tr("换个关键词，或切换到「全部」分类再试。", "Try another keyword, or switch back to All.")
		}
		secLabel := theme.Tr("用 AI 创建", "Create with AI")
		secIcon := icons.Sparkles
		secStyle := bui.ButtonSecondary
		if ctrl.isPromptCopiedActive(c, &ctrl.storeEmptyPromptCopiedAt) {
			secLabel = theme.Tr("已复制", "Copied")
			secIcon = icons.Check
			secStyle = bui.ButtonSuccess
		}
		return storeEmptySpec{
			glyph:        icons.FindSearch,
			title:        fmt.Sprintf(theme.Tr("没有找到「%s」相关插件", "No plugins found for %q"), query),
			body:         body,
			primaryID:    "app-store-empty-clear-search",
			primaryLabel: theme.Tr("清除搜索", "Clear search"),
			primaryIcon:  icons.Close,
			onPrimary: func() {
				ctrl.storeQuery = ""
				if c != nil {
					c.Invalidate()
				}
			},
			secondaryID:      "app-store-empty-create-ai",
			secondaryLabel:   secLabel,
			secondaryTooltip: ctrl.createPluginTooltip(),
			secondaryIcon:    secIcon,
			secondaryStyle:   secStyle,
			onSecondary: func() {
				ctrl.startCreatePluginFlowFromEmpty(c, query)
			},
		}
	}

	if ctrl.storeSource != "" {
		return storeEmptySpec{
			glyph:        icons.FindSearch,
			title:        theme.Tr("当前筛选条件下暂无插件", "No plugins match the current filter"),
			body:         theme.Tr("切换来源筛选，或查看全部插件。", "Try switching the source filter or viewing all plugins."),
			primaryID:    "app-store-empty-reset-filter",
			primaryLabel: theme.Tr("重置筛选", "Reset filters"),
			primaryIcon:  icons.Refresh,
			onPrimary: func() {
				ctrl.setStoreSource("")
				ctrl.setStoreCategory("")
				c.Invalidate()
			},
		}
	}

	if selectedCat != "" {
		title, body := plugins.CategoryEmptyCopy(selectedCat, locale)
		return storeEmptySpec{
			glyph:        storeCategoryIcon(selectedCat),
			title:        title,
			body:         body,
			primaryID:    "app-store-empty-idea",
			primaryLabel: theme.Tr("提交插件想法", "Suggest a plugin"),
			primaryIcon:  icons.Plus,
			onPrimary: func() {
				ctrl.suggestPlugin(selectedCat)
			},
			showGuide: true,
		}
	}

	return storeEmptySpec{
		glyph:        icons.Package,
		title:        theme.Tr("暂无可用插件", "No plugins available"),
		body:         theme.Tr("插件上架后会出现在这里。", "Plugins will appear here once published."),
		primaryID:    "app-store-empty-idea",
		primaryLabel: theme.Tr("提交插件想法", "Suggest a plugin"),
		primaryIcon:  icons.Plus,
		onPrimary: func() {
			ctrl.suggestPlugin("")
		},
		showGuide: true,
	}
}

func renderStoreEmptyState(
	c *ui.Context,
	ctrl *Controller,
	selectedCat plugins.Category,
	locale string,
) {
	pal := theme.Ocean()
	spec := resolveStoreEmptySpec(c, ctrl, selectedCat, locale)

	root := ui.Column(c.Key("app-store-empty")).
		FillWidth().MinWidth(0).
		Padding(theme.StoreEmptyPadY, theme.Space24).
		Gap(theme.Space16).
		AlignItems(ui.Center)
	bui.Probe(root, "app-store-empty")

	root.Children(func() {
		ui.Box(c).
			Size(theme.StoreEmptyIconBox, theme.StoreEmptyIconBox).
			Shrink(0).
			Radius(theme.RadiusXL).
			Background(pal.Shell).
			Center().
			Children(func() {
				icons.Draw(c, spec.glyph, theme.StoreEmptyIconGlyph, pal.DuoIconColors(pal.Text))
			})

		ui.Column(c).
			FillWidth().
			MaxWidth(theme.StoreEmptyMaxWidth).
			Gap(theme.Space6).
			AlignItems(ui.Center).
			Children(func() {
				ui.Text(c, spec.title).
					FontSize(theme.FontHeading).
					FixedLineHeight(theme.LineHeading).
					FontWeight(theme.WeightTitle).
					TextColor(pal.Text).
					TextAlign(ui.Center)
				ui.Text(c, spec.body).
					FontSize(theme.FontBody).
					FixedLineHeight(theme.LineBody).
					TextColor(pal.TextSecondary).
					TextAlign(ui.Center)
			})

		ui.Row(c).
			Gap(theme.Space16).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Wrap().
			Children(func() {
				primaryIc := spec.primaryIcon
				primary := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:       spec.primaryID,
					Label:    spec.primaryLabel,
					Leading:  &primaryIc,
					Style:    bui.ButtonAccentOutline,
					Height:   theme.HeightControl,
					PaddingX: theme.Space16,
				})
				if primary.Clicked() && spec.onPrimary != nil {
					spec.onPrimary()
				}

				if spec.secondaryID != "" && spec.secondaryLabel != "" {
					secIc := spec.secondaryIcon
					secStyle := spec.secondaryStyle
					if secStyle == 0 {
						secStyle = bui.ButtonSecondary
					}
					secondary := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
						ID:       spec.secondaryID,
						Label:    spec.secondaryLabel,
						Leading:  &secIc,
						Style:    secStyle,
						Height:   theme.HeightControl,
						PaddingX: theme.Space16,
					})
					if spec.secondaryTooltip != "" {
						bui.Tooltip(c, secondary, spec.secondaryTooltip)
					}
					if secondary.Clicked() && spec.onSecondary != nil {
						spec.onSecondary()
					}
				}

				if spec.showGuide {
					guideLabel := theme.Tr("插件开发指南", "Plugin developer guide")
					link := ui.ButtonBase(c.Key("app-store-empty-guide")).
						Height(theme.HeightControl).
						PaddingX(theme.Space4).
						AlignItems(ui.Center).
						Radius(theme.RadiusSM).
						Cursor(ui.CursorPointer).
						Label(guideLabel)
					linkFG := pal.Accent
					if link.Pressed() {
						linkFG = pal.AccentPressed
					} else if link.Hovered() {
						linkFG = pal.AccentHover
					}
					link.Children(func() {
						ui.Text(c, guideLabel).
							FontSize(theme.FontBody).
							FixedLineHeight(theme.LineBody).
							FontWeight(theme.WeightControl).
							TextColor(linkFG).
							SingleLine()
					})
					bui.Probe(link, "app-store-empty-guide")
					if link.Clicked() {
						c.OpenURL(pluginDevGuideURL())
					}
				}
			})
	})
}
