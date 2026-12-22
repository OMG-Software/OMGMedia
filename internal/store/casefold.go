package store

import (
	"database/sql/driver"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"modernc.org/sqlite"
)

// casefold makes text that differs only in case the same.
func casefold(s string) string { return strings.ToLower(s) }

// SQLite's own functions only know about A to Z.
func init() {
	err := sqlite.RegisterDeterministicScalarFunction("casefold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if s, ok := args[0].(string); ok {
			return casefold(s), nil
		}
		return args[0], nil
	})
	if err == nil {
		err = sqlite.RegisterDeterministicScalarFunction("shuffle", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			seed, ok := args[0].(int64)
			id, ok2 := args[1].(int64)
			if !ok || !ok2 {
				return nil, errors.New("shuffle needs two whole numbers")
			}
			return shuffle(seed, id), nil
		})
	}
	if err == nil {
		err = sqlite.RegisterDeterministicScalarFunction("has_words", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			text, ok := args[0].(string)
			words, ok2 := args[1].(string)
			return ok && ok2 && hasWords(text, words), nil
		})
	}
	if err != nil {
		panic(err) // only if it's registered twice
	}
}

// hasWords reports whether every word in a search is in some text, or is how
// one of its words begins. It's how items_fts matches too.
func hasWords(text, search string) bool {
	have, want := wordsOf(plain(text)), wordsOf(plain(search))
	for _, w := range want {
		if !slices.ContainsFunc(have, func(h string) bool { return strings.HasPrefix(h, w) }) {
			return false
		}
	}
	return len(want) > 0
}

// plain takes away case and accents.
func plain(s string) string {
	return casefold(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}

// wordsOf separates the words in a text.
func wordsOf(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
}

// shuffle returns where something goes in the random order that belongs to a
// seed. That depends on nothing else, so adding or removing one thing leaves
// the others in the same order. It's the SplitMix64 generator.
func shuffle(seed, id int64) int64 {
	x := uint64(seed) + uint64(id)*0x9E3779B97F4A7C15
	x = (x ^ x>>30) * 0xBF58476D1CE4E5B9
	x = (x ^ x>>27) * 0x94D049BB133111EB
	return int64((x ^ x>>31) >> 1)
}

// wholeNumber returns the number that s is, or nil.
func wholeNumber(s string) *int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}
