package office

import (
	"strconv"
	"strings"
)

// SetAnimations rebuilds only the parallel timing wrappers. Retained effects
// move intact with their original shape targets, attributes and behaviors.
func (e *Editor) SetAnimations(page *Node, effects []Animation) {
	t := e.pkg.Animations(page)
	if len(effects) > MaxSlideEffects || page.Space != e.namespace("p") {
		e.Fail(errInvalid)
		return
	}
	if !t.Editable {
		e.patchAnimations(page, t, effects)
		return
	}
	if builds := page.Child("timing").Child("bldLst"); builds != nil {
		left := len(builds.Children)
		for _, build := range builds.Children {
			if !usesBuild(effects, build) {
				e.Delete(build)
				left--
			}
		}
		if left == 0 {
			e.Delete(builds)
		}
	}
	if len(effects) == 0 {
		e.Delete(t.main)
		return
	}
	ids := map[string]bool{}
	for _, meta := range page.Child("cSld").Child("spTree").Descendants("cNvPr") {
		ids[meta.Attr("id")] = true
	}
	sources := map[*Node]Animation{}
	for _, fx := range t.Effects {
		sources[fx.source] = fx
	}
	w := animationWriter{Editor: e, id: t.lastID}
	list := t.main
	if list == nil {
		seq := t.sequence
		if seq == nil {
			timing := e.Insert(page, page.Child("extLst"), "p:timing")
			root := w.timeNode(e.Append(e.Append(timing, "p:tnLst"), "p:par"))
			e.SetAttr(root, "nodeType", "tmRoot")
			e.SetAttr(root, "dur", "indefinite")
			e.SetAttr(root, "restart", "never")
			s := e.Append(e.Append(root, "p:childTnLst"), "p:seq")
			e.SetAttr(s, "concurrent", "1")
			e.SetAttr(s, "nextAc", "seek")
			seq = w.timeNode(s)
			e.SetAttr(seq, "nodeType", "mainSeq")
			e.SetAttr(seq, "dur", "indefinite")
			for _, condition := range []struct{ list, event string }{{"p:prevCondLst", "onPrev"}, {"p:nextCondLst", "onNext"}} {
				cond := w.condition(s, condition.list, "0")
				e.SetAttr(cond, "evt", condition.event)
				e.Append(e.Append(cond, "p:tgtEl"), "p:sldTgt")
			}
		}
		list = e.Insert(seq, seq.Child("subTnLst"), "p:childTnLst")
	}
	for _, child := range list.Children {
		e.Delete(child)
	}
	var group *Node
	var start, end int
	for _, fx := range effects {
		if (fx.Kind == "appear" || fx.Kind == "appearOut") && sources[fx.source].Kind != fx.Kind {
			fx.Duration = 1
		}
		if _, err := strconv.ParseUint(fx.Target, 10, 32); err != nil || !ids[fx.Target] || !validStart(fx.Start) || fx.Delay < 0 || fx.Delay >= 3600000 || fx.Duration < 1 || fx.Duration >= 3600000 {
			e.Fail(errInvalid)
			return
		}
		if group == nil || fx.Start == OnClick {
			delay := "0"
			if fx.Start == OnClick {
				delay = "indefinite"
			}
			group = w.parallel(list, delay)
			start, end = 0, 0
		}
		if fx.Start == AfterPrevious {
			start = end
		}
		if start+fx.Delay >= 3600000 {
			e.Fail(errLimit)
			return
		}
		batch := w.parallel(group, strconv.Itoa(start))
		start += fx.Delay
		end = start + fx.Span()
		if fx.source != nil {
			orig, ok := sources[fx.source]
			if !ok || orig.Target != fx.Target {
				e.Fail(errInvalid)
				return
			}
			delete(sources, fx.source)
			if orig.Kind == fx.Kind && orig.Direction == fx.Direction {
				e.Move(fx.source.Parent(), batch, nil)
				w.retime(orig, fx)
				continue
			}
		}
		w.newEffect(batch, fx)
	}
}

