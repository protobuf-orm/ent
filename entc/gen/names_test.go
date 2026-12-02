// Copyright 2026 Seunghyun Hwang. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package gen

import (
	"reflect"
	"strings"
	"testing"

	"github.com/protobuf-orm/ent/entc/load"
	"github.com/protobuf-orm/ent/schema/field"
	"github.com/stretchr/testify/require"
)

// namesGraph makes a graph of the schemas with the given features.
func namesGraph(features []Feature, schemas ...*load.Schema) error {
	_, err := NewGraph(&Config{
		Package:  "entc/gen",
		Storage:  drivers[0],
		IdType:   &field.TypeInfo{Type: field.TypeInt},
		Features: features,
	}, schemas...)
	return err
}

func stringFields(names ...string) []*load.Field {
	fs := make([]*load.Field, len(names))
	for i, n := range names {
		fs[i] = &load.Field{Name: n, Info: &field.TypeInfo{Type: field.TypeString}}
	}
	return fs
}

// plainSchemas is a schema of the name in the plain shape protoc-gen-orm-ent
// writes: fields, an edge to another schema bound to a field, and the edge to
// its own kind it writes as two.
func plainSchemas(name string) []*load.Schema {
	str := &field.TypeInfo{Type: field.TypeString}
	return []*load.Schema{
		{
			Name: name,
			Fields: []*load.Field{
				{Name: "name", Info: str, Optional: true, Default: true, DefaultValue: "", DefaultKind: reflect.String, Position: &load.Position{}},
				{Name: "peer_id", Info: &field.TypeInfo{Type: field.TypeInt}},
				{Name: "follows_id", Info: &field.TypeInfo{Type: field.TypeInt}, Optional: true},
			},
			Edges: []*load.Edge{
				{Name: "peer", Type: "Peer", Unique: true, Required: true, Field: "peer_id"},
				{Name: "follows_inverse", Type: name},
				{Name: "follows", Type: name, Inverse: true, RefName: "follows_inverse", Unique: true, Field: "follows_id"},
			},
		},
		{Name: "Peer", Fields: []*load.Field{{Name: "name", Info: str}}},
	}
}

// protocGenOrmEnt is the features protoc-gen-orm-ent generates with.
var protocGenOrmEnt = []Feature{FeatureModifier, FeatureReturning}

// TestValidSchemaName_takenPackage refuses a schema whose name the generated
// code cannot take, as the probe found, for every schema and whatever the
// features; and takes the names whose package the generated code would hide
// but for its alias, which protoc-gen-orm-ent's fixture builds.
func TestValidSchemaName_takenPackage(t *testing.T) {
	for _, name := range builtByProtocGenOrmEnt {
		require.NoError(t, ValidSchemaName(name), name)
		for _, features := range [][]Feature{nil, protocGenOrmEnt, AllFeatures} {
			require.NoError(t, namesGraph(features, plainSchemas(name)...), name)
		}
	}
	for pkg, what := range takenPackage {
		schema := strings.ToUpper(pkg[:1]) + pkg[1:]
		msg := `schema lowercase name conflicts with ` + what + `: "` + pkg + `"`
		require.EqualError(t, ValidSchemaName(schema), msg)
		require.EqualError(t, namesGraph(nil, &load.Schema{Name: schema}), `entc/gen: create type `+schema+`: `+msg)
	}
}

// TestType_PackageAlias imports every schema's package by an alias, and
// names its package clause as before: by its directory, or by the alias when
// the directory's name is a package the generated code imports.
func TestType_PackageAlias(t *testing.T) {
	g, err := NewGraph(&Config{Package: "example.com/app/ent", Storage: drivers[0], IdType: &field.TypeInfo{Type: field.TypeInt}},
		&load.Schema{Name: "Ctx"}, &load.Schema{Name: "Time"})
	require.NoError(t, err)
	ctx, tm := g.Nodes[0], g.Nodes[1]
	require.Equal(t, "entctx", ctx.Package())
	require.Equal(t, "entctx", ctx.PackageAlias())
	require.Equal(t, "ctx", ctx.PackageName())
	require.Equal(t, "ctx", ctx.PackageDir())
	require.Equal(t, "enttime", tm.Package())
	require.Equal(t, "enttime", tm.PackageName())
	require.Equal(t, "time", tm.PackageDir())
}

