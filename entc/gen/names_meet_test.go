// Copyright 2026 Seunghyun Hwang. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package gen

import (
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/protobuf-orm/ent/entc/load"
	"github.com/protobuf-orm/ent/schema/field"
	"github.com/stretchr/testify/require"
)

// richSchemas are schemas of every kind of field and edge the templates
// name differently, and of the names the namers rename: a field named field,
// ids, op, where, type, value and get_value, and a count beside the edge it
// counts.
func richSchemas() []*load.Schema {
	str := &field.TypeInfo{Type: field.TypeString}
	num := &field.TypeInfo{Type: field.TypeInt}
	id := field.Uuid("id").Descriptor().Info
	pos := func(i int) *load.Position { return &load.Position{Index: i} }
	return []*load.Schema{
		{
			Name: "Item",
			Fields: []*load.Field{
				{Name: "title", Info: str, Optional: true, Nillable: true, Default: true, DefaultValue: "", DefaultKind: reflect.String, Validators: 1, Position: pos(0)},
				{Name: "rank", Info: num, Optional: true, Default: true, DefaultValue: 0, DefaultKind: reflect.Int, UpdateDefault: true, Position: pos(1)},
				{Name: "weight", Info: &field.TypeInfo{Type: field.TypeFloat64}},
				{Name: "flag", Info: &field.TypeInfo{Type: field.TypeBool}, Optional: true, Default: true, DefaultValue: false, DefaultKind: reflect.Bool, Position: pos(3)},
				{Name: "blob", Info: &field.TypeInfo{Type: field.TypeBytes}, Optional: true, Sensitive: true},
				{Name: "tags", Info: &field.TypeInfo{Type: field.TypeJson, Ident: "[]string", RType: &field.RType{Kind: reflect.Slice, Ident: "[]string"}}, Optional: true},
				{Name: "labels", Info: &field.TypeInfo{Type: field.TypeJson, Ident: "map[string]string", RType: &field.RType{Kind: reflect.Map, Ident: "map[string]string"}}},
				{Name: "state", Info: &field.TypeInfo{Type: field.TypeEnum}, Enums: []struct{ N, V string }{{"on", "on"}, {"off", "off"}}, Default: true, DefaultValue: "on", Position: pos(7)},
				{Name: "date_created", Info: &field.TypeInfo{Type: field.TypeTime}, Immutable: true},
				{Name: "old", Info: num, Deprecated: true, Optional: true},
				{Name: "field", Info: num, Optional: true},
				{Name: "ids", Info: str, Optional: true},
				{Name: "op", Info: str},
				{Name: "where", Info: str},
				{Name: "type", Info: str},
				{Name: "value", Info: str},
				{Name: "peers_count", Info: num},
				{Name: "owner_id", Info: id, Optional: true},
				{Name: "maker_id", Info: id, Immutable: true},
			},
			Edges: []*load.Edge{
				{Name: "peers", Type: "Peer"},
				{Name: "owner", Type: "Peer", Unique: true, Field: "owner_id"},
				{Name: "made", Type: "Peer", Unique: true, Required: true, Immutable: true, Field: "maker_id"},
				{Name: "loose", Type: "Peer", Unique: true},
				{Name: "friends", Type: "Item"},
				{Name: "spouse", Type: "Item", Unique: true},
				{Name: "linked", Type: "Peer", Through: &struct{ N, T string }{"links", "Link"}},
			},
			Hooks:        []*load.Position{pos(0)},
			Interceptors: []*load.Position{pos(0)},
			Policy:       []*load.Position{pos(0)},
		},
		{
			Name: "Peer",
			Fields: []*load.Field{
				{Name: "id", Info: id, Default: true, DefaultKind: reflect.Func, Position: pos(0)},
				{Name: "name", Info: str, Unique: true},
				{Name: "item_id", Info: num, Optional: true},
			},
			Edges: []*load.Edge{
				{Name: "item", Type: "Item", RefName: "peers", Inverse: true, Unique: true, Field: "item_id"},
				{Name: "items", Type: "Item", RefName: "linked", Inverse: true, Through: &struct{ N, T string }{"links_back", "Link"}},
				{Name: "followers", Type: "Peer"},
				{Name: "following", Type: "Peer", RefName: "followers", Inverse: true},
			},
		},
		{
			Name:        "Link",
			Annotations: map[string]any{field.Annotation{}.Name(): &field.Annotation{Id: []string{"item_id", "peer_id"}}},
			Fields: []*load.Field{
				{Name: "item_id", Info: num},
				{Name: "peer_id", Info: id},
				{Name: "date_linked", Info: &field.TypeInfo{Type: field.TypeTime}},
			},
			Edges: []*load.Edge{
				{Name: "item", Type: "Item", Unique: true, Required: true, Field: "item_id"},
				{Name: "peer", Type: "Peer", Unique: true, Required: true, Field: "peer_id"},
			},
		},
	}
}

