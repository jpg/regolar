// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"regexp/syntax"
	"testing"
	"unicode"
	"unicode/utf8"
)

var classTests = []struct {
	expr    string
	classes int
}{
	{``, 1},
	{`.`, 2},
	{`(?s).`, 1},
	{`abc`, 4},
	{`[a-z]+[a-z]`, 2},
	{`[a-m][h-z]`, 4},
	{`(?i)k`, 2}, // with the Kelvin sign
	{`(?i)strasse`, 6},
	{`\w+`, 2},
	{`\bfoo\b`, 5},  // f, o, other word characters, newline, the rest
	{`^[a-z]+$`, 4}, // the same without [a-z] to itself
	{`[а-я]+`, 2},
	{`\pL+`, 2},
	{`(\pL|\pN){3}`, 2},
	{`(?i)\p{Lu}`, 2},
	{`[^\x00-\x{10FFFF}]`, 1},
	{`[\x{10FFFF}]`, 2},
}

func TestRuneClasses(t *testing.T) {
	var c runeClasses // used again for each pattern
	for _, tt := range classTests {
		re := MustCompile(tt.expr)
		c.init(re.prog)
		if len(c.rep) != tt.classes {
			t.Errorf("%q has %d classes, want %d", tt.expr, len(c.rep), tt.classes)
		}
		// Every rune is treated as the one that stands for its class.
		for i := range re.prog.Inst {
			inst := &re.prog.Inst[i]
			switch inst.Op {
			case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
			case syntax.InstEmptyWidth:
			default:
				continue
			}
			for r := rune(0); r <= unicode.MaxRune; r++ {
				k := uint32(0)
				if r < utf8.RuneSelf {
					k = uint32(c.ascii[r])
				} else {
					k = c.of(r)
					if again := c.of(r); again != k {
						t.Fatalf("%q: %q is in class %d, then %d", tt.expr, r, k, again)
					}
				}
				rep := c.rep[k]
				if inst.Op == syntax.InstEmptyWidth {
					if syntax.IsWordChar(r) != syntax.IsWordChar(rep) || (r == '\n') != (rep == '\n') {
						t.Fatalf("%q: %q is in the class of %q", tt.expr, r, rep)
					}
				} else if inst.MatchRune(r) != inst.MatchRune(rep) {
					t.Fatalf("%q: instruction %d tells %q from %q", tt.expr, i, r, rep)
				}
			}
		}
	}
}
