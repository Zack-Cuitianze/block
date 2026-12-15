//go:build darwin

package app

import (
	"math"
	"sync"

	blockui "block/internal/ui"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// AppKit keeps the native buttons at a fixed size. Only their center line
// follows the title bar when the shell or the whole-interface zoom changes.
//
// AppKit's NSThemeFrame / NSTitlebarView can silently reset the titlebar
// container and button frames on appearance changes, display or backing scale
// changes, sheets, deminiaturize, fullscreen exit, window tiling, or internal
// tile passes. Observing NSViewFrameDidChangeNotification on the titlebar
// views (plus window/app lifecycle notifications) catches every reset and
// restores our layout on the next main-loop turn after AppKit finishes.

type nsPoint struct{ X, Y float64 }
type nsSize struct{ W, H float64 }
type nsRect struct {
	Origin nsPoint
	Size   nsSize
}

var trafficSync struct {
	mu       sync.Mutex
	win      *mygo.Window
	zoom     float32
	x        float64
	centerY  float64
	observed bool
	pending  bool
}

// trafficMain holds main-thread-only AppKit observer and layout state.
var trafficMain struct {
	layingOut  bool
	gap        float64
	block      objc.Block
	winID      objc.ID
	winTokens  []objc.ID
	viewIDs    [5]objc.ID // container, titlebar, close, mini, zoom
	viewTokens []objc.ID
}

// InitTrafficLights binds the main window for native traffic-light alignment.
func InitTrafficLights(win *mygo.Window, x, _ int) {
	blockui.SetMacLaunchTrafficX(x)
	trafficSync.mu.Lock()
	trafficSync.win = win
	trafficSync.zoom, trafficSync.x, trafficSync.centerY = 1, 0, 0
	trafficSync.observed = false
	trafficSync.mu.Unlock()
	realign := func() { syncTrafficLights(0) }
	win.OnResize(realign)
	win.OnLeaveFullScreen(realign)
	win.OnShow(realign)
	win.OnRestore(realign)
	win.OnMaximize(realign)
	win.OnUnmaximize(realign)
	win.OnClosed(func() {
		trafficSync.mu.Lock()
		if trafficSync.win == win {
			trafficSync.win = nil
			trafficSync.observed = false
		}
		trafficSync.mu.Unlock()
		go mygo.RunOnMain(detachTrafficLightObserversMain)
	})
	syncTrafficLights(0)
}

// A zero zoom requests a native relayout using the last render's scale.
func syncTrafficLights(zoom float32) {
	_, left, center := blockui.MainTitleBarGeometry()
	trafficSync.mu.Lock()
	force := zoom <= 0
	if !force {
		trafficSync.zoom = zoom
	}
	x, centerY := float64(left), float64(center*trafficSync.zoom)
	changed := x != trafficSync.x || centerY != trafficSync.centerY
	trafficSync.x, trafficSync.centerY = x, centerY
	needInit := !trafficSync.observed
	if trafficSync.win == nil || trafficSync.pending || (!force && !changed && !needInit) {
		trafficSync.mu.Unlock()
		return
	}
	trafficSync.pending = true
	trafficSync.mu.Unlock()
	go mygo.RunOnMain(runTrafficLightsLayout)
}

func runTrafficLightsLayout() {
	trafficSync.mu.Lock()
	trafficSync.pending = false
	win, x, centerY := trafficSync.win, trafficSync.x, trafficSync.centerY
	trafficSync.mu.Unlock()
	layoutTrafficLights(win, x, centerY)
}

func ensureTrafficLightBlockMain() objc.Block {
	if trafficMain.block == 0 {
		trafficMain.block = objc.NewBlock(func(_ objc.Block, _ objc.ID) {
			if trafficMain.layingOut {
				return
			}
			syncTrafficLights(0)
		})
	}
	return trafficMain.block
}

func removeObserverTokensMain(tokens []objc.ID) {
	if len(tokens) == 0 {
		return
	}
	center := objc.ID(objc.GetClass("NSNotificationCenter")).Send(objc.RegisterName("defaultCenter"))
	removeSel := objc.RegisterName("removeObserver:")
	releaseSel := objc.RegisterName("release")
	for _, tok := range tokens {
		if tok != 0 {
			center.Send(removeSel, tok)
			tok.Send(releaseSel)
		}
	}
}

func detachTrafficLightObserversMain() {
	removeObserverTokensMain(trafficMain.viewTokens)
	trafficMain.viewTokens = nil
	trafficMain.viewIDs = [5]objc.ID{}
	removeObserverTokensMain(trafficMain.winTokens)
	trafficMain.winTokens = nil
	trafficMain.winID = 0
	trafficMain.gap = 0
}

func ensureTrafficLightWindowObserversMain(nsWin objc.ID) {
	if trafficMain.winID == nsWin {
		return
	}
	detachTrafficLightObserversMain()
	trafficMain.winID = nsWin
	block := ensureTrafficLightBlockMain()
	center := objc.ID(objc.GetClass("NSNotificationCenter")).Send(objc.RegisterName("defaultCenter"))
	strCls := objc.ID(objc.GetClass("NSString"))
	strSel := objc.RegisterName("stringWithUTF8String:")
	addSel := objc.RegisterName("addObserverForName:object:queue:usingBlock:")
	retainSel := objc.RegisterName("retain")
	winNotifications := []string{
		"NSWindowDidDeminiaturizeNotification",
		"NSWindowDidExitFullScreenNotification",
		"NSWindowDidChangeScreenNotification",
		"NSWindowDidChangeBackingPropertiesNotification",
		"NSWindowDidEndSheetNotification",
	}
	for _, n := range winNotifications {
		name := strCls.Send(strSel, n)
		if tok := center.Send(addSel, name, nsWin, uintptr(0), block); tok != 0 {
			trafficMain.winTokens = append(trafficMain.winTokens, tok.Send(retainSel))
		}
	}
	appUnhide := strCls.Send(strSel, "NSApplicationDidUnhideNotification")
	if tok := center.Send(addSel, appUnhide, uintptr(0), uintptr(0), block); tok != 0 {
		trafficMain.winTokens = append(trafficMain.winTokens, tok.Send(retainSel))
	}
}

func ensureTrafficLightViewObserversMain(views [5]objc.ID) {
	if trafficMain.viewIDs == views && len(trafficMain.viewTokens) == len(views) {
		return
	}
	removeObserverTokensMain(trafficMain.viewTokens)
	trafficMain.viewTokens = nil
	trafficMain.viewIDs = views
	block := ensureTrafficLightBlockMain()
	center := objc.ID(objc.GetClass("NSNotificationCenter")).Send(objc.RegisterName("defaultCenter"))
	name := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), "NSViewFrameDidChangeNotification")
	postSel := objc.RegisterName("setPostsFrameChangedNotifications:")
	addSel := objc.RegisterName("addObserverForName:object:queue:usingBlock:")
	retainSel := objc.RegisterName("retain")
	for _, v := range views {
		if v == 0 {
			continue
		}
		v.Send(postSel, true)
		if tok := center.Send(addSel, name, v, uintptr(0), block); tok != 0 {
			trafficMain.viewTokens = append(trafficMain.viewTokens, tok.Send(retainSel))
		}
	}
}