// On a native timeline only properties of existing effects may change.
// Reject reordered or copied rows rather than losing a reference or metadata.
func (e *Editor) patchAnimations(page *Node, t Timeline, effects []Animation) {
	if len(t.Effects) != len(effects) {
		e.Fail(errInvalid)
		return
	}
	w := animationWriter{Editor: e}
	retargeted := map[*Node]string{}
	for i, fx := range effects {
		old := t.Effects[i]
		if old == fx {
			continue
		}
		allowed := old
		allowed.Duration, allowed.Delay = fx.Duration, fx.Delay
		allowed.RepeatCount, allowed.RepeatDuration, allowed.AutoReverse = fx.RepeatCount, fx.RepeatDuration, fx.AutoReverse
		if old.PathEditable {
			allowed.Path = fx.Path
		}
		if old.TriggerEditable {
			allowed.Trigger = fx.Trigger
		}
		if !old.TimingEditable || allowed != fx || fx.Delay < 0 || fx.Delay >= 3600000 || fx.Duration < 1 || fx.Duration >= 3600000 {
			e.Fail(errInvalid)
			return
		}
		if fx.Trigger != old.Trigger {
			// The next-click condition can repeat the start target. Keep
			// both synchronized, but never retarget the animated shape.
			if id := retargeted[old.triggerNode]; id != "" && id != fx.Trigger {
				e.Fail(errInvalid)
				return
			}
			retargeted[old.triggerNode] = fx.Trigger
			valid := false
			for _, meta := range page.Child("cSld").Child("spTree").Descendants("cNvPr") {
				if meta.Attr("id") == fx.Trigger && fx.Trigger != "" {
					valid = true
					break
				}
			}
			if !valid {
				e.Fail(errInvalid)
				return
			}
			e.SetAttr(old.triggerNode, "spid", fx.Trigger)
			ct := old.triggerNode.Parent().Parent().Parent().Parent()
			if seq := ct.Parent(); seq != nil && seq.Local == "seq" {
				for _, name := range []string{"prevCondLst", "nextCondLst"} {
					for _, cond := range seq.Child(name).All("cond") {
						tgt := cond.Child("tgtEl").Child("spTgt")
						if cond.Attr("evt") == "onClick" && tgt.Attr("spid") == old.Trigger {
							e.SetAttr(tgt, "spid", fx.Trigger)
						}
					}
				}
			}
		}
		w.retime(old, fx)
	}
}

type animationWriter struct {
	*Editor
	id int
}

func (w *animationWriter) timeNode(parent *Node) *Node {
	w.id++
	n := w.Append(parent, "p:cTn")
	w.SetAttr(n, "id", strconv.Itoa(w.id))
	return n
}

func (w *animationWriter) condition(n *Node, name, delay string) *Node {
	cond := w.Append(w.Append(n, name), "p:cond")
	w.SetAttr(cond, "delay", delay)
	return cond
}

func (w *animationWriter) parallel(list *Node, delay string) *Node {
	n := w.timeNode(w.Append(list, "p:par"))
	w.SetAttr(n, "fill", "hold")
	w.condition(n, "p:stCondLst", delay)
	return w.Append(n, "p:childTnLst")
}

func (w *animationWriter) retime(before, fx Animation) {
	n := fx.source
	w.writeClock(fx.clockNode, before, fx)
	if before.Start != fx.Start {
		w.SetAttr(n, "nodeType", fx.Start)
	}
	if effectTime(n.Child("stCondLst").Child("cond"), "delay") != fx.Delay {
		cond := n.Child("stCondLst").Child("cond")
		if cond == nil {
			cond = w.Append(w.Ensure(n, "p:stCondLst", "endCondLst", "endSync", "iterate", "childTnLst", "subTnLst"), "p:cond")
		}
		w.SetAttr(cond, "delay", strconv.Itoa(fx.Delay))
	}
	if before.Duration != fx.Duration {
		if n.Attr("dur") != "" {
			w.SetAttr(n, "dur", strconv.Itoa(fx.Duration))
		}
		// A finite parent can clip a longer behavior. Scale child intervals
		// against their own extent, never against that clipping duration.
		base := max(1, behaviorDuration(n))
		for _, child := range n.Child("childTnLst").Children {
			b := child.Child("cBhvr")
			ct := b.Child("cTn")
			d := effectTime(ct, "dur")
			if d <= 1 && b.Parent().Local == "set" {
				continue
			}
			if d == 0 {
				d = base
			}
			ms := max(1, (int64(d)*int64(fx.Duration)+int64(base/2))/int64(base))
			w.SetAttr(ct, "dur", strconv.FormatInt(ms, 10))
		}
	}
	if before.Path != fx.Path {
		path := writablePath(fx.Path)
		if fx.Kind != "motion" || !before.PathEditable || path == "" {
			w.Fail(errInvalid)
			return
		}
		m := n.Find("animMotion")
		w.SetAttr(m, "path", path)
		w.RemoveAttr(m, "ptsTypes")
	}
}

func (w *animationWriter) writeClock(n *Node, before, fx Animation) {
	set := func(key string, old, value int) {
		if old == value {
			return
		}
		switch {
		case value == 0:
			w.RemoveAttr(n, key)
		case value == -1:
			w.SetAttr(n, key, "indefinite")
		case value < 0 || value > 1<<32-1:
			w.Fail(errInvalid)
		default:
			w.SetAttr(n, key, strconv.Itoa(value))
		}
	}
	set("repeatCount", before.RepeatCount, fx.RepeatCount)
	set("repeatDur", before.RepeatDuration, fx.RepeatDuration)
	if before.AutoReverse != fx.AutoReverse {
		if fx.AutoReverse {
			w.SetAttr(n, "autoRev", "1")
		} else {
			w.RemoveAttr(n, "autoRev")
		}
	}
}

