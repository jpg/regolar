// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// dropDFAWorkers starts a test without workers.
func dropDFAWorkers(t *testing.T) {
	dfaWorkers.mu.Lock()
	defer dfaWorkers.mu.Unlock()
	for _, w := range dfaWorkers.list {
		if !w.busy.CompareAndSwap(false, true) {
			t.Fatal("a worker is busy")
		}
	}
	dfaWorkers.list = nil
	dfaWorkers.count.Store(0)
}

// checkDFAWorkers checks the counts of bytes in the idle workers and returns the
// number of patterns with DFAs.
func checkDFAWorkers(t *testing.T) (dfas int) {
	dfaWorkers.mu.Lock()
	defer dfaWorkers.mu.Unlock()
	for _, w := range dfaWorkers.list {
		used := dfaBytesInSets * len(w.set.sparse)
		for prog, d := range w.dfas {
			if d.prog != prog {
				t.Error("DFA of another pattern")
			}
			if d.base+d.used > d.size {
				t.Errorf("DFA counts %d bytes, needs %d", d.size, d.base+d.used)
			}
			used += d.size
			if d.starts != nil {
				used += d.starts.size
			}
			dfas++
		}
		if used != w.used {
			t.Errorf("worker counts %d bytes, holds %d", w.used, used)
		}
		if used > dfaTotalLimit {
			t.Errorf("%d bytes held, limit %d", used, dfaTotalLimit)
		}
	}
	return dfas
}

// TestDFATotalLimit uses many patterns from many goroutines with little memory.
func TestDFATotalLimit(t *testing.T) {
	dropDFAWorkers(t)
	defer func(n int) { dropDFAWorkers(t); dfaTotalLimit = n }(dfaTotalLimit)
	dfaTotalLimit = 300 << 10
	var res []*Regexp
	for i := range 200 {
		res = append(res, MustCompile(fmt.Sprintf(`[a-z]+@[a-z]+\.%c%c`, 'a'+i%26, 'a'+i/26)))
	}
	miss := strings.Repeat("some words@here ", 300)
	hit := miss + "x@y.aa x@y.ba x@y.ca"
	var wg sync.WaitGroup
	for g := range 50 {
		wg.Go(func() {
			for i := range 400 {
				n := (i*7 + g) % len(res)
				if res[n].MatchString(miss) || res[n].MatchString(hit) != (n < 3) {
					t.Errorf("wrong answer for %s", res[n])
				}
			}
		})
	}
	wg.Wait()
	checkDFAWorkers(t)
}

// TestDFAOneTimePatterns checks that a pattern gets no DFA for one short search,
// and gets one when it is searched often.
func TestDFAOneTimePatterns(t *testing.T) {
	dropDFAWorkers(t)
	s := strings.Repeat("some text ", 10)
	for i := range 1000 {
		MustCompile(fmt.Sprintf(`[a-z]+\d%d`, i)).MatchString(s)
	}
	if n := checkDFAWorkers(t); n != 0 {
		t.Errorf("%d DFAs for patterns that were searched once", n)
	}
	re := MustCompile(`[a-z]+\d`)
	for range dfaWarmUp/len(s) + 1 {
		re.MatchString(s)
	}
	if n := checkDFAWorkers(t); n == 0 {
		t.Error("no DFA for a pattern that was searched often")
	}
}

func TestDFALeavesRegexpAlone(t *testing.T) {
	for _, expr := range dfaExprs {
		used, unused := MustCompile(expr), MustCompile(expr)
		s := strings.Repeat("some text ", 1000)
		used.MatchString(s)
		used.FindAllString(s, -1)
		if !reflect.DeepEqual(used, unused) {
			t.Errorf("%q: used pattern is not equal to unused one", expr)
		}
	}
}

// TestDFAWorkersAge checks that workers live through a few collections, and
// that all memory is given back when nobody searches.
func TestDFAWorkersAge(t *testing.T) {
	dropDFAWorkers(t)
	re := MustCompile(`[a-z]+\d`)
	s := strings.Repeat("some text ", 1000)
	for range 3 {
		re.MatchString(s)
		for range dfaMaxIdle {
			ageDFAWorkers()
		}
	}
	if n := checkDFAWorkers(t); n != 1 {
		t.Errorf("%d DFAs of a pattern that is still used, want the first one", n)
	}
	for wait := time.Now().Add(10 * time.Second); dfaWorkers.count.Load() > 0; time.Sleep(time.Millisecond) {
		runtime.GC()
		if time.Now().After(wait) {
			t.Fatal("workers left after many collections without a search")
		}
	}
}

