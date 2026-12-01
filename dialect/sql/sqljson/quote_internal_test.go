// Copyright 2019-present Facebook Inc. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package sqljson

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/protobuf-orm/ent/dialect"
	"github.com/protobuf-orm/ent/dialect/sql"
	"github.com/stretchr/testify/require"
)

// The reference lexers below read a SQL string literal the way each engine
// does, from the start of s. They return the index of the quote that ends
// the literal and the string it denotes, or -1 if the literal never ends.

// lexSQLite reads a SQLite literal: only ” is special.
func lexSQLite(s string) (int, string) {
	if !strings.HasPrefix(s, "'") {
		return -1, ""
	}
	return lexQuoted(s, 1, false)
}

// lexMySQL reads a MySQL literal, with \ as an escape or (under
// NO_BACKSLASH_ESCAPES) as an ordinary character.
func lexMySQL(s string, backslashEscapes bool) (int, string) {
	if !strings.HasPrefix(s, "'") {
		return -1, ""
	}
	return lexQuoted(s, 1, backslashEscapes)
}

// lexPostgres reads a PostgreSQL literal, '…' or E'…'. A '…' literal has \
// as an escape only when standard_conforming_strings is off.
func lexPostgres(s string, standardConforming bool) (int, string) {
	switch {
	case strings.HasPrefix(s, "E'"):
		return lexQuoted(s, 2, true)
	case strings.HasPrefix(s, "'"):
		return lexQuoted(s, 1, !standardConforming)
	}
	return -1, ""
}

func lexQuoted(s string, i int, backslash bool) (int, string) {
	var v strings.Builder
	for i < len(s) {
		switch c := s[i]; {
		case c == '\'' && i+1 < len(s) && s[i+1] == '\'':
			v.WriteByte('\'')
			i += 2
		case c == '\'':
			return i, v.String()
		case c == '\\' && backslash:
			if i+1 == len(s) {
				return -1, ""
			}
			// Only \\ and \' matter here; the writer emits no other.
			v.WriteByte(s[i+1])
			i += 2
		default:
			v.WriteByte(c)
			i++
		}
	}
	return -1, ""
}

// lexMember reads a double-quoted member name of a JSON path from the start
// of s. With quoteEnds (SQLite before 3.45) the name ends at the first ",
// otherwise (MySQL, SQLite since) \" does not end it. It returns the index
// of the closing quote and the name with JSON escapes decoded.
func lexMember(s string, quoteEnds bool) (int, string) {
	if !strings.HasPrefix(s, `"`) {
		return -1, ""
	}
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			return i, decodeJSON(s[1:i])
		case '\\':
			if !quoteEnds {
				i++
			}
		}
	}
	return -1, ""
}

// decodeJSON decodes the escapes of a JSON string body.
func decodeJSON(s string) string {
	var (
		v     strings.Builder
		units []uint16
	)
	flush := func() {
		if len(units) > 0 {
			v.WriteString(string(utf16.Decode(units)))
			units = units[:0]
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			flush()
			v.WriteByte(c)
			continue
		}
		i++
		if s[i] == 'u' && i+5 <= len(s) {
			n, err := strconv.ParseUint(s[i+1:i+5], 16, 16)
			if err == nil {
				units = append(units, uint16(n))
				i += 4
				continue
			}
		}
		flush()
		switch s[i] {
		case 'b':
			v.WriteByte('\b')
		case 'f':
			v.WriteByte('\f')
		case 'n':
			v.WriteByte('\n')
		case 'r':
			v.WriteByte('\r')
		case 't':
			v.WriteByte('\t')
		default:
			v.WriteByte(s[i])
		}
	}
	flush()
	return v.String()
}

// lexArrayElem reads the one element of a PostgreSQL array literal "{…}".
func lexArrayElem(s string) (string, bool) {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return "", false
	}
	in := s[1 : len(s)-1]
	if !strings.HasPrefix(in, `"`) {
		if strings.ContainsAny(in, `"\,{}`) {
			return "", false
		}
		v := strings.Trim(in, " \t\n\r\v\f")
		return v, v == in && !strings.EqualFold(v, "NULL") && v != ""
	}
	var v strings.Builder
	for i := 1; i < len(in); i++ {
		switch in[i] {
		case '"':
			return v.String(), i == len(in)-1
		case '\\':
			i++
			if i == len(in) {
				return "", false
			}
		}
		v.WriteByte(in[i])
	}
	return "", false
}

