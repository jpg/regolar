# go-regexp-engine

Go's `regexp` with a lazy DFA, so that most searches read each character once. A working name, and private.

It starts as a copy of `regexp` from Go 1.27.5, under Go's licence. The first commit is that copy with its tests, unchanged but for two import paths and a stand-in for `internal/testenv`, so `git diff` against it shows everything we changed. It uses Go's own `regexp/syntax`, not a copy, so parsing, compiling and error types stay Go's.

The API is Go's, and so is every answer. [go-regexp-check](https://github.com/jpg/go-regexp-check) checks that, and times it.

## Credits

- Go's `regexp` is by the Go authors.
- [CL 848107](https://go-review.googlesource.com/c/go/+/848107) by Alexandre Daubois is an open change that adds a lazy DFA to Go. We measured it before writing this one. No code comes from it.
- The method is that of RE2, by Russ Cox, and of Rust's regex, by Andrew Gallant. Their ideas are used, not their code.
