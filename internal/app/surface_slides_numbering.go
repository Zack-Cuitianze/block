package app

import (
	"strconv"
	"strings"

	"block/internal/office"
)

// PowerPoint repeats the scheme and often startAt on every paragraph.
// Keep an independent sequence per indentation level and per text body.
type slideListLevel struct {
	kind        string
	start, next int
}

func (l *slideListLevel) marker(n *office.Node) string {
	kind := n.Attr("type")
	start, _ := strconv.Atoi(n.Attr("startAt"))
	if start < 1 || start > 32767 {
		start = 0
	}
	if l.next == 0 || kind != l.kind || start != 0 && start != l.start {
		l.kind, l.start, l.next = kind, max(start, 1), max(start, 1)
	}
	number := l.next
	l.next++
	return slideListNumber(kind, number) + " "
}

func slideListNumber(kind string, n int) string {
	s := strconv.Itoa(n)
	// MS-PPT TextAutoNumberSchemeEnum uses synchronized letters: after
	// z comes aa, bb, ... . Use Unicode for the legacy symbol fonts.
	alphabet := func(letters string) string {
		chars := []rune(letters)
		if n < 1 || n > 32767 {
			return s
		}
		return strings.Repeat(string(chars[(n-1)%len(chars)]), 1+(n-1)/len(chars))
	}
	digits := func(zero rune) string { return strings.Map(func(r rune) rune { return zero + r - '0' }, s) }
	switch {
	case strings.HasPrefix(kind, "alpha"):
		s = alphabet("abcdefghijklmnopqrstuvwxyz")
	case kind == "arabic1Minus":
		s = alphabet("أبتثجحخدذرزسشصضطظعغفقكلمنهوي")
	case kind == "arabic2Minus":
		s = alphabet("أبجدهوزحطيكلمنسعفصقرشتثخذضظغ")
	case kind == "hebrew2Minus":
		s = alphabet("אבגדהוזחטיכלמנסעפצקרשת")
	case strings.HasPrefix(kind, "thaiAlpha"):
		s = alphabet("กขคงจฉชซฌญฎฏฐฑฒณดตถทธนบปผฝพฟภมยรลวศษสหฬอฮ")
	case kind == "hindiAlphaPeriod":
		s = alphabet("अआइईउऊऋएऐओऔ")
	case kind == "hindiAlpha1Period":
		s = alphabet("कखगघङचछजझञटठडढणतथदधनपफबभमयरलवशषसह")
	case strings.HasPrefix(kind, "thaiNum"):
		s = digits('๐')
	case strings.HasPrefix(kind, "hindiNum"):
		s = digits('०')
	case strings.HasPrefix(kind, "ea1") && n > 0 && n < 100000:
		s = slideEastAsianNumber(kind, s)
	case strings.HasPrefix(kind, "roman") && n >= 1 && n < 4000:
		var b strings.Builder
		for _, r := range []struct {
			value  int
			symbol string
		}{
			{1000, "m"}, {900, "cm"}, {500, "d"}, {400, "cd"}, {100, "c"}, {90, "xc"}, {50, "l"}, {40, "xl"}, {10, "x"}, {9, "ix"}, {5, "v"}, {4, "iv"}, {1, "i"},
		} {
			for n >= r.value {
				b.WriteString(r.symbol)
				n -= r.value
			}
		}
		s = b.String()
	case strings.HasPrefix(kind, "arabicDb"):
		s = digits('０')
	case strings.HasPrefix(kind, "circleNum") && n >= 1 && n <= 20:
		if kind == "circleNumWdBlackPlain" {
			if n <= 10 {
				return string(rune('❶' + n - 1))
			}
			return string(rune('⓫' + n - 11))
		}
		return string(rune('①' + n - 1))
	}
	if strings.Contains(kind, "Uc") {
		s = strings.ToUpper(s)
	}
	switch {
	case strings.HasSuffix(kind, "ParenBoth"):
		return "(" + s + ")"
	case strings.HasSuffix(kind, "ParenR"):
		return s + ")"
	case strings.HasSuffix(kind, "Plain"):
		return s
	case strings.HasSuffix(kind, "Minus"):
		return s + "-"
	case kind == "arabicDbPeriod" || kind == "ea1JpnChsDbPeriod":
		return s + "．"
	default:
		return s + "."
	}
}

func slideEastAsianNumber(kind, digits string) string {
	chars := [...]rune{'零', '一', '二', '三', '四', '五', '六', '七', '八', '九'}
	units := [...]string{"", "十", "百", "千", "万"}
	if strings.HasPrefix(kind, "ea1Cht") || kind == "ea1JpnKorPeriod" || kind == "ea1JpnKorPlain" {
		units[4] = "萬"
	}
	japanese := strings.HasPrefix(kind, "ea1Jpn")
	var b strings.Builder
	zero := false
	for i, digit := range digits {
		pos := len(digits) - i - 1
		if digit == '0' {
			zero = true
			continue
		}
		if zero && !japanese {
			b.WriteRune(chars[0])
		}
		zero = false
		if digit != '1' || !(i == 0 && pos == 1 || japanese && pos > 0 && pos < 4) {
			b.WriteRune(chars[digit-'0'])
		}
		b.WriteString(units[pos])
	}
	return b.String()
}