// TestDFAManyInTurn checks that patterns used in turn, without room for all, do
// not make DFAs at every search, and that later patterns still get theirs.
func TestDFAManyInTurn(t *testing.T) {
	defer func(n int) { dfaTotalLimit = n }(dfaTotalLimit)
	dfaTotalLimit = 100 << 10
	w := newDFAWorker()
	match := func(re *Regexp, s string) {
		if d := w.get(re, len(s)); d != nil {
			d.find(re, nil, s, 0, true)
		}
	}
	var res []*Regexp
	for i := range 40 {
		res = append(res, MustCompile(fmt.Sprintf(`^[a-z]+\d%d`, i)))
	}
	s := strings.Repeat("some text ", 1000) // all stop at the first space
	turn := func() {
		for _, re := range res {
			match(re, s)
		}
	}
	for range 100 {
		turn()
	}
	if n := testing.AllocsPerRun(100, turn); n > float64(5*len(res)) {
		t.Errorf("%v allocations for %d searches", n, len(res))
	}
	later := MustCompile(`[a-z]+\d`)
	for range 10000 {
		match(later, s[:dfaWarmUp])
	}
	if w.dfas[later.prog] == nil {
		t.Error("no DFA for the only pattern that is still used")
	}
}

// TestDFATooLarge checks that searches for a pattern whose DFA cannot be had do
// not each pay to find that out.
func TestDFATooLarge(t *testing.T) {
	words := func(n int) string {
		var l []string
		for i := range n {
			l = append(l, fmt.Sprintf("%05d", i*7919%100000))
		}
		return "id=(?:" + strings.Join(l, "|") + ")"
	}
	text := strings.Repeat("no number here ", 300)
	for _, tt := range []struct {
		name               string
		words, each, total int
	}{
		{"no memory for one DFA", 200, 8 << 10, dfaTotalLimit},
		{"no memory for what they share", 200, dfaEachLimit, 16 << 10},
	} {
		dropDFAWorkers(t)
		func() {
			defer func(total, each int) {
				dropDFAWorkers(t)
				dfaTotalLimit, dfaEachLimit = total, each
			}(dfaTotalLimit, dfaEachLimit)
			dfaTotalLimit, dfaEachLimit = tt.total, tt.each
			re := MustCompile(words(tt.words))
			// The first searches may try.
			for range 1000 {
				re.FindStringIndex(text)
				re.MatchString(text)
			}
			n := testing.AllocsPerRun(50, func() {
				re.FindStringIndex(text)
				re.MatchString(text)
			})
			if n != 0 {
				t.Errorf("%s: %v allocations for each two searches", tt.name, n)
			}
		}()
	}
}

// TestDFAFreedPatterns checks that a pattern with the address of one that was
// freed seldom gets a DFA for what the two have read together.
func TestDFAFreedPatterns(t *testing.T) {
	dropDFAWorkers(t)
	s := strings.Repeat("some text ", dfaWarmUp/20)
	const patterns = 5000
	early := 0
	for i := range patterns {
		re := MustCompile(`[a-z]+\d`)
		if re.MatchString(s) || re.MatchString(s[:200]) {
			t.Fatal("found a match")
		}
		w := findDFAWorker()
		if w.dfas[re.prog] != nil {
			early++
		}
		putDFAWorker(w)
		if i%10 == 0 {
			runtime.GC()
		}
	}
	if early > patterns/20 {
		t.Errorf("%d of %d patterns got a DFA before they had read enough", early, patterns)
	}
}

// TestDFAWarmStays checks that a pattern stays warm if it never gets a DFA,
// as when there is no room, and so counts at every search.
func TestDFAWarmStays(t *testing.T) {
	p := MustCompile(`[a-z]+\d`).prog
	w := newDFAWorker()
	for range 4 {
		w.warm(p, 1500)
	}
	for h, c := range w.cold {
		if int(c.bytes) > dfaWarmUp {
			t.Errorf("counted %d bytes, more than dfaWarmUp", c.bytes)
			c.bytes = math.MaxInt32 - 2000 // where this leads to
			w.cold[h] = c
		}
	}
	for i := range 4 {
		if !w.warm(p, 1500) {
			t.Fatalf("search %d: the pattern is cold again", i)
		}
	}
}
