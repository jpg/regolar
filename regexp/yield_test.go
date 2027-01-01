// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"iter"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestWorkerFreeInYield checks that no DFA worker is held while the code of a
// caller runs, however that code ends the loop.
func TestWorkerFreeInYield(t *testing.T) {
	re, other := MustCompile(`[a-m]+[n-z]`), MustCompile(`[n-z]+[a-m]`)
	text := strings.Repeat("the quick brown fox jumps over the lazy dog ", 100)
	want, inner := re.FindAllStringIndex(text, -1), other.FindAllStringIndex(text, -1)
	free := func(when string) {
		t.Helper()
		dfaWorkers.mu.Lock()
		defer dfaWorkers.mu.Unlock()
		for _, w := range dfaWorkers.list {
			if w.busy.Load() {
				t.Fatalf("%s: a worker is held", when)
			}
		}
	}
	free("before")
	if len(dfaWorkers.list) == 0 {
		t.Fatal("no DFA was used")
	}

	var got [][]int
	for m := range re._AllStringIndex(text) {
		free("in the loop")
		if len(got)%50 == 0 && !slices.EqualFunc(other.FindAllStringIndex(text, -1), inner, slices.Equal) {
			t.Fatal("wrong matches of a search in the loop")
		}
		got = append(got, m)
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Error("wrong matches of a loop with searches in it")
	}
	free("after the loop")

	for range re._AllStringIndex(text) {
		break
	}
	free("after a break")
	re.FindAllStringIndex(text, 3)
	free("after a limit")

	func() {
		defer func() { recover() }()
		for range re._AllStringIndex(text) {
			panic("in the loop")
		}
	}()
	free("after a panic")

	next, stop := iter.Pull(re._AllStringIndex(text))
	next()
	free("between two calls of next")
	stop()
}

// TestLoopsAtOnce has loops in several goroutines that let others run in each
// round, so that a worker given back is often taken by another loop.
func TestLoopsAtOnce(t *testing.T) {
	text := strings.Repeat("the quick brown fox jumps over the lazy dog ", 50)
	var wg sync.WaitGroup
	for i, expr := range []string{`[a-m]+[n-z]`, `[n-z]+[a-m]`, `[aeiou][^aeiou]+`, `o[a-z]|[a-z]o`} {
		re := MustCompile(expr)
		want := re.FindAllStringIndex(text, -1)
		for k := range 4 {
			wg.Go(func() {
				for n := range 30 {
					var got [][]int
					for m := range re._AllStringIndex(text) {
						got = append(got, m)
						if (len(got)+i+k+n)%3 == 0 {
							runtime.Gosched()
						}
					}
					if !slices.EqualFunc(got, want, slices.Equal) {
						t.Errorf("%q: wrong matches", expr)
						return
					}
				}
			})
		}
	}
	wg.Wait()
}
