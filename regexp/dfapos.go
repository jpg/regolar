// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"regexp/syntax"
	"slices"
	"unicode/utf8"
)

// This file finds where a match is. A forward pass, with searchEnd, finds where
// the match ends that Go prefers. A backward pass from there, with searchStart,
// finds where it starts: at the leftmost place from which some match reaches
// that end. No match starts further left, or the forward pass would have found
// that one.

// A reversed holds the edges of a program backwards, so that the backward pass
// needs no program of its own.
type reversed struct {
	// The instructions that lead to pc are from[first[pc]:first[pc+1]].
	first []uint32
	from  []uint32

	matches []uint32 // the match instructions
}

func (v *reversed) to(pc uint32) []uint32 { return v.from[v.first[pc]:v.first[pc+1]] }

func (v *reversed) size() int { return 4 * (cap(v.first) + cap(v.from) + cap(v.matches)) }

// reverse returns the edges of p, of the instructions that can be reached.
func reverse(p *syntax.Prog) *reversed {
	v := &reversed{first: make([]uint32, len(p.Inst)+1)}
	var reached threadSet
	reached.init(len(p.Inst))
	reached.add(uint32(p.Start))
	for i := 0; i < len(reached.dense); i++ {
		pc := reached.dense[i]
		inst := &p.Inst[pc]
		switch inst.Op {
		case syntax.InstMatch:
			v.matches = append(v.matches, pc)
			continue
		case syntax.InstFail:
			continue
		case syntax.InstAlt, syntax.InstAltMatch:
			v.first[inst.Arg]++
			reached.add(inst.Arg)
		}
		v.first[inst.Out]++
		reached.add(inst.Out)
	}

	// Turn the counts into the ends of the lists, then fill the lists from
	// the back, which leaves their starts.
	n := uint32(0)
	for pc := range v.first {
		n += v.first[pc]
		v.first[pc] = n
	}
	v.from = make([]uint32, n)
	put := func(from, to uint32) {
		v.first[to]--
		v.from[v.first[to]] = from
	}
	for _, pc := range reached.dense {
		switch inst := &p.Inst[pc]; inst.Op {
		case syntax.InstMatch, syntax.InstFail:
		case syntax.InstAlt, syntax.InstAltMatch:
			put(pc, inst.Arg)
			put(pc, inst.Out)
		default:
			put(pc, inst.Out)
		}
	}
	return v
}

// A thread of a DFA that reads backwards stands for the place before its
// instruction: what the program does from there on matches the text up to the end
// of the match.

// back adds the place before pc to set, with all places that lead to it without
// reading a rune. It is follow, backwards.
func (d *dfa) back(set *threadSet, pc uint32, cond syntax.EmptyOp) {
	if !set.add(pc) {
		return
	}
	for _, from := range d.edges.to(pc) {
		switch inst := &d.prog.Inst[from]; inst.Op {
		case syntax.InstAlt, syntax.InstAltMatch, syntax.InstCapture, syntax.InstNop:
			d.back(set, from, cond)
		case syntax.InstEmptyWidth:
			if syntax.EmptyOp(inst.Arg)&^cond == 0 {
				d.back(set, from, cond)
			}
		}
	}
}

// stepBack is the part of step that is different backwards: it puts the places
// before r into d.worker.after, unless r is behind the edge, and reports whether
// a match starts here.
func (d *dfa) stepBack(places []uint32, r rune, edge bool, cond syntax.EmptyOp) (starts bool) {
	set, after := &d.worker.set, &d.worker.after
	for _, pc := range places {
		d.back(set, pc, cond)
	}
	for _, pc := range set.dense {
		starts = starts || pc == uint32(d.prog.Start)
		for _, from := range d.edges.to(pc) {
			if inst := &d.prog.Inst[from]; !edge && readsRune(inst) && inst.MatchRune(r) {
				after.add(from)
			}
		}
	}
	slices.Sort(after.dense) // their order says nothing
	return starts
}

// contextAfter returns the context of the place i in s, from what is after it.
func contextAfter[T string | []byte](s T, i int) uint32 {
	if i == len(s) {
		return textStart // or its end
	}
	return contextOf(rune(s[i]))
}

// searchStart returns the leftmost place in s, but not before pos, where a match
// starts that ends at end.
func searchStart[T string | []byte](d *dfa, s T, pos, end int) (dfaResult, int) {
	st := d.startIn(contextAfter(s, end))
	if st == unknownRow {
		return dfaGaveUp, end
	}
	i, begin, start := end, end, -1
	dead := deadRow * d.stride
	next, ascii := d.next, &d.classes.ascii
	for st != dead {
		class, width := uint32(0), 1
		if i == pos {
			class = uint32(len(d.classes.rep)) + contextBefore(s, i)
		} else if c := s[i-1]; c < utf8.RuneSelf {
			class = uint32(ascii[c])
		} else {
			// Runes are the same backwards: a byte that begins one is
			// never inside another.
			var b [utf8.UTFMax]byte
			var r rune
			r, width = utf8.DecodeLastRune(b[:copy(b[:], s[max(pos, i-utf8.UTFMax):i])])
			class = d.classes.of(r)
		}
		to := next[st+class]
		if to == unknownRow {
			to = d.step(st, class)
			if to == unknownRow {
				if st = d.makeRoom(st, begin-i, i-pos); st == unknownRow {
					return dfaGaveUp, i
				}
				begin = i
				next = d.next
				continue
			}
			next = d.next
		}
		step := to
		if to&hit != 0 {
			start = i
			to &^= hit
		}
		if i == pos {
			break
		}
		i -= width
		if to == st {
			for i > pos && s[i-1] < utf8.RuneSelf && next[st+uint32(ascii[s[i-1]])] == step {
				if i--; step&hit != 0 {
					start = i + 1
				}
			}
		}
		st = to
	}
	d.hasRead(begin - i)
	if start < 0 {
		return dfaNoMatch, i
	}
	return dfaMatch, start
}

// endsAtEnd reports whether every match of p ends at the end of the text.
func endsAtEnd(p *syntax.Prog) bool {
	isEnd := func(inst *syntax.Inst) bool {
		return inst.Op == syntax.InstEmptyWidth && syntax.EmptyOp(inst.Arg)&syntax.EmptyEndText != 0
	}
	if !slices.ContainsFunc(p.Inst, func(inst syntax.Inst) bool { return isEnd(&inst) }) {
		return false
	}
	// See whether there is a way to a match around those.
	seen := make([]bool, len(p.Inst))
	todo := []uint32{uint32(p.Start)}
	for len(todo) > 0 {
		pc := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		inst := &p.Inst[pc]
		if seen[pc] || inst.Op == syntax.InstFail || isEnd(inst) {
			continue
		}
		seen[pc] = true
		if inst.Op == syntax.InstMatch {
			return false
		}
		todo = append(todo, inst.Out)
		if inst.Op == syntax.InstAlt || inst.Op == syntax.InstAltMatch {
			todo = append(todo, inst.Arg)
		}
	}
	return true
}