func randomSegment(r *rand.Rand) string {
	alphabet := []string{
		`'`, `"`, `\`, `.`, `,`, `{`, `}`, `[`, `]`, `$`, ` `, `*`, `#`, "\n", "\t", "\x01", "\x7f",
		"a", "u", "E", "0", "1", "é", "한", "null",
	}
	var sb strings.Builder
	for n := r.IntN(12); n > 0; n-- {
		sb.WriteString(alphabet[r.IntN(len(alphabet))])
	}
	return sb.String()
}

func writeWith(d string, w func(*sql.Builder)) (string, error) {
	b := &sql.Builder{}
	b.SetDialect(d)
	w(b)
	return b.String(), b.Err()
}

func TestPathLiteralsEndWhereWritten(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		seg := randomSegment(r)
		if _, isIndex := isJsonIdx(seg); isIndex {
			continue
		}
		p := identPath("c", Path(seg))
		// The member name the path should address.
		name := seg
		if isWellQuoted(seg) {
			name = decodeJSON(seg[1 : len(seg)-1])
		}

		// SQLite: one literal, then one label that ends at its first "
		// (as old versions read it), which decodes to the name.
		out, err := writeWith(dialect.SQLite, p.mysqlPath)
		require.NoError(t, err)
		end, path := lexSQLite(out)
		require.Equal(t, len(out)-1, end, "segment %q: %s", seg, out)
		checkMember(t, seg, name, path, true)

		// MySQL, under either sql_mode.
		out, err = writeWith(dialect.MySql, p.mysqlPath)
		require.NoError(t, err)
		end, path = lexMySQL(out, true)
		require.Equal(t, len(out)-1, end, "segment %q: %s", seg, out)
		checkMember(t, seg, name, path, false)
		end, _ = lexMySQL(out, false)
		require.Equal(t, len(out)-1, end, "segment %q (NO_BACKSLASH_ESCAPES): %s", seg, out)

		// PostgreSQL text path: "c"->'…', under either
		// standard_conforming_strings.
		out, err = writeWith(dialect.Postgres, p.pgTextPath)
		require.NoError(t, err)
		lit := strings.TrimPrefix(out, `"c"->`)
		for _, std := range []bool{true, false} {
			end, key := lexPostgres(lit, std)
			require.Equal(t, len(lit)-1, end, "segment %q: %s", seg, out)
			require.Equal(t, seg, key, "segment %q: %s", seg, out)
		}

		// PostgreSQL array path: '{…}', one element that is the segment.
		out, err = writeWith(dialect.Postgres, p.pgArrayPath)
		require.NoError(t, err)
		for _, std := range []bool{true, false} {
			end, arr := lexPostgres(out, std)
			require.Equal(t, len(out)-1, end, "segment %q: %s", seg, out)
			elem, ok := lexArrayElem(arr)
			require.True(t, ok, "segment %q: %s", seg, out)
			require.Equal(t, seg, elem, "segment %q: %s", seg, out)
		}
	}
}

// checkMember checks that a MySQL/SQLite path is "$" and one step that
// addresses name.
func checkMember(t *testing.T, seg, name, path string, sqlite bool) {
	t.Helper()
	require.True(t, strings.HasPrefix(path, "$."), "segment %q: %s", seg, path)
	step := path[2:]
	if seg == "*" || isIdentifier(seg) {
		require.Equal(t, seg, step)
		return
	}
	end, got := lexMember(step, sqlite)
	require.Equal(t, len(step)-1, end, "segment %q: %s", seg, path)
	require.Equal(t, name, got, "segment %q: %s", seg, path)
	if sqlite {
		// Read as SQLite since 3.45 reads it, too.
		end, got = lexMember(step, false)
		require.Equal(t, len(step)-1, end, "segment %q: %s", seg, path)
		require.Equal(t, name, got, "segment %q: %s", seg, path)
	}
}

func TestIsWellQuoted(t *testing.T) {
	for s, want := range map[string]bool{
		`""`:                 true,
		`"a"`:                true,
		`"a.b"`:              true,
		`"a\"b"`:             true,
		`"a\\"`:              true,
		`"a\/b"`:             true,
		`"` + `\` + `u00e9"`: true,
		`"`:                  false,
		`"a`:                 false,
		`a"`:                 false,
		`"a"b"`:              false,
		`"a\"`:               false,
		`"a\x"`:              false,
		`"` + `\` + `u00g9"`: false,
		`"` + `\` + `u00"`:   false,
		"\"a\nb\"":           false,
	} {
		require.Equal(t, want, isWellQuoted(s), "%q", s)
	}
}
