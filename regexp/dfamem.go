// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"hash/maphash"
	"regexp/syntax"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"weak"
)

// These are variables so that tests can change them.
var (
	dfaTotalLimit = 16 << 20  // bytes, for all DFAs, in equal shares for the workers
	dfaEachLimit  = 512 << 10 // bytes, for the states of one DFA
	dfaMaxGrowth  = 8         // times that, in a long text

	// A DFA that reads fewer bytes than this for each state it makes is no
	// faster than the other matchers. When its table fills, this many
	// searches go to them, and if that repeats, twice as many each time.
	dfaBytesPerState = 20
	dfaSkip          = 64
	dfaMaxSkip       = 4096

	// Making a DFA again costs as much as the other matchers take for about one
	// byte of text for each of this many bytes that it holds.
	dfaDropCost = 64

	// No more credit than this is kept, in bytes of text.
	dfaMaxCredit = 64 << 10

	// Other matchers read this many bytes for a pattern before it gets a
	// DFA. Making one costs about as much as they take for a few hundred.
	dfaWarmUp = 2 << 10

	// The NFA counts the threads that it runs at each place. So many take as
	// long as the backtracker needs for a byte, and a search with more than the
	// second counts.
	dfaWorkPerByte = 16
	dfaMinWork     = 4 << 10

	// A worker counts for no more patterns than this at a time.
	dfaMaxCold = 4096

	// Workers not used for this many garbage collections are dropped.
	dfaMaxIdle = 10

	// The DFA is not used for shorter texts, where asking for one takes too
	// large a part of the time. The second is for when groups are wanted,
	// which needs another matcher too, and for whether there is a match of a
	// pattern with a prefix, which the other matchers find as fast.
	dfaMinText  = 16
	dfaMinTwice = 40

	// Those lengths are for a program of this many instructions. The other
	// matchers take longer for a larger one, so a shorter text is enough.
	dfaSmallProg = 16

	// When a match is at least half the text, the backtracker reads most of the
	// text again to find the groups. Up to this many searches for groups then
	// go straight to it.
	dfaMaxSkipGroups = 64

	// When the last match began after fewer bytes than this, the backtracker
	// looks for the next match with groups, if the program has no more
	// instructions than the second.
	dfaNear     = 8
	dfaNearProg = 32
)

// dfaBytesPerInst is about what a pattern's DFAs share for each instruction of
// its program, the program itself included.
const dfaBytesPerInst = 64

// dfaBytesInSets is what a worker's sets take for each instruction.
const dfaBytesInSets = 16

// A dfaWorker holds a DFA for each of many patterns. A search borrows a worker
// and has it to itself, so it needs no locks. There are about as many workers
// as searches that run at the same moment, not one for each goroutine.
type dfaWorker struct {
	_    [128]byte   // each search writes here, so keep off the cache lines of others
	busy atomic.Bool // borrowed. The other fields belong to who sets it.

	dfas map[*syntax.Prog]*dfa
	last *dfa                 // the one used last
	cold map[uint64]coldCount // for patterns without a DFA, by their hash

	// Used by all its DFAs to make a state, so as large as the largest program.
	set, after threadSet

	idle  int  // garbage collections since it was last used
	used  int  // bytes held
	share int  // bytes that it may hold
	full  bool // there was no room for something

	// What the DFAs have read since all were last dropped, less what making them
	// again costs. If it is not enough, patterns that find no room are left to the
	// other matchers. Otherwise patterns used in turn would drop each other's
	// DFAs at every search.
	credit int
	_      [128]byte
}

// A coldCount counts the bytes that other matchers read for a pattern.
type coldCount struct {
	bytes int32
	prog  uint32 // tells which pattern, once bytes is half of dfaWarmUp
}

// dfaWorkers finds an idle worker. The pool is fast, as each processor has a
// place of its own in it, but it forgets workers when garbage is collected, and
// a search does not always find those of other processors. Then the list finds
// them, so that their DFAs are not made again. A worker can be in the pool more
// than once.
var dfaWorkers struct {
	pool  sync.Pool
	count atomic.Int64 // len(list)
	mu    sync.Mutex
	list  []*dfaWorker
}

func getDFAWorker() *dfaWorker {
	w, _ := dfaWorkers.pool.Get().(*dfaWorker)
	if w == nil || !w.busy.CompareAndSwap(false, true) {
		w = findDFAWorker()
	}
	w.idle = 0
	return w
}

func putDFAWorker(w *dfaWorker) {
	w.busy.Store(false)
	dfaWorkers.pool.Put(w)
}

