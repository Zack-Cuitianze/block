package office

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

// Animation keeps the original behavior tree. A reorder or timing change
// must not rebuild the author's motion path, text range or filter parameters.
type Animation struct {
	AnimationClock
	nested                                        AnimationClock
	clockNode, triggerNode                        *Node
	ParagraphStart, ParagraphEnd                  int // one-based inclusive, zero means the entire object
	TimingEditable, PathEditable, TriggerEditable bool
	Track                                         int // independent interactive sequence, zero for the main sequence

	Target, Kind, Start string
	Trigger             string // shape whose click starts this group, distinct from Target
	Restart             string // containing interactive sequence restart policy
	ClickGroup          int
	Duration, Delay     int // milliseconds
	Path, Direction     string
	Amount              float32
	Exit, Entrance      bool
	// The start offset within the current click group, including wrapper delays.
	Offset          int
	WaitingForEvent bool
	source          *Node
}

type Timeline struct {
	Effects        []Animation
	Editable       bool
	main, sequence *Node
	lastID         int
}

const (
	OnClick         = "clickEffect"
	WithPrevious    = "withEffect"
	AfterPrevious   = "afterEffect"
	MaxSlideEffects = 256
)

func effectTime(n *Node, key string) int {
	v, err := strconv.ParseUint(n.Attr(key), 10, 32)
	if err != nil {
		return 0
	}
	return min(int(v), 3600000)
}

func animationAmount(n *Node, key string, divisor float32) float32 {
	s := n.Attr(key)
	if strings.HasSuffix(s, "%") {
		s, divisor = strings.TrimSuffix(s, "%"), 100
	}
	v, err := strconv.ParseFloat(s, 32)
	if err != nil || !(v >= -1e8 && v <= 1e8) {
		return 0
	}
	return float32(v) / divisor
}

// A simple sequence contains parallel click groups, nested parallel timing
// offsets, and complete effect subtrees. Interactive triggers, references to
// time node IDs, media and unknown wrapper metadata are never flattened.
func (p *Package) Animations(page *Node) Timeline {
	t := page.Child("timing")
	result := Timeline{Editable: true}
	if nested := page.Descendants("timing"); len(nested) != len(page.All("timing")) || len(nested) > 1 {
		result.Editable = false
		if t == nil && len(nested) > 0 {
			t = nested[0]
		}
	}
	if t == nil {
		return result
	}
	if t.Space != page.Space || len(t.All("tnLst")) != 1 || len(t.All("bldLst")) > 1 {
		result.Editable = false
	}
	trust := result.Editable
	root := t.Child("tnLst").Child("par").Child("cTn")
	seq := root.Child("childTnLst").Child("seq").Child("cTn")
	result.sequence = seq
	result.main = seq.Child("childTnLst")
	if root.Attr("nodeType") != "tmRoot" || seq.Attr("nodeType") != "mainSeq" ||
		len(root.Child("childTnLst").Children) != 1 || len(t.Child("tnLst").Children) != 1 ||
		len(seq.All("childTnLst")) > 1 || t.Find("tn") != nil || t.Find("subTnLst") != nil || t.Find("extLst") != nil {
		result.Editable = false
	}
	ids := make(map[uint64]bool)
	for _, n := range t.Descendants("cTn") {
		id, err := strconv.ParseUint(n.Attr("id"), 10, 32)
		if err != nil || id > 1<<31 || ids[id] {
			trust = false
			result.Editable = false
		}
		ids[id] = true
		result.lastID = max(result.lastID, int(id))
	}
	if result.main != nil {
		list := result.main
		raw := p.parts[t.Part].raw[list.start:list.end]
		if !plainTiming(list) || bytes.Contains(raw, []byte("<!--")) || bytes.Contains(raw, []byte("<?")) {
			result.Editable = false
		}
		for _, block := range list.Children {
			first := len(result.Effects)
			if !result.collect(block, 0, true) || len(result.Effects) <= first {
				result.Editable = false
				break
			}
			click := block.Child("cTn").Child("stCondLst").Child("cond").Attr("delay") == "indefinite"
			if click != (result.Effects[first].Start == OnClick) || slices.ContainsFunc(result.Effects[first+1:], func(fx Animation) bool { return fx.Start == OnClick }) {
				result.Editable = false
			}
		}
	}
	if list := t.Child("bldLst"); list != nil {
		for _, build := range list.Children {
			kind := build.Attr("build")
			if build.Local != "bldP" || build.Space != t.Space || len(build.Children) > 0 ||
				(kind != "" && kind != "whole" && kind != "allAtOnce") || !usesBuild(result.Effects, build) {
				result.Editable = false
				break
			}
		}
	}
	if !result.Editable {
		// A complex timeline has to keep its timing tree intact. The direct
		// behaviors are still editable without moving any node or ID.
		result.Effects = nil
		result.collectNative(t.Child("tnLst"), trust)
	}
	groups := make(map[int]int)
	for i := range result.Effects {
		fx := &result.Effects[i]
		if fx.Start == OnClick {
			groups[fx.Track]++
		}
		fx.ClickGroup = groups[fx.Track]
	}
	if trust && t.Find("tn") != nil {
		result.resolveTimeConditions()
	}
	return result
}

