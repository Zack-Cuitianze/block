package ai

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// UI-only draft. Workers receive a copy and report back without touching input state.
type remoteSettingsUI struct {
	editing  string
	endpoint string
	headers  []remoteHeader
	expanded bool
	deleting string
	message  string
	pending  chan remoteUpdate
}
type remoteUpdate struct {
	loading bool
	rows    []remoteHeader
	err     error
}

func (c *Controller) renderSettingsSource(ctx *ui.Context, pal theme.Palette, cfg *model.AIProviderConfig) bool {
	ui.Row(ctx.Key("ai-source-row")).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space8).Wrap().Children(func() {
		if bui.SegmentedControl(ctx, "ai-source", &c.settingsSource, []bui.SegmentOption{{ID: "ai-source-builtin", Label: theme.Tr("内置 AI", "Built-in AI")}, {ID: "ai-source-local", Label: theme.Tr("本机 Agent", "Local agents")}}) {
			c.mu.Lock()
			c.annotMenuOpen = false
			c.modelMgrOpen = false
			c.mu.Unlock()
			for i := range c.remoteUI.headers {
				c.remoteUI.headers[i].Visible = false
			}
		}
		ui.Row(ctx).Gap(theme.Space10).AlignItems(ui.Center).Children(func() {
			label := theme.Tr("启用 AI Agent", "Enable AI Agent")
			ui.Text(ctx, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
			if bui.TogglePill(ctx, "ai-enabled-switch", label, &cfg.Enabled, false) {
				_ = c.SaveProviderConfig(*cfg)
			}
		})
	})
	return c.settingsSource == 1
}

func settingsHint(ctx *ui.Context, pal theme.Palette, text string) {
	ui.Text(ctx, text).FillWidth().MinWidth(0).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).Margin(0, 0, theme.Space8, 0)
}
func (c *Controller) renderLocalAgentScope(ctx *ui.Context, pal theme.Palette) {
	bui.SettingsGroup(ctx, theme.Tr("配置范围", "Configuration"), nil, func() {
		for _, item := range [][2]string{
			{theme.Tr("对话模型", "Chat models"), theme.Tr("在聊天栏为每个 Agent 选择模型，Block 会分别记住你的选择。独立启动时沿用 Agent 自己的默认模型。", "Block remembers your choice for each agent in the composer. Outside Block, agents use their own defaults.")},
			{theme.Tr("系统提示词与 MCP 服务器", "System prompt and MCP servers"), theme.Tr("在各自的 Agent 中配置。内置 AI 的设置只用于 API 对话。", "Configure these in each agent. Built-in AI settings apply only to API chats.")},
		} {
			bui.SettingsRowFrame(ui.Row(ctx)).Children(func() {
				ui.Column(ctx).FillWidth().MinWidth(0).Padding(theme.Space8, 0, 0, 0).Gap(theme.Space4).Children(func() {
					ui.Text(ctx, item[0]).FontSize(theme.FontBody).TextColor(pal.Text)
					settingsHint(ctx, pal, item[1])
				})
			})
		}
	})
}

func (c *Controller) saveBuiltinLocked(next builtinOptions) error {
	if err := c.writeJSONFile(builtinOptionsFile, next); err != nil {
		return errors.New(theme.Tr("无法保存内置 AI 设置。", "Could not save built-in AI settings."))
	}
	c.builtinOpts = next
	return nil
}

