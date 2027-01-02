# Go's Regex situation: a way forward

By John Philip Green, 2 January 2027

Go's regex runs about 17x slower than Rust's, and about 7x slower than RE2 in C++. That's the middle result of about 200 search tests in [rebar](https://github.com/BurntSushi/rebar) on my dev machine

I have a dream that Go could have world class regex performance. I have been chipping away at this for over a year, and over the holidays finally brought it together

## This dream has been shared by many, for over a decade

Most of them were after the two things Rust has and Go currently does not. One is a lazy DFA, which reads each character once, however complicated the pattern is. The other is SIMD, which looks for words 16 bytes or more at a time

- **2015:** Michael Matloob [ported RE2's DFA to Go](https://github.com/golang/go/issues/11646). Russ Cox, who wrote both RE2 and Go's regexp, was OK with it if its memory had a limit and got reused. It went [on the back burner](https://go-review.googlesource.com/c/go/+/12081) in 2016, and the issue is still open
- **2017:** Sylvain Zimmer [proposed a faster matcher](https://github.com/golang/go/issues/21463) for patterns of a fixed length, then sent Go some smaller speedups. [One got in](https://go-review.googlesource.com/c/go/+/171023), others are still waiting
- **2021:** Bryan Boreham's speedups went into [Grafana's fork](https://github.com/grafana/regexp), which is Go's regexp with extra shortcuts. Loki, Mimir and Zoekt run on it. Go took two of Bryan's changes, and four are still open
- **2022:** [go-re2](https://github.com/wasilibs/go-re2) took another road and packaged RE2 itself for Go, with WebAssembly. gitleaks, TruffleHog and CrowdSec use it
- **2025:** Andrey Kolkov's [coregex](https://github.com/coregx/coregex) brought the design of Rust's engine to Go, with a lazy DFA and SIMD. Its [proposal to Go](https://github.com/golang/go/issues/76818) was closed the same day, because it had no users yet
- **October 2026:** Alexandre Daubois sent Go [a lazy DFA](https://go-review.googlesource.com/c/go/+/848107) that cuts the time of Go's own regexp benchmarks by 63% on an M4. No reviewer has answered yet
- **December 2026:** two more engines showed up, [re7](https://github.com/tom96da/re7) and [ggrep](https://github.com/ironpark/ggrep)

So it's not for lack of ideas, or of speed. I think what's missing is **trust**. In December [Vale](https://github.com/errata-ai/vale/releases/tag/v3.33.1), a popular linter for prose, tried coregex and [took it out 17 days later](https://github.com/vale-cli/vale/commit/9f6492d976c4e3cf7a3961fe60ae177c8d3f3f11), because it could miss a match

## Step 1: an airtight correctness check

It seems to me like this is the first thing we need. However fast an engine is, nobody should switch to it if they can't count on its answers

So I built [Regatta](https://github.com/jpg/regatta). It makes up patterns and texts, runs them through the new engine and through Go's current regexp, and compares every answer of every method. Regatta in fact found a bug in Go's current regexp library, it is that rigorous. [Why I built Regatta](https://github.com/jpg/regatta/blob/main/docs/why.md) has that story

## Step 2: a benchmark suite

With Regatta on hand for correctness, the next thing we need is benchmarks. [rebar](https://github.com/BurntSushi/rebar) is nearly perfect for that. It's by Andrew Gallant, who wrote Rust's regex. It can run the same searches on Go, Rust, RE2, PCRE2 and more, and check their answers too

I added 120 patterns nobody tuned for, drawn at random from published .NET packages, and whole programs like gitleaks. They're in Regatta's repo

## Step 3: iterate together

Then we can collectively iterate. I decided to make a drop-in replacement for regexp, and called it Regolar. Same API, same syntax, and it's meant to give the same answers. Only the import changes:

```go
import "github.com/jpg/regolar/regexp"
```

That's the difference with [regexp2](https://github.com/dlclark/regexp2), which has its own API. It's made for .NET features like lookaheads and backreferences, so it can't promise linear time

Regolar is a copy of regexp from Go 1.27.5 plus four big changes, about 1,350 lines:

1. **Better word search.** It looks for the rarest byte of a word first
2. **A lazy DFA.** It does the two things Russ Cox asked for in 2015. Its tables get at most 16 MB, for all patterns together, and when a table is full it clears it and reuses the memory
3. **Long texts.** Tables can grow when there's a lot left to read, and patterns like `x+$` are searched from the end
4. **Skipping ahead.** If every match must contain a word, like in `\w+\s+Holmes`, it jumps to that word

The ideas come from RE2 and Rust, and the people above showed that they can work in Go. I put Alexandre's DFA through Regatta before writing a new one, and it was the one to beat

It's all plain Go: no cgo, no assembly, no unsafe. No SIMD yet either. In a first trial it made one part 2.4x as fast, so there's more to come. [The design notes](design.md) have the details

The goal is to get this into Go itself, one change at a time

## Where it stands

Regolar is new, so you may want to regard it as a prototype for now. It passes Regatta, but the new code hasn't had a full review yet

So far I've only timed it on an M1 Max, with Go 1.27.5. Intel, AMD and Graviton are next, and [the README](../README.md#how-fast-is-it) will have the newest figures

- **Against Rust:** on those 120 patterns, the middle one takes Go 11x as long as Rust. Regolar takes 1.2x (Rust can run 112 of them). The geometric mean is 32x for Go and 2.1x for Regolar, because Rust is still far ahead on some
- **Against RE2:** Go takes 8.8x as long, and Regolar is level
- **Against Go:** 166 of the 238 benchmarks take at least 20% less time, and 2 take 8% longer
- **gitleaks:** 80 to 92% less time than with Go's regexp
- **Coraza:** less than half the time, on average over 15 kinds of request. The simplest gains 19%, the best 66%
- **Correctness:** the same answer as Go in more than a billion cases so far

It's not all free:

- Compiling a pattern to use it just once takes 2 to 4% longer
- Some very short searches take 2 to 3 ns longer
- The tables need memory. gitleaks' patterns in 100 goroutines peak at 41 MB instead of 10. That's over the 16 MB because dropped tables stay until the next garbage collection
- Programs that ask for the longest match, like GoAWK, don't get faster yet
- `*regexp.Regexp` is Regolar's own type, so you can't pass it to a library that asks for Go's

## I've done this before

[Goaring](https://github.com/jpg/goaring) is the same idea for Roaring bitmaps: take an established library, check every answer against it, then make it fast. It's about 3x as fast as RoaringBitmap/roaring, and on average faster than CRoaring, the C library, on every processor I raced them on. It runs in production, in the search behind [my job board](https://ceruleanjobs.com)

## I can't do this alone

Many of you know regex engines better than I do, and getting a better regexp into Go is too big for me alone. Changing a core package of Go's standard library can take years, and the list above is full of good work that hasn't made it

How can we succeed here when there's been over a decade of attempts?

If you have the skill and the time, please help. Try Regolar on your own patterns and programs, or see [where to help](../README.md#where-to-help). If you have the skill but no time, tell me what to do and I'll try my best. If you have neither, but want a better Go, emotional support is welcome during what may be a long road ahead