func (t *Timeline) collectNative(root *Node, trust bool) {
	if root == nil {
		return
	}
	tracks := 0
	var walk func(*Node, int, *Node, int)
	walk = func(n *Node, offset int, trigger *Node, track int) {
		if n.Space != root.Space || n.Local == "extLst" || len(t.Effects) >= MaxSlideEffects {
			return
		}
		if n.Local == "cTn" {
			conds := n.Child("stCondLst").All("cond")
			for _, cond := range conds {
				if target := cond.Child("tgtEl").Child("spTgt"); cond.Attr("evt") == "onClick" && target.Attr("spid") != "" {
					tracks++
					track, trigger = tracks, target
					break
				}
			}
			offset += effectTime(n.Child("stCondLst").Child("cond"), "delay")
			if n.Attr("presetClass") != "" {
				fx := readAnimation(n)
				if fx.Target != "" {
					fx.triggerNode, fx.Trigger, fx.Track, fx.Offset = trigger, trigger.Attr("spid"), track, offset
					if trigger != nil {
						fx.Restart = trigger.Parent().Parent().Parent().Parent().Attr("restart")
					}
					if track != 0 && (len(t.Effects) == 0 || t.Effects[len(t.Effects)-1].Track != track) {
						fx.Start = OnClick
					}
					// Keep the editable delay local. The wrapper may be shared
					// with other effects or use an event-based dependency.
					fx.TimingEditable = trust && patchableEffect(n)
					fx.TriggerEditable = fx.TimingEditable && trigger != nil && trigger.Space == n.Space &&
						len(trigger.Parent().Parent().Parent().All("cond")) == 1
					t.Effects = append(t.Effects, fx)
					return
				}
			}
		}
		for _, child := range n.Children {
			walk(child, offset, trigger, track)
		}
	}
	walk(root, 0, nil, 0)
}

// Only direct, finite behaviors can be scaled together. Leave nested media,
// conditional subtrees and external control nodes entirely alone.
func patchableEffect(n *Node) bool {
	list := n.Child("childTnLst")
	if list == nil || list.Space != n.Space || len(list.Children) == 0 || len(n.All("childTnLst")) != 1 || len(n.All("stCondLst")) > 1 {
		return false
	}
	if start := n.Child("stCondLst"); start != nil {
		if start.Space != n.Space || len(start.Children) != 1 || start.Child("cond") == nil || start.Child("cond").Space != n.Space || !finiteTiming(start.Child("cond"), "delay") {
			return false
		}
	}
	if !finiteTiming(n, "dur") {
		return false
	}
	for _, b := range list.Children {
		switch b.Local {
		case "set", "anim", "animMotion", "animEffect", "animRot", "animScale", "animClr":
		default:
			return false
		}
		ct := b.Child("cBhvr").Child("cTn")
		if ct == nil || ct.Space != n.Space || ct.Parent().Space != n.Space || b.Space != n.Space || !finiteTiming(ct, "dur") {
			return false
		}
	}
	return true
}

func finiteTiming(n *Node, name string) bool {
	if n.Attr(name) == "" {
		return true
	}
	ms, err := strconv.ParseUint(n.Attr(name), 10, 32)
	return err == nil && ms < 3600000
}

// Group IDs refer to a build on one shape; another shape may reuse an ID.
func usesBuild(effects []Animation, build *Node) bool {
	id, group := build.Attr("spid"), build.Attr("grpId")
	return group != "" && slices.ContainsFunc(effects, func(fx Animation) bool {
		return fx.Target == id && fx.source.Attr("grpId") == group
	})
}

func plainTiming(n *Node, names ...string) bool {
	if n == nil || strings.TrimSpace(n.Text) != "" {
		return false
	}
	for _, a := range n.attrs {
		if a.Name.Space == "xmlns" && a.Name.Local == "p" && a.Value == n.Space {
			continue
		}
		if a.Name.Space != "" || !slices.Contains(names, a.Name.Local) {
			return false
		}
	}
	return true
}

