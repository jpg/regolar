// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"regexp/syntax"
	"slices"
	"unicode/utf8"
)

// A dfa runs all the threads of the NFA as one state, which it looks up in a
// table, so it reads each rune once. It makes a state when a search first meets
// it. It says where the match ends that Go prefers, or with edges, when it reads
// backwards from there, where that match starts.
type dfa struct {
	_        [128]byte
	prog     *syntax.Prog
	anchored bool        // a match can only start at the start of the text
	asks     []bool      // whether each instruction leads to an assertion without reading a rune
	prefix   string      // every match starts with it, if d is not anchored
	rare     int         // the place of its rarest byte
	need     *neededWord // a word in every match, if there is no prefix, or nil
	gain     int         // bytes that need has saved lately
	worker   *dfaWorker
	classes  *runeClasses // shared with starts
	edges    *reversed    // the program's edges backwards, or nil
	starts   *dfa         // the DFA that reads backwards, or nil
	stride   uint32       // columns of the table: one for each class, then the edges

	// A state is named by the index of its row, so that finding the next
	// state takes one addition. Row 0 is not used: a next state of 0 is
	// not known yet.
	next   []uint32
	jump   uint32 // names up to this one need care in the search loop
	start  [4]uint32
	states []dfaState // one for each row
	pcs    []uint32   // the threads of all states

	// index has each state at its hash, modulo the length, or at the first free
	// place after that. It is at most half full.
	index []uint32

	base  int // bytes held besides the states
	used  int // bytes that the states need
	size  int // bytes counted by worker
	limit int // bytes for states
	read  int // bytes read since the table was last empty
	skip  int // searches to leave to other matchers
	rest  int // the last value given to skip, if the table was no use since

	skipGroups int // searches for groups to leave to other matchers
	groupsWait int // the last value given to skipGroups
	_          [128]byte
}

// A dfaState has the threads pcs[start:end], and the context before the next rune.
// It has them as they were after the last rune, before following what needs no
// rune. They are in Go's order of preference. If searching is set in the context,
// the last is the thread that starts here, which is left out.
type dfaState struct{ context, start, end, hash uint32 }

// The first rows of the table.
const (
	unknownRow = iota
	deadRow    // no match, whatever follows
	firstRow   // if there is a prefix, no match has begun
)

// A match often shows only when the next rune is known, because of assertions.
// So it is a flag on the step to the next state: there is a match up to the place
// before the rune just read.
const hit = 1 << 31

// The table's last columns are for the edge of the text to search. Behind it is
// the end of the whole text or, backwards, a rune of one of the contexts.

// A context is what comes before a rune, as far as assertions can tell.
const (
	textStart = iota
	afterLine
	afterWord
	afterOther

	searching = 1 << 2 // a match may still start later
)

var contextRune = [...]rune{textStart: -1, afterLine: '\n', afterWord: 'a', afterOther: ' '}

func contextOf(r rune) uint32 {
	switch {
	case r == '\n':
		return afterLine
	case syntax.IsWordChar(r):
		return afterWord
	}
	return afterOther
}

// A dfaResult is what a DFA says of a text.
type dfaResult int

const (
	dfaGaveUp dfaResult = iota
	dfaNoMatch
	dfaMatch
)

// A threadSet is a set of program counters, as in the NFA's queue.
type threadSet struct {
	sparse []uint32
	dense  []uint32
}

func (s *threadSet) init(n int) {
	s.sparse = slices.Grow(s.sparse[:0], n)[:n]
	s.dense = slices.Grow(s.dense[:0], n)
}

// add adds pc and reports whether it is new.
func (s *threadSet) add(pc uint32) bool {
	if j := s.sparse[pc]; int(j) < len(s.dense) && s.dense[j] == pc {
		return false
	}
	s.sparse[pc] = uint32(len(s.dense))
	s.dense = append(s.dense, pc)
	return true
}

// asks returns whether each instruction of p leads to an assertion without
// reading a rune.
func asks(p *syntax.Prog) []bool {
	asks := make([]bool, len(p.Inst))
	// An instruction mostly comes soon after those that it leads to, or before
	// them, so a few rounds in both directions are enough.
	for more := true; more; {
		more = false
		look := func(i int) {
			inst := &p.Inst[i]
			if asks[i] || readsRune(inst) || inst.Op == syntax.InstMatch || inst.Op == syntax.InstFail {
				return
			}
			alt := inst.Op == syntax.InstAlt || inst.Op == syntax.InstAltMatch
			if inst.Op == syntax.InstEmptyWidth || asks[inst.Out] || alt && asks[inst.Arg] {
				asks[i], more = true, true
			}
		}
		for i := range p.Inst {
			look(i)
		}
		for i := range p.Inst {
			look(len(p.Inst) - 1 - i)
		}
	}
	return asks
}

