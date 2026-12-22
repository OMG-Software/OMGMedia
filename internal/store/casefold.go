package store

import (
	"database/sql/driver"
	"strconv"
	"strings"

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
	if err != nil {
		panic(err) // only if it's registered twice
	}
}

// wholeNumber returns the number that s is, or nil.
func wholeNumber(s string) *int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}