func (c *Controller) renderBuiltinOptions(ctx *ui.Context, pal theme.Palette) {
	d := &c.remoteUI
	c.mu.Lock()
	opts := c.builtinOpts
	opts.Servers = slices.Clone(opts.Servers)
	failures := maps.Clone(c.remoteErrors)
	var authID string
	if d.pending == nil && d.editing == "" && d.endpoint == "" && !d.expanded && len(d.headers) == 0 && d.deleting == "" {
		authID, c.remoteAuthNeeded = c.remoteAuthNeeded, ""
	}
	c.mu.Unlock()
	if authID != "" {
		for _, s := range opts.Servers {
			if s.ID == authID && s.Enabled && errors.Is(failures[s.ID], errMCPAuth) {
				c.editRemote(s, true)
				break
			}
		}
	}
	select {
	case result := <-d.pending:
		d.pending = nil
		if result.err != nil {
			d.message = remoteMessage(result.err)
			if errors.Is(result.err, errMCPAuth) {
				d.expand()
			}
			if result.loading {
				d.expand()
				d.message = theme.Tr("无法读取原请求头，请重新填写。取消可保留原设置。", "Could not read saved headers. Re-enter them or cancel to keep the original settings.")
			}
		} else if result.loading {
			d.headers = result.rows
			if d.expanded {
				d.expand()
			}
		} else {
			*d = remoteSettingsUI{}
		}
	default:
	}
	bui.SettingsGroup(ctx, theme.Tr("系统提示词", "System prompt"), nil, func() {
		send, text := opts.SendPrompt, opts.Prompt
		label := theme.Tr("发送自定义系统提示词", "Send custom system prompt")
		bui.SettingsRow(ctx, label, func() { bui.TogglePill(ctx, "builtin-send-prompt", label, &send, false) })
		if send {
			bui.TextArea(ctx, &text, bui.TextAreaOptions{ID: "builtin-prompt", Label: label, Placeholder: theme.Tr("例如，使用简体中文回答，保留笔记中的链接。", "Example: Keep links intact when editing notes."), Height: theme.LineBody*4 + theme.Space16}).FillWidth().MinWidth(0).Margin(0, 0, theme.Space8, 0)
			settingsHint(ctx, pal, theme.Tr("每轮内置 AI 对话都会附加这段提示词，并计入用量。", "Appended to each built-in AI chat turn and counted toward token usage."))
		}
		if send != opts.SendPrompt || text != opts.Prompt {
			c.mu.Lock()
			next := c.builtinOpts
			next.SendPrompt, next.Prompt = send, text
			err := c.saveBuiltinLocked(next)
			c.mu.Unlock()
			if err != nil {
				d.message = err.Error()
			}
		}
	})
	bui.SettingsGroup(ctx, theme.Tr("MCP 服务器", "MCP servers"), nil, func() {
		for _, s := range opts.Servers {
			c.renderRemoteRow(ctx, pal, s, failures[s.ID])
		}
		c.renderRemoteForm(ctx, pal)
		settingsHint(ctx, pal, theme.Tr("内置 AI 可直接调用已启用服务器的全部工具。", "Built-in AI can use all tools on enabled servers without prompting."))
	})
}

func (d *remoteSettingsUI) expand() {
	d.expanded = true
	if len(d.headers) == 0 {
		d.headers = []remoteHeader{{Name: "Authorization"}}
	}
}

func (c *Controller) editRemote(s remoteServer, auth bool) {
	d := &c.remoteUI
	if auth {
		c.mu.Lock()
		if c.remoteAuthNeeded == s.ID {
			c.remoteAuthNeeded = ""
		}
		c.mu.Unlock()
	}
	*d = remoteSettingsUI{editing: s.ID, endpoint: s.URL, expanded: auth}
	if !s.HasHeaders {
		if auth {
			d.expand()
		}
		return
	}
	done := make(chan remoteUpdate, 1)
	d.pending = done
	go func() {
		rows, err := s.headers(context.Background())
		done <- remoteUpdate{loading: true, rows: rows, err: err}
		c.requestRedraw()
	}()
}

func (c *Controller) changeRemote(id string, remove bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.builtinOpts
	next.Servers = slices.Clone(next.Servers)
	i := slices.IndexFunc(next.Servers, func(item remoteServer) bool { return item.ID == id })
	if i < 0 {
		return nil
	}
	old := next.Servers[i]
	if remove {
		next.Servers = slices.Delete(next.Servers, i, i+1)
	} else {
		next.Servers[i].Enabled = !old.Enabled
	}
	if err := c.saveBuiltinLocked(next); err != nil {
		return err
	}
	delete(c.remoteErrors, id)
	if remove && old.HasHeaders {
		go old.secret(context.Background(), "delete", "")
	}
	return nil
}