// TestType_checkMethods_edge refuses an edge whose own mutation method is one
// every mutation has. Edges named added and removed are the only ones: their
// getters are AddedIds and RemovedIds, which the namers do not rename, and the
// ones the namers do rename never land on such a method.
func TestType_checkMethods_edge(t *testing.T) {
	for _, tt := range []struct {
		edge   string
		unique bool
		method string
	}{
		{"added", false, "AddedIds"},
		{"added", true, "AddedIds"},
		{"removed", false, "RemovedIds"},
		{"removed", true, "RemovedIds"},
	} {
		err := namesGraph(nil,
			&load.Schema{Name: "Item", Edges: []*load.Edge{{Name: tt.edge, Type: "Peer", Unique: tt.unique}}},
			&load.Schema{Name: "Peer"},
		)
		require.EqualError(t, err, `entc/gen: check "Item" method names: edge "`+tt.edge+`" of schema "Item" conflicts with the mutation method `+tt.method)
	}

	// Every name an edge's method can be made of, beside those two, compiles.
	var refused []string
	for m := range mutMethods {
		for _, rest := range append(trimmed(m), m) {
			name := snakeWords(rest)
			for _, unique := range []bool{false, true} {
				err := namesGraph(nil,
					&load.Schema{Name: "Item", Edges: []*load.Edge{{Name: name, Type: "Peer", Unique: unique}}},
					&load.Schema{Name: "Peer"},
				)
				if err != nil && strings.Contains(err.Error(), "method names") {
					refused = append(refused, name)
				}
			}
		}
	}
	require.ElementsMatch(t, []string{"added", "added", "removed", "removed"}, refused)
}

// trimmed is what is left of m without each pair of words an edge's methods
// put around its name.
func trimmed(m string) (rest []string) {
	for _, a := range [][2]string{
		{"Set", "Id"}, {"Add", "Ids"}, {"Remove", "Ids"}, {"Removed", "Ids"}, {"", "Ids"}, {"", "Id"},
		{"Clear", ""}, {"", "Cleared"}, {"Reset", ""},
	} {
		if len(m) > len(a[0])+len(a[1]) && m[:len(a[0])] == a[0] && m[len(m)-len(a[1]):] == a[1] {
			rest = append(rest, m[len(a[0]):len(m)-len(a[1])])
		}
	}
	return rest
}

// TestType_checkMethods_entql refuses a field whose getter is the Filter
// method entql gives the query and the mutation, with entql on or not: a
// schema that took it could not turn entql on without renaming the field.
func TestType_checkMethods_entql(t *testing.T) {
	item := func() *load.Schema { return &load.Schema{Name: "Item", Fields: stringFields("filter")} }
	for _, features := range [][]Feature{{FeatureEntQL}, nil} {
		require.EqualError(t, namesGraph(features, item()),
			`entc/gen: check "Item" method names: field "filter" of schema "Item" conflicts with the method Filter that entql generates on the query and the mutation`)
	}
	require.NoError(t, namesGraph([]Feature{FeatureEntQL}, &load.Schema{Name: "Item", Fields: stringFields("filters", "where_filter")}))
}

// TestType_checkMethods_old refuses two fields where the old-value getter of
// one is the getter of the other: name and old_name, and through the namers,
// which put Get before a getter that every mutation has, field and old_field,
// and field and get_old_field.
func TestType_checkMethods_old(t *testing.T) {
	for _, tt := range []struct{ a, b, method string }{
		{"name", "old_name", "OldName"},
		{"field", "old_field", "GetOldField"},
		{"field", "get_old_field", "GetOldField"},
	} {
		for _, fields := range [][]string{{tt.a, tt.b}, {tt.b, tt.a}} {
			err := namesGraph(nil, &load.Schema{Name: "Item", Fields: stringFields(fields...)})
			require.EqualError(t, err, `entc/gen: check "Item" method names: field "`+tt.b+`" of schema "Item" conflicts with field "`+tt.a+`": the getter of one and the old-value getter of the other are both `+tt.method)
		}
	}
	require.NoError(t, namesGraph(nil, &load.Schema{Name: "Item", Fields: stringFields("name", "old", "name_old", "old_names")}))
}
