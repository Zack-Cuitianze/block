package office

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// FadeSequence recognizes only the exact sequence produced here. Even minor
// additions by a different authoring tool may carry timings or triggers that
// cannot safely be reconstructed from a list of shape IDs.
func (p *Package) FadeSequence(page *Node) ([]string, bool) {
	t := page.Child("timing")
	if t == nil {
		return nil, true
	}
	var ids []string
	for _, target := range t.Descendants("spTgt") {
		id := target.Attr("spid")
		if _, err := strconv.ParseUint(id, 10, 32); err != nil || len(ids) >= 256 {
			return nil, false
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, false
	}
	raw := p.parts[t.Part].raw[t.start:t.end]
	return ids, string(raw) == fadeTiming(page.Space, ids)
}

func (e *Editor) ToggleFade(page *Node, id string) {
	ids, ok := e.pkg.FadeSequence(page)
	if _, err := strconv.ParseUint(id, 10, 32); err != nil || !ok || page.Space != e.namespace("p") {
		e.Fail(errInvalid)
		return
	}
	if i := slices.Index(ids, id); i >= 0 {
		ids = slices.Delete(ids, i, i+1)
	} else {
		if len(ids) >= 256 {
			e.Fail(errLimit)
			return
		}
		ids = append(ids, id)
	}
	e.Delete(page.Child("timing"))
	if len(ids) > 0 {
		e.InsertXML(page, page.Child("extLst"), fadeTiming(page.Space, ids))
	}
}

// One click group per object. PowerPoint uses the main sequence's previous /
// next conditions for keyboard navigation. The in-app preview plays in order.
func fadeTiming(space string, ids []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<p:timing xmlns:p="%s"><p:tnLst><p:par><p:cTn id="1" dur="indefinite" restart="never" nodeType="tmRoot"><p:childTnLst><p:seq concurrent="1" nextAc="seek"><p:cTn id="2" dur="indefinite" nodeType="mainSeq"><p:childTnLst>`, space)
	for i, id := range ids {
		start := 3 + i*4
		fmt.Fprintf(&b, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="indefinite"/></p:stCondLst><p:childTnLst>`, start)
		fmt.Fprintf(&b, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`, start+1)
		fmt.Fprintf(&b, `<p:par><p:cTn id="%d" presetID="10" presetClass="entr" presetSubtype="0" fill="hold" nodeType="clickEffect"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`, start+2)
		fmt.Fprintf(&b, `<p:animEffect transition="in" filter="fade"><p:cBhvr><p:cTn id="%d" dur="500"/><p:tgtEl><p:spTgt spid="%s"/></p:tgtEl></p:cBhvr></p:animEffect>`, start+3, id)
		b.WriteString(strings.Repeat(`</p:childTnLst></p:cTn></p:par>`, 3))
	}
	b.WriteString(`</p:childTnLst></p:cTn><p:prevCondLst><p:cond evt="onPrev" delay="0"><p:tgtEl><p:sldTgt/></p:tgtEl></p:cond></p:prevCondLst><p:nextCondLst><p:cond evt="onNext" delay="0"><p:tgtEl><p:sldTgt/></p:tgtEl></p:cond></p:nextCondLst></p:seq></p:childTnLst></p:cTn></p:par></p:tnLst></p:timing>`)
	return b.String()
}