func (c *Controller) renderRemoteRow(ctx *ui.Context, pal theme.Palette, s remoteServer, failure error) {
	d := &c.remoteUI
	key := "mcp-" + s.ID
	bui.SettingsRowFrame(ui.Row(ctx.Key(key))).Gap(theme.Space8).Padding(theme.Space8, 0).Children(func() {
		icons.Draw(ctx, icons.Plug, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
		ui.Column(ctx).Grow(1).Basis(0).MinWidth(0).Gap(theme.Space2).Children(func() {
			ui.Row(ctx).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				bui.FadeText(ctx, s.Name).MinWidth(0).Shrink(1).FontSize(theme.FontBody).TextColor(pal.Text)
				bui.CountTag(ctx, fmt.Sprintf(theme.Tr("%d 个工具", "%d tools"), s.Count), s.Enabled)
			})
			addr := s.URL
			if u, err := remoteEndpoint(addr); err == nil {
				u.RawQuery = ""
				addr = u.String()
			}
			ui.Text(ctx, addr).FillWidth().MinWidth(0).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine().Ellipsis("…").TruncateMiddle()
			if failure != nil {
				ui.Text(ctx, remoteMessage(failure)).FillWidth().FontSize(theme.FontSmall).TextColor(pal.Danger)
			}
		})
		if d.deleting == s.ID {
			yes, no := bui.InlineConfirm(ctx, bui.InlineConfirmOptions{ID: key + "-confirm", ConfirmLabel: theme.Tr("删除", "Delete"), Danger: true})
			if yes || no {
				d.deleting = ""
			}
			if yes {
				if err := c.changeRemote(s.ID, true); err != nil {
					d.message = err.Error()
				} else if d.editing == s.ID {
					*d = remoteSettingsUI{}
				}
			}
			return
		}
		edit := theme.Tr("编辑服务器", "Edit server")
		if bui.IconButton(ctx, icons.Pencil, bui.IconButtonOptions{ID: key + "-edit", Label: edit, Tooltip: edit, Variant: bui.IconPlain, Disabled: d.pending != nil}).Clicked() {
			c.editRemote(s, errors.Is(failure, errMCPAuth))
		}
		del := theme.Tr("删除服务器", "Delete server")
		if bui.IconButton(ctx, icons.Trash, bui.IconButtonOptions{ID: key + "-remove", Label: del, Tooltip: del, Variant: bui.IconPlain, Danger: true, Disabled: d.pending != nil}).Clicked() {
			d.deleting = s.ID
		}
		enabled := s.Enabled
		if bui.TogglePill(ctx, key+"-enabled", s.Name, &enabled, d.pending != nil) {
			if err := c.changeRemote(s.ID, false); err != nil {
				d.message = err.Error()
			}
		}
	})
}

