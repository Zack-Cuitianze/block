package app

import (
	"bytes"
	"encoding/json"
	"html"
	"image/color"
	"image/png"
	"log"
	"reflect"
	"strconv"
	"strings"
	"time"

	"block/internal/plugins"
	"block/internal/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// pluginMenubar keeps one system tray icon per contributes.menubar_items
// entry of enabled plugins. Updates are driven by Supervisor.MenubarChanged()
// rather than polling, so enabling, disabling, updating, switching language,
// switching notebooks, and host.menubar.set apply without idle wakeups.
// Tray state is touched on the main thread.
type pluginMenubar struct {
	h       *pluginHostUI
	trays   map[string]*menubarTray
	names   map[string]string // plugin id -> localized name, for notifications
	lastSig string
	wakeCh  chan struct{}
}

type menubarTray struct {
	tray     *mygo.Tray
	item     plugins.ResolvedMenubarItem
	offClick func()
	detach   func()
	// busy and flash are host feedback drawn over the plugin's title, so a
	// click or drop always shows a reaction on the icon itself, even when
	// system notifications are off.
	busyUntil  time.Time
	busyTimer  *time.Timer
	flash      string
	flashTip   string
	flashUntil time.Time
	flashTimer *time.Timer
}

const (
	menubarBusyTimeout = 35 * time.Second // command timeout plus a margin
	menubarFlashFor    = 4 * time.Second
	menubarFlashRunes  = 14
)

func (h *pluginHostUI) startMenubar() {
	h.menubar = &pluginMenubar{
		h:      h,
		trays:  map[string]*menubarTray{},
		names:  map[string]string{},
		wakeCh: make(chan struct{}, 1),
	}
	mygo.App.WhenReady(func() { go h.menubar.loop() })
}

func (m *pluginMenubar) poke() {
	if m == nil || m.wakeCh == nil {
		return
	}
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *pluginMenubar) waitSupervisor() *plugins.Supervisor {
	if m.h == nil || m.h.w == nil {
		return nil
	}
	if sup := m.h.w.Plugins(); sup != nil {
		return sup
	}
	// w.pluginsUI is normally set right after newPluginHostUI, before
	// App.WhenReady fires; if loop starts early, retry briefly with backoff
	// then sleep until AttachPluginSystem pokes wakeCh or closing fires.
	delay := 20 * time.Millisecond
	const maxWait = 2 * time.Second
	waited := time.Duration(0)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for waited < maxWait {
		select {
		case <-m.h.closing:
			return nil
		case <-m.wakeCh:
			if sup := m.h.w.Plugins(); sup != nil {
				return sup
			}
		case <-timer.C:
			if sup := m.h.w.Plugins(); sup != nil {
				return sup
			}
			waited += delay
			delay = min(delay*2, 500*time.Millisecond)
			timer.Reset(delay)
		}
	}
	for {
		select {
		case <-m.h.closing:
			return nil
		case <-m.wakeCh:
			if sup := m.h.w.Plugins(); sup != nil {
				return sup
			}
		}
	}
}

func (m *pluginMenubar) loop() {
	sup := m.waitSupervisor()
	if sup == nil {
		return
	}
	changed := sup.MenubarChanged()
	for {
		select {
		case <-m.h.closing:
			return
		default:
		}
		m.sync(sup)
		select {
		case <-m.h.closing:
			return
		case <-changed:
		case <-m.wakeCh:
		}
	}
}

func (m *pluginMenubar) sync(sup *plugins.Supervisor) {
	items := sup.MenubarItems()
	if len(items) == 0 && m.lastSig == "" {
		return
	}
	raw, _ := json.Marshal(items)
	if sig := string(raw); sig != m.lastSig {
		m.lastSig = sig
		mygo.RunOnMain(func() {
			select {
			case <-m.h.closing:
				return
			default:
			}
			m.apply(items)
		})
	}
}

func (m *pluginMenubar) apply(items []plugins.ResolvedMenubarItem) {
	seen := map[string]bool{}
	for _, it := range items {
		key := it.PluginID + "/" + it.ID
		seen[key] = true
		m.names[it.PluginID] = it.PluginName
		mt := m.trays[key]
		if mt != nil && (!reflect.DeepEqual(mt.item.Drop, it.Drop) || !reflect.DeepEqual(mt.item.Icon, it.Icon)) {
			m.destroy(mt)
			mt = nil
		}
		if mt == nil {
			if mt = m.create(it); mt == nil {
				continue
			}
			m.trays[key] = mt
		}
		m.update(mt, it)
	}
	for key, mt := range m.trays {
		if !seen[key] {
			m.destroy(mt)
			delete(m.trays, key)
		}
	}
}

func (m *pluginMenubar) create(it plugins.ResolvedMenubarItem) *menubarTray {
	icon, err := menubarIconPNG(it.Icon)
	if err != nil {
		return nil
	}
	// The one-off tooltip lets the native layer find this tray's button.
	sentinel := "block-menubar-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "block.plugin." + it.PluginID + "." + it.ID,
		Icon:           icon,
		IconIsTemplate: true,
		ToolTip:        sentinel,
	})
	if err != nil {
		return nil
	}
	pluginID, itemID := it.PluginID, it.ID
	mt := &menubarTray{tray: tray}
	mt.detach = attachMenubarDrop(sentinel, it.Drop, func(p plugins.MenubarPayload) {
		mygo.RunOnMain(func() {
			m.run(pluginID, func(sup *plugins.Supervisor) {
				if !sup.DeliverMenubarDrop(pluginID, itemID, p) {
					mygo.RunOnMain(func() { m.setBusy(pluginID, false) })
				}
			})
		})
	})
	return mt
}

