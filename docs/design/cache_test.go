// Package design times ways to find a pattern's DFA cache. docs/design.md has the results and what we chose.
package design

import (
	"fmt"
	"hash/maphash"
	"regexp"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"weak"
)

// A pattern stands for a Regexp. The hash is made from the expression, so two
// patterns with one expression are still deeply equal.
type pattern struct {
	expr string
	hash uint32
	prog *[8]uint64 // stands for *syntax.Prog
}

type cache struct {
	pat   *[8]uint64
	expr  string
	state [64]byte
	next  atomic.Pointer[cache]
}

func newCache(p *pattern) *cache { return &cache{pat: p.prog, expr: p.expr} }

type store interface {
	get(p *pattern) (*cache, any)
	put(p *pattern, c *cache, token any)
}

// oneLock is a map and a list of idle caches for each pattern, under one lock.
type oneLock struct {
	mu   sync.Mutex
	idle map[*[8]uint64][]*cache
}

func (s *oneLock) get(p *pattern) (*cache, any) {
	s.mu.Lock()
	l := s.idle[p.prog]
	if len(l) == 0 {
		s.mu.Unlock()
		return newCache(p), nil
	}
	c := l[len(l)-1]
	s.idle[p.prog] = l[:len(l)-1]
	s.mu.Unlock()
	return c, nil
}

func (s *oneLock) put(p *pattern, c *cache, _ any) {
	s.mu.Lock()
	s.idle[p.prog] = append(s.idle[p.prog], c)
	s.mu.Unlock()
}

// poolEach is a pool for each pattern, found by a weak pointer to its program,
// which is close to what CL 848107 does without unsafe.
type poolEach struct{ m sync.Map }

func (s *poolEach) get(p *pattern) (*cache, any) {
	k := weak.Make(p.prog)
	v, ok := s.m.Load(k)
	if !ok {
		v, ok = s.m.LoadOrStore(k, new(sync.Pool))
		if !ok {
			runtime.AddCleanup(p.prog, func(k weak.Pointer[[8]uint64]) { s.m.Delete(k) }, k)
		}
	}
	pool := v.(*sync.Pool)
	if c, _ := pool.Get().(*cache); c != nil {
		return c, pool
	}
	return newCache(p), pool
}

func (s *poolEach) put(_ *pattern, c *cache, token any) { token.(*sync.Pool).Put(c) }

// slots is a table of idle caches, taken and returned with atomic operations.
type slots struct{ t [4096]atomic.Pointer[cache] }

func (s *slots) get(p *pattern) (*cache, any) {
	for i := range uint32(8) {
		slot := &s.t[(p.hash+i)%4096]
		if c := slot.Load(); c != nil && c.pat == p.prog && slot.CompareAndSwap(c, nil) {
			return c, nil
		}
	}
	return newCache(p), nil
}

func (s *slots) put(p *pattern, c *cache, _ any) {
	for i := range uint32(8) {
		if slot := &s.t[(p.hash+i)%4096]; slot.Load() == nil && slot.CompareAndSwap(nil, c) {
			return
		}
	}
}

// workers is one pool of workers. Each has its own map of caches, which needs
// no lock while a search has the worker.
type workers struct{ pool sync.Pool }

type worker struct {
	last *cache
	m    map[uint32]*cache
}

func (s *workers) get(p *pattern) (*cache, any) {
	w, _ := s.pool.Get().(*worker)
	if w == nil {
		w = &worker{m: map[uint32]*cache{}}
	}
	if c := w.last; c != nil && c.pat == p.prog {
		return c, w
	}
	c := w.m[p.hash]
	if c == nil || c.pat != p.prog && c.expr != p.expr {
		c = newCache(p)
		w.m[p.hash] = c
	}
	w.last = c
	return c, w
}

func (s *workers) put(_ *pattern, _ *cache, token any) { s.pool.Put(token) }

// listed is workers with a list of them all. When the pool has none, an idle
// one from the list is taken before a new one is made.
type listed struct {
	pool sync.Pool
	mu   sync.Mutex
	list []*listedWorker
}

