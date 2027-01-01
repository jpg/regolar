// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"slices"
	"strings"
	"testing"
)

// groupsTests have matches in the middle of a text, where what is around the
// match decides what the groups are.
var groupsTests = []struct{ expr, text string }{
	{`(a+)(b+)`, "xxaabbxx"},
	{`(a)(?:.*(z))?`, "xxabcabcabc"},        // the thread that Go prefers reads on, and fails
	{`(a)(?:.*(z))??`, "xxabcz"},            // the one it likes less would match
	{`(a|ab)(c|bcd)?`, "xabcd"},             // the order of the threads
	{`(a*)*(b)`, "xaaab"},                   // empty turns
	{`(a*)+`, "b"},                          // an empty match
	{`(\w+)\b(.?)`, "  word word"},          // the rune after the match
	{`\b(\w+)(\b|o)`, "two"},                // the rune before it
	{`\B(\w)(\w*)\b`, "word"},               //
	{`(\w+)($|\b)`, "one two"},              // not the end of the text
	{`(ab)$|(a)(b)`, "ab"},                  // the end of the text, or not
	{`(?m)^(\w*)$()`, "one two\nthree\n"},   // lines
	{`(.)(.)\b`, "é\xff\xe2\x82 x"},         // invalid UTF-8
	{`([^x]+)()`, "x\xe2\x82\xac\xe2\x82x"}, //
	{`foo(\d+)(\d)`, "foofoo123 foo"},       // a prefix
	{`(x)?(y)?z`, "xz yz"},                  // a group that is not reached
}

// TestGroupsInMatch checks that both matchers find the same groups when they
// are told where the match is as when they search the whole text.
func TestGroupsInMatch(t *testing.T) {
	for _, tt := range groupsTests {
		for _, text := range []string{tt.text, tt.text + strings.Repeat(" ", 100), tt.text + "é", "é" + tt.text, "é" + tt.text + "é"} {
			re := MustCompile(tt.expr)
			ncap := re.prog.NumCap
			want := re.findNoDFA(nil, nil, text, 0, ncap, nil)
			if want == nil {
				if text != tt.text {
					continue
				}
				t.Fatalf("%q does not match %q", tt.expr, text)
			}
			start, end := want[0], want[1]
			for _, maxLen := range []int{re.maxBitStateLen, 0} {
				re.maxBitStateLen = maxLen
				if got := re.findGroups(nil, text, start, end, ncap, nil); !slices.Equal(got, want) {
					t.Errorf("%q in %q: got %v, want %v (backtrack up to %d)", tt.expr, text, got, want, maxLen)
				}
				if got := re.findGroups([]byte(text), "", start, end, ncap, nil); !slices.Equal(got, want) {
					t.Errorf("%q in %q as bytes: got %v, want %v (backtrack up to %d)", tt.expr, text, got, want, maxLen)
				}
			}
		}
	}
}

// TestGroupsReadOnce checks that the NFA reads no more than the match, even for a
// thread that would read on, and that the backtracker keeps to the match.
func TestGroupsReadOnce(t *testing.T) {
	re := MustCompile(`(a)(?:.*(z))?`)
	text := strings.Repeat(" ", 100) + "a" + strings.Repeat("b", 1000)
	in := &countInput{inputString: inputString{str: text}}
	m := re.get()
	defer re.put(m)
	m.init(re.prog.NumCap)
	if !m.match(in, 100, 101) {
		t.Fatal("no match")
	}
	if in.last > 103 {
		t.Errorf("the NFA read up to %d, and the match ends at 101", in.last)
	}

	b := newBitState()
	b.reset(re.prog, 100, 101, 2)
	if b.end != 101 || len(b.visited) > len(re.prog.Inst) {
		t.Errorf("the backtracker goes to %d with %d words, and the match ends at 101", b.end, len(b.visited))
	}
}

// A countInput keeps the last position read.
type countInput struct {
	inputString
	last int
}

func (i *countInput) step(pos int) (rune, int) {
	i.last = max(i.last, pos)
	return i.inputString.step(pos)
}