func (m *pluginMenubar) update(mt *menubarTray, it plugins.ResolvedMenubarItem) {
	mt.item = it
	m.paint(mt)
	menu := m.buildMenu(it)
	mt.tray.SetMenu(menu)
	switch {
	case menu == nil && it.Command != "" && mt.offClick == nil:
		mt.offClick = mt.tray.OnClick(func() {
			cur := mt.item
			if cur.Command != "" {
				m.run(cur.PluginID, func(sup *plugins.Supervisor) {
					sup.RunMenubarCommand(cur.PluginID, cur.ID, cur.Command, "", nil)
				})
			}
		})
	case menu != nil && mt.offClick != nil:
		mt.offClick()
		mt.offClick = nil
	}
}

// paint draws the title and tooltip: host feedback first, then the plugin's.
func (m *pluginMenubar) paint(mt *menubarTray) {
	now := time.Now()
	title, tip := mt.item.Title, mt.item.Tooltip
	switch {
	case now.Before(mt.busyUntil):
		title = "…"
	case now.Before(mt.flashUntil):
		title, tip = mt.flash, mt.flashTip
	}
	mt.tray.SetToolTip(tip)
	mt.tray.SetTitle(title)
}

// setBusy marks the plugin's icons as running a command. Main thread only.
func (m *pluginMenubar) setBusy(pluginID string, busy bool) {
	for _, mt := range m.trays {
		if mt.item.PluginID != pluginID {
			continue
		}
		if mt.busyTimer != nil {
			mt.busyTimer.Stop()
			mt.busyTimer = nil
		}
		mt.busyUntil = time.Time{}
		if busy {
			mt.busyUntil = time.Now().Add(menubarBusyTimeout)
			mt.busyTimer = m.repaintAfter(mt, menubarBusyTimeout)
		}
		m.paint(mt)
	}
}