type listedWorker struct {
	busy atomic.Bool
	last *cache
	m    map[*[8]uint64]*cache
}

func (s *listed) worker() *listedWorker {
	if w, _ := s.pool.Get().(*listedWorker); w != nil && w.busy.CompareAndSwap(false, true) {
		return w
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.list {
		if w.busy.CompareAndSwap(false, true) {
			return w
		}
	}
	w := &listedWorker{m: map[*[8]uint64]*cache{}}
	w.busy.Store(true)
	s.list = append(s.list, w)
	return w
}

func (s *listed) get(p *pattern) (*cache, any) {
	w := s.worker()
	if c := w.last; c != nil && c.pat == p.prog {
		return c, w
	}
	c := w.m[p.prog]
	if c == nil {
		c = newCache(p)
		w.m[p.prog] = c
	}
	w.last = c
	return c, w
}

func (s *listed) put(_ *pattern, _ *cache, token any) {
	w := token.(*listedWorker)
	w.busy.Store(false)
	s.pool.Put(w)
}

var stores = []struct {
	name string
	make func() store
}{
	{"OneLock", func() store { return &oneLock{idle: map[*[8]uint64][]*cache{}} }},
	{"PoolEach", func() store { return new(poolEach) }},
	{"Slots", func() store { return new(slots) }},
	{"Workers", func() store { return new(workers) }},
	{"Listed", func() store { return new(listed) }},
}

func patterns(n int) []*pattern {
	seed := maphash.MakeSeed()
	var ps []*pattern
	for i := range n {
		e := fmt.Sprintf("(foo|bar)[a-z]+%d", i)
		ps = append(ps, &pattern{e, uint32(maphash.String(seed, e)), new([8]uint64)})
	}
	return ps
}

func BenchmarkBorrow(b *testing.B) {
	for _, st := range stores {
		for _, n := range []int{1, 221} {
			b.Run(fmt.Sprintf("%s/patterns=%d", st.name, n), func(b *testing.B) {
				s, ps := st.make(), patterns(n)
				b.RunParallel(func(pb *testing.PB) {
					for i := 0; pb.Next(); i++ {
						p := ps[i%n]
						c, t := s.get(p)
						c.state[i&63]++
						s.put(p, c, t)
					}
				})
			})
		}
	}
}

// BenchmarkHash is what a hash of the expression adds to Compile.
func BenchmarkHash(b *testing.B) {
	const expr = `(?i)\b(AKIA[0-9A-Z]{16})\b`
	b.Run("FNV", func(b *testing.B) {
		for b.Loop() {
			h := uint32(2166136261)
			for i := range len(expr) {
				h = (h ^ uint32(expr[i])) * 16777619
			}
			sink = h
		}
	})
	b.Run("Compile", func(b *testing.B) {
		for b.Loop() {
			regexp.MustCompile(expr)
		}
	})
}

var sink uint32

// TestAfterCollections counts the caches made again when garbage is collected
// between rounds of 221 patterns, and those alive at once with 100 goroutines.
func TestAfterCollections(t *testing.T) {
	for _, st := range stores {
		s, ps := st.make(), patterns(221)
		var made int
		for round := range 10 {
			for _, p := range ps {
				c, tok := s.get(p)
				if c.state[0] == 0 {
					made++
				}
				c.state[0] = 1
				s.put(p, c, tok)
			}
			if round < 9 {
				runtime.GC()
				if round%2 == 1 {
					runtime.GC()
				}
			}
		}
		s = st.make()
		var many atomic.Int64
		var wg sync.WaitGroup
		for range 100 {
			wg.Go(func() {
				for range 20 {
					for _, p := range ps {
						c, tok := s.get(p)
						if c.state[0] == 0 {
							many.Add(1)
						}
						c.state[0] = 1
						for i := range 2000 { // a search of about 2 microseconds
							c.state[1+i%63]++
						}
						s.put(p, c, tok)
					}
				}
			})
		}
		wg.Wait()
		t.Logf("%-9s %5d caches made in 10 rounds of 221 patterns with collections between; %5d with 100 goroutines", st.name, made, many.Load())
	}
}