func (c *Controller) renderRemoteForm(ctx *ui.Context, pal theme.Palette) {
	d := &c.remoteUI
	busy := d.pending != nil
	bui.SettingsRowFrame(ui.Row(ctx)).Padding(theme.Space8, 0).Gap(theme.Space8).Children(func() {
		label := theme.Tr("MCP 服务器地址", "MCP server URL")
		frame, in := bui.TextInput(ctx, &d.endpoint, bui.TextInputOptions{ID: "mcp-url-" + d.editing, Label: label, Placeholder: theme.Tr("粘贴 MCP 服务器地址", "Paste an MCP server URL"), Height: theme.HeightControl, Disabled: busy})
		frame.Grow(1).Basis(0).MinWidth(0)
		if in.Changed() {
			d.message = ""
			if d.editing != "" && len(d.headers) > 0 {
				d.headers = nil
				d.expanded = false
				d.message = theme.Tr("地址已更改，如需认证请重新填写请求头。", "URL changed. Re-enter headers if required.")
			}
		}
		action := theme.Tr("添加", "Add")
		if d.editing != "" {
			action = theme.Tr("保存", "Save")
		}
		if busy {
			action = theme.Tr("连接中…", "Connecting…")
		}
		if !busy && (d.editing != "" || d.endpoint != "" || d.expanded || len(d.headers) > 0) && bui.ActionButton(ctx, "mcp-cancel", theme.Tr("取消", "Cancel"), nil, bui.ButtonGhost, false).Clicked() {
			*d = remoteSettingsUI{}
			return
		}
		disabled := busy || strings.TrimSpace(d.endpoint) == ""
		submit := bui.ActionButton(ctx, "mcp-save", action, nil, bui.ButtonPrimary, disabled)
		if !disabled && (submit.Clicked() || in.Submitted()) {
			c.submitRemote()
			busy = d.pending != nil
		}
	})
	if d.message != "" {
		settingsHint(ctx, pal, d.message)
	}
	if busy {
		return
	}
	ui.Row(ctx).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Margin(0, 0, theme.Space4, 0).Children(func() {
		chevron := icons.ChevronRight
		if d.expanded {
			chevron = icons.ChevronDown
		}
		text := theme.Tr("请求头（可选）", "Headers (optional)")
		if len(d.headers) > 0 && !d.expanded {
			text = fmt.Sprintf(theme.Tr("请求头（%d）", "Headers (%d)"), len(d.headers))
		}
		if bui.SettingsTextAction(ctx, "mcp-headers", text, &chevron).Expanded(d.expanded).Clicked() {
			if d.expanded {
				d.expanded = false
				for i := range d.headers {
					d.headers[i].Visible = false
				}
			} else {
				d.expand()
			}
		}
		if d.expanded {
			plus := icons.Plus
			if bui.SettingsTextAction(ctx, "mcp-add-header", theme.Tr("添加请求头", "Add header"), &plus).Clicked() {
				d.headers = append(d.headers, remoteHeader{})
			}
		}
	})
	if !d.expanded {
		return
	}
	remove := -1
	for i := range d.headers {
		h := &d.headers[i]
		key := fmt.Sprintf("mcp-header-%s-%d", d.editing, i)
		ui.Row(ctx.Key(key)).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Margin(0, 0, theme.Space8, 0).Children(func() {
			name, _ := bui.TextInput(ctx, &h.Name, bui.TextInputOptions{ID: key + "-name", Label: theme.Tr("请求头名称", "Header name"), Placeholder: "X-API-Key"})
			name.Grow(1).Basis(0).MinWidth(0)
			placeholder := theme.Tr("值", "Value")
			if strings.EqualFold(h.Name, "Authorization") {
				placeholder = "Bearer …"
			}
			value, _ := bui.TextInput(ctx, &h.Value, bui.TextInputOptions{ID: key + "-value", Label: theme.Tr("请求头值", "Header value"), Placeholder: placeholder, Password: !h.Visible})
			value.Grow(2).Basis(0).MinWidth(0)
			eye, label := icons.Eye, theme.Tr("显示值", "Show value")
			if h.Visible {
				eye, label = icons.EyeOff, theme.Tr("隐藏值", "Hide value")
			}
			if bui.IconButton(ctx, eye, bui.IconButtonOptions{ID: key + "-show", Label: label, Tooltip: label, Variant: bui.IconPlain}).Clicked() {
				h.Visible = !h.Visible
			}
			del := theme.Tr("移除请求头", "Remove header")
			if bui.IconButton(ctx, icons.Trash, bui.IconButtonOptions{ID: key + "-delete", Label: del, Tooltip: del, Variant: bui.IconPlain, Danger: true}).Clicked() {
				remove = i
			}
		})
	}
	if remove >= 0 {
		d.headers = slices.Delete(d.headers, remove, remove+1)
		d.expanded = len(d.headers) > 0
	}
	settingsHint(ctx, pal, theme.Tr("请求头保存在系统钥匙串中。", "Headers are stored in the system keychain."))
}

func (c *Controller) submitRemote() {
	d := &c.remoteUI
	u, err := remoteEndpoint(d.endpoint)
	if err != nil {
		d.message = err.Error()
		return
	}
	if _, err = remoteHeaders(d.headers); err != nil {
		d.message = err.Error()
		d.expand()
		return
	}
	for i := range d.headers {
		d.headers[i].Visible = false
	}
	id, endpoint, rows := d.editing, u.String(), slices.Clone(d.headers)
	c.mu.RLock()
	duplicate := slices.ContainsFunc(c.builtinOpts.Servers, func(s remoteServer) bool { return s.URL == endpoint && s.ID != id })
	c.mu.RUnlock()
	if duplicate {
		d.message = theme.Tr("已添加该服务器。", "This server has already been added.")
		return
	}
	done := make(chan remoteUpdate, 1)
	d.pending = done
	d.message = ""
	d.deleting = ""
	go func() {
		server, err := prepareRemote(endpoint, rows)
		if err == nil {
			c.mu.Lock()
			next := c.builtinOpts
			next.Servers = slices.Clone(next.Servers)
			var old remoteServer
			if id == "" {
				next.Servers = append(next.Servers, server)
			} else if i := slices.IndexFunc(next.Servers, func(s remoteServer) bool { return s.ID == id }); i >= 0 {
				old = next.Servers[i]
				server.Enabled = old.Enabled
				next.Servers[i] = server
			} else {
				err = errors.New(theme.Tr("服务器已移除。", "Server was removed."))
			}
			if err == nil {
				err = c.saveBuiltinLocked(next)
			}
			if err == nil {
				delete(c.remoteErrors, id)
			}
			c.mu.Unlock()
			if err != nil {
				old = server
			}
			if old.HasHeaders {
				_, _ = old.secret(context.Background(), "delete", "")
			}
		}
		done <- remoteUpdate{err: err}
		c.requestRedraw()
	}()
}