// showResult flashes a command's message next to the plugin's icons. Main
// thread only.
func (m *pluginMenubar) showResult(pluginID, message string) {
	short := []rune(strings.TrimSpace(strings.ReplaceAll(message, "\n", " ")))
	if len(short) > menubarFlashRunes {
		short = append(short[:menubarFlashRunes-1], '…')
	}
	for _, mt := range m.trays {
		if mt.item.PluginID != pluginID {
			continue
		}
		if mt.flashTimer != nil {
			mt.flashTimer.Stop()
			mt.flashTimer = nil
		}
		mt.flash, mt.flashTip = string(short), message
		mt.flashUntil = time.Now().Add(menubarFlashFor)
		mt.flashTimer = m.repaintAfter(mt, menubarFlashFor)
		m.paint(mt)
	}
}

func (m *pluginMenubar) repaintAfter(mt *menubarTray, d time.Duration) *time.Timer {
	return time.AfterFunc(d+50*time.Millisecond, func() {
		select {
		case <-m.h.closing:
			return
		default:
		}
		mygo.RunOnMain(func() {
			select {
			case <-m.h.closing:
				return
			default:
			}
			if m.trays[mt.item.PluginID+"/"+mt.item.ID] == mt {
				m.paint(mt)
			}
		})
	})
}

// run starts a menu bar command with the icon showing that it is busy.
func (m *pluginMenubar) run(pluginID string, start func(sup *plugins.Supervisor)) {
	sup := m.h.w.Plugins()
	if sup == nil {
		return
	}
	m.setBusy(pluginID, true)
	go start(sup)
}

func (m *pluginMenubar) destroy(mt *menubarTray) {
	if mt.busyTimer != nil {
		mt.busyTimer.Stop()
		mt.busyTimer = nil
	}
	if mt.flashTimer != nil {
		mt.flashTimer.Stop()
		mt.flashTimer = nil
	}
	if mt.detach != nil {
		mt.detach()
	}
	if mt.offClick != nil {
		mt.offClick()
	}
	mt.tray.Destroy()
}

func (m *pluginMenubar) destroyAll() {
	if m == nil || !mygo.App.IsReady() {
		return
	}
	mygo.RunOnMain(func() {
		for key, mt := range m.trays {
			m.destroy(mt)
			delete(m.trays, key)
		}
	})
}

func (m *pluginMenubar) buildMenu(it plugins.ResolvedMenubarItem) *mygo.Menu {
	var items []*mygo.MenuItem
	separator := func() {
		if n := len(items); n > 0 && items[n-1].Type != mygo.MenuItemSeparator {
			items = append(items, mygo.Separator())
		}
	}
	for _, e := range it.Menu {
		if e.Separator {
			separator()
			continue
		}
		entry := e
		items = append(items, &mygo.MenuItem{
			Label:    entry.Title,
			Subtitle: entry.Subtitle,
			Disabled: entry.Disabled || entry.Command == "",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				m.runEntry(it.PluginID, it.ID, entry)
			},
		})
	}
	// A command icon runs on click, so it gets no menu of its own.
	if len(it.Menu) > 0 || it.Command == "" {
		separator()
		pluginID := it.PluginID
		if it.HasSettings {
			items = append(items, &mygo.MenuItem{
				Label: theme.Tr("插件设置…", "Plugin settings…"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					// Activating while the status menu is still tracking is
					// ignored by macOS, so reveal Block once the menu closed.
					time.AfterFunc(50*time.Millisecond, func() { m.h.OpenPluginSettings(pluginID) })
				},
			})
		}
		items = append(items, &mygo.MenuItem{
			Label: theme.Tr("隐藏菜单栏图标", "Hide from menu bar"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go m.hide(pluginID)
			},
		})
	}
	for len(items) > 0 && items[len(items)-1].Type == mygo.MenuItemSeparator {
		items = items[:len(items)-1]
	}
	if len(items) == 0 {
		return nil
	}
	return mygo.NewMenu(items)
}

// hide removes a plugin's icons from the menu bar and says where to bring
// them back.
func (m *pluginMenubar) hide(pluginID string) {
	sup := m.h.w.Plugins()
	if sup == nil {
		return
	}
	sup.SetMenubarHidden(pluginID, true)
	m.h.MenubarFeedback(plugins.ToastRequest{
		PluginID: pluginID,
		Message:  theme.Tr("已隐藏菜单栏图标", "Hidden from the menu bar"),
		Body:     theme.Tr("可在该插件设置页右上角「更多」菜单中重新显示", "Show it again from the More menu on the plugin's settings page"),
		Tone:     "info",
	}, "")
}

