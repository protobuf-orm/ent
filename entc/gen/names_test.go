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
