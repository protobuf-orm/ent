// Copyright 2019-present Facebook Inc. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package json

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/protobuf-orm/ent/dialect"
	"github.com/protobuf-orm/ent/dialect/sql"
	"github.com/protobuf-orm/ent/dialect/sql/sqljson"

	"github.com/stretchr/testify/require"
)

// The JSON path is written into the statement text, so a key with quotes or
// backslashes in it must be quoted for the engine. These tests store one row
// per key and check that HasKey, ValueEQ and Append with each key address
// exactly that row, on the engine itself.

func TestPathQuoteSQLite(t *testing.T) {
	db, err := stdsql.Open("sqlite3", "file:pathquote?mode=memory&cache=shared")
	require.NoError(t, err)
	defer db.Close()
	PathQuote(t, db, dialect.SQLite, nil)
}

func TestPathQuoteMySql(t *testing.T) {
	for version, port := range map[string]int{"8": 3308, "84": 3309} {
		t.Run(version, func(t *testing.T) {
			db := openPathQuoteMySQL(t, port)
			PathQuote(t, db, dialect.MySql, nil)
		})
	}
}

func TestPathQuoteMaria(t *testing.T) {
	for version, port := range map[string]int{"1011": 4309, "114": 4310} {
		t.Run(version, func(t *testing.T) {
			db := openPathQuoteMySQL(t, port)
			// MariaDB's JSON path reader is its own, and how it treats
			// escapes inside a quoted member name is not documented. For
			// keys that need them, finding nothing (or an error) is
			// accepted, and logged; finding another row never is.
			PathQuote(t, db, dialect.MySql, func(key string) bool {
				return strings.ContainsAny(key, "\"\\\n")
			})
		})
	}
}

func TestPathQuotePostgres(t *testing.T) {
	for version, port := range map[string]int{"14": 5434, "17": 5437} {
		t.Run(version, func(t *testing.T) {
			dsn := fmt.Sprintf("host=localhost port=%d user=postgres password=pass sslmode=disable", port)
			admin, err := stdsql.Open(dialect.Postgres, dsn)
			require.NoError(t, err)
			defer admin.Close()
			_, err = admin.Exec("DROP DATABASE IF EXISTS sqljson_paths")
			require.NoError(t, err)
			_, err = admin.Exec("CREATE DATABASE sqljson_paths")
			require.NoError(t, err)
			defer admin.Exec("DROP DATABASE IF EXISTS sqljson_paths")
			db, err := stdsql.Open(dialect.Postgres, dsn+" dbname=sqljson_paths")
			require.NoError(t, err)
			defer db.Close()
			PathQuote(t, db, dialect.Postgres, nil)
		})
	}
}