func richConfig() *Config {
	return &Config{
		Package:  "example.com/app/ent",
		Schema:   "example.com/app/schema",
		Target:   "/example.com/app/ent",
		Storage:  drivers[0],
		Features: AllFeatures,
	}
}

// TestNames_generated generates the code of schemas of every kind of field
// and edge, with every feature, and requires that every name it declares in
// each scope is one the names say it has, and no other: one computed for a
// schema, a field or an edge, or one of ent's own.
func TestNames_generated(t *testing.T) {
	own, err := ownNamesOf()
	require.NoError(t, err)
	require.Empty(t, own.foreign, "a generated type embeds one from outside whose methods knownForeign does not have")
	require.NotEmpty(t, own.names["{t}.Mutation"], "ent's own were not read")

	g, err := newGraph(richConfig(), richSchemas()...)
	require.NoError(t, err)
	require.NoError(t, g.checkNames(), "the probe has no names that meet")
	d, err := g.declaredNames()
	require.NoError(t, err)
	gn, err := g.generatedNames()
	require.NoError(t, err)
	want := gn.names

	// The type of an enum is a field's, and nothing but it declares there.
	enums := map[string]bool{}
	for _, n := range g.Nodes {
		for _, f := range n.EnumFields() {
			enums[n.PackageDir()+"."+trimPackage(f.Type.String(), n.Package())] = true
		}
	}
	scopes := map[string]bool{}
	for s := range d.names {
		scopes[s] = !enums[s]
	}
	for s := range want {
		scopes[s] = scopes[s] || !enums[s]
	}
	for _, scope := range slices.Sorted(maps.Keys(scopes)) {
		if !scopes[scope] {
			continue
		}
		got := slices.Sorted(maps.Keys(d.names[scope]))
		exp := slices.Sorted(maps.Keys(want[scope]))
		// A schema's, a field's and an edge's are what it declares; ent's own
		// are those of every schema, some of which a schema has only with a
		// construct (a type with no key of its own has no FirstId).
		var mine []string
		for n, os := range want[scope] {
			if slices.ContainsFunc(os, func(o *nameOwner) bool { return o != nil }) {
				mine = append(mine, n)
			}
		}
		if missing, extra := minus(got, exp), minus(mine, got); len(missing)+len(extra) > 0 {
			t.Errorf("the names of %q: declared and not known %q; known and not declared %q", scope, missing, extra)
		}
	}
}

