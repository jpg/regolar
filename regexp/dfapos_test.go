// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// placeExprs have a choice between matches, or ends that show late.
var placeExprs = []string{
	`a|ab`, `ab|a`, `(a|ab)(c|bcd)?`, `a*?`, `a*?b`, `a+?`, `(?:a|b)*?c`, `a??b`,
	`a(?:.*c)?`, `a(?:.*?c)?`, `(?:.*c)??a`, `(?:a|ab|abc)$`, `(?:abc|ab|a)\b`,
	`(?:|a)+`, `(?:|a)*`, `(?:a|)+b`, `(?:$|a)+`, `(?:\b|a)+?`, `b|(?:a|b)+`,
	`a\z`, `[ab]*\z`, `(?:a|b\z)`, `(?:a\z|b\z)`, `(?s).*\z`, `\z`, `c?\z|b\z`,
	`^[ab]+`, `^a*?`, `^(?:a|ab)`, `\Ba|b\B`, `(?m)(?:^|b)a*$`, `(?m)$\s^`,
	`(?:\b|b)+`, `(?:\B|a)+`, `(?:(?:|a)\b)*`, `(?:$|a|\b)+`, `(?:(?:\B|a)*?b)*`,
	`\xff`, `[^a]\z`, `.\b`, `é|\xe9b`,
}

// TestDFAPlace compares the place that the DFAs find with the place that the
// other matchers find, from every place in each text.
func TestDFAPlace(t *testing.T) {
	defer func(each, bytes, text int) {
		dfaEachLimit, dfaBytesPerState, dfaMinText = each, bytes, text
	}(dfaEachLimit, dfaBytesPerState, dfaMinText)
	each := dfaEachLimit
	dfaMinText = math.MaxInt // find does not use the DFA
	texts := append(dfaTexts(), "\xe2\x82", "a\xe2\x82b", "\xf0\x9f\x98a", "\x82\x82é\xc3")
	for _, few := range []bool{false, true} {
		dfaBytesPerState = 0
		for _, expr := range append(placeExprs, dfaExprs...) {
			re := MustCompile(expr)
			ends := roomyDFA(re)
			starts := newDFA(re, ends.worker, ends)
			dfaEachLimit = each
			if few {
				dfaEachLimit = max(fewStates(ends), fewStates(starts))
			}
			for _, s := range texts {
				for pos := range len(s) + 1 {
					want := re.find(nil, nil, s, pos, 2, nil)
					var got, gotBytes []int
					if ok, from, end := searchEnd(ends, s, pos, false); ok == dfaMatch {
						_, start := searchStart(starts, s, from, end)
						got = []int{start, end}
					}
					if ok, from, end := searchEnd(ends, []byte(s), pos, false); ok == dfaMatch {
						_, start := searchStart(starts, []byte(s), from, end)
						gotBytes = []int{start, end}
					}
					if !slices.Equal(got, want) || !slices.Equal(gotBytes, want) {
						t.Fatalf("few states %t: %q in %q from %d: got %v, in bytes %v, want %v", few, expr, s, pos, got, gotBytes, want)
					}
				}
			}
		}
	}
}

// TestDFAFind checks that find gives the place without another matcher.
func TestDFAFind(t *testing.T) {
	text := strings.Repeat("some words ", 300)
	for _, tt := range []struct {
		expr       string
		start, end int
	}{
		{`[a-z]+\d`, 3300, 3304}, {`[a-z]+\d$`, 3300, 3304}, {`^[a-z]+`, 0, 4}, {`w[a-z]+`, 5, 10}, {`\d\d`, -1, -1},
	} {
		dropDFAWorkers(t)
		result, start, end := MustCompile(tt.expr).findDFA(nil, nil, text+"end1", 0, 2)
		if tt.start < 0 {
			if result != dfaNoMatch {
				t.Errorf("%q: got %d, want no match", tt.expr, result)
			}
		} else if result != dfaMatch || start != tt.start || end != tt.end {
			t.Errorf("%q: got %d at %d to %d, want a match at %d to %d", tt.expr, result, start, end, tt.start, tt.end)
		}
	}
}

// TestDFAReadsOnce checks that all the searches of FindAll together read no byte
// more than once backwards, however close the matches are.
func TestDFAReadsOnce(t *testing.T) {
	for _, tt := range []struct{ expr, text string }{
		{`[a-z]+\d`, strings.Repeat("ab1", 3000)},
		{`<[^>]*>`, strings.Repeat("some text <b>", 1000)},
		{`(?:a|.*b)`, strings.Repeat("a", 3000) + "b"},
		{`.*?a`, strings.Repeat("bbba", 3000)},
	} {
		re := MustCompile(tt.expr)
		ends := roomyDFA(re)
		starts := newDFA(re, ends.worker, ends)
		matches := 0
		for pos := 0; pos < len(tt.text); matches++ {
			result, from, end := searchEnd(ends, tt.text, pos, false)
			if result != dfaMatch {
				break
			}
			searchStart(starts, tt.text, from, end)
			pos = end
		}
		if matches == 0 || starts.read > len(tt.text) {
			t.Errorf("%q: read %d bytes backwards for %d matches in %d bytes", tt.expr, starts.read, matches, len(tt.text))
		}
	}
}

// TestDFAManyWords checks that a long list of words leaves room for its states.
func TestDFAManyWords(t *testing.T) {
	var words []string
	for i := range 5000 {
		words = append(words, fmt.Sprintf("%c%c%05d", 'a'+i%26, 'a'+i/26%26, i*7919%100000))
	}
	re := MustCompile(strings.Join(words, "|"))
	w := newDFAWorker()
	w.share = dfaTotalLimit
	s := strings.Repeat("the quick brown fox jumped ", 200)
	for _, tt := range []struct {
		text string
		want dfaResult
	}{{s, dfaNoMatch}, {s + words[4321], dfaMatch}} {
		p := w.get(re, len(tt.text))
		if p == nil {
			t.Fatal("no DFA")
		}
		if got, _, _ := p.find(re, nil, tt.text, 0, true); got != tt.want {
			t.Errorf("got %d in a text of %d bytes, want %d", got, len(tt.text), tt.want)
		}
	}
}
