# Design

Regolar makes Go's `regexp` faster in four changes.

1. **Words.** The fixed word that a match must begin with is found by its rarest byte. A pattern that is only a word needs no matcher.
2. **A lazy DFA.** It says whether there is a match, and where it ends. A second one reads backwards from there to where it starts. Go's own matchers find the groups, but read only the match.
3. **Long texts.** A table may grow if much text is left, and a pattern that can match only at the end of the text is searched from there.
4. **A needed word.** In `\w+\s+Holmes` every match has the word `Holmes`, so most of a text without it can be skipped.

All times are from an Apple M1 Max with Go 1.27.5. Regatta's [`docs/explore.md`](https://github.com/jpg/regatta/blob/main/docs/explore.md) has the trials behind each choice, with those that failed.

## Where the data of a pattern lives

The DFA of a pattern cannot be in its `Regexp`. Go's tests expect a used pattern to equal an unused one, and `reflect.DeepEqual` looks at every field. We timed five ways to keep it elsewhere, before writing the DFA. [`design/cache_test.go`](design/cache_test.go) has the code.

- **OneLock:** a map with a list of idle caches for each pattern, under one lock.
- **PoolEach:** a `sync.Pool` for each pattern, found by a weak pointer. This is close to CL 848107, but without unsafe.
- **Slots:** one table of caches, taken and returned with atomic operations. It needs a hash in the `Regexp`.
- **Workers:** one `sync.Pool` of workers. Each worker has a map of its own, from pattern to cache.
- **Listed:** Workers, plus a list of all workers for when the pool has none. **We chose this one.**

Time to borrow a cache and return it:

| | 1 pattern, 1 thread | 1 pattern, 8 threads | 221 patterns, 1 thread | 221 patterns, 8 threads |
|---|---|---|---|---|
| OneLock | 27 ns | 252 ns | 28 ns | 397 ns |
| PoolEach | 40 ns | 80 ns | 176 ns | 101 ns |
| Slots | 16 ns | 202 ns | 12 ns | 21 ns |
| Workers | 10 ns | 2.2 ns | 19 ns | 2.6 ns |
| **Listed** | **12 ns** | **4.0 ns** | **21 ns** | **3.8 ns** |

Caches made for 221 patterns, where fewer is better:

| | 10 rounds, garbage collected between them | 100 goroutines |
|---|---|---|
| OneLock | 221 | 973 |
| PoolEach | 1,768 | 2,236 |
| Slots | 221 | 2,186 |
| Workers | 1,768 | 2,652 |
| **Listed** | **221** | **2,873** |

A search borrows a worker, has it to itself, and returns it. So there are no locks inside, and no unsafe. There are about as many workers as searches that run at the same moment, not one for each goroutine.

Workers alone was faster still, but a `sync.Pool` forgets what is in it when garbage is collected. In Coraza, which makes much garbage, the DFAs were made again and again, and its SQL injection patterns gained 53%. With the list they gain 93%.

A hash in the `Regexp`, made from the expression, would pass Go's tests. It adds 55 ns to `Compile`, which is 2.6% of 2.1 µs. Our limit for the whole change is 5%, and the workers don't need it.

## Memory

- **16 MB for all DFAs together.** Each worker may hold an equal share. It counts every byte before it is allocated, for twice what a state needs, because slices grow by doubling.
- **512 KB for the states of one DFA.** If more text is left than the table has bytes, it may double, up to 4 MB.

When a worker finds no room, it remembers that, and drops all its DFAs before the next search. It pays for that with the text that its DFAs have read since the last time. If that is not enough, patterns without room stay with Go's matchers. Otherwise patterns used in turn would drop each other's DFAs at every search, which was up to 577 times slower than Go in an earlier version. Now 60 large patterns in turn take at most 1.28 times Go's time.

When a DFA's own table is full, it is cleared and filled again in the same memory. A test checks that this allocates nothing.

A worker that no search has used for 10 garbage collections is dropped with all it holds.

**What the limits leave out:** the counts of cold patterns, up to 4,096 for each worker, and memory that a dropped DFA holds until the next garbage collection. So a program's highest use can rise by more than 16 MB. gitleaks' 221 patterns in 100 goroutines went from about 10 to about 41 MB.

## When a pattern gets a DFA

Making a DFA takes 5 to 80 µs, which is more than most programs spend on a pattern that they use once. So a pattern gets one only after other matchers have read 2 KB for it, or at once if the text is that long. What the NFA does counts too: an expensive pattern gets its DFA after fewer bytes.

