package store_test

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// dump returns every row of the tables that people's data is in, with the
// columns that there are now.
func dump(t *testing.T, db *sql.DB, columns map[string][]string) map[string][]string {
	t.Helper()
	all := map[string][]string{}
	for table, names := range columns {
		rows, err := db.Query(`SELECT ` + strings.Join(names, ", ") + ` FROM ` + table)
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		for rows.Next() {
			values := make([]any, len(names))
			into := make([]any, len(names))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				t.Fatal(err)
			}
			all[table] = append(all[table], fmt.Sprintf("%v", values))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(all[table])
	}
	return all
}

func columnsOf(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	rows, err := db.Query(`SELECT t.name, c.name FROM pragma_table_list t JOIN pragma_table_xinfo(t.name) c
		WHERE t.schema = 'main' AND t.type = 'table' AND t.name NOT LIKE 'sqlite_%' AND c.hidden = 0`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	all := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		all[table] = append(all[table], column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return all
}

// Whatever version someone comes from, an update keeps all that they had. A
// migration that has to change something people have needs to say so here.
func TestUpgrades(t *testing.T) {
	ctx := t.Context()
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Passwords as this version makes them. How they're kept hasn't changed.
	key := make([]byte, 32)
	scratch, err := store.Open(ctx, filepath.Join(t.TempDir(), "scratch.db"))
	must(t, err)
	defer scratch.Close()
	home := netip.MustParseAddr("127.0.0.1")
	accounts := auth.New(scratch)
	_, err = accounts.Setup(ctx, "Ann", "correct horse battery")
	must(t, err)
	ann, err := scratch.UserByName(ctx, "Ann")
	must(t, err)
	apps, err := auth.NewApps(scratch, key)
	must(t, err)
	appPassword, kept, err := apps.Add(ctx, ann.ID, "Phone")
	must(t, err)
	fill := strings.NewReplacer("@HASH@", ann.PasswordHash, "@APPHASH@", hex.EncodeToString(kept.Hash), "@SEALED@", hex.EncodeToString(kept.Sealed))

	migrations := store.Migrations()
	for from := 1; from <= len(migrations); from++ {
		t.Run(fmt.Sprintf("from %04d", from), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "omgmedia.db")
			old, err := store.OpenVersion(ctx, path, from)
			must(t, err)
			for n := 1; n <= from; n++ {
				script, err := os.ReadFile(filepath.Join("testdata", "upgrade", fmt.Sprintf("%04d.sql", n)))
				must(t, err)
				if _, err := old.Exec(fill.Replace(string(script))); err != nil {
					t.Fatalf("%04d.sql: %v", n, err)
				}
			}
			columns := columnsOf(t, old)
			before := dump(t, old, columns)
			for table := range columns {
				if len(before[table]) == 0 && table != "changes" { // that's only for while a file moves
					t.Errorf("there's nothing in %s to keep", table)
				}
			}
			must(t, old.Close())

			// By way of a backup too, as that's another way to get to a new version.
			copied := filepath.Join(t.TempDir(), "copy.db")
			must(t, store.Snapshot(ctx, path, copied))
			must(t, store.Revive(ctx, copied))

			db, err := store.Open(ctx, path)
			must(t, err)
			raw, err := sql.Open("sqlite", path)
			must(t, err)
			defer raw.Close()
			after := dump(t, raw, columns)
			for table := range columns {
				if !slices.Equal(before[table], after[table]) && table != "server_state" && !strings.HasPrefix(table, "items_fts") {
					t.Errorf("%s had\n%s\nand now has\n%s", table, strings.Join(before[table], "\n"), strings.Join(after[table], "\n"))
				}
			}
			var broken int
			must(t, raw.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&broken))
			if broken > 0 {
				t.Errorf("%d rows are about something that isn't there", broken)
			}
			must(t, db.Close())

			for _, path := range []string{path, copied} {
				db, err := store.Open(ctx, path)
				must(t, err)
				if id, err := db.DeviceUUID(ctx); id != "11111111-2222-4333-8444-555555555555" || err != nil {
					t.Errorf("TVs would take it for another server: %s, %v", id, err)
				}
				if from >= 2 {
					found, err := db.Search(ctx, "ole", store.Page{Limit: 5})
					if err != nil || len(found) != 1 || found[0].ID != 9 {
						t.Errorf("found %+v, %v", found, err)
					}
				}
				if from >= 3 {
					if _, u, err := auth.New(db).Login(ctx, home, "ann", "correct horse battery"); err != nil || u.ID != 1 || u.Role != store.Admin {
						t.Errorf("Ann can't log in: %+v, %v", u, err)
					}
					progress, err := db.Progress(ctx, 1, []int64{5})
					if err != nil || progress[5].Position.Seconds() != 61 {
						t.Errorf("Ann is at %+v, %v", progress, err)
					}
				}
				if from >= 7 {
					if item, err := db.Item(ctx, 5); err != nil || item.Title != "A Better Name" {
						t.Errorf("got %+v, %v", item, err)
					}
					if data, err := db.Picture(ctx, "p1"); err != nil || len(data) != 4 {
						t.Errorf("the picture is %x, %v", data, err)
					}
					list, err := db.PlaylistItems(ctx, 41, nil, store.Page{Limit: 5})
					if err != nil || len(list.Items) != 3 || list.Items[1].ID != 5 {
						t.Errorf("the playlist has %+v, %v", list, err)
					}
					if trash, _, err := db.Trash(ctx, store.Page{Limit: 5}); err != nil || len(trash) != 1 || trash[0].ID != "t1" {
						t.Errorf("the trash has %+v, %v", trash, err)
					}
				}
				if from >= 9 {
					apps, err := auth.NewApps(db, key)
					must(t, err)
					if app, err := apps.Login(ctx, home, auth.AppLogin{Name: "Ann", Password: appPassword}); err != nil || app.PasswordID != 61 {
						t.Errorf("Ann's app can't log in: %+v, %v", app, err)
					}
				}
				if from >= 10 {
					if p, err := db.Prepared(ctx, 11); err != nil || p.ID != 71 {
						t.Errorf("the copy is %+v, %v", p, err)
					}
				}
				// Nobody has agreed to anything by upgrading.
				if l, err := db.Library(ctx, 1); from >= 2 && (err != nil || l.OnlinePictures != (from >= 12)) {
					t.Errorf("the library is %+v, %v", l, err)
				}
				if from >= 12 {
					if q, err := db.OnlineQuestionOf(ctx, 0, 21); err != nil || q.ID != 81 || q.State != store.OnlineFound {
						t.Errorf("the poster is %+v, %v", q, err)
					}
				}
				must(t, db.Close())
			}
		})
	}
}
