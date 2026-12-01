// Copyright 2019-present Facebook Inc. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package sqljson

import (
	"fmt"
	"strings"

	"github.com/protobuf-orm/ent/dialect"
	"github.com/protobuf-orm/ent/dialect/sql"
)

// A JSON path is written into the statement text, not bound as an argument:
// MySQL and SQLite accept only a constant path in some places (expression
// indexes, generated columns), and PostgreSQL's -> needs the key's type known
// at plan time. So every path segment, whatever string the caller gave, is
// quoted twice on its way into the statement: once for the engine's JSON path
// syntax (a member name in "$.\"name\"", an element of a text[] literal), and
// then the whole path once more as a SQL string literal by writeLiteral.
//
// A segment that needs neither quoting is written exactly as it always was,
// because expression indexes on JSON paths match on the statement text.

var (
	// SQLite string literals have no escape character: only ' is special.
	sqliteLiteral = strings.NewReplacer(`'`, `''`)
	// MySQL string literals take both '' and \', and treat \ as an escape
	// unless sql_mode has NO_BACKSLASH_ESCAPES. Doubling both characters
	// keeps the literal closed under either mode. Under NO_BACKSLASH_ESCAPES
	// a string that contains a backslash then reads as one with two of them
	// at each place: it names a different key (which normally does not
	// exist), it cannot end the literal early.
	mysqlLiteral = strings.NewReplacer(`'`, `''`, `\`, `\\`)
	// PostgreSQL treats \ in '…' as an escape only when
	// standard_conforming_strings is off, and always in E'…'. A string
	// with a backslash is written as E'…' so that its meaning does not
	// depend on the setting; '' closes neither form.
	pgLiteral  = strings.NewReplacer(`'`, `''`)
	pgELiteral = strings.NewReplacer(`'`, `''`, `\`, `\\`)
)

// writeLiteral writes s to b as a SQL string literal for b's dialect. It is
// the one place in this package where a string becomes literal text in a
// statement.
//
// The rules assume the connection's character set is UTF-8 (as ent uses), in
// which neither ' nor \ is ever a byte of a multi-byte character.
//
// A string with a NUL byte is refused (see refuseNUL).
func writeLiteral(b *sql.Builder, s string) {
	if refuseNUL(b, s) {
		return
	}
	switch b.Dialect() {
	case dialect.SQLite:
		b.B('\'').S(sqliteLiteral.Replace(s)).B('\'')
	case dialect.Postgres:
		if strings.IndexByte(s, '\\') >= 0 {
			b.S("E'").S(pgELiteral.Replace(s)).B('\'')
		} else {
			b.B('\'').S(pgLiteral.Replace(s)).B('\'')
		}
	default:
		// MySQL, and a builder with no dialect, which this package writes
		// in MySQL's form.
		b.B('\'').S(mysqlLiteral.Replace(s)).B('\'')
	}
}

// refuseNUL reports whether s has a NUL byte, and if so records a builder
// error and writes NULL where the literal would have been: a path that is
// NULL selects nothing. A NUL cannot be written into the statement as it is
// (PostgreSQL rejects it in text, SQLite stops reading the statement at it)
// and a key with one is not worth an escape whose meaning differs by engine.
func refuseNUL(b *sql.Builder, s string) bool {
	if strings.IndexByte(s, 0) < 0 {
		return false
	}
	b.AddError(fmt.Errorf("sqljson: JSON path segment %q contains a NUL byte", s))
	b.S("NULL")
	return true
}

// writeMemberName writes name as a double-quoted member name of a MySQL or
// SQLite JSON path ("$.\"name\""), escaped so that no character of the name
// can end it or start another step of the path.
//
// MySQL reads a quoted member name as a JSON string, so " and \ are written
// \" and \\, and control characters with their JSON escapes.
//
// SQLite is written the same way except for ", which is written as its
// JSON \u escape (\u0022) rather than as \". The reason is SQLite's history:
//
//   - The SQLite this was checked against (3.53.4, which has the JSON code
//     rewritten for JSONB in 3.45.0) skips \" when it looks for the end of
//     a quoted label and decodes every escape in the label before comparing it with
//     the decoded key. Both \" and \u0022 name exactly the key asked for.
//   - Older versions (the json1 code before that rewrite, as its source
//     reads; not run here) end a quoted label at the first " whatever
//     precedes it, and compare the label byte for byte with the key as it is
//     spelled in the stored JSON text. There \" would end the label early
//     and the rest of the name would be read as further path steps, which
//     can name another key. \u0022 has no " in it, so the label always ends
//     where it is meant to; it then matches the same key spelled the same
//     way in the document, or (as a key with " is usually stored as \")
//     nothing.
//
// So on every version the predicate addresses the key asked for or nothing,
// never another key. \\ and the control escapes are the spellings JSON
// encoders use, so on old versions they match the usual stored spelling.
func writeMemberName(sb *strings.Builder, name string, sqlite bool) {
	sb.WriteByte('"')
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c == '"' && sqlite:
			sb.WriteString(sqliteQuoteEscape)
		case c == '"' || c == '\\':
			sb.WriteByte('\\')
			sb.WriteByte(c)
		case c < 0x20:
			writeControlEscape(sb, c)
		default:
			sb.WriteByte(c)
		}
	}
	sb.WriteByte('"')
}

// sqliteQuoteEscape is how a " in a member name is written for SQLite: its
// JSON \u escape (see writeMemberName).
const sqliteQuoteEscape = `\` + "u0022"

// writeQuotedName writes a member name the caller quoted already, which
// isWellQuoted accepted. MySQL reads it as written. For SQLite, the escape
// \" in it is written as sqliteQuoteEscape, for the reason given on
// writeMemberName; the other escapes are kept.
func writeQuotedName(sb *strings.Builder, quoted string, sqlite bool) {
	if !sqlite {
		sb.WriteString(quoted)
		return
	}
	for i := 0; i < len(quoted); i++ {
		c := quoted[i]
		if c == '\\' && i+1 < len(quoted) {
			if quoted[i+1] == '"' {
				sb.WriteString(sqliteQuoteEscape)
			} else {
				sb.WriteByte(c)
				sb.WriteByte(quoted[i+1])
			}
			i++
			continue
		}
		sb.WriteByte(c)
	}
}

func writeControlEscape(sb *strings.Builder, c byte) {
	switch c {
	case '\b':
		sb.WriteString(`\b`)
	case '\f':
		sb.WriteString(`\f`)
	case '\n':
		sb.WriteString(`\n`)
	case '\r':
		sb.WriteString(`\r`)
	case '\t':
		sb.WriteString(`\t`)
	default:
		const hex = "0123456789abcdef"
		sb.WriteString(`\u00`)
		sb.WriteByte(hex[c>>4])
		sb.WriteByte(hex[c&0xf])
	}
}

// isWellQuoted reports whether s is a member name the caller quoted already:
// it starts and ends with ", and inside them every " and \ is part of a JSON
// escape and there is no control character. Any other segment that starts
// and ends with " is a plain name, quoted like any other.
func isWellQuoted(s string) bool {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return false
	}
	in := s[1 : len(s)-1]
	for i := 0; i < len(in); i++ {
		switch c := in[i]; {
		case c == '"' || c < 0x20:
			return false
		case c == '\\':
			if i+1 == len(in) {
				return false
			}
			switch in[i+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i++
			case 'u':
				if i+6 > len(in) || !isHex(in[i+2:i+6]) {
					return false
				}
				i += 5
			default:
				return false
			}
		}
	}
	return true
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case '0' <= c && c <= '9', 'a' <= c && c <= 'f', 'A' <= c && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// writeArrayElem writes s as an element of a PostgreSQL array literal
// ('{a,b}'), quoted with " and \-escaped when the array parser would
// otherwise read it differently: when it is empty or NULL, has a character
// the parser treats specially, starts or ends with white space, or has a
// control character.
func writeArrayElem(sb *strings.Builder, s string) {
	if !arrayElemNeedsQuote(s) {
		sb.WriteString(s)
		return
	}
	sb.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == '"' || c == '\\' {
			sb.WriteByte('\\')
		}
		sb.WriteByte(s[i])
	}
	sb.WriteByte('"')
}

func arrayElemNeedsQuote(s string) bool {
	if s == "" || strings.EqualFold(s, "NULL") || s[0] == ' ' || s[len(s)-1] == ' ' {
		return true
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"', c == '\\', c == ',', c == '{', c == '}', c < 0x20, c == 0x7f:
			return true
		}
	}
	return false
}