The count cannot be in the `Regexp` either. Each worker has a small map of counts, by a hash of the pattern's address, which does not keep the pattern alive. After a garbage collection a new pattern can get the address of an old one, and the two must not add up to enough for a DFA.

- **A weak pointer tells them apart.** Making one takes too long for a pattern that is used once, so that waits until half of the 2 KB are read.
- **The map keeps only a hash of it.** With the weak pointers themselves, the garbage collector had to follow them, and patterns used once took up to 10% longer.
- **It is not certain.** A new weak pointer can be equal to one that was freed. In our worst test 76 of 20,000 patterns got a DFA too early. That cannot change an answer.

At first all counts were halved after each garbage collection. Coraza makes much garbage, so some of its patterns got their DFA late or never, and a simple POST gained 27% instead of 35%.

## The DFA

- **It reads runes, not bytes,** because Go reads an invalid byte as one U+FFFD. ASCII has a direct table. Others are found by a binary search.
- **Runes are put into classes.** Two runes that no instruction tells apart share a column of the table. A pattern whose classes have many ranges, such as `\pL`, remembers the classes of 256 runes it met lately.
- **A state is a list of threads,** in Go's order of preference, as they were after the last rune, and the kind of rune before the next place. The thread that could start at each place is left out and added again when it is needed. Without that, each state for a list of 5,000 words had 5,000 threads.
- **The table is one flat slice of numbers.** A state is named by the index of its row, so each rune costs one addition and one load.
- **Assertions wait.** `^`, `$` and `\b` depend on the runes on both sides. So a state keeps its threads from before they are followed, and follows them when the next rune is known. Following them as far as possible and leaving only the assertion open gives wrong answers: in `(?:\b|%)+` before `%`, whether `\b` holds also decides the order of the rest. The checker found that in our first version.
- **A match shows one rune late** for the same reason. It is a flag on the step to the next state: a match ended before the rune just read.
- **The first rows have fixed names:** not known, no match possible, and, for a pattern with a prefix or a needed word, no match begun yet. They are the lowest, so one comparison in the loop catches them and the flag. In the last one the search jumps to the next place where a match can start.
- **It uses the program that `Compile` made.** Nothing is parsed or compiled again.

## Where a match is

Go prefers the match that starts leftmost and, of those, the one that a backtracking search would find first. Two passes find it.

1. **Forwards** from where the search begins, to where that match ends. When a thread matches, the threads after it are dropped, because Go likes them less. The search goes on while there are threads before it, and remembers the last end it saw.
2. **Backwards** from there, to where it starts: the leftmost place from which some match reaches that end. If a match started further left, Go would have preferred it, and the first pass would have found that one.

If every match must start at the start of the text, only the first pass runs. If every match must end at the end of the text, as in `foo$`, only the second does.

Keeping the order hardly makes more states. On gitleaks' 220 patterns and 292 of the OWASP rules, in 5.5 MB of Go's `src/crypto`, it makes 0.2% more.

### Backwards

- **The program is not compiled again.** `searchStart` walks the edges of Go's own program backwards. A list of the edges that lead to each instruction is made in 0.2 to 1 µs, when a place is first wanted. RE2 compiles a second, reversed program. That would need the parsed pattern, which Go does not keep.
- **A state is a set of places in the program** from which the rest matches the text up to the end. There is no order, because the leftmost start is the one wanted.
- **The text around the search stays visible.** A search that starts in the middle of a text stops there, but the rune before that place still decides `\b` and `^`. The table has a column for each kind of rune that can be there.
- **Invalid UTF-8 is read the same in both directions.** Go reads each byte that is not part of a valid rune as one U+FFFD, and a valid rune is never part of another, so the borders are the same either way.
- **It reads no more than it must.** It stops at the last place that the forward pass jumped to, since no match can start before that.

### Many matches

`FindAll`, `ReplaceAll` and `Split` begin each search where the last match ended.

- **One worker does all the searches of a `FindAll`.** It is free while the caller's code runs, because that code may search too, take long, or never come back.
- **Backwards, every byte is read at most once** in all these searches together. A test counts it.
- **Forwards, a search can read on past the match** to see whether a better one follows, as `a(?:.*b)?` does. Go's matchers do that too, and as far.

## Groups

When the DFAs have said where the match starts and ends, one of Go's own matchers reads that stretch and records the groups: the backtracker for most, and the NFA for a long match or a large program.