// runEntry runs on the main thread, where the clipboard is read for an
// entry with input "clipboard".
func (m *pluginMenubar) runEntry(pluginID, itemID string, e plugins.ResolvedMenubarEntry) {
	if e.Command == "" {
		return
	}
	var clip *plugins.MenubarPayload
	if e.Input == "clipboard" {
		sup := m.h.w.Plugins()
		if sup == nil || !sup.PluginHasPermission(pluginID, plugins.PermClipboardRead) {
			if sup != nil {
				m.run(pluginID, func(sup *plugins.Supervisor) {
					sup.RunMenubarCommand(pluginID, itemID, e.Command, e.Payload, &plugins.MenubarPayload{})
				})
			}
			return
		}
		p := readMenubarClipboard()
		clip = &p
	}
	m.run(pluginID, func(sup *plugins.Supervisor) {
		sup.RunMenubarCommand(pluginID, itemID, e.Command, e.Payload, clip)
	})
}

// MenubarFeedback reports a menu bar command's result: copyText goes to the
// clipboard, and the message shows as a toast while Block is in front, or as
// a system notification while it is not.
func (h *pluginHostUI) MenubarFeedback(req plugins.ToastRequest, copyText string) {
	h.onMain(func() {
		if h.menubar != nil {
			h.menubar.setBusy(req.PluginID, false)
		}
		if copyText != "" && mygo.App.IsReady() {
			allowed := req.PluginID == ""
			if !allowed {
				if sup := h.w.Plugins(); sup != nil {
					allowed = sup.PluginHasPermission(req.PluginID, plugins.PermClipboardWrite)
				}
			}
			if !allowed {
				req.Message = theme.Tr("插件未获得写入剪贴板权限", "Plugin lacks clipboard write permission")
				req.Body = ""
				req.Tone = "error"
				req.Action = nil
			} else if err := mygo.Clipboard.Write(transfer.TextData(copyText)); err != nil {
				req.Message = theme.Tr("无法写入剪贴板", "Could not write to the clipboard")
				req.Body = ""
				req.Tone = "error"
				req.Action = nil
			}
		}
		if strings.TrimSpace(req.Message) == "" {
			return
		}
		if h.menubar != nil {
			h.menubar.showResult(req.PluginID, req.Message)
		}
		win := h.w.Window()
		if !mygo.App.IsReady() || (mygo.App.IsActive() && win != nil && win.IsFocused()) {
			h.toastReq(req)
			return
		}
		title := "Block"
		if h.menubar != nil && h.menubar.names[req.PluginID] != "" {
			title = h.menubar.names[req.PluginID]
		}
		body := req.Message
		if strings.TrimSpace(req.Body) != "" {
			body += "\n" + strings.TrimSpace(req.Body)
		}
		n := mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body, Silent: req.Tone != "error"})
		go func() {
			if err := n.Show(); err != nil {
				log.Printf("menubar: notification not shown: %v", err)
			}
		}()
	})
}

var _ plugins.MenubarFeedbackHost = (*pluginHostUI)(nil)

// menubarIconPNG draws a plugin icon's line layers as a black template image
// for the menu bar; the soft fill layer would read as a solid blob there.
func menubarIconPNG(spec plugins.DuoIconSpec) ([]byte, error) {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">`)
	b.WriteString(`<g fill="none" stroke="black" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">`)
	for _, p := range append(append([]string(nil), spec.StrokePaths...), spec.AccentPaths...) {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString(`<path d="` + html.EscapeString(p) + `"/>`)
		}
	}
	b.WriteString(`</g></svg>`)
	svg, err := ui.ParseSVG([]byte(b.String()))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, svg.Image(36, 36, color.Black)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