// again returns w, which the caller gave back a moment ago, or another worker if
// somebody else has it now.
func (w *dfaWorker) again() *dfaWorker {
	if !w.busy.CompareAndSwap(false, true) {
		return getDFAWorker()
	}
	w.idle = 0
	return w
}

// findDFAWorker returns an idle worker from the list, or a new one.
func findDFAWorker() *dfaWorker {
	dfaWorkers.mu.Lock()
	defer dfaWorkers.mu.Unlock()
	for _, w := range dfaWorkers.list {
		if w.busy.CompareAndSwap(false, true) {
			return w
		}
	}
	if len(dfaWorkers.list) == 0 {
		afterCollection(ageDFAWorkers)
	}
	w := newDFAWorker()
	w.busy.Store(true)
	dfaWorkers.list = append(dfaWorkers.list, w)
	dfaWorkers.count.Add(1)
	return w
}

func newDFAWorker() *dfaWorker {
	return &dfaWorker{
		dfas: make(map[*syntax.Prog]*dfa),
		cold: make(map[uint64]coldCount),
	}
}

// afterCollection calls f in a goroutine after the next garbage collection.
func afterCollection(f func()) {
	// Not a tiny object, which could share its block with a live one.
	runtime.AddCleanup(new([4]uint64), func(f func()) { f() }, f)
}

// ageDFAWorkers drops the workers that no search has used for some time, with
// all their memory. It runs after each garbage collection while there are any.
func ageDFAWorkers() {
	dfaWorkers.mu.Lock()
	defer dfaWorkers.mu.Unlock()
	dfaWorkers.list = slices.DeleteFunc(dfaWorkers.list, func(w *dfaWorker) bool {
		if !w.busy.CompareAndSwap(false, true) {
			return false
		}
		w.idle++
		if w.idle > dfaMaxIdle {
			return true // still busy, so that nobody takes it from the pool
		}
		w.busy.Store(false)
		return false
	})
	dfaWorkers.count.Store(int64(len(dfaWorkers.list)))
	if len(dfaWorkers.list) > 0 {
		afterCollection(ageDFAWorkers)
	}
}

// get returns the DFAs with which to search n bytes for re, or nil if another
// matcher should do it.
func (w *dfaWorker) get(re *Regexp, n int) *dfa {
	if re.cond&syntax.EmptyBeginText == 0 {
		// So that patterns no longer used are dropped in the end. An anchored
		// search may stop at once, and shows no need for more DFAs.
		w.earn(1 + n/256)
	}
	share := dfaTotalLimit / int(max(1, dfaWorkers.count.Load()))
	if w.full && w.credit >= 0 || share < w.share && w.used > share {
		w.drop()
	}
	w.share = share
	if w.last != nil && w.last.prog == re.prog {
		return w.last
	}
	d := w.dfas[re.prog]
	if d == nil {
		insts := len(re.prog.Inst)
		if !w.warm(re.prog, n) || !w.makeSets(insts) || !w.hasRoom(dfaBytesPerInst*insts) {
			return nil
		}
		d = newDFA(re, w, nil)
		w.dfas[re.prog] = d
	}
	w.last = d
	return d
}

// makeSets makes w's sets large enough for n instructions.
func (w *dfaWorker) makeSets(n int) bool {
	more := n - len(w.set.sparse)
	if more <= 0 {
		return true
	}
	if !w.reserve(dfaBytesInSets * more) {
		return false
	}
	w.set.init(n)
	w.after.init(n)
	return true
}

// hasRoom reports whether w can hold n bytes more. If it could after dropping
// all that it has, it remembers that.
func (w *dfaWorker) hasRoom(n int) bool {
	w.full = w.full || w.used+n > w.share && n <= w.share
	return w.used+n <= w.share
}

// reserve counts n bytes more, if there is room.
func (w *dfaWorker) reserve(n int) bool {
	if !w.hasRoom(n) {
		return false
	}
	w.used += n
	return true
}

// earn counts n bytes of text towards dropping all DFAs.
func (w *dfaWorker) earn(n int) { w.credit = min(w.credit+n, dfaMaxCredit) }

// drop drops all DFAs.
func (w *dfaWorker) drop() {
	w.credit -= w.used / dfaDropCost
	clear(w.dfas)
	clear(w.cold) // a pattern no longer used should not get a DFA again
	w.last, w.used, w.full = nil, 0, false
	w.set, w.after = threadSet{}, threadSet{}
}

var coldSeed = maphash.MakeSeed()