**Why the answer is the same.** At one start, Go takes the first thread in its order that matches, and the DFAs have said where that thread ends. Both matchers keep Go's order. So the first thread to match is the same one, and it takes the same way through the groups. The threads that Go likes better do not match anywhere, or one of them would have won. So they can be stopped at the end of the match.

**Little of Go's code changes for it.** The backtracker and the NFA take a place to end, and see the whole text, so that `\b` and `$` are right at the edges. The backtracker's marks start where the search starts, so it can also read a match that is far into a long text.

**Where it does not pay,** the backtracker does it all, as today:

- **Close matches.** If the last match began within 8 bytes, the program has at most 32 instructions, and the text is short enough, the next search goes to it at once. Without this rule `ReplaceAll` in 1,000 bytes takes up to 16% longer than in Go.
- **Matches that are most of the text.** After one, the next search for groups of that pattern goes to it, then the next 3, 7, 15, up to 64. One shorter match, or none, ends that. Programs that take a line of a log apart do this all the time. Without the rule they take 48% longer.

**Why not a DFA that records groups itself?** With groups a search costs 100 to 200 ns more than without, and the time no longer depends on the text around the match.

## A word that every match has

`findNeeded` looks for the longest word without which the program cannot reach a match. It says only where not to look:

1. No match has begun at i, and the word comes next at p.
2. A match that starts at i or later comes to the word at p or later. If it starts before p, then at p it is still in the part of the pattern before the word, and that part has read all from its start to p.
3. So no match starts before the last byte that this part cannot read. The DFA goes on there, and finds places as it always does.
4. It jumps again only after p. So each byte is read at most once to find the word, once backwards, and once by the DFA.
5. If the jumps save less than they cost, by 4 KB in all, they are switched off for that DFA.

Rust's engine works out the place of a match from such a word, and had faults there. The patterns on which it was wrong are in our tests.

## Words

`strings.Index` looks for the first two bytes of a word. They are often common: in Russian text every letter starts with one of two bytes. `rareByte` picks the byte of the word that is likely to be rarest, by the order of letters in English, and `indexWord` looks for that. If it is not rare after all, `strings.Index` goes on. In texts under 64 bytes it is used from the start.

A pattern that is one word needs no matcher. That is not true of a word with a surrogate, which UTF-8 cannot hold: Go writes it into the prefix as U+FFFD, but it matches nothing.

## When a table is full

It is cleared, and the search goes on from the same state. That is worth it only if the DFA has read at least 8 bytes for each state. If not, Go's matchers do the search from where it began, and the next 64 searches too, then 128, and so on up to 4,096, until a table has been of use again. This keeps the time in step with the length of the text.

The limit was 20 bytes at first. One large pattern in gitleaks reads about 12 bytes for each state, so its DFA gave up, and the NFA then took over a third of a whole scan for it. With 8 bytes that scan takes 12 to 27% less time, and no other benchmark got slower. 4 bytes did as well.

## When Go's matchers take over

- **Always:** one-pass patterns, `Longest`, POSIX and readers.
- **When groups are wanted,** for the match alone.
- **Short texts:** under 16 bytes, or under 40 if groups are wanted or for `Match` of a pattern with a prefix. These limits are for a program of up to 16 instructions and lower in proportion for larger ones, because Go's matchers take longer for those.
- **New patterns,** until 2 KB have been read.
- **Too many states,** as above.

## How this differs from CL 848107

[CL 848107](https://go-review.googlesource.com/c/go/+/848107), by Alexandre Daubois, is an open change that adds a lazy DFA to Go, sent before this one was written. In our tests its answers were the same as Go's, and its gains on real programs were large. The two differ in what they aim for:

| | CL 848107, as of December 2026 | Here |
|---|---|---|
| Memory | A limit for each cache | One limit of 16 MB for all of them |
| A full cache | Allocated again | Cleared and filled again in the same memory |
| When a pattern gets a DFA | At its first search | After 2 KB of text |
| Runes outside ASCII | | Sorted into classes, found by a short binary search |

## Open questions

- `regexp` would import `hash/maphash` and `weak`, which it does not today. Go has a test that lists the allowed imports, so the change would have to update it.
- `Match` could use the DFA for `Longest` and POSIX patterns too, because whether there is a match does not depend on which is chosen. That would help GoAWK. For now both are left to Go's matchers.
- A search that the scheduler stops halfway keeps its worker. With many goroutines there can be more workers than processors.
