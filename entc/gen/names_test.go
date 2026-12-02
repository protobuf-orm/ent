// Copyright 2026 Seunghyun Hwang. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package gen

import (
	"testing"

	"github.com/protobuf-orm/ent/entc/load"
	"github.com/protobuf-orm/ent/schema/field"
	"github.com/stretchr/testify/require"
)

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
