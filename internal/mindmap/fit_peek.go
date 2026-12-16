package mindmap

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// fitPeek shows the whole map as plain blocks while the pointer rests on the
// fit button. It only changes the painted camera: the real one stays put, so
// leaving the button returns to the exact view and nothing is persisted.
type fitPeek struct {
	hovered bool // set by the zoom HUD on every build
	spent   bool // a click, zoom or pan ended the peek until the pointer leaves
	since   time.Time
	tick    time.Time
	t       float32 // 0 = real view, 1 = whole map
	base    Camera
	scale   float32 // last painted scale, shown in the zoom HUD
}

const (
	fitPeekDelay    = 120 * time.Millisecond
	fitPeekDuration = 220 * time.Millisecond
)

func (st *BlockState) fitPeekBlocked() bool {
	return !st.CameraInit || st.AutoFitPending || st.fsAnimActive || st.fsCamAnimActive ||
		st.EditingID != 0 || st.LinkNodeID != 0 || st.ComposeText != "" || st.popup != "" ||
		st.Panning || st.DragActive || st.TopicDragActive || st.BoxSelecting
}

// advanceFitPeek runs after the zoom HUD is built and before the canvas paints.
func (st *BlockState) advanceFitPeek(c *ui.Context) {
	g := &st.fitPeek
	now := c.Now()
	if !g.hovered {
		g.spent, g.since = false, time.Time{}
	} else if g.since.IsZero() {
		g.since = now
	}
	blocked := st.fitPeekBlocked()
	if g.t > 0 && (blocked || st.Camera != g.base) {
		g.t, g.tick, g.spent = 0, time.Time{}, g.hovered
		c.AnimationFrame()
		return
	}
	want := g.hovered && !g.spent && !blocked
	if want && g.t == 0 {
		// Passing over the button on the way elsewhere must not move the map.
		if wait := fitPeekDelay - now.Sub(g.since); wait > 0 {
			c.After(wait)
			return
		}
		g.base, g.scale = st.Camera, st.Camera.Scale
	}
	goal := float32(0)
	if want {
		goal = 1
	}
	if g.t == goal {
		g.tick = time.Time{}
		return
	}
	if !st.mapMotionEnabled() {
		g.t = goal
	} else {
		dt := time.Second / 60
		if !g.tick.IsZero() {
			dt = min(now.Sub(g.tick), 50*time.Millisecond)
		}
		g.tick = now
		step := float32(dt) / float32(fitPeekDuration)
		if goal == 0 {
			step = -step
		}
		g.t = clampFloat32(g.t+step, 0, 1)
	}
	c.AnimationFrame()
}

// paintCamera returns the camera to draw with and how far the labels have
// faded out (0 = normal, 1 = blocks only).
func (st *BlockState) paintCamera(b Bounds, r ui.Rect) (Camera, float32) {
	g, from := &st.fitPeek, st.Camera
	if g.t <= 0 || from.Scale <= 0 {
		return from, 0
	}
	to := st.fitCanvas(b, r.W, r.H)
	if to.Scale <= 0 || abs32(to.Scale/from.Scale-1) < .02 &&
		abs32(to.X-from.X)*to.Scale < 8 && abs32(to.Y-from.Y)*to.Scale < 8 {
		g.scale = from.Scale
		return from, 0 // Already fitted: there is nothing to preview.
	}
	e := g.t * g.t * (3 - 2*g.t)
	cam := Camera{Scale: lerpFloat32(from.Scale, to.Scale, e)}
	// Blend screen offsets so every topic travels in a straight line.
	cam.X = lerpFloat32(from.X*from.Scale, to.X*to.Scale, e) / cam.Scale
	cam.Y = lerpFloat32(from.Y*from.Scale, to.Y*to.Scale, e) / cam.Scale
	g.scale = cam.Scale
	return cam, min(1, g.t*2.5)
}