// TestNames_ownProbe requires that the probe ownNames reads ent's own names
// from has every scope the rich schemas have, so that none of ent's own is
// missed for a construct the probe lacks.
func TestNames_ownProbe(t *testing.T) {
	own, err := ownNamesOf()
	require.NoError(t, err)
	for _, scope := range []string{"", "{t}", "{t}.Mutation", ".{T}", ".{T}Edges", ".{T}Query", ".{T}Mutation", ".{T}Create", ".{T}Update", ".{T}UpdateOne", ".{T}Upsert", ".{T}UpsertOne", ".{T}UpsertBulk", ".{T}Filter", ".{T}Client", ".Client", ".Tx", "migrate", "privacy", "hook", "intercept"} {
		require.Contains(t, own.names, scope)
	}
	require.Contains(t, own.embeds[".{T}Mutation"], "{t}.Mutation")
	updateSet := foreignScope + "github.com/protobuf-orm/ent/dialect/sql.UpdateSet"
	require.Contains(t, own.embeds[".{T}Upsert"], updateSet)
	require.True(t, own.names[updateSet]["SetNull"], "the methods of the UpdateSet an upsert embeds")
	require.True(t, own.used[".{T}Upsert"]["SetNull"], "what the upsert's methods select on it")
	require.False(t, strings.Contains(strings.ToLower(strings.Join(slices.Collect(maps.Keys(own.names[""])), " ")), ownMarker))
}

// minus is what of a is not in b.
func minus(a, b []string) (d []string) {
	for _, x := range a {
		if !slices.Contains(b, x) {
			d = append(d, x)
		}
	}
	return d
}

// TestNames_payday gives the names lesomnus/payday#369 probed its apps with
// -- Go's keywords and predeclared identifiers, and the words payday and its
// generated code use -- to schemas of the shapes protoc-gen-orm-ent writes
// for payday's: each name a required string, a unique one, an optional one
// with a default, an identifier with a default, and an edge with its key
// field, in entities that have a key, a tenant and the dates payday keeps.
// What it refuses must be what did not build there: the names that met
// another's, or ent's own.
func TestNames_payday(t *testing.T) {
	b, err := os.ReadFile("testdata/payday-names.txt")
	require.NoError(t, err)
	names := strings.Fields(string(b))
	require.Len(t, names, 540)
	// What payday's probe left out for the other generators: protoc-gen-orm-
	// service's ref and all, protoc-gen-orm-ent's tenant_id, which ent never
	// saw.
	names = slices.DeleteFunc(names, func(n string) bool { return n == "ref" || n == "all" || n == "tenant_id" })

	str := &field.TypeInfo{Type: field.TypeString}
	id := field.Uuid("id").Descriptor().Info
	tm := &field.TypeInfo{Type: field.TypeTime}
	entity := func(name string, fields []*load.Field, edges ...*load.Edge) *load.Schema {
		return &load.Schema{
			Name: name,
			Fields: append([]*load.Field{
				{Name: "id", Info: id, Unique: true, Immutable: true},
				{Name: "date_updated", Info: tm},
				{Name: "date_erased", Info: tm, Optional: true, Nillable: true},
				{Name: "date_created", Info: tm, Optional: true, Immutable: true},
				{Name: "tenant_id", Info: id, Immutable: true},
			}, fields...),
			Edges: append([]*load.Edge{{Name: "tenant", Type: "Tenant", Unique: true, Required: true, Immutable: true, Field: "tenant_id"}}, edges...),
		}
	}
	each := func(f func(n string) *load.Field) (fs []*load.Field) {
		for _, n := range names {
			fs = append(fs, f(n))
		}
		return fs
	}
	var edges []*load.Edge
	edgeFields := []*load.Field{{Name: "serial", Info: str}}
	for _, n := range names {
		edges = append(edges, &load.Edge{Name: n, Type: "ProbeTarget", Unique: true, Field: n + "_id"})
		edgeFields = append(edgeFields, &load.Field{Name: n + "_id", Info: id, Optional: true})
	}
	schemas := []*load.Schema{
		{Name: "Tenant", Fields: []*load.Field{{Name: "id", Info: id, Unique: true, Immutable: true}}},
		entity("ProbeTarget", []*load.Field{{Name: "code", Info: str, Unique: true}}),
		entity("Probe", each(func(n string) *load.Field { return &load.Field{Name: n, Info: str} })),
		entity("ProbeUniq", each(func(n string) *load.Field { return &load.Field{Name: n, Info: str, Unique: true} })),
		entity("ProbeEdge", edgeFields, edges...),
		entity("ProbeSecret", each(func(n string) *load.Field {
			return &load.Field{Name: n, Info: str, Optional: true, Default: true, DefaultValue: "", DefaultKind: reflect.String}
		})),
		entity("ProbeEvent", each(func(n string) *load.Field {
			return &load.Field{Name: n, Info: id, Optional: true, Default: true, DefaultKind: reflect.Func}
		})),
	}
	g, err := newGraph(&Config{Package: "example.com/app/ent", Storage: drivers[0], Features: AllFeatures}, schemas...)
	require.NoError(t, err)
	meets, err := g.nameMeets()
	require.NoError(t, err)

	// A name refused, and what it met: other names, or ent's own.
	refused := map[string][]string{}
	name := func(o *nameOwner) string {
		if o == nil {
			return "ent"
		}
		if e, ok := strings.CutSuffix(o.name, "_id"); ok && o.schema == "ProbeEdge" && slices.Contains(names, e) {
			return e
		}
		return o.name
	}
	for _, m := range meets {
		a, b := name(m.a), name(m.b)
		if !slices.Contains(refused[a], b) {
			refused[a] = append(refused[a], b)
			slices.Sort(refused[a])
		}
		t.Logf("%s.%s: %s %s, with %s", m.a.schema, m.a.name, m.name, g.scopeName(m.scope), b)
	}
	// What did not build in payday's probe, with what it met, and nothing else
	// (#29, and the edge added of #23); and null, which sql/upsert's setter
	// SetNull meets, a feature payday's apps do not turn on.
	require.Equal(t, map[string][]string{
		"edges": {"ent"}, "string": {"ent"}, "update": {"ent"},
		"in": {"by", "default", "field"}, "refs_in": {"refs"}, "subjects_in": {"subjects"}, "by_kind": {"kind"}, "cleared": {"clear"},
		"by": {"id"}, "ids": {"clear"}, "added": {"ent"},
		"null": {"ent"},
	}, refused)
}