func openPathQuoteMySQL(t *testing.T, port int) *stdsql.DB {
	admin, err := stdsql.Open("mysql", fmt.Sprintf("root:pass@tcp(localhost:%d)/", port))
	require.NoError(t, err)
	t.Cleanup(func() { admin.Close() })
	_, err = admin.Exec("CREATE DATABASE IF NOT EXISTS sqljson_paths")
	require.NoError(t, err)
	t.Cleanup(func() { admin.Exec("DROP DATABASE IF EXISTS sqljson_paths") })
	db, err := stdsql.Open("mysql", fmt.Sprintf("root:pass@tcp(localhost:%d)/sqljson_paths", port))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// pathQuoteKeys are the object keys stored, one row each. Some are there to
// be what a mis-quoted path would address instead: "a" and "b" for "a'b",
// two backslashes for one, the text of an escape for the character.
var pathQuoteKeys = []string{
	"a", "b", "ab", "a b", "a.b", "a,b", "}{", "NULL", "한글 키",
	`a'b`, `a"b`, `a\b`, `a\\b`, `ab\`, `a\` + `u0022b`, `a\"b`,
	`') OR ('1'='1`, `"; DROP`, `"a"b"`, `"ab\"`, "a\nb",
	strings.Repeat(`k'"\`, 300),
}

// PathQuote runs the cases against db, of dialect d. lenient reports the
// keys for which the engine may find nothing rather than the key's row.
func PathQuote(t *testing.T, db *stdsql.DB, d string, lenient func(string) bool) {
	ctx := context.Background()
	const table = "sqljson_path_quote"
	typ := "JSON"
	if d == dialect.Postgres {
		typ = "JSONB"
	}
	_, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "CREATE TABLE "+table+" (id INTEGER PRIMARY KEY, j "+typ+" NOT NULL)")
	require.NoError(t, err)
	defer db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)

	insert := sql.Dialect(d).Insert(table).Columns("id", "j")
	for i, k := range pathQuoteKeys {
		doc, err := json.Marshal(map[string]any{k: i + 1})
		require.NoError(t, err)
		insert.Values(i+1, string(doc))
	}
	query, args := insert.Query()
	_, err = db.ExecContext(ctx, query, args...)
	require.NoError(t, err)

	ids := func(p *sql.Predicate) ([]int, error) {
		s := sql.Dialect(d).Select("id").From(sql.Table(table)).Where(p).OrderBy("id")
		query, args := s.Query()
		if err := s.Err(); err != nil {
			return nil, err
		}
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var ids []int
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	}
	for i, k := range pathQuoteKeys {
		for _, tt := range []struct {
			name string
			p    *sql.Predicate
		}{
			{"HasKey", sqljson.HasKey("j", sqljson.Path(k))},
			{"ValueEQ", sqljson.ValueEQ("j", i+1, sqljson.Path(k))},
		} {
			got, err := ids(tt.p)
			if lenient != nil && lenient(k) && (err != nil || len(got) == 0) {
				t.Logf("%s(%q): found nothing (%v)", tt.name, k, err)
				continue
			}
			require.NoError(t, err, "%s(%q)", tt.name, k)
			require.Equal(t, []int{i + 1}, got, "%s(%q)", tt.name, k)
		}
	}

	// A NUL byte is refused before anything runs.
	_, err = ids(sqljson.HasKey("j", sqljson.Path("a\x00b")))
	require.ErrorContains(t, err, "NUL byte")

	// Append at each key, to the array stored there, and nowhere else.
	for i, k := range pathQuoteKeys {
		doc, err := json.Marshal(map[string]any{k: []int{0}})
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, rebind(d, "UPDATE "+table+" SET j = ? WHERE id = ?"), string(doc), i+1)
		require.NoError(t, err)
	}
	for i, k := range pathQuoteKeys {
		u := sql.Dialect(d).Update(table).Where(sql.EQ("id", i+1))
		sqljson.Append(u, "j", []int{i + 1}, sqljson.Path(k))
		require.NoError(t, u.Err())
		query, args := u.Query()
		_, err := db.ExecContext(ctx, query, args...)
		if lenient != nil && lenient(k) && err != nil {
			t.Logf("Append(%q): %v", k, err)
			continue
		}
		require.NoError(t, err, "Append(%q): %s", k, query)
	}
	rows, err := db.QueryContext(ctx, "SELECT id, j FROM "+table+" ORDER BY id")
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var (
			id  int
			raw []byte
			got map[string][]int
		)
		require.NoError(t, rows.Scan(&id, &raw))
		require.NoError(t, json.Unmarshal(raw, &got), "%s", raw)
		k := pathQuoteKeys[id-1]
		want := map[string][]int{k: {0, id}}
		if lenient != nil && lenient(k) && !equalAppend(got, want) {
			// Only "unchanged" is the accepted failure.
			require.Equal(t, map[string][]int{k: {0}}, got, "Append(%q)", k)
			t.Logf("Append(%q): row unchanged", k)
			continue
		}
		require.Equal(t, want, got, "Append(%q)", k)
	}
	require.NoError(t, rows.Err())
}

func equalAppend(got, want map[string][]int) bool {
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	return string(a) == string(b)
}

func rebind(d, query string) string {
	if d != dialect.Postgres {
		return query
	}
	var (
		sb strings.Builder
		n  int
	)
	for _, c := range query {
		if c == '?' {
			n++
			fmt.Fprintf(&sb, "$%d", n)
			continue
		}
		sb.WriteRune(c)
	}
	return sb.String()
}
