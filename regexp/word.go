// Copyright 2027 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"bytes"
	"strings"
)

// rareByte returns the place of the byte in word that is likely to be rarest in
// text that contains it, of the first 256.
func rareByte(word string) int {
	// For each letter its place in "etaoinsrhldcumfpgwybvkxjqz", as a letter.
	const rareness = "ctlkaoqiexvjnfdpyhgbmurwsz"
	rare, best := 0, -1
	for i := range min(len(word), 256) {
		c, n := word[i], 0
		switch {
		case 'a' <= c && c <= 'z':
			n = int(rareness[c-'a'] - 'a')
		case c == ' ' || c >= 0xC0: // text in one script has few other first bytes
			n = -1
		case c >= 0x80:
			n = 40
		default:
			n = 22
		}
		if n > best {
			rare, best = i, n
		}
	}
	return rare
}

// indexWord returns the place of the next word in s at i or later, or -1. It
// looks for the byte at rare, and if that is not rare after all, for the word.
func indexWord[T string | []byte](s T, i int, word string, rare int) int {
	if len(s)-i < 64 { // one call costs less here than two
		if j := index(s[i:], word); j >= 0 {
			return i + j
		}
		return -1
	}
	c := word[rare]
	for k, misses := i+rare, 0; ; {
		if k >= len(s) {
			return -1
		}
		j := indexByte(s[k:], c)
		if j < 0 {
			return -1
		}
		k += j
		at := k - rare
		if len(s)-at < len(word) {
			return -1
		}
		if string(s[at:at+len(word)]) == word {
			return at
		}
		k++
		if misses++; misses > 4+(k-i)>>5 {
			j := index(s[at+1:], word)
			if j < 0 {
				return -1
			}
			return at + 1 + j
		}
	}
}

func indexByte[T string | []byte](s T, c byte) int {
	switch s := any(s).(type) {
	case string:
		return strings.IndexByte(s, c)
	case []byte:
		return bytes.IndexByte(s, c)
	}
	panic("unreachable")
}

func index[T string | []byte](s T, word string) int {
	switch s := any(s).(type) {
	case string:
		return strings.Index(s, word)
	case []byte:
		return bytes.Index(s, []byte(word))
	}
	panic("unreachable")
}