func (t *Timeline) collect(par *Node, offset int, outer bool) bool {
	if par.Local != "par" || par.Space != t.main.Space || len(par.Children) != 1 || !plainTiming(par) {
		return false
	}
	n := par.Child("cTn")
	if n == nil || n.Space != par.Space {
		return false
	}
	cond := n.Child("stCondLst")
	delay := cond.Child("cond")
	if cond != nil && (len(cond.Children) != 1 || !plainTiming(cond) || !plainTiming(delay, "delay") || len(delay.Children) != 0 || cond.Space != par.Space || delay.Space != par.Space) {
		return false
	}
	if s := delay.Attr("delay"); s != "" && !(outer && s == "indefinite") {
		if _, err := strconv.ParseUint(s, 10, 32); err != nil || effectTime(delay, "delay") >= 3600000 {
			return false
		}
	}
	if n.Attr("presetClass") != "" {
		if len(t.Effects) >= MaxSlideEffects || delay.Attr("delay") == "indefinite" || !simpleEffect(n) {
			return false
		}
		fx := readAnimation(n)
		if fx.Target == "" || !validStart(n.Attr("nodeType")) || fx.Duration >= 3600000 {
			return false
		}
		for _, shape := range n.Descendants("spTgt") {
			if shape.Attr("spid") != fx.Target || len(shape.Children) != 0 {
				return false
			}
		}
		fx.TimingEditable = true
		fx.Offset = offset + fx.Delay
		// Some producers put the delay in an enclosing parallel group.
		// Expose the effective delay so moving another row won't lose it.
		fx.Delay = effectDelay(t.Effects, fx)
		if fx.Delay < 0 || fx.Offset >= 3600000 {
			return false
		}
		t.Effects = append(t.Effects, fx)
		return true
	}
	list := n.Child("childTnLst")
	// Rebuilt click wrappers hold their result. Other fill policies, including
	// remove and freeze, must keep the original time nodes and their IDs.
	if n.Attr("fill") != "hold" {
		return false
	}
	if !plainTiming(n, "id", "fill", "nodeType") || !plainTiming(list) || len(list.Children) == 0 || len(n.Children) != 1+len(n.All("stCondLst")) || len(n.All("stCondLst")) > 1 {
		return false
	}
	if kind := n.Attr("nodeType"); kind != "" && kind != "clickPar" && kind != "withGroup" && kind != "afterGroup" {
		return false
	}
	for _, child := range list.Children {
		if !t.collect(child, offset+effectTime(delay, "delay"), false) {
			return false
		}
	}
	return true
}

func effectDelay(previous []Animation, fx Animation) int {
	delay := fx.Offset
	if i := len(previous); i > 0 && fx.Start != OnClick {
		prev := previous[i-1]
		delay -= prev.Offset
		if fx.Start == AfterPrevious {
			delay -= prev.Span()
		}
	}
	return delay
}

func simpleEffect(n *Node) bool {
	if dur := n.Attr("dur"); dur != "" {
		if _, err := strconv.ParseUint(dur, 10, 32); err != nil || effectTime(n, "dur") == 0 {
			return false
		}
	}
	list := n.Child("childTnLst")
	if list == nil || len(n.Children) != 1+len(n.All("stCondLst")) || len(n.All("stCondLst")) > 1 {
		return false
	}
	for _, child := range list.Children {
		switch child.Local {
		case "anim", "animMotion", "animEffect", "animRot", "animScale", "animClr", "set":
		default:
			return false
		}
		b := child.Child("cBhvr")
		ct := b.Child("cTn")
		if ct == nil || ct.Space != n.Space || b.Space != n.Space || child.Space != n.Space || b.Child("tgtEl").Child("spTgt") == nil || ct.Attr("presetClass") != "" ||
			ct.Child("endCondLst") != nil || ct.Child("childTnLst") != nil || ct.Child("iterate") != nil {
			return false
		}
		if dur := ct.Attr("dur"); dur != "" {
			if _, err := strconv.ParseUint(dur, 10, 32); err != nil {
				return false
			}
		}
		if start := ct.Child("stCondLst"); start != nil {
			d := start.Child("cond")
			if len(start.Children) != 1 || !plainTiming(d, "delay") || len(d.Children) != 0 || d.Attr("delay") != "0" {
				return false
			}
		}
	}
	return true
}

func validStart(s string) bool { return s == OnClick || s == WithPrevious || s == AfterPrevious }

func behaviorDuration(n *Node) int {
	var duration int
	for _, b := range n.Child("childTnLst").Children {
		duration = max(duration, effectTime(b.Child("cBhvr").Child("cTn"), "dur"))
	}
	return duration
}

