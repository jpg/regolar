// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"regexp/syntax"
	"unicode/utf8"
)

// A neededWord is a word that every match contains. It lets a search skip text in
// which no match can start, and it says nothing else about matches.
//
// Say no match has begun at i, and the word comes next at p. A match that starts
// at i or later reaches the word at p or later. So if it starts before p, then
// at p it is still in the part of the pattern before the word, and has read all
// from its start to p there. No match starts before the last byte that this part
// cannot read.
type neededWord struct {
	word  string
	rare  int                     // the place of its rarest byte
	reads [utf8.RuneSelf + 1]bool // what the part before the word reads, the last for all that is not ASCII
}

// neededWords tried for a pattern, each of which takes a pass over the program.
const maxNeededWords = 16

// findNeeded returns the best word that every match of p contains, or nil.
func findNeeded(p *syntax.Prog, set *threadSet) *neededWord {
	best, bestPC := "", -1
	// An instruction that only another one of a word leads to begins no word.
	into, follows := make([]int, len(p.Inst)), make([]bool, len(p.Inst))
	for pc := range p.Inst {
		switch inst := &p.Inst[pc]; inst.Op {
		case syntax.InstFail, syntax.InstMatch, syntax.InstCapture, syntax.InstNop:
		case syntax.InstAlt, syntax.InstAltMatch:
			into[skipNops(p, inst.Out)]++
			into[skipNops(p, inst.Arg)]++
		default:
			out := skipNops(p, inst.Out)
			into[out]++
			follows[out] = inst.Op == syntax.InstRune1
		}
	}
	tries := 0
	for pc := range p.Inst {
		if p.Inst[pc].Op != syntax.InstRune1 || follows[pc] && into[pc] == 1 {
			continue
		}
		var word []byte
		for i := uint32(pc); p.Inst[i].Op == syntax.InstRune1 && len(word) < 64; i = skipNops(p, p.Inst[i].Out) {
			word = utf8.AppendRune(word, p.Inst[i].Rune[0])
			if p.Inst[i].Rune[0] == utf8.RuneError {
				word = nil // an invalid byte matches too
				break
			}
		}
		if len(word) <= len(best) {
			continue
		}
		if tries++; tries > maxNeededWords {
			break
		}
		if !reachesMatch(p, set, uint32(pc)) {
			best, bestPC = string(word), pc
		}
	}
	if bestPC < 0 {
		return nil
	}
	n := &neededWord{word: best, rare: rareByte(best)}
	reachesMatch(p, set, uint32(bestPC))
	all := true
	for _, pc := range set.dense {
		inst := &p.Inst[pc]
		if !readsRune(inst) {
			continue
		}
		for c := range rune(utf8.RuneSelf) {
			n.reads[c] = n.reads[c] || inst.MatchRune(c)
		}
		rs := inst.Rune
		n.reads[utf8.RuneSelf] = n.reads[utf8.RuneSelf] || inst.Op == syntax.InstRuneAny || inst.Op == syntax.InstRuneAnyNotNL ||
			len(rs) > 0 && rs[len(rs)-1] >= utf8.RuneSelf || len(rs) == 1 && syntax.Flags(inst.Arg)&syntax.FoldCase != 0
	}
	for _, r := range n.reads {
		all = all && r
	}
	if all {
		return nil // a match can start anywhere before the word
	}
	return n
}

// skipNops returns the first instruction from pc on that does something other
// than note a place.
func skipNops(p *syntax.Prog, pc uint32) uint32 {
	for p.Inst[pc].Op == syntax.InstCapture || p.Inst[pc].Op == syntax.InstNop {
		pc = p.Inst[pc].Out
	}
	return pc
}

// reachesMatch sets set to the instructions that p can reach without going through
// without, and reports whether a match is among them.
func reachesMatch(p *syntax.Prog, set *threadSet, without uint32) bool {
	set.dense = set.dense[:0]
	match := false
	if uint32(p.Start) != without {
		set.add(uint32(p.Start))
	}
	for i := 0; i < len(set.dense); i++ {
		inst := &p.Inst[set.dense[i]]
		switch inst.Op {
		case syntax.InstMatch:
			match = true
			continue
		case syntax.InstFail:
			continue
		case syntax.InstAlt, syntax.InstAltMatch:
			if inst.Arg != without {
				set.add(inst.Arg)
			}
		}
		if inst.Out != without {
			set.add(inst.Out)
		}
	}
	return match
}

// indexNeeded returns the first place from i on where a match may start, and the
// place of the word, or -1 if there is no match.
func indexNeeded[T string | []byte](s T, i int, n *neededWord) (start, word int) {
	p := indexWord(s, i, n.word, n.rare)
	if p < 0 {
		return -1, -1
	}
	for start = p; start > i && n.reads[min(s[start-1], utf8.RuneSelf)]; {
		start--
	}
	return start, p
}
