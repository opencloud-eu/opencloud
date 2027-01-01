// Copyright 2015 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package xstrings

import (
	"unicode"
	"unicode/utf8"
)

// Len returns str's utf8 rune length.
func Len(str string) int {
	return utf8.RuneCountInString(str)
}

// WordCount returns number of words in a string.
//
// A word consists of Unicode letters, excluding Han ideographs.
// It may also contain ASCII apostrophes and hyphens, but cannot start with them.
// The classification does not use the system locale.
func WordCount(str string) int {
	var r rune
	var size, n int

	inWord := false

	for len(str) > 0 {
		r, size = utf8.DecodeRuneInString(str)

		switch {
		case isAlphabet(r):
			if !inWord {
				inWord = true
				n++
			}

		case inWord && (r == '\'' || r == '-'):
			// Still in word.

		default:
			inWord = false
		}

		str = str[size:]
	}

	return n
}

// Checks r is a letter but not a CJK ideograph.
func isAlphabet(r rune) bool {
	return unicode.IsLetter(r) && !unicode.Is(unicode.Han, r)
}

// Width returns string width in monotype font.
// Multi-byte characters are usually twice the width of single byte characters.
//
// The width table is derived from `mb_strwidth` in PHP
// (http://php.net/manual/en/function.mb-strwidth.php), but follows the Unicode
// standard for control codes: all Unicode control codes have zero width.
// See RuneWidth for details on the differences from PHP.
func Width(str string) int {
	var r rune
	var size, n int

	for len(str) > 0 {
		r, size = utf8.DecodeRuneInString(str)
		n += RuneWidth(r)
		str = str[size:]
	}

	return n
}

// Boundaries of the mb_strwidth-derived width table used by RuneWidth.
const (
	wideStart      = '\u2000' // start of the double-width range
	halfwidthStart = '\uFF61' // start of the halfwidth range (Halfwidth Katakana)
	wideResume     = '\uFFA0' // end of the halfwidth range; double-width resumes here
)

// RuneWidth returns character width in monotype font.
// Multi-byte characters are usually twice the width of single byte characters.
//
// The width table is derived from `mb_strwidth` in PHP
// (http://php.net/manual/en/function.mb-strwidth.php), but follows the Unicode
// standard for control codes and thus differs slightly from PHP, where the
// Unicode-based behavior is more correct:
//
//   - Unicode control codes (General_Category=Cc: C0, DEL and C1) have no
//     visible glyph and therefore zero width. PHP's mb_strwidth reports
//     width 1 for DEL and C1.
//   - The Unicode replacement character (utf8.RuneError) has zero width.
//
// Other differences from PHP, such as ambiguous-width characters like
// U+2018 (2 here, 1 in PHP), are kept for backward compatibility.
func RuneWidth(r rune) int {
	switch {
	case r == utf8.RuneError || unicode.IsControl(r):
		// Control codes and the replacement character have no visible glyph.
		return 0

	case r < wideStart:
		return 1

	case r < halfwidthStart:
		return 2

	case r < wideResume:
		return 1

	default:
		return 2
	}
}
