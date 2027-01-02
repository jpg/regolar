# Regolar

Go regular expressions, faster.

Regolar is a copy of the `regexp` package from Go 1.27.5 with a lazy DFA added, so that most searches read each character once. The API is the same, and the answers are meant to be the same.

> **Regolar is new. Please treat it as a prototype for now.** It passes Go's tests and has been compared with Go on billions of cases, but nobody uses it in production yet, and the new code has not had a full code review yet. It may change without notice, and there are no releases.

For why it exists and who tried before, read [Go's Regex situation: a way forward](docs/why.md).

## Try it

It needs Go 1.27 or later. Change the import, and nothing else:

```go
import "github.com/jpg/regolar/regexp"
```

`*regexp.Regexp` is then Regolar's own type. You can't pass it to a library that asks for the standard one.

## How fast is it?

Against Go 1.27.5, on an Apple M1 Max:

- **[gitleaks](https://github.com/gitleaks/gitleaks)** scans Go's own source in 80 to 92% less time.
- **[Coraza](https://github.com/corazawaf/coraza)**, a web firewall, handles a request in 54% less time over 15 kinds of request (geometric mean). The simplest gains 19%, the best 66%.
- **GoAWK** gains nothing, because it asks for the longest match, and that still goes to Go's matchers.

Against other engines, on 120 patterns from published .NET packages that Regolar was not tuned for. This is how many times as long each takes:

| | Rust's regex, middle pattern | Rust, geometric mean | RE2, middle pattern | RE2, geometric mean |
|---|---|---|---|---|
| Go | 11 | 32 | 9 | 10 |
| **Regolar** | **1.2** | **2.1** | **1.0** | **0.7** |

Not every pattern gains. On those 120 the middle one takes 62% less time than in Go, some gain little or nothing, and some gain so much that the geometric mean is 14 times as fast. Regatta's [`docs/explore.md`](https://github.com/jpg/regatta/blob/main/docs/explore.md) has the measurements.

## What works

- **All of Go's `regexp` API.** Parsing and syntax errors are still Go's own, from `regexp/syntax`.
- **Finding whether and where a pattern matches** goes through the DFA. When you ask for groups, Go's own matchers read only the match.
- **The time stays in step with the length of the text**, as in Go. When the DFA would need too many states, Go's matchers do the search.
- **Limited memory.** All DFAs together get at most 16 MB, counted before it is used.
- No unsafe code, no assembly and no dependencies.

## What is unfinished

- **Times come from one machine**, an Apple M1 Max. Intel, AMD and Linux have not been timed.
- **No gain** for `Longest`, POSIX patterns and readers, and next to none for very short texts and for patterns that start with `^` and can go only one way at each character.
- **Slower:** compiling a pattern to use it only once takes 2 to 4% longer. A few searches in very short texts take 2 to 3 ns longer. Of 238 benchmarks, 2 are more than 5% slower than Go: one of those short texts, and finding every empty match in 1,000 bytes.
- **More memory:** tables are kept between searches. A test with 221 patterns in 100 goroutines went from about 10 to 41 MB at its highest. That is more than the 16 MB, because tables that are dropped stay until the next garbage collection.
- **Long lists of words**, and scripts such as Chinese, could be faster still.

## Is it correct?

[Regatta](https://github.com/jpg/regatta) compares every answer with Go's, on patterns and texts that it makes up. On the version here it found no mistake in Regolar: not in a billion cases on Intel, and not in almost half a billion on ARM. The version before the last two changes to the code went through over 13 billion on ARM, most of them from RE2's list of small patterns and texts. Part of all these cases force the DFA on where it would not normally run, or give it very little memory. Regatta did find wrong answers in earlier versions, so please don't take that as proof.

With the DFA forced on, a rare kind of pattern shows [a bug in Go](https://github.com/jpg/regatta/blob/main/docs/go-surrogate-prefix.md), where Go's own matchers disagree with each other. Used normally, Regolar gives Go's answer there.

If you find a pattern and a text for which Regolar and Go 1.27.5 differ, that is a bug. Please open an issue with both.

## How it works

[docs/design.md](docs/design.md) explains the DFA, the choices behind it and what they cost. The first commit is Go's package with its tests, unchanged but for two import paths and a stand-in for `internal/testenv`. So `git diff -M 744c03e` shows everything that is new.

## Where to help

The goal is to get this into Go itself, one change at a time. So each change is a commit, or a few, that can be read alone. A careful review of any one of them would help most:

1. **Faster search for a word:** [f6a193d](https://github.com/jpg/regolar/commit/f6a193d)
2. **The lazy DFA:** [cdf7868](https://github.com/jpg/regolar/commit/cdf7868) says whether there is a match, [45ba281](https://github.com/jpg/regolar/commit/45ba281) finds where, and [1a61b5e](https://github.com/jpg/regolar/commit/1a61b5e) finds its groups
3. **Long texts:** [812b048](https://github.com/jpg/regolar/commit/812b048) and [29c75c2](https://github.com/jpg/regolar/commit/29c75c2)
4. **Skipping to a word that every match contains:** [fa4149f](https://github.com/jpg/regolar/commit/fa4149f)
5. **When to use the DFA:** [ade9f0d](https://github.com/jpg/regolar/commit/ade9f0d) counts how much a pattern is used, and [38592ad](https://github.com/jpg/regolar/commit/38592ad) says when to give up

## Credits

- **Go's `regexp`** is by the Go authors. Most of the code here is theirs.
- **Michael Matloob** ported RE2's DFA to Go in 2015, in [golang/go#11646](https://github.com/golang/go/issues/11646).
- **Alexandre Daubois** sent Go a lazy DFA in October 2026, [CL 848107](https://go-review.googlesource.com/c/go/+/848107). We measured it before writing this one. None of its code is here.
- **RE2**, by Russ Cox, and **Rust's regex**, by Andrew Gallant, are where the methods come from. None of their code is here.

## Licence

Go's BSD licence, in [LICENSE](LICENSE), for the copied code and the new code alike. New files carry Go's usual header, as they would in Go itself. Regolar is not a Go project, and the Go team has not endorsed it.