// newDFA returns a DFA for re. It reads backwards if forward is given.
func newDFA(re *Regexp, w *dfaWorker, forward *dfa) *dfa {
	d := &dfa{prog: re.prog, worker: w}
	d.anchored = re.cond&syntax.EmptyBeginText != 0
	d.jump = deadRow
	if forward != nil {
		d.classes = forward.classes
		d.edges = reverse(re.prog)
		d.asks = forward.asks
		d.stride = uint32(len(d.classes.rep) + len(contextRune))
		d.base = 512 + d.edges.size()
	} else {
		d.classes = new(runeClasses)
		d.classes.init(re.prog)
		d.stride = uint32(len(d.classes.rep)) + 1
		// The program too, since d may be all that keeps it.
		d.asks = asks(re.prog)
		d.base = 1024 + 41*len(re.prog.Inst) + d.classes.size()
		if re.prefix != "" && !d.anchored {
			d.prefix, d.rare = re.prefix, int(re.prefixRare)
			d.jump = firstRow
		} else if !d.anchored && !d.asks[re.prog.Start] {
			if d.need = findNeeded(re.prog, &w.set); d.need != nil {
				d.base += 256
				d.jump = firstRow
			}
		}
	}
	d.jump *= d.stride
	d.base += firstRow * 2 * 4 * int(d.stride+8)
	d.size, d.limit = d.base, dfaEachLimit
	w.used += d.size
	d.clear()
	return d
}

// clear forgets all states and keeps their memory.
func (d *dfa) clear() {
	d.next = addZeros(d.next[:0], int(firstRow*d.stride))
	d.states = addZeros(d.states[:0], firstRow)
	d.pcs = d.pcs[:0]
	clear(d.index)
	d.start = [4]uint32{}
	d.used, d.read = 0, 0
	if d.jump > deadRow*d.stride {
		// Every match starts with a rune, so this state is the same in
		// every context, and it gets the first row. If there is no room
		// for it, there is none for others.
		d.row(afterOther|searching, nil)
	}
}

// addZeros adds n zeros to s.
func addZeros[T any](s []T, n int) []T {
	s = slices.Grow(s, n)[:len(s)+n]
	clear(s[len(s)-n:])
	return s
}

// hasRead counts n more bytes that d has read.
func (d *dfa) hasRead(n int) {
	d.read += n
	d.worker.earn(n)
}

// follow adds pc to set with all that it leads to without reading a rune, where
// cond says which assertions hold. It reports whether the program matches here.
// Then it may stop early.
func (d *dfa) follow(set *threadSet, pc uint32, cond syntax.EmptyOp) (matched bool) {
	for set.add(pc) {
		inst := &d.prog.Inst[pc]
		switch inst.Op {
		case syntax.InstMatch:
			return true
		case syntax.InstAlt, syntax.InstAltMatch:
			if d.follow(set, inst.Out, cond) {
				return true
			}
			pc = inst.Arg
		case syntax.InstCapture, syntax.InstNop:
			pc = inst.Out
		case syntax.InstEmptyWidth:
			if syntax.EmptyOp(inst.Arg)&^cond != 0 {
				return false
			}
			pc = inst.Out
		default:
			return false
		}
	}
	return false
}

// startIn returns the state in which a search starts in this context, and makes
// room for it if the table is full. It returns 0 if there is none.
func (d *dfa) startIn(context uint32) uint32 {
	for range 2 {
		if d.start[context] == unknownRow {
			switch {
			case d.edges != nil:
				d.start[context] = d.row(context, d.edges.matches)
			case d.anchored:
				d.start[context] = d.row(context, []uint32{uint32(d.prog.Start)})
			default:
				d.start[context] = d.row(context|searching, nil)
			}
		}
		if d.start[context] != unknownRow {
			break
		}
		d.clear()
	}
	return d.start[context]
}

