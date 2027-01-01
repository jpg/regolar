// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestFindNeeded(t *testing.T) {
	for _, tt := range []struct{ expr, word, reads string }{
		{`\w+\s+Holmes`, "Holmes", "a_ \t"},
		{`[a-z]+(foo)bar\d*`, "foobar", "az"},
		{`(?:a+|b)xyz(?:q|$)`, "xyz", "ab"},
		{`\d(?:xyz)+`, "xyz", "09"},
		{`\dxy|\dyx`, "", ""},
		{`\d(?:xyz)?`, "", ""},
		{`\d(?:xyz)*`, "", ""},
		{`(?s).*xyz`, "", ""},
		{`.*xyz`, "xyz", "a\u00e9\xff"},
		{`[^a]*xyz`, "xyz", "b\n\u00e9"},
		{`\d(?i)xyz`, "", ""},
		{`\dx\x{FFFD}z`, "", ""},
		{`\d+ab\d+cdef\d+gh`, "cdef", "09ab"},
	} {
		re := MustCompile(tt.expr)
		var set threadSet
		set.init(len(re.prog.Inst))
		n := findNeeded(re.prog, &set)
		if n == nil {
			if tt.word != "" {
				t.Errorf("%q needs nothing, want %q", tt.expr, tt.word)
			}
			continue
		}
		if n.word != tt.word {
			t.Errorf("%q needs %q, want %q", tt.expr, n.word, tt.word)
		}
		for i := range len(tt.reads) {
			if !n.reads[min(tt.reads[i], 0x80)] {
				t.Errorf("%q: %q cannot come before the word", tt.expr, tt.reads[i])
			}
		}
	}
}

// TestNeededWord compares places with those of Go's other matchers.
func TestNeededWord(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	parts := []string{"ab", "ab", "abb", "a", "b", "z", "zz", "1", " ", "\n", "é", "京", "\xff", "\xe4\xba", "A", "xab", strings.Repeat("z", 70), strings.Repeat("1", 70)}
	for _, expr := range []string{
		`.abb|b`, `(?:[A-Za-z]ab)?b`, // where Rust's search for a word at the end went wrong
		`[a-z]+ab`, `[a-z]*?ab`, `\w+\s+ab`, `\w+\s+ab\s+\w+`, `.*ab`, `.*?abb`, `[^\n]*ab.*`, `(?:z|za)abb?`, `[zé]+ab\w*`, `\d+(ab)+`,
		`(?:\d|\d.*)abb`, `[A-Z].*ab`, `(?:z+|1+)ab(?:z|$)`, `(?m)z*ab$`, `\D+ab1`, `[ab]+abz`, `[ab]*zab`, `[^a]?ab`, `京?é*ab`, `[\x{FFFD}z]+ab`,
	} {
		re := MustCompile(expr)
		d := roomyDFA(re)
		for range 3000 {
			text := ""
			for range r.IntN(12) {
				text += parts[r.IntN(len(parts))]
			}
			pos := 0
			for pos <= len(text) {
				want := re.findNoDFA(nil, nil, text, pos, 2, nil)
				var got []int
				result, start, end := d.find(re, nil, text, pos, false)
				if result == dfaMatch {
					got = []int{start, end}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("%q in %q from %d: got %v, want %v", expr, text, pos, got, want)
				}
				if len(want) == 0 {
					break
				}
				pos = max(want[1], pos+1)
			}
		}
	}
}