// TestNames_issues refuses what #28 and #29 found the generated code could
// not take, each by what it meets and where; and every one of a graph at
// once.
func TestNames_issues(t *testing.T) {
	str := &field.TypeInfo{Type: field.TypeString}
	num := &field.TypeInfo{Type: field.TypeInt}
	optional := func(name string) *load.Field { return &load.Field{Name: name, Info: str, Optional: true} }
	defaulted := func(name string) *load.Field {
		return &load.Field{Name: name, Info: str, Optional: true, Default: true, DefaultValue: "", DefaultKind: reflect.String}
	}
	// An item with a tenant, and the fields and edges given.
	item := func(fields []*load.Field, edges ...*load.Edge) []*load.Schema {
		return []*load.Schema{
			{
				Name:   "Item",
				Fields: append([]*load.Field{{Name: "tenant_id", Info: num}}, fields...),
				Edges:  append([]*load.Edge{{Name: "tenant", Type: "Tenant", Unique: true, Required: true, Field: "tenant_id"}}, edges...),
			},
			{Name: "Tenant"},
		}
	}
	for _, tt := range []struct {
		schemas []*load.Schema
		err     string
	}{
		// #29: a row's members.
		{item(stringFields("edges")), `Item.edges: its generated Edges on Item meets ent's own Edges`},
		{item(stringFields("string")), `Item.string: its generated String on Item meets ent's own String`},
		{item(stringFields("update")), `Item.update: its generated Update on Item meets ent's own Update`},
		{item(stringFields("unwrap")), `Item.unwrap: its generated Unwrap on Item meets ent's own Unwrap`},
		{item(stringFields("query_tenant")), `Item.query_tenant: its generated QueryTenant on Item meets Item.tenant's QueryTenant`},
		{item(stringFields("mutation")), `Item.mutation: its generated Mutation in package item meets ent's own Mutation`},
		// #29: pairs whose names meet.
		{item(stringFields("field", "in")), `Item.in: its generated FieldIn in package item meets Item.field's FieldIn`},
		{item(stringFields("by", "in")), `Item.in: its generated ByIn in package item meets Item.by's ByIn`},
		{item([]*load.Field{{Name: "default", Info: str}, defaulted("in")}), `Item.in: its generated DefaultIn in package item meets Item.default's DefaultIn`},
		{item(stringFields("refs", "refs_in")), `Item.refs_in: its generated RefsIn in package item meets Item.refs's RefsIn`},
		{item(stringFields("subjects", "subjects_in")), `Item.subjects_in: its generated SubjectsIn in package item meets Item.subjects's SubjectsIn`},
		{item(stringFields("kind", "by_kind")), `Item.by_kind: its generated ByKind in package item meets Item.kind's ByKind`},
		{item([]*load.Field{optional("clear"), optional("cleared")}), `Item.cleared: its generated ClearCleared on item.Mutation meets Item.clear's ClearCleared`},
		{item([]*load.Field{{Name: "by_id", Info: num, Optional: true}}, &load.Edge{Name: "by", Type: "Tenant", Unique: true, Field: "by_id"}),
			`Item.by_id: its generated ById in package item meets Item.id's ById`},
		{item(nil, &load.Edge{Name: "clear", Type: "Tenant"}, &load.Edge{Name: "ids", Type: "Tenant"}),
			`Item.ids: its generated ClearIds on item.Mutation meets Item.clear's ClearIds`},
		// #28: a field beside set_<it>, exec_context, and two schemas that meet.
		{item(stringFields("name", "set_name")), `Item.set_name: its generated SetName on item.Mutation meets Item.name's SetName`},
		{item(stringFields("exec_context")), `Item.exec_context: its generated ExecContext on ItemMutation meets ent's own ExecContext`},
		{item(stringFields("query_context")), `Item.query_context: its generated QueryContext on ItemMutation meets ent's own QueryContext`},
		{[]*load.Schema{{Name: "User"}, {Name: "UserFilter"}}, `UserFilter: its generated UserFilter in package gen meets User's UserFilter`},
		{[]*load.Schema{{Name: "User"}, {Name: "UserQuery"}}, `UserQuery: its generated UserQuery in package gen meets User's UserQuery`},
		// What sql/upsert's setter meets, refused with the feature off.
		{item([]*load.Field{{Name: "null", Info: str}, optional("note")}), `Item.null: its generated SetNull on ItemUpsert meets ent's own SetNull`},
	} {
		require.EqualError(t, namesGraph(nil, tt.schemas...), "entc/gen: "+tt.err+"; name it otherwise")
	}

	// Every one at once, in the order the schemas declare them.
	err := namesGraph(nil, item(append(stringFields("edges", "field", "in"), optional("clear"), optional("cleared")))...)
	require.EqualError(t, err, "entc/gen: "+strings.Join([]string{
		"Item.edges: its generated Edges on Item meets ent's own Edges; name it otherwise",
		"Item.in: its generated FieldIn in package item meets Item.field's FieldIn; name it otherwise",
		"Item.cleared: its generated ClearCleared on item.Mutation meets Item.clear's ClearCleared; name it otherwise",
	}, "\n"))

	// What only hides a name ent's code does not reach through the type is
	// taken: Dialect's setter, which the upsert's UpdateSet has promoted, and
	// an edge named context, whose QueryContext the row and the client have
	// beside the one sql/execquery gives their config.
	require.NoError(t, namesGraph(AllFeatures, item(stringFields("dialect"), &load.Edge{Name: "context", Type: "Tenant"})...))
}