func readAnimation(n *Node) Animation {
	target := n.Child("childTnLst").Find("cBhvr").Child("tgtEl").Child("spTgt")
	if target == nil {
		return Animation{}
	}
	fx := Animation{source: n, Target: target.Attr("spid"), Start: n.Attr("nodeType"), Delay: effectTime(n.Child("stCondLst").Child("cond"), "delay")}
	if !validStart(fx.Start) {
		fx.Start = OnClick
	}
	fx.Entrance, fx.Exit = n.Attr("presetClass") == "entr", n.Attr("presetClass") == "exit"
	fx.Duration = effectTime(n, "dur")
	if fx.Duration == 0 {
		fx.Duration = behaviorDuration(n)
	}
	if fx.Duration <= 0 {
		fx.Duration = 500
	}
	fx.Offset = fx.Delay
	fx.readClocks(n)
	if tx := target.Child("txEl").Child("pRg"); tx != nil {
		start, err1 := strconv.ParseUint(tx.Attr("st"), 10, 31)
		end, err2 := strconv.ParseUint(tx.Attr("end"), 10, 31)
		if err1 == nil && err2 == nil && start <= end {
			fx.ParagraphStart, fx.ParagraphEnd = int(start)+1, int(end)+1
		}
	}
	switch {
	case n.Find("animMotion") != nil:
		fx.Kind = "motion"
		fx.Path = n.Find("animMotion").Attr("path")
		m := n.Find("animMotion")
		fx.PathEditable = m.Space == n.Space && m.Parent() == n.Child("childTnLst") && len(n.Descendants("animMotion")) == 1
	case n.Find("animRot") != nil:
		fx.Kind = "spin"
		rot := n.Find("animRot")
		fx.Amount = animationAmount(rot, "by", 60000)
		if rot.Attr("by") == "" {
			fx.Amount = animationAmount(rot, "to", 60000) - animationAmount(rot, "from", 60000)
		}
	case n.Find("animScale") != nil && !fx.Exit && !fx.Entrance:
		fx.Kind = "grow"
		scale := n.Find("animScale")
		fx.Amount = animationAmount(scale.Child("by"), "x", 100000)
		if scale.Child("by") == nil {
			fx.Amount = animationAmount(scale.Child("to"), "x", 100000)
		}
		if fx.Amount < 1 {
			fx.Kind = "shrink"
		}
	case fx.Entrance || fx.Exit:
		filter := n.Find("animEffect").Attr("filter")
		switch {
		case filter == "fade":
			fx.Kind = "fade"
		case strings.HasPrefix(filter, "wipe("):
			fx.Kind = "wipe"
			fx.Direction = map[string]string{"wipe(right)": "l", "wipe(left)": "r", "wipe(up)": "d", "wipe(down)": "u"}[filter]
		case strings.HasPrefix(filter, "zoom(") || n.Attr("presetID") == "23" || n.Find("animScale") != nil:
			fx.Kind = "zoom"
		case n.Attr("presetID") == "2":
			fx.Kind = "fly"
			fx.Direction = map[string]string{"1": "u", "2": "r", "4": "d", "8": "l"}[n.Attr("presetSubtype")]
			for _, key := range n.Descendants("tav") {
				value := key.Child("val").Child("strVal").Attr("val")
				if strings.Contains(value, "#ppt_w") {
					fx.Direction = "l"
					if strings.Contains(value, "1+") {
						fx.Direction = "r"
					}
				} else if strings.Contains(value, "#ppt_h") {
					fx.Direction = "u"
					if strings.Contains(value, "1+") {
						fx.Direction = "d"
					}
				}
			}
		case n.Find("set") != nil && n.Find("animEffect") == nil && n.Find("anim") == nil:
			fx.Kind = "appear"
		default:
			fx.Kind = "other"
		}
		if fx.Exit {
			fx.Kind += "Out"
		}
	default:
		fx.Kind = "other"
	}
	return fx
}

func (p *Package) FadeSequence(page *Node) ([]string, bool) {
	t := p.Animations(page)
	var ids []string
	for _, fx := range t.Effects {
		if fx.Kind == "fade" {
			ids = append(ids, fx.Target)
		}
	}
	return ids, t.Editable
}

func (e *Editor) ToggleFade(page *Node, id string) {
	t := e.pkg.Animations(page)
	for i, fx := range t.Effects {
		if fx.Target == id && fx.Kind == "fade" {
			e.SetAnimations(page, slices.Delete(t.Effects, i, i+1))
			return
		}
	}
	e.SetAnimations(page, append(t.Effects, Animation{Target: id, Kind: "fade", Start: OnClick, Duration: 500}))
}