func (w *animationWriter) newEffect(batch *Node, fx Animation) {
	kind := strings.TrimSuffix(fx.Kind, "Out")
	preset := map[string]string{"appear": "1", "fade": "10", "fly": "2", "wipe": "22", "zoom": "23", "spin": "8", "grow": "6", "shrink": "6", "motion": "0"}[kind]
	if preset == "" {
		w.Fail(errInvalid)
		return
	}
	class, transition, sub := "entr", "in", "0"
	if kind != fx.Kind {
		class, transition = "exit", "out"
	}
	switch kind {
	case "spin", "grow", "shrink":
		class = "emph"
	case "motion":
		class = "path"
	case "fly", "wipe":
		if fx.Direction == "" {
			fx.Direction = "l"
			if class == "exit" {
				fx.Direction = "r"
			}
		}
		sub = map[string]string{"u": "1", "r": "2", "d": "4", "l": "8"}[fx.Direction]
		if sub == "" {
			w.Fail(errInvalid)
			return
		}
	}
	n := w.timeNode(w.Append(batch, "p:par"))
	w.writeClock(n, Animation{}, fx)
	w.SetAttr(n, "presetID", preset)
	w.SetAttr(n, "presetClass", class)
	w.SetAttr(n, "presetSubtype", sub)
	if group := fx.source.Attr("grpId"); group != "" {
		w.SetAttr(n, "grpId", group)
	}
	w.SetAttr(n, "fill", "hold")
	w.SetAttr(n, "nodeType", fx.Start)
	w.condition(n, "p:stCondLst", strconv.Itoa(fx.Delay))
	list := w.Append(n, "p:childTnLst")
	behavior := func(tag string, duration int, attrs ...string) *Node {
		b := w.Append(list, "p:"+tag)
		common := w.Append(b, "p:cBhvr")
		ct := w.timeNode(common)
		w.SetAttr(ct, "dur", strconv.Itoa(duration))
		w.SetAttr(ct, "fill", "hold")
		target := w.Append(w.Append(common, "p:tgtEl"), "p:spTgt")
		w.SetAttr(target, "spid", fx.Target)
		if len(attrs) > 0 {
			names := w.Append(common, "p:attrNameLst")
			for _, name := range attrs {
				w.SetText(w.Append(names, "p:attrName"), name)
			}
		}
		return b
	}
	if class == "entr" || kind == "appear" {
		visibility := "visible"
		if class == "exit" {
			visibility = "hidden"
		}
		b := behavior("set", 1, "style.visibility")
		w.SetAttr(w.Append(w.Append(b, "p:to"), "p:strVal"), "val", visibility)
	}
	switch kind {
	case "wipe", "fade":
		b := behavior("animEffect", fx.Duration)
		w.SetAttr(b, "transition", transition)
		filter := "fade"
		if kind == "wipe" {
			filter = map[string]string{"l": "wipe(right)", "r": "wipe(left)", "u": "wipe(down)", "d": "wipe(up)"}[fx.Direction]
		}
		w.SetAttr(b, "filter", filter)
	case "fly":
		axis, size := "ppt_x", "#ppt_w"
		if fx.Direction == "u" || fx.Direction == "d" {
			axis, size = "ppt_y", "#ppt_h"
		}
		b := behavior("anim", fx.Duration, axis)
		w.SetAttr(b, "calcmode", "lin")
		w.SetAttr(b, "valueType", "num")
		vals := w.Append(b, "p:tavLst")
		a, z := "0-"+size+"/2", "#"+axis
		if fx.Direction == "r" || fx.Direction == "d" {
			a = "1+" + size + "/2"
		}
		if class == "exit" {
			a, z = z, a
		}
		for i, value := range []string{a, z} {
			step := w.Append(vals, "p:tav")
			w.SetAttr(step, "tm", strconv.Itoa(i*100000))
			w.SetAttr(w.Append(w.Append(step, "p:val"), "p:strVal"), "val", value)
		}
	case "spin":
		w.SetAttr(behavior("animRot", fx.Duration, "r"), "by", "21600000")
	case "zoom":
		b := behavior("animScale", fx.Duration, "ppt_w", "ppt_h")
		a, z := "0", "100000"
		if class == "exit" {
			a, z = z, a
		}
		for _, step := range []struct{ name, value string }{{"p:from", a}, {"p:to", z}} {
			size := w.Append(b, step.name)
			w.SetAttr(size, "x", step.value)
			w.SetAttr(size, "y", step.value)
		}
	case "grow", "shrink":
		by := w.Append(behavior("animScale", fx.Duration, "ppt_w", "ppt_h"), "p:by")
		scale := "125000"
		if kind == "shrink" {
			scale = "75000"
		}
		w.SetAttr(by, "x", scale)
		w.SetAttr(by, "y", scale)
	case "motion":
		path := writablePath(fx.Path)
		if path == "" {
			w.Fail(errInvalid)
			return
		}
		b := behavior("animMotion", fx.Duration, "ppt_x", "ppt_y")
		w.SetAttr(b, "origin", "layout")
		w.SetAttr(b, "path", path)
		w.SetAttr(b, "pathEditMode", "relative")
	}
}