func layoutTrafficLights(win *mygo.Window, baseX, centerY float64) {
	if win == nil || win.IsDestroyed() {
		return
	}
	handle := win.NativeHandle()
	if handle == 0 {
		return
	}
	nsWin := objc.ID(handle)
	ensureTrafficLightWindowObserversMain(nsWin)
	trafficSync.mu.Lock()
	trafficSync.observed = true
	trafficSync.mu.Unlock()
	if win.IsFullScreen() {
		return
	}
	btnSel := objc.RegisterName("standardWindowButton:")
	frameSel := objc.RegisterName("frame")
	superviewSel := objc.RegisterName("superview")
	closeBtn := objc.Send[objc.ID](nsWin, btnSel, uintptr(0))
	miniBtn := objc.Send[objc.ID](nsWin, btnSel, uintptr(1))
	zoomBtn := objc.Send[objc.ID](nsWin, btnSel, uintptr(2))
	if closeBtn == 0 || miniBtn == 0 || zoomBtn == 0 {
		return
	}
	titlebar := objc.Send[objc.ID](closeBtn, superviewSel)
	if titlebar == 0 {
		return
	}
	container := objc.Send[objc.ID](titlebar, superviewSel)
	if container == 0 {
		return
	}
	// Skip while AppKit still hosts the titlebar in a fullscreen auxiliary window.
	if objc.Send[objc.ID](container, objc.RegisterName("window")) != nsWin {
		return
	}
	ensureTrafficLightViewObserversMain([5]objc.ID{container, titlebar, closeBtn, miniBtn, zoomBtn})

	closeFrame := objc.Send[nsRect](closeBtn, frameSel)
	miniFrame := objc.Send[nsRect](miniBtn, frameSel)
	zoomFrame := objc.Send[nsRect](zoomBtn, frameSel)
	winFrame := objc.Send[nsRect](nsWin, frameSel)
	if closeFrame.Size.H <= 0 || winFrame.Size.H <= 0 {
		return
	}
	// Sample the native horizontal pitch once while all three buttons agree
	// (20pt through macOS 15, 23pt on macOS 26+) so mid-transition frames never
	// corrupt the spacing.
	if g1, g2 := miniFrame.Origin.X-closeFrame.Origin.X, zoomFrame.Origin.X-miniFrame.Origin.X; g1 >= 12 && g1 <= 48 && math.Abs(g1-g2) < 0.5 {
		if trafficMain.gap <= 0 {
			trafficMain.gap = g1
		}
	}
	gap := trafficMain.gap
	if gap <= 0 {
		gap = 20
	}

	radius := closeFrame.Size.H / 2
	y := max(4, math.Round(centerY-radius))
	height := closeFrame.Size.H + 2*y
	wantContY := winFrame.Size.H - height
	cf := objc.Send[nsRect](container, frameSel)
	tbf := objc.Send[nsRect](titlebar, frameSel)
	contOK := cf.Size.H == height && cf.Origin.Y == wantContY
	tbOK := tbf.Size.H == height && tbf.Origin.Y == 0
	btnsOK := closeFrame.Origin.X == baseX && closeFrame.Origin.Y == y &&
		miniFrame.Origin.X == baseX+gap && miniFrame.Origin.Y == y &&
		zoomFrame.Origin.X == baseX+2*gap && zoomFrame.Origin.Y == y
	if contOK && tbOK && btnsOK {
		return
	}

	trafficMain.layingOut = true
	defer func() { trafficMain.layingOut = false }()

	if !contOK {
		cf.Size.H = height
		cf.Origin.Y = wantContY
		objc.Send[objc.ID](container, objc.RegisterName("setFrame:"), cf)
		tbf = objc.Send[nsRect](titlebar, frameSel)
	}
	if tbf.Size.H != height || tbf.Origin.Y != 0 {
		tbf.Origin.Y = 0
		tbf.Size.H = height
		objc.Send[objc.ID](titlebar, objc.RegisterName("setFrame:"), tbf)
	}
	originSel := objc.RegisterName("setFrameOrigin:")
	buttons := [3]objc.ID{closeBtn, miniBtn, zoomBtn}
	for i, b := range buttons {
		objc.Send[objc.ID](b, originSel, nsPoint{baseX + float64(i)*gap, y})
	}
}
