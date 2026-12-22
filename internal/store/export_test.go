package store

import (
	"context"
	"database/sql"
	"io/fs"
	"testing/fstest"
)

// OpenVersion opens a database as an older version of the program would have
// left it: with only the first n migrations.
func OpenVersion(ctx context.Context, path string, n int) (*sql.DB, error) {
	some := fstest.MapFS{}
	for i, name := range Migrations() {
		if i < n {
			data, err := embedded.ReadFile("migrations/" + name)
			if err != nil {
				return nil, err
			}
			some[name] = &fstest.MapFile{Data: data}
		}
	}
	return open(ctx, path, some)
}

// Migrations lists the names of all of them, in order.
func Migrations() (names []string) {
	entries, err := fs.ReadDir(embedded, "migrations")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}