// step finds the state that follows from when a rune of this class is read, and
// puts it into the table. It returns 0 if there is no room.
func (d *dfa) step(from, class uint32) uint32 {
	r, edge := rune(-1), int(class) >= len(d.classes.rep)
	if !edge {
		r = d.classes.rep[class]
	} else if d.edges != nil {
		r = contextRune[int(class)-len(d.classes.rep)]
	}
	s := d.states[from/d.stride]
	set, after := &d.worker.set, &d.worker.after
	set.dense, after.dense = set.dense[:0], after.dense[:0]
	flags := s.context & searching
	// Both runes around this place are known, so it is known which assertions hold.
	var matched bool
	if other := contextRune[s.context&^searching]; d.edges != nil {
		matched = d.stepBack(d.pcs[s.start:s.end], r, edge, syntax.EmptyOpContext(r, other))
	} else {
		cond := syntax.EmptyOpContext(other, r)
		for _, pc := range d.pcs[s.start:s.end] {
			matched = matched || d.follow(set, pc, cond)
		}
		if flags != 0 {
			matched = matched || d.follow(set, uint32(d.prog.Start), cond)
		}
		if matched {
			flags = 0 // the threads left are for matches that Go likes better
		}
		for _, pc := range set.dense {
			if inst := &d.prog.Inst[pc]; r >= 0 && readsRune(inst) && inst.MatchRune(r) {
				after.add(inst.Out)
			}
		}
	}
	next := deadRow * d.stride
	if !edge {
		if next = d.row(contextOf(r)|flags, after.dense); next == unknownRow {
			return unknownRow
		}
	}
	if matched {
		next |= hit
	}
	d.next[from+class] = next
	return next
}

// readsRune reports whether inst waits for a rune.
func readsRune(inst *syntax.Inst) bool {
	switch inst.Op {
	case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
		return true
	}
	return false
}

// row returns the state with these threads and context, which it makes if it is
// new, or 0 if there is no room.
func (d *dfa) row(context uint32, threads []uint32) uint32 {
	if len(threads) == 0 && context&searching == 0 {
		return deadRow * d.stride
	}
	// The edges to the left of a place may ask when those to its right do not.
	ask := d.edges != nil && slices.Contains(d.asks, true) || context&searching != 0 && d.asks[d.prog.Start]
	for _, pc := range threads {
		ask = ask || d.asks[pc]
	}
	if !ask {
		context = context&searching | afterOther // which makes no difference
	}
	h := context
	for _, pc := range threads {
		h = (h ^ pc) * 0x9E3779B1
		h ^= h >> 15
	}
	if 2*len(d.states) >= len(d.index) {
		d.index = make([]uint32, max(16, 2*len(d.index)))
		for n := firstRow; n < len(d.states); n++ {
			i := d.states[n].hash & uint32(len(d.index)-1)
			for d.index[i] != 0 {
				i = (i + 1) & uint32(len(d.index)-1)
			}
			d.index[i] = uint32(n) * d.stride
		}
	}
	mask := uint32(len(d.index) - 1)
	i := h & mask
	for ; d.index[i] != 0; i = (i + 1) & mask {
		st := d.index[i]
		if s := d.states[st/d.stride]; s.hash == h && s.context == context && slices.Equal(d.pcs[s.start:s.end], threads) {
			return st
		}
	}
	// The slices and the index may hold twice what is used.
	used := d.used + 2*4*(int(d.stride)+len(threads)+8)
	if more := d.base + used - d.size; more > 0 {
		if used > d.limit || !d.worker.reserve(more) {
			return 0
		}
		d.size += more
	}
	d.used = used
	st := uint32(len(d.next))
	d.index[i] = st
	d.next = addZeros(d.next, int(d.stride))
	start := uint32(len(d.pcs))
	d.pcs = append(d.pcs, threads...)
	d.states = append(d.states, dfaState{context, start, uint32(len(d.pcs)), h})
	return st
}

// makeRoom clears the table when it is full, and returns the new name of state
// st. It returns 0 if the search should go to another matcher instead: the DFA
// makes states so fast that it is no use, or there is no room at all. If much of
// the text is left, it makes the table larger instead.
func (d *dfa) makeRoom(st uint32, read, left int) uint32 {
	d.worker.earn(read)
	if left >= d.limit && d.limit < dfaMaxGrowth*dfaEachLimit && d.worker.used+d.limit <= d.worker.share {
		// Other matchers take longer for what is left than making as many
		// states again does.
		d.limit *= 2
		d.read += read
		return st
	}
	if d.read+read < len(d.states)*dfaBytesPerState {
		// Each time in a row the rest is longer, as making large states can
		// take as long as hundreds of searches.
		d.skip = max(dfaSkip, min(2*d.rest, dfaMaxSkip))
		d.rest = d.skip
		d.clear()
		return 0
	}
	d.rest = 0
	s := d.states[st/d.stride]
	threads := append(d.worker.set.dense[:0], d.pcs[s.start:s.end]...)
	d.clear()
	return d.row(s.context, threads)
}