// TestDFALongMatches checks that after matches that are most of the text, more
// and more searches for groups go straight to the backtracker, and that others
// do not.
func TestDFALongMatches(t *testing.T) {
	dropDFAWorkers(t)
	re := MustCompile(`(\w) (.*)z`)
	long := "a " + strings.Repeat("b", dfaWarmUp) + "z"
	short := long + strings.Repeat(" ", 2*len(long))
	find := func(s string, groups bool) dfaResult {
		ncap := 2
		if groups {
			ncap = 6
		}
		result, _, _ := re.findDFA(nil, nil, s, 0, ncap)
		return result
	}
	for _, skipped := range []int{1, 3, 7} {
		if got := find(long, true); got != dfaMatch {
			t.Fatalf("got %d, want a match", got)
		}
		for range skipped {
			if got := find(long, false); got != dfaMatch {
				t.Errorf("got %d for a search without groups, want a match", got)
			}
			if got := find(long, true); got != dfaGaveUp {
				t.Errorf("got %d, want %d searches held back", got, skipped)
			}
		}
	}
	for range 3 {
		if got := find(short, true); got != dfaMatch {
			t.Errorf("got %d for a match that is less than half the text", got)
		}
	}
}

// TestFindNext checks that a search after a close match gives the same answer,
// whether or not it uses the DFA.
func TestFindNext(t *testing.T) {
	for _, tt := range groupsTests {
		re := MustCompile(tt.expr)
		ncap := re.prog.NumCap
		for _, text := range []string{tt.text, strings.Repeat(tt.text, 50), strings.Repeat(tt.text, 1000)} {
			for _, pos := range []int{0, 1, len(tt.text)} {
				want := re.findNoDFA(nil, nil, text, pos, ncap, nil)
				for _, near := range []int{0, dfaNear} {
					if got := re.findNext(nil, nil, text, pos, ncap, nil, near); !slices.Equal(got, want) {
						t.Errorf("%q in %d bytes from %d, %d bytes after the last: got %v, want %v", tt.expr, len(text), pos, near, got, want)
					}
					if got := re.findNext(nil, []byte(text), "", pos, ncap, nil, near); !slices.Equal(got, want) {
						t.Errorf("%q in %d bytes from %d as bytes, %d bytes after the last: got %v, want %v", tt.expr, len(text), pos, near, got, want)
					}
				}
			}
		}
	}
}

// TestUseDFA checks from which length the DFA is used.
func TestUseDFA(t *testing.T) {
	small := MustCompile(`(a+)b`)
	large := MustCompile(`(` + strings.Repeat("(?:a|b)", 100) + `)c`)
	for _, tt := range []struct {
		re      *Regexp
		n, ncap int
		want    bool
	}{
		{small, dfaMinText - 1, 2, false},
		{small, dfaMinText, 2, true},
		{small, dfaMinTwice - 1, 4, false},
		{small, dfaMinTwice, 4, true},
		{large, 3, 2, true},
		{large, 7, 4, true},
		{large, 2, 2, false},
		{large, 6, 4, false},
	} {
		if got := tt.re.useDFA(tt.n, tt.ncap); got != tt.want {
			t.Errorf("program of %d, text of %d, ncap %d: got %v, want %v", len(tt.re.prog.Inst), tt.n, tt.ncap, got, tt.want)
		}
	}
}

// TestCloseMatchesAtEnd has close matches where little is left of a text that is
// too long for the backtracker.
func TestCloseMatchesAtEnd(t *testing.T) {
	text := strings.Repeat(" ", 100000) + "xaa xaa"
	want := [][]int{{100000, 100003, 100000, 100001}, {100004, 100007, 100004, 100005}}
	if got := MustCompile(`(x)a+`).FindAllStringSubmatchIndex(text, -1); !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestRemovedGroup has a last group that is not in the program.
func TestRemovedGroup(t *testing.T) {
	text := strings.Repeat(" ", 3000) + "xxz"
	want := []int{3000, 3003, 3000, 3002, -1, -1}
	if got := MustCompile(`(x+)(?:(y){0}z)`).FindStringSubmatchIndex(text); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestGroupsFarIntoText reads groups at the end of a text that is too long for
// the backtracker as a whole.
func TestGroupsFarIntoText(t *testing.T) {
	re := MustCompile(`([a-c]+)(\d*)x`)
	text := strings.Repeat("the quick brown fox, ", 20_000)
	if len(text) < re.maxBitStateLen {
		t.Fatal("the text is too short")
	}
	n := len(text)
	want := []int{n, n + 6, n, n + 3, n + 3, n + 5}
	if got := re.FindStringSubmatchIndex(text + "abc12x"); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
