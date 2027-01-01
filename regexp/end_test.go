// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// TestSearchFromEnd compares patterns that match only at the end of the text with
// Go's other matchers.
func TestSearchFromEnd(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	parts := []string{"ab", "a", "b", "z", "1", " ", "\n", "é", "\xff", "\xe4\xba", "zzzz"}
	for _, tt := range []struct {
		expr string
		want bool
	}{
		{`ab$`, true}, {`$`, true}, {`(?:ab|z+)$`, true}, {`a*$`, true}, {`a*?$`, true}, {`(?:a|ab|b)*?$`, true}, {`\w+\s*\z`, true},
		{`a$|b\z`, true}, {`(?m)ab\z`, true}, {`\b$`, true}, {`\Bb$`, true}, {`[^a]*$`, true}, {`(?:a$|b)$`, true}, {`(?m)^z*\z`, true},
		{`(?m)ab$`, false}, {`ab$|z`, false}, {`(?:a$)?b*`, false}, {`^ab$`, false}, {`a+`, false},
	} {
		re := MustCompile(tt.expr)
		if re.atEnd != tt.want {
			t.Errorf("%q: %v, want %v", tt.expr, re.atEnd, tt.want)
		}
		if re.onepass != nil {
			continue
		}
		d := roomyDFA(re)
		for range 2000 {
			text := ""
			for range r.IntN(10) {
				text += parts[r.IntN(len(parts))]
			}
			for pos := range len(text) + 1 {
				want := re.findNoDFA(nil, nil, text, pos, 2, nil)
				var got []int
				result, start, end := d.find(re, nil, text, pos, false)
				if result == dfaMatch {
					got = []int{start, end}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("%q in %q from %d: got %v, want %v", tt.expr, text, pos, got, want)
				}
				if any, _, _ := d.find(re, nil, text, pos, true); any != result {
					t.Fatalf("%q in %q from %d: %v, but %v if the place is not asked for", tt.expr, text, pos, result, any)
				}
			}
		}
	}
}
