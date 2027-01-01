// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"slices"
	"strings"
	"testing"
)

// TestDFALongRuns checks searches that can jump, each twice, as what makes them
// jump is found out in the first.
func TestDFALongRuns(t *testing.T) {
	gaps := []string{"x", "b", "é", "京", "\xff", "x\xe4\xba"}
	ends := []string{"", "s", "ſ", "k", "K", "[", "\ufffd", "\xef\xbf", "\n", "\xff", "é", "ab", "=", "a", "东京", "sky", "ſKy for"}
	for _, expr := range []string{
		`[\x{FFFD}[]`, `(?i)s`, `(?i)k|q`, `(?im)sky.*for`, `.*=.*`, `.*.*=.*`, `.*`, `(?s).*`, `[^\n]*`, `[^s]+`, `(?i)[^s]+`,
		`[^é]+`, `(?i)[\x{FFFD}a]+东京`, `a|b.*`, `(?i)东京|sky|ab`, `.*\b`, `.*?[=a]`, `[^=]*?$`, `(?m).*$`, `(?:x|b)*ab`,
	} {
		re := MustCompile(expr)
		d := roomyDFA(re)
		for _, gap := range gaps {
			for _, n := range []int{0, 60, 70, 200} {
				for _, before := range ends {
					for _, after := range ends {
						s := before + strings.Repeat(gap, n) + after
						want := re.findNoDFA(nil, nil, s, 0, 2, nil)
						for range 2 {
							var got []int
							if result, start, end := d.find(re, nil, s, 0, false); result == dfaMatch {
								got = []int{start, end}
							}
							if !slices.Equal(got, want) {
								t.Fatalf("%q in %q, %d times %q, %q: got %v, want %v", expr, before, n, gap, after, got, want)
							}
						}
					}
				}
			}
		}
	}
}

// TestIndexWord compares the search for a word with strings.Index.
func TestIndexWord(t *testing.T) {
	for _, word := range []string{"a", " ", "ab", "aab", "Sherlock", "é", "Шерлок", "夏洛克", "\xff", "zz"} {
		for _, text := range []string{"", "a", "aaab", strings.Repeat("a", 300) + "b", strings.Repeat("z z", 200), strings.Repeat("Шерло", 100), strings.Repeat("xy", 50)} {
			for _, s := range []string{text, text + word, text + word + text, text[:len(text)/2] + word + text} {
				for i := range len(s) + 1 {
					want := strings.Index(s[i:], word)
					if want >= 0 {
						want += i
					}
					if got := indexWord(s, i, word, rareByte(word)); got != want {
						t.Fatalf("%q in %q from %d: got %d, want %d", word, s, i, got, want)
					}
					if got := indexWord([]byte(s), i, word, rareByte(word)); got != want {
						t.Fatalf("%q in bytes %q from %d: got %d, want %d", word, s, i, got, want)
					}
				}
			}
		}
	}
}

// TestSurrogateWord has patterns that are one word with a surrogate. They match
// nothing, though in the prefix a surrogate looks like U+FFFD.
func TestSurrogateWord(t *testing.T) {
	for _, expr := range []string{`\x{D935}`, `a\x{D935}`, `\x{DFFF}b`, `(a\x{D800})`} {
		re := MustCompile(expr)
		for _, text := range []string{"\ufffd", "xa\ufffdb", "a\xed\xa0\x80b", "a\xffb"} {
			if got := re.FindStringIndex(text); got != nil {
				t.Errorf("%s in %q: got %v", expr, text, got)
			}
			if got := re.FindAllStringIndex(text, -1); got != nil {
				t.Errorf("all %s in %q: got %v", expr, text, got)
			}
			if re.MatchString(text) {
				t.Errorf("%s matches %q", expr, text)
			}
		}
	}
}
