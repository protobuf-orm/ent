// Copyright 2019-present Facebook Inc. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package sqljson_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/protobuf-orm/ent/dialect"
	"github.com/protobuf-orm/ent/dialect/sql"
	"github.com/protobuf-orm/ent/dialect/sql/sqljson"
	"github.com/stretchr/testify/require"
)

// jsonU returns the JSON escape of code point c, \u and four hex digits.
func jsonU(c int) string { return fmt.Sprintf(`\`+"u%04x", c) }

// hostileSegments are path segments that each need quoting somewhere, with
// the text each dialect is expected to write for a path of that one segment:
// the whole MySQL/SQLite path literal, and the PostgreSQL key literal.
var hostileSegments = func() []struct {
	name, seg            string
	sqlite, mysql, pgKey string
} {
	q := jsonU('"')
	long := strings.Repeat(`'"\`, 2000)
	return []struct {
		name, seg            string
		sqlite, mysql, pgKey string
	}{
		{"single quote", `a'b`, `'$."a''b"'`, `'$."a''b"'`, `'a''b'`},
		{"double quote", `a"b`, `'$."a` + q + `b"'`, `'$."a\\"b"'`, `'a"b'`},
		{"backslash", `a\b`, `'$."a\\b"'`, `'$."a\\\\b"'`, `E'a\\b'`},
		{"two backslashes", `a\\b`, `'$."a\\\\b"'`, `'$."a\\\\\\\\b"'`, `E'a\\\\b'`},
		{"trailing backslash", `ab\`, `'$."ab\\"'`, `'$."ab\\\\"'`, `E'ab\\'`},
		{"closing the literal", `') OR ('1'='1`, `'$."'') OR (''1''=''1"'`, `'$."'') OR (''1''=''1"'`, `''') OR (''1''=''1'`},
		{"opening quote", `"; DROP`, `'$."` + q + `; DROP"'`, `'$."\\"; DROP"'`, `'"; DROP'`},
		{"malformed quoted", `"a"b"`, `'$."` + q + `a` + q + `b` + q + `"'`, `'$."\\"a\\"b\\""'`, `'"a"b"'`},
		{"quoted with escaped end", `"ab\"`, `'$."` + q + `ab\\` + q + `"'`, `'$."\\"ab\\\\\\""'`, `E'"ab\\"'`},
		{"quoted with bad escape", `"a\x"`, `'$."` + q + `a\\x` + q + `"'`, `'$."\\"a\\\\x\\""'`, `E'"a\\x"'`},
		{"well quoted", `"a.b"`, `'$."a.b"'`, `'$."a.b"'`, `'"a.b"'`},
		{"well quoted with escapes", `"a\"b\\c"`, `'$."a` + q + `b\\c"'`, `'$."a\\"b\\\\c"'`, `E'"a\\"b\\\\c"'`},
		{"newline", "a\nb", `'$."a\nb"'`, `'$."a\\nb"'`, "'a\nb'"},
		{"control", "a\x01b", `'$."a` + jsonU(1) + `b"'`, `'$."a\` + jsonU(1) + `b"'`, "'a\x01b'"},
		{"non-ASCII", "한글 키", `'$."한글 키"'`, `'$."한글 키"'`, `'한글 키'`},
		{"non-ASCII identifier", "한글", `'$.한글'`, `'$.한글'`, `'한글'`},
		{
			"long", long,
			`'$."` + strings.Repeat(`''`+q+`\\`, 2000) + `"'`,
			`'$."` + strings.Repeat(`''\\"\\\\`, 2000) + `"'`,
			`E'` + strings.Repeat(`''"\\`, 2000) + `'`,
		},
	}
}()

func selectWhere(d string, p *sql.Predicate) *sql.Selector {
	return sql.Dialect(d).Select("*").From(sql.Table("t")).Where(p)
}

func TestHostileSegmentHasKeyValueEQ(t *testing.T) {
	for _, tt := range hostileSegments {
		t.Run(tt.name, func(t *testing.T) {
			tests := []struct {
				input     *sql.Selector
				wantQuery string
				wantArgs  []any
			}{
				{
					selectWhere(dialect.SQLite, sqljson.HasKey("j", sqljson.Path(tt.seg))),
					"SELECT * FROM `t` WHERE Json_TYPE(`j`, " + tt.sqlite + ") IS NOT NULL", nil,
				},
				{
					selectWhere(dialect.SQLite, sqljson.ValueEQ("j", 1, sqljson.Path(tt.seg))),
					"SELECT * FROM `t` WHERE Json_EXTRACT(`j`, " + tt.sqlite + ") = ?", []any{1},
				},
				{
					selectWhere(dialect.MySql, sqljson.HasKey("j", sqljson.Path(tt.seg))),
					"SELECT * FROM `t` WHERE Json_EXTRACT(`j`, " + tt.mysql + ") IS NOT NULL", nil,
				},
				{
					selectWhere(dialect.MySql, sqljson.ValueEQ("j", "v", sqljson.Path(tt.seg))),
					"SELECT * FROM `t` WHERE Json_EXTRACT(`j`, " + tt.mysql + ") = ?", []any{"v"},
				},
				{
					selectWhere(dialect.Postgres, sqljson.HasKey("j", sqljson.Path(tt.seg))),
					`SELECT * FROM "t" WHERE "j"->` + tt.pgKey + ` IS NOT NULL`, nil,
				},
				{
					selectWhere(dialect.Postgres, sqljson.ValueEQ("j", 1, sqljson.Path(tt.seg))),
					`SELECT * FROM "t" WHERE ("j"->>` + tt.pgKey + `)::int = $1`, []any{1},
				},
			}
			for _, tc := range tests {
				query, args := tc.input.Query()
				require.NoError(t, tc.input.Err())
				require.Equal(t, tc.wantQuery, query)
				require.Equal(t, tc.wantArgs, args)
			}
		})
	}
}

func TestHostileSegmentOtherFuncs(t *testing.T) {
	for _, tt := range hostileSegments {
		t.Run(tt.name, func(t *testing.T) {
			path := sqljson.Path("x", tt.seg)
			// The path writers with a leading benign segment, to see that
			// the quoting is per segment.
			sqlite := `'$.x` + strings.TrimPrefix(tt.sqlite, `'$`)
			mysql := `'$.x` + strings.TrimPrefix(tt.mysql, `'$`)
			tests := []struct {
				input     *sql.Selector
				wantQuery string
			}{
				{
					selectWhere(dialect.SQLite, sqljson.ValueContains("j", 1, path)),
					"SELECT * FROM `t` WHERE EXISTS(SELECT * FROM Json_EACH(`j`, " + sqlite + ") WHERE `value` = ?)",
				},
				{
					selectWhere(dialect.SQLite, sqljson.ValueIsNull("j", path)),
					"SELECT * FROM `t` WHERE Json_TYPE(`j`, " + sqlite + ") = 'null'",
				},
				{
					selectWhere(dialect.SQLite, sqljson.LenEQ("j", 1, path)),
					"SELECT * FROM `t` WHERE Json_ARRAY_LENGTH(`j`, " + sqlite + ") = ?",
				},
				{
					selectWhere(dialect.MySql, sqljson.ValueIsNull("j", path)),
					"SELECT * FROM `t` WHERE Json_CONTAINS(`j`, 'null', " + mysql + ")",
				},
				{
					selectWhere(dialect.MySql, sqljson.ValueContains("j", 1, path)),
					"SELECT * FROM `t` WHERE Json_CONTAINS(`j`, ?, " + mysql + ") = ?",
				},
				{
					selectWhere(dialect.MySql, sqljson.LenGT("j", 1, path)),
					"SELECT * FROM `t` WHERE Json_LENGTH(`j`, " + mysql + ") > ?",
				},
				{
					selectWhere(dialect.Postgres, sqljson.ValueContains("j", 1, path)),
					`SELECT * FROM "t" WHERE ("j"->'x'->` + tt.pgKey + `)::jsonb @> $1`,
				},
				{
					selectWhere(dialect.Postgres, sqljson.LenEQ("j", 1, path)),
					`SELECT * FROM "t" WHERE JsonB_ARRAY_LENGTH("j"->'x'->` + tt.pgKey + `) = $1`,
				},
				{
					selectWhere(dialect.Postgres, sqljson.ValueIn("j", []any{"a", "b"}, path)),
					`SELECT * FROM "t" WHERE "j"->'x'->>` + tt.pgKey + ` IN ($1, $2)`,
				},
			}
			for _, tc := range tests {
				query, _ := tc.input.Query()
				require.NoError(t, tc.input.Err())
				require.Equal(t, tc.wantQuery, query)
			}
		})
	}
}

func TestHostileSegmentAppend(t *testing.T) {
	q := jsonU('"')
	tests := []struct {
		name, seg string
		// The path as PostgreSQL's text[] literal, and as SQLite's and
		// MySQL's path literal.
		pgArray, sqlite, mysql string
	}{
		{"benign", "a b", `'{x, a b}'`, `'$.x."a b"'`, `'$.x."a b"'`},
		{"single quote", `a'b`, `'{x, a''b}'`, `'$.x."a''b"'`, `'$.x."a''b"'`},
		{"double quote", `a"b`, `E'{x, "a\\"b"}'`, `'$.x."a` + q + `b"'`, `'$.x."a\\"b"'`},
		{"backslash", `a\b`, `E'{x, "a\\\\b"}'`, `'$.x."a\\b"'`, `'$.x."a\\\\b"'`},
		{"comma", `a,b`, `'{x, "a,b"}'`, `'$.x."a,b"'`, `'$.x."a,b"'`},
		{"braces", `}{`, `'{x, "}{"}'`, `'$.x."}{"'`, `'$.x."}{"'`},
		{"null", `NuLL`, `'{x, "NuLL"}'`, `'$.x.NuLL'`, `'$.x.NuLL'`},
		{"empty", ``, `'{x, ""}'`, `'$.x.""'`, `'$.x.""'`},
		{"leading space", ` a`, `'{x, " a"}'`, `'$.x." a"'`, `'$.x." a"'`},
		{"closing the literal", `a}') || ('{`, `'{x, "a}'') || (''{"}'`, `'$.x."a}'') || (''{"'`, `'$.x."a}'') || (''{"'`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := sqljson.Path("x", tt.seg)
			pgKey := `'` + strings.ReplaceAll(tt.seg, `'`, `''`) + `'`
			if strings.Contains(tt.seg, `\`) {
				pgKey = `E'` + strings.ReplaceAll(strings.ReplaceAll(tt.seg, `\`, `\\`), `'`, `''`) + `'`
			}

			u := sql.Dialect(dialect.Postgres).Update("t")
			sqljson.Append(u, "c", []string{"v"}, path)
			query, _ := u.Query()
			require.NoError(t, u.Err())
			value := `"c"->'x'->` + pgKey
			require.Equal(t, `UPDATE "t" SET "c" = CASE WHEN ((`+value+`)::jsonb IS NULL OR (`+value+`)::jsonb = 'null'::jsonb) `+
				`THEN jsonb_set("c", `+tt.pgArray+`, $1, true) ELSE jsonb_set("c", `+tt.pgArray+`, `+value+` || $2, true) END`, query)

			u = sql.Dialect(dialect.SQLite).Update("t")
			sqljson.Append(u, "c", []string{"v"}, path)
			query, _ = u.Query()
			require.NoError(t, u.Err())
			insert := strings.TrimSuffix(tt.sqlite, `'`) + `[#]'`
			require.Equal(t, "UPDATE `t` SET `c` = CASE WHEN (Json_TYPE(`c`, "+tt.sqlite+") IS NULL OR Json_TYPE(`c`, "+tt.sqlite+") = 'null') "+
				"THEN Json_SET(`c`, "+tt.sqlite+", Json(?)) ELSE Json_INSERT(`c`, "+insert+", ?) END", query)

			u = sql.Dialect(dialect.MySql).Update("t")
			sqljson.Append(u, "c", []string{"v"}, path)
			query, _ = u.Query()
			require.NoError(t, u.Err())
			require.Equal(t, "UPDATE `t` SET `c` = CASE WHEN (Json_TYPE(Json_EXTRACT(`c`, "+tt.mysql+")) IS NULL OR Json_TYPE(Json_EXTRACT(`c`, "+tt.mysql+")) = 'NULL') "+
				"THEN Json_SET(`c`, "+tt.mysql+", Json_ARRAY(?)) ELSE Json_ARRAY_APPEND(`c`, "+tt.mysql+", ?) END", query)
		})
	}
}

func TestDotPathHostile(t *testing.T) {
	// DotPath hands its segments to the same writers as Path.
	p := sqljson.DotPath(`a."b'c".d`)
	query, _ := selectWhere(dialect.SQLite, sqljson.HasKey("j", p)).Query()
	require.Equal(t, "SELECT * FROM `t` WHERE Json_TYPE(`j`, '$.a.\"b''c\".d') IS NOT NULL", query)
	query, _ = selectWhere(dialect.Postgres, sqljson.HasKey("j", p)).Query()
	require.Equal(t, `SELECT * FROM "t" WHERE "j"->'a'->'"b''c"'->'d' IS NOT NULL`, query)
}

func TestNULSegment(t *testing.T) {
	path := sqljson.Path("a\x00b")
	for _, d := range []string{dialect.SQLite, dialect.MySql, dialect.Postgres} {
		for _, p := range []*sql.Predicate{
			sqljson.HasKey("j", path),
			sqljson.ValueEQ("j", 1, path),
			sqljson.ValueIsNull("j", path),
			sqljson.ValueContains("j", 1, path),
			sqljson.LenEQ("j", 1, path),
		} {
			s := selectWhere(d, p)
			query, _ := s.Query()
			require.NotContains(t, query, "\x00", d)
			require.Contains(t, query, "NULL", d)
			require.ErrorContains(t, s.Err(), "NUL byte", "%s: %s", d, query)
		}
		// Append refuses it before it sets anything.
		u := sql.Dialect(d).Update("t")
		sqljson.Append(u, "c", []string{"v"}, path)
		require.ErrorContains(t, u.Err(), "NUL byte", d)
		require.True(t, u.Empty(), d)
	}
}