// contextBefore returns the context of the place i in s, from what is before it.
func contextBefore[T string | []byte](s T, i int) uint32 {
	if i == 0 {
		return textStart
	}
	return contextOf(rune(s[i-1])) // no byte of a longer rune is a word character
}

// searchEnd returns where the match ends that Go prefers of those in s that
// start at pos or later. It cannot say where that match starts, but it does say
// from where on. If any is set it stops at the first match that it meets, which
// only says that there is one.
func searchEnd[T string | []byte](d *dfa, s T, pos int, any bool) (result dfaResult, from, end int) {
	st := d.startIn(contextBefore(s, pos))
	if st == unknownRow {
		return dfaGaveUp, pos, pos
	}
	i, begin := pos, pos
	from, end = pos, -1
	dead := deadRow * d.stride
	if st == dead {
		return dfaNoMatch, pos, pos
	}

	word := -1 // the needed word, if the search has jumped to where a match with it may start
	next, jump, ascii := d.next, d.jump, &d.classes.ascii
	for i < len(s) {
		class, width := uint32(0), 1
		if c := s[i]; c < utf8.RuneSelf {
			class = uint32(ascii[c])
		} else if c < 0xE0 && c >= 0xC2 && i+1 < len(s) && s[i+1]&0xC0 == 0x80 {
			class, width = d.classes.of(rune(c&0x1F)<<6|rune(s[i+1]&0x3F)), 2
		} else if c > 0xE0 && c < 0xF0 && c != 0xED && i+2 < len(s) && s[i+1]&0xC0 == 0x80 && s[i+2]&0xC0 == 0x80 {
			class, width = d.classes.of(rune(c&0x0F)<<12|rune(s[i+1]&0x3F)<<6|rune(s[i+2]&0x3F)), 3
		} else {
			var b [utf8.UTFMax]byte
			var r rune
			r, width = utf8.DecodeRune(b[:copy(b[:], s[i:])])
			class = d.classes.of(r)
		}
		to := next[st+class]
		step := to
		if int32(to) <= int32(jump) { // or hit is set
			if to == unknownRow {
				to = d.step(st, class)
				if to == unknownRow {
					if st = d.makeRoom(st, i-begin, len(s)-i); st == unknownRow {
						return dfaGaveUp, from, i
					}
					begin = i
					next = d.next
					continue
				}
				next = d.next
			}
			step = to
			if to&hit != 0 {
				end = i
				if any {
					d.hasRead(i - begin)
					return dfaMatch, from, end
				}
				to &^= hit
			}
			switch to {
			case dead:
				d.hasRead(i - begin)
				if end < 0 {
					return dfaNoMatch, from, i
				}
				return dfaMatch, from, end
			case jump:
				j := i + width
				if d.need != nil {
					if j <= word {
						break // so that no text is read more than three times
					}
					if j, word = indexNeeded(s, j, d.need); j >= 0 {
						d.gain = min(d.gain+j-(i+width)-(word-j)-48, 1<<12)
						if d.gain < -1<<12 {
							d.need = nil
							d.jump, jump = dead, dead
						}
					}
				} else {
					j = indexWord(s, i+width, d.prefix, d.rare)
				}
				if j < 0 {
					d.hasRead(i - begin)
					return dfaNoMatch, from, len(s)
				}
				begin += j - (i + width) // not read
				st, i, from = to, j, j
				continue
			}
		}
		i += width
		if to == st && to != jump && i+1 < len(s) && s[i] < utf8.RuneSelf && next[st+uint32(ascii[s[i]])] == step {
			// Text often keeps a state for long, as when no match has begun.
			// Then no lookup waits for the last one, and this loop is faster.
			for i++; i < len(s) && s[i] < utf8.RuneSelf && next[st+uint32(ascii[s[i]])] == step; {
				i++
			}
			if step&hit != 0 {
				end = i - 1
			}
		}
		st = to
	}
	d.hasRead(i - begin)
	edge := uint32(len(d.classes.rep))
	to := next[st+edge]
	if to == unknownRow {
		to = d.step(st, edge) // makes no state, so there is room
	}
	if to&hit != 0 {
		end = i
	}
	if end < 0 {
		return dfaNoMatch, from, i
	}
	return dfaMatch, from, end
}
