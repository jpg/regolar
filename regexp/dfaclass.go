// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"
)

// A runeClasses divides all runes into classes. No instruction of the program
// tells two runes of a class apart, so the DFA needs one table column for each
// class and not one for each rune.
type runeClasses struct {
	ascii [utf8.RuneSelf]uint8 // class of each ASCII rune

	// Range i holds the runes from lo[i] to lo[i+1]-1. The first starts at 0.
	lo    []rune
	class []uint32 // class of each range

	high int // the range with the first rune that is not ASCII

	rep []rune // one rune of each class

	moved []uint32 // used by split

	// recent[r%len(recent)] is the class of a rune looked up lately. It is
	// empty if there are few ranges to search.
	recent []recentClass
}

type recentClass struct {
	r     rune
	class uint32
}

// init sets c to the classes of p, reusing c's memory.
func (c *runeClasses) init(p *syntax.Prog) {
	// Cut at the ends of every range that an instruction matches.
	c.lo = append(c.lo[:0], 0)
	empty := false
	c.eachSet(p, func(lo, hi rune) { c.lo = append(c.lo, lo, hi+1) }, func() {})
	for i := range p.Inst {
		empty = empty || p.Inst[i].Op == syntax.InstEmptyWidth
	}
	if empty {
		for _, r := range contextRanges {
			c.lo = append(c.lo, r[0], r[1]+1)
		}
	}
	slices.Sort(c.lo)
	c.lo = slices.Compact(c.lo)
	if c.lo[len(c.lo)-1] > unicode.MaxRune {
		c.lo = c.lo[:len(c.lo)-1]
	}

	// Start with one class and split it by what each instruction matches.
	c.class = slices.Grow(c.class[:0], len(c.lo))[:len(c.lo)]
	clear(c.class)
	n := uint32(1)
	c.moved = append(c.moved[:0], 0)
	first := n
	split := func(lo, hi rune) {
		i, _ := slices.BinarySearch(c.lo, lo)
		for ; i < len(c.lo) && c.lo[i] <= hi; i++ {
			k := c.class[i]
			if k >= first {
				continue // this set has moved it already
			}
			if c.moved[k] < first {
				c.moved[k] = n
				c.moved = append(c.moved, 0)
				n++
			}
			c.class[i] = c.moved[k]
		}
	}
	c.eachSet(p, split, func() { first = n })
	if empty {
		// Assertions look at newlines and word characters.
		split(contextRanges[0][0], contextRanges[0][1])
		first = n
		for _, r := range contextRanges[1:] {
			split(r[0], r[1])
		}
	}

	// Splitting leaves unused numbers. Number the classes again.
	c.moved = slices.Grow(c.moved[:0], int(n))[:n]
	clear(c.moved)
	c.rep = c.rep[:0]
	for i, k := range c.class {
		if c.moved[k] == 0 {
			c.rep = append(c.rep, c.lo[i])
			c.moved[k] = uint32(len(c.rep))
		}
		c.class[i] = c.moved[k] - 1
	}
	i := 0
	for r := range rune(utf8.RuneSelf) {
		if i+1 < len(c.lo) && c.lo[i+1] == r {
			i++
		}
		c.ascii[r] = uint8(c.class[i]) // at most 128 classes are met by here
	}
	if i+1 < len(c.lo) && c.lo[i+1] == utf8.RuneSelf {
		i++
	}
	c.high = i
	c.recent = nil
	if len(c.lo)-c.high > 16 {
		c.recent = make([]recentClass, 256)
	}
}

// contextRanges are the newline and the word characters.
var contextRanges = [...][2]rune{{'\n', '\n'}, {'0', '9'}, {'A', 'Z'}, {'_', '_'}, {'a', 'z'}}

// eachSet calls f with each range of runes that an instruction of p matches,
// and done after each instruction.
func (c *runeClasses) eachSet(p *syntax.Prog, f func(lo, hi rune), done func()) {
	var last []rune
	for i := range p.Inst {
		inst := &p.Inst[i]
		switch inst.Op {
		case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAnyNotNL:
		default:
			continue
		}
		rs := inst.Rune
		switch {
		case len(rs) == 0:
			continue
		case len(rs) == 1:
			f(rs[0], rs[0])
			if inst.Op == syntax.InstRune && syntax.Flags(inst.Arg)&syntax.FoldCase != 0 {
				for r := unicode.SimpleFold(rs[0]); r != rs[0]; r = unicode.SimpleFold(r) {
					f(r, r)
				}
			}
		case len(rs) == len(last) && &rs[0] == &last[0]:
			continue // a repeated part shares its runes
		default:
			for j := 0; j < len(rs); j += 2 {
				f(rs[j], rs[j+1])
			}
			last = rs
		}
		done()
	}
}

// of returns the class of r, which is not ASCII.
func (c *runeClasses) of(r rune) uint32 {
	if len(c.recent) == 0 {
		return c.find(r)
	}
	e := &c.recent[uint(r)%256]
	if e.r != r {
		*e = recentClass{r, c.find(r)}
	}
	return e.class
}

// find returns the class of r, which is not ASCII.
func (c *runeClasses) find(r rune) uint32 {
	// The last range that starts at or before r.
	i, j := c.high, len(c.lo)
	for j-i > 1 {
		if m := int(uint(i+j) >> 1); c.lo[m] <= r {
			i = m
		} else {
			j = m
		}
	}
	return c.class[i]
}

// size returns the memory c holds, in bytes.
func (c *runeClasses) size() int {
	return 4 * (cap(c.lo) + cap(c.class) + cap(c.rep) + cap(c.moved) + 2*cap(c.recent))
}
