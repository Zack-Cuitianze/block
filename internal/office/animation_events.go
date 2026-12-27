package office

import "math"

// A native start condition may reference another time node, not necessarily
// the preceding row. Resolve it against this version of the document so a
// timing edit updates dependent effects without rewriting their conditions.
func (t *Timeline) resolveTimeConditions() {
	type interval struct {
		owner      int
		start, end int // offsets relative to the owning effect, -1 for an indefinite end
	}
	type dependency struct {
		id    string
		end   bool
		delay int
	}
	deps := make([]dependency, len(t.Effects))
	nodes := make(map[string][]interval)
	for i, fx := range t.Effects {
		end := fx.Span()
		if math.IsInf(fx.AnimationClock.span(fx.baseDuration()), 1) {
			end = -1
		}
		n := fx.source
		nodes[n.Attr("id")] = []interval{{i, 0, end}}
		for _, b := range n.Child("childTnLst").Children {
			child := b.Child("cBhvr").Child("cTn")
			if id := child.Attr("id"); id != "" {
				start := effectTime(child.Child("stCondLst").Child("cond"), "delay")
				finish := end
				if dur := effectTime(child, "dur"); dur != 0 {
					span := readClock(child).span(dur)
					if !math.IsInf(span, 1) {
						finish = start + clockMillis(span)
					}
				}
				nodes[id] = []interval{{i, start, finish}}
			}
		}
		// Delay outside the referenced wrapper is already included in the
		// event's time. Add only delays from that wrapper down to the effect.
		local := 0
		for ct := n; ct != nil; ct = ct.Parent() {
			if ct.Local != "cTn" || ct.Space != n.Space {
				continue
			}
			if ct != n {
				id := ct.Attr("id")
				nodes[id] = append(nodes[id], interval{i, -local, end})
			}
			cond := ct.Child("stCondLst").Child("cond")
			local += effectTime(cond, "delay")
			if id := cond.Child("tn").Attr("val"); id != "" && deps[i].id == "" {
				switch cond.Attr("evt") {
				case "end", "onEnd":
					deps[i] = dependency{id, true, local}
				case "begin", "onBegin":
					deps[i] = dependency{id, false, local}
				}
			}
		}
	}

	// A wrapper ends after its last child. Cycles, missing IDs and unknown
	// event times remain dormant instead of firing at the start of the slide.
	state := make([]uint8, len(t.Effects))
	var resolve func(int) bool
	resolve = func(i int) bool {
		fx := &t.Effects[i]
		if state[i] != 0 {
			return state[i] == 2 && !fx.WaitingForEvent
		}
		state[i] = 1
		if d := deps[i]; d.id != "" {
			anchor := -1
			for _, ref := range nodes[d.id] {
				target := &t.Effects[ref.owner]
				if target.Track != fx.Track || target.ClickGroup != fx.ClickGroup || !resolve(ref.owner) || d.end && ref.end < 0 {
					anchor = -1
					break
				}
				if d.end {
					anchor = max(anchor, target.Offset+ref.end)
				} else if start := target.Offset + ref.start; anchor < 0 || start < anchor {
					anchor = start
				}
			}
			if anchor < 0 {
				fx.WaitingForEvent = true
			} else {
				fx.Offset = anchor + d.delay
			}
		}
		state[i] = 2
		return !fx.WaitingForEvent
	}
	for i := range t.Effects {
		resolve(i)
	}
}
