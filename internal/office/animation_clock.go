package office

import (
	"math"
	"strconv"
)

// RepeatCount is in thousandths of an iteration. PowerPoint can put the
// clock on the effect container or on an individual behavior. Keep these
// separate so a behavior repeats inside the containing effect's local time.
type AnimationClock struct {
	RepeatCount, RepeatDuration   int // -1 denotes indefinite
	AutoReverse                   bool
	Speed, Accelerate, Decelerate float32
}

func readClock(n *Node) AnimationClock {
	count := func(name string) int {
		v := n.Attr(name)
		if v == "indefinite" {
			return -1
		}
		u, _ := strconv.ParseUint(v, 10, 32)
		return int(u)
	}
	return AnimationClock{
		RepeatCount: count("repeatCount"), RepeatDuration: count("repeatDur"),
		AutoReverse: n.Attr("autoRev") == "1" || n.Attr("autoRev") == "true",
		Speed:       animationAmount(n, "spd", 100000),
		Accelerate:  animationAmount(n, "accel", 100000), Decelerate: animationAmount(n, "decel", 100000),
	}
}

func (k AnimationClock) cycle(ms int) float64 {
	period := float64(max(1, ms))
	if k.AutoReverse {
		period *= 2
	}
	if k.Speed > 0 {
		period /= float64(k.Speed)
	}
	return max(.001, period)
}

func (k AnimationClock) span(ms int) float64 {
	length := k.cycle(ms)
	if k.RepeatCount == -1 || k.RepeatCount == 0 && k.RepeatDuration != 0 {
		length = math.Inf(1)
	} else if k.RepeatCount > 0 {
		length *= float64(k.RepeatCount) / 1000
	}
	if k.RepeatDuration > 0 {
		length = min(length, float64(k.RepeatDuration))
	}
	return length
}

func (k AnimationClock) progress(ms int, elapsed float64) (float64, bool) {
	span := k.span(ms)
	done := elapsed >= span
	period := k.cycle(ms)
	if done {
		// Seeking past an indefinite animation resolves at one full cycle.
		elapsed = span
		if math.IsInf(span, 1) {
			elapsed = period
		}
	}
	t := math.Mod(max(0, elapsed), period) / period
	if done && t < 1e-8 {
		t = 1
	}
	if k.AutoReverse {
		t = 1 - math.Abs(1-2*t)
	}
	// Integrate the linear acceleration and deceleration ramps. Normalize
	// by the area under the speed curve to keep both endpoints exact.
	a, b := float64(k.Accelerate), float64(k.Decelerate)
	if a >= 0 && b >= 0 && a+b <= 1.000001 && a+b > 0 {
		v := 1 / (1 - (a+b)/2)
		switch {
		case t < a:
			t = v * t * t / (2 * a)
		case t > 1-b:
			t = 1 - v*(1-t)*(1-t)/(2*b)
		default:
			t = v * (t - a/2)
		}
	}
	return max(0, min(1, t)), done
}

func (f Animation) baseDuration() int {
	if f.nested == (AnimationClock{}) || f.source.Attr("dur") != "" {
		return f.Duration
	}
	return clockMillis(f.nested.span(f.Duration))
}

func clockMillis(ms float64) int {
	return max(1, int(math.Round(min(ms, math.MaxInt32))))
}

// Span returns elapsed time to the end of the effect, including reversals.
// A click-driven infinite loop should not disable timed slide transitions.
func (f Animation) Span() int {
	ms := f.baseDuration()
	span := f.AnimationClock.span(ms)
	if math.IsInf(span, 1) {
		span = f.AnimationClock.cycle(ms)
	}
	return clockMillis(span)
}

func (f Animation) Progress(elapsed float64) (float32, bool) {
	base := f.baseDuration()
	t, done := f.AnimationClock.progress(base, elapsed)
	if f.nested != (AnimationClock{}) {
		t, _ = f.nested.progress(f.Duration, t*float64(base))
	}
	return float32(t), done
}

func (f *Animation) readClocks(n *Node) {
	f.clockNode = n
	f.AnimationClock = readClock(n)
	var primary *Node
	for _, b := range n.Child("childTnLst").Children {
		ct := b.Child("cBhvr").Child("cTn")
		if ct != nil && (primary == nil || effectTime(ct, "dur") > effectTime(primary, "dur")) {
			primary = ct
		}
	}
	if primary == nil {
		return
	}
	child := readClock(primary)
	if child != (AnimationClock{}) {
		if f.AnimationClock == (AnimationClock{}) && n.Attr("dur") == "" {
			f.AnimationClock, f.clockNode = child, primary
		} else {
			f.nested = child
		}
	}
}
