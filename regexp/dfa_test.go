// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"math"
	"strings"
	"testing"
	"unsafe"
)

// roomyWorker returns a worker of its own for a test, with no limit but the
// limit for each DFA.
func roomyWorker() *dfaWorker {
	w := newDFAWorker()
	w.share = 1 << 30
	return w
}

// roomyDFA returns a DFA for re with a worker of its own.
func roomyDFA(re *Regexp) *dfa {
	w := roomyWorker()
	w.makeSets(len(re.prog.Inst))
	return newDFA(re, w, nil)
}

// fewStates returns a limit with room for about eight states of d.
func fewStates(d *dfa) int {
	return 8 * 2 * 4 * (int(d.stride) + len(d.prog.Inst) + 8)
}

var dfaExprs = []string{
	``, `a`, `ab|cd`, `(a|ab)(c|bcd)*`, `[a-c]+d`, `(a+)+b`, `a.{3}b`, `(?s)a.*b`,
	`^a`, `a$`, `(?m)^a`, `(?m)a$`, `(?m)^$`, `^$`, `\Aab\z`, `x*`,
	`\bab`, `ab\b`, `\Bb`, `b\B`, `\b`, `\B`, `\b\B`, `a\b.`, `(?m)a$\n^b`,
	`(?i)k`, `(?i)ſt`, `é+`, `[^a]`, `[^é]b`, `\x{FFFD}`, `(\b|a)+c`,
}

func dfaTexts() []string {
	// All texts of up to four of these pieces.
	pieces := []string{"a", "b", "c", "\n", " ", "é", "K", "\xff"}
	texts := []string{""}
	for from := 0; from < len(texts) && len(texts) < 1+8+64+512; from++ {
		for _, p := range pieces {
			texts = append(texts, texts[from]+p)
		}
	}
	return append(texts, strings.Repeat("ab ", 50)+"d", strings.Repeat("a\n", 50)+"b", strings.Repeat("é", 50)+"ab")
}

// TestDFA compares the DFA with the other matchers from every place in each
// text, with room for all states and with room for very few,
// but enough for a search to start and go on.
func TestDFA(t *testing.T) {
	defer func(each, bytes, text int) {
		dfaEachLimit, dfaBytesPerState, dfaMinText = each, bytes, text
	}(dfaEachLimit, dfaBytesPerState, dfaMinText)
	each := dfaEachLimit
	dfaMinText = math.MaxInt // find does not use the DFA
	texts := dfaTexts()
	for _, few := range []bool{false, true} {
		dfaBytesPerState = 0
		for _, expr := range dfaExprs {
			re := MustCompile(expr)
			d := roomyDFA(re)
			dfaEachLimit = each
			if few {
				dfaEachLimit = fewStates(d)
			}
			for _, s := range texts {
				for pos := range len(s) + 1 {
					want := dfaNoMatch
					if re.find(nil, nil, s, pos, 0, nil) != nil {
						want = dfaMatch
					}
					if got, _, _ := searchEnd(d, s, pos, true); got != want {
						t.Fatalf("few states %t: %q in %q from %d: got %d, want %d", few, expr, s, pos, got, want)
					}
					if got, _, _ := searchEnd(d, []byte(s), pos, true); got != want {
						t.Fatalf("few states %t: %q in bytes %q from %d: got %d, want %d", few, expr, s, pos, got, want)
					}
				}
			}
		}
	}
}

// manyStates makes a new state for almost every rune of manyStatesText.
const manyStates = `(a|b)*a(a|b){16}c`

func manyStatesText(n int) string {
	b := make([]byte, n)
	x := uint32(1)
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = 'a' + byte(x>>16&1)
	}
	return string(b)
}

func TestDFAGivesUp(t *testing.T) {
	d := roomyDFA(MustCompile(manyStates))
	s := manyStatesText(1 << 20)
	got, _, end := searchEnd(d, s, 0, true)
	if got != dfaGaveUp || d.skip != dfaSkip {
		t.Errorf("got %d after %d bytes and %d searches to skip, want to give up", got, end, d.skip)
	}
	if end > dfaBytesPerState*dfaEachLimit/(2*4*int(d.stride)) {
		t.Errorf("gave up only after %d bytes", end)
	}
	if d.size > d.base+dfaMaxGrowth*dfaEachLimit {
		t.Errorf("holds %d bytes for states, more than %d", d.size-d.base, dfaMaxGrowth*dfaEachLimit)
	}
}

// TestDFAGrows checks that the table gets larger if much of the text is left, and
// only then.
func TestDFAGrows(t *testing.T) {
	for _, tt := range []struct{ text, limit int }{
		{dfaEachLimit, dfaEachLimit},
		{3 << 20, dfaMaxGrowth * dfaEachLimit},
	} {
		d := roomyDFA(MustCompile(manyStates))
		searchEnd(d, manyStatesText(tt.text), 0, true)
		if d.limit != tt.limit {
			t.Errorf("room for %d bytes of states in %d bytes of text, want %d", d.limit, tt.text, tt.limit)
		}
	}
}

func TestDFAClearKeepsMemory(t *testing.T) {
	defer func(n int) { dfaBytesPerState = n }(dfaBytesPerState)
	dfaBytesPerState = 0 // never give up
	d := roomyDFA(MustCompile(manyStates))
	s := manyStatesText(1 << 18)
	searchEnd(d, s, 0, true)
	size := d.size
	if n := testing.AllocsPerRun(5, func() { searchEnd(d, s, 0, true) }); n != 0 {
		t.Errorf("%v allocations when the table is filled again, want 0", n)
	}
	if d.size != size {
		t.Errorf("held %d bytes, then %d", size, d.size)
	}
}

// TestDFACountsBytes checks that d holds no more than it has counted.
func TestDFACountsBytes(t *testing.T) {
	for _, expr := range append(dfaExprs, manyStates, `\pL+\d`) {
		d := roomyDFA(MustCompile(expr))
		searchEnd(d, manyStatesText(10000), 0, true)
		held := int(unsafe.Sizeof(*d)) + 40*len(d.prog.Inst) + d.classes.size() +
			4*(cap(d.next)+cap(d.pcs)+4*cap(d.states)+len(d.index))
		if d.size < held || d.worker.used < d.size {
			t.Errorf("%q: counted %d and %d bytes, holds %d", expr, d.size, d.worker.used, held)
		}
	}
}

// TestDFANoRoom checks that searches give up when there is no room for a state.
func TestDFANoRoom(t *testing.T) {
	defer func(n int) { dfaEachLimit = n }(dfaEachLimit)
	dfaEachLimit = 8
	for _, expr := range append(dfaExprs, `abc+\d`) {
		d := roomyDFA(MustCompile(expr))
		for _, s := range []string{"", "abcc", strings.Repeat("abcc ", 100)} {
			if got, _, _ := searchEnd(d, s, 0, true); got != dfaGaveUp {
				t.Errorf("%q in %d bytes: got %d, want to give up", expr, len(s), got)
			}
		}
	}
}