// warm counts n more bytes that other matchers read for p, and reports whether
// they are enough. Making a DFA for a pattern that is used once would be a waste.
// There is no place for the count in a Regexp, which must not change when it is
// used.
func (w *dfaWorker) warm(p *syntax.Prog, n int) bool {
	// A hash of the address does not keep the pattern alive. But a new pattern
	// can get the address of an old one, and the two must not add up to enough
	// for a DFA. A weak pointer tells them apart. Making one takes too long to do
	// it for every pattern, so that waits until half of the bytes are read.
	//
	// It is not certain: the map keeps only a hash of the weak pointer, so that
	// the garbage collector has no pointers to follow there, and a new weak
	// pointer can be equal to one that was freed. Then a DFA comes too early,
	// which changes no result.
	h := maphash.Comparable(coldSeed, p)
	c := w.cold[h]
	c.bytes = int32(min(int(c.bytes)+min(n, dfaWarmUp), dfaWarmUp)) // no more, as it could overflow
	if int(c.bytes) >= dfaWarmUp/2 && n < dfaWarmUp {
		if now := uint32(maphash.Comparable(coldSeed, weak.Make(p))) | 1; c.prog != now {
			if c.prog != 0 {
				c.bytes = int32(n) // some were for another pattern
			}
			c = coldCount{min(c.bytes, int32(dfaWarmUp-1)), now}
		}
	}
	if len(w.cold) >= dfaMaxCold {
		clear(w.cold)
	}
	w.cold[h] = c
	return int(c.bytes) >= dfaWarmUp
}

// findDFA returns the place of the match that Go prefers of those that start at
// pos or later. If ncap is 0 it only says whether there is one, and if it is more
// than 2 another matcher will read the match again.
func (re *Regexp) findDFA(w *dfaWorker, b []byte, s string, pos, ncap int) (result dfaResult, start, end int) {
	if re.prefix != "" && re.cond&syntax.EmptyBeginText == 0 && !re.atEnd {
		// Where there is no prefix there is no need for a DFA.
		if b != nil {
			pos = indexWord(b, pos, re.prefix, int(re.prefixRare))
		} else {
			pos = indexWord(s, pos, re.prefix, int(re.prefixRare))
		}
		if pos < 0 {
			return dfaNoMatch, 0, 0
		}
	}
	if w == nil {
		w = getDFAWorker()
		defer putDFAWorker(w)
	}
	n := len(b) + len(s) - pos
	d := w.get(re, n)
	if d == nil {
		return dfaGaveUp, 0, 0
	}
	if ncap <= 2 {
		return d.find(re, b, s, pos, ncap == 0)
	}
	if d.skipGroups > 0 {
		d.skipGroups--
		return dfaGaveUp, 0, 0
	}
	result, start, end = d.find(re, b, s, pos, false)
	// Long matches tend to come in runs.
	if result == dfaMatch && 2*(end-start) >= n && len(b)+len(s) < re.maxBitStateLen {
		d.groupsWait = min(2*d.groupsWait+1, dfaMaxSkipGroups)
	} else {
		d.groupsWait = 0
	}
	d.skipGroups = d.groupsWait
	return result, start, end
}

// resting reports whether to leave a search to other matchers, and counts it.
func (d *dfa) resting() bool {
	if d.skip == 0 {
		return false
	}
	d.skip--
	return true
}

// find returns the match in the text from pos on that Go prefers. If any is set
// it only says whether there is one.
func (d *dfa) find(re *Regexp, b []byte, s string, pos int, any bool) (result dfaResult, start, end int) {
	// Without the start, the end is no use.
	if (!any || re.atEnd) && d.starts != nil && d.starts.resting() || d.resting() {
		return dfaGaveUp, 0, 0
	}
	if re.atEnd {
		result, start, end = dfaMatch, pos, len(b)+len(s) // if there is a start
	} else {
		if b != nil {
			result, start, end = searchEnd(d, b, pos, any)
		} else {
			result, start, end = searchEnd(d, s, pos, any)
		}
		if result != dfaMatch || any || d.anchored || start == end {
			return result, start, end
		}
	}
	if d.starts == nil {
		if !d.worker.hasRoom(dfaBytesPerInst * len(d.prog.Inst)) {
			return dfaGaveUp, 0, 0
		}
		d.starts = newDFA(re, d.worker, d)
	}
	if b != nil {
		result, start = searchStart(d.starts, b, start, end)
	} else {
		result, start = searchStart(d.starts, s, start, end)
	}
	return result, start, end
}
