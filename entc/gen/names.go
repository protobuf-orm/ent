// Copyright 2026 Seunghyun Hwang. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package gen

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/protobuf-orm/ent/dialect/sql"
	"github.com/protobuf-orm/ent/entc/load"
	"github.com/protobuf-orm/ent/schema/field"
)

// The names the generated code declares, and the ones that meet.
//
// Every field, edge and schema gives the generated code identifiers of its
// own: a field named status gives its package the constant FieldStatus and
// the predicates StatusEQ and StatusIn, its mutation SetStatus and
// ResetStatus, the row the struct field Status. Two of them that are the
// same identifier in the same place do not compile, or one hides the other:
// a field field and a field in both make FieldIn, the constant of the one and
// the predicate of the other; a field edges is a struct field Edges beside
// the row's own. ent's output is not renamed for it; such a schema is
// refused when it is loaded, whatever the features, by names.
//
// A place is a scope: the declarations of a package, or the fields and
// methods of a type, with those of the types it embeds. A scope is keyed by
// the package's directory under the target, "" for the generated package
// itself, and the type after a dot: "user" for the package user, ".UserQuery"
// and "user.Mutation" for those types.
//
// What a field, an edge and a schema give each scope is computed by
// schemaNames from the namers the templates call, under the conditions they
// call them on. What ent declares of its own is not listed: ownNames
// generates the code of a probe whose every schema, field and edge is named
// with a marker, with every feature, parses it, and keeps what is not named
// after one. TestNames_generated generates a graph of every kind of field
// and edge and requires that what it declares is what the two say, scope by
// scope, so that a template that declares a name schemaNames does not know
// fails there and not in an app.

// A nameOwner is the field, the edge or the schema a generated name is for.
type nameOwner struct {
	schema string
	name   string // the field or the edge, or "" for the schema itself
	// family is shared by owners whose names may meet: an edge and the field
	// that holds its key are given one storage in the mutation, and the field's
	// setter stands for the edge's.
	family string
	seq    int // the order owners are declared in
}

func (o *nameOwner) String() string {
	if o.name == "" {
		return o.schema
	}
	return o.schema + "." + o.name
}

// nameScopes is what each scope declares: a name, and its owners. A nil
// owner is ent's own.
type nameScopes map[string]map[string][]*nameOwner

func (s nameScopes) add(scope, name string, o *nameOwner) {
	if s[scope] == nil {
		s[scope] = map[string][]*nameOwner{}
	}
	for _, p := range s[scope][name] {
		if p == o {
			return
		}
	}
	s[scope][name] = append(s[scope][name], o)
}

// schemaNames are the names the generated code declares for the schemas of
// the graph, by scope.
func (g *Graph) schemaNames() nameScopes {
	s := nameScopes{}
	seq := 0
	owner := func(t *Type, name, family string) *nameOwner {
		seq++
		return &nameOwner{schema: t.Name, name: name, family: t.Name + "/" + family, seq: seq}
	}
	schemas := map[string]*nameOwner{}
	for _, t := range g.Nodes {
		schemas[t.Name] = owner(t, "", "")
	}
	edges := map[*Edge]*nameOwner{}
	for _, t := range g.Nodes {
		fields := map[*Field]*nameOwner{}
		if t.HasOneFieldId() {
			fields[t.Id] = owner(t, t.Id.Name, "field:"+t.Id.Name)
		}
		for _, e := range t.Edges {
			edges[e] = owner(t, e.Name, "edge:"+e.Name)
		}
		for _, f := range t.Fields {
			family := "field:" + f.Name
			if e, err := f.Edge(); err == nil {
				family = "edge:" + e.Name
			}
			fields[f] = owner(t, f.Name, family)
		}
		t.schemaNames(s, schemas[t.Name], fields, edges, schemas)
	}
	// A key the generated code keeps for an edge that has no field for it.
	for _, t := range g.Nodes {
		for _, fk := range t.UnexportedForeignKeys() {
			o := edges[fk.Edge]
			if o == nil {
				o = schemas[t.Name]
			}
			s.add("."+t.Name, fk.StructField(), o)
		}
	}
	// The tables, of the schemas and the joins of their edges.
	if tables, err := g.Tables(); err == nil {
		for _, tb := range tables {
			var o *nameOwner
			for _, t := range g.Nodes {
				if t.Table() == tb.Name {
					o = schemas[t.Name]
				}
				for _, e := range t.Edges {
					if o == nil && e.M2M() && !e.IsInverse() && e.Rel.Table == tb.Name {
						o = edges[e]
					}
				}
			}
			if o == nil {
				continue
			}
			s.add("migrate", pascal(tb.Name)+"Columns", o)
			s.add("migrate", pascal(tb.Name)+"Table", o)
		}
	}
	return s
}

// schemaNames adds the names the generated code declares for the schema t,
// its fields and its edges.
func (t *Type) schemaNames(s nameScopes, o *nameOwner, fields map[*Field]*nameOwner, edges map[*Edge]*nameOwner, schemas map[string]*nameOwner) {
	pkg := t.PackageDir()
	in := func(typ string) string { return "." + typ }
	of := func(typ string) string { return pkg + "." + typ }

	// The schema's own, in the generated package and the others.
	for _, n := range []string{
		t.Name, t.ClientName(), t.CreateName(), t.CreateBulkName(), t.DeleteName(), t.DeleteOneName(),
		t.FilterName(), t.Name + "GroupBy", t.MutationName(), t.QueryName(), t.Name + "Select",
		t.UpdateName(), t.UpdateOneName(), t.Name + "Upsert", t.Name + "UpsertBulk", t.Name + "UpsertOne",
		sliceType(t.Name), "New" + t.ClientName(), t.TypeName(), camel(t.Name) + "Option", "new" + t.MutationName(),
	} {
		s.add("", n, o)
	}
	if len(t.Edges) > 0 {
		s.add("", t.Name+"Edges", o)
	}
	// The query its selection embeds.
	s.add(in(t.Name+"Select"), t.QueryName(), o)
	if t.HasOneFieldId() {
		s.add("", "with"+t.Name, o)
		s.add("", "with"+t.Name+"Id", o)
	}
	for _, scope := range []string{".Client", ".Tx", ".hooks", ".inters", "internal.SchemaConfig"} {
		s.add(scope, t.Name, o)
	}
	s.add("hook", t.Name+"Func", o)
	s.add("intercept", t.Name+"Func", o)
	s.add("intercept", "Traverse"+t.Name, o)
	s.add("privacy", t.Name+"QueryRuleFunc", o)
	s.add("privacy", t.Name+"MutationRuleFunc", o)
	s.add("predicate", t.Name, o)
	if t.HasValueScanner() {
		s.add("predicate", t.Name+"OrErr", o)
	}
	s.add(in(t.Name), t.ValueName(), o)
	for _, rt := range t.RelatedTypes() {
		withId := t.HasCompositeId()
		if !withId && rt.HasOneFieldId() && rt.Id.StorageKey() != t.Id.StorageKey() {
			withId = true
		}
		if withId {
			s.add(pkg, rt.Name+"FieldId", schemas[rt.Name])
		}
	}

	// The fields', the id's first.
	all := t.Fields
	if t.HasOneFieldId() {
		id := t.Id
		fo := fields[id]
		s.add(pkg, id.Constant(), fo)
		s.add(pkg, "Id", fo)
		for _, op := range opsOf(id) {
			s.add(pkg, "Id"+op.Name(), fo)
		}
		s.add(pkg, id.OrderName(), fo)
		s.add(in(t.Name), "Id", fo)
		s.add(in(t.MutationName()), id.BuilderField(), fo)
		s.add(in(t.MutationName()), "Id", fo)
		s.add(in(t.FilterName()), "WhereId", fo)
		if id.UserDefined {
			s.add(in(t.MutationName()), "SetId", fo)
			if id.Default {
				s.add(pkg, id.DefaultName(), fo)
			}
			if id.Validators > 0 {
				s.add(pkg, id.Validator(), fo)
			}
		}
	}
	creates := slices.Clone(all)
	if !t.HasCompositeId() && t.HasOneFieldId() && t.Id.UserDefined {
		creates = append(creates, t.Id)
	}
	mutable := t.MutableFields()
	for _, f := range all {
		fo := fields[f]
		sf := f.StructField()
		s.add(pkg, f.Constant(), fo)
		hasP := !f.IsJson() && !f.IsEnum()
		comparable := f.ConvertedToBasic() || f.Type.Valuer() || f.HasValueScanner()
		undeclared := !slices.Contains([]string{"Label", "OrderOption", "Hooks", "Policy", "Table", "FieldId"}, sf)
		if hasP && comparable && undeclared {
			s.add(pkg, sf, fo)
		}
		for _, op := range opsOf(f) {
			s.add(pkg, sf+op.Name(), fo)
		}
		if f.Type.Comparable() {
			s.add(pkg, f.OrderName(), fo)
		}
		if f.Default {
			s.add(pkg, f.DefaultName(), fo)
		}
		if f.UpdateDefault {
			s.add(pkg, f.UpdateDefaultName(), fo)
		}
		if f.Validators > 0 || f.IsEnum() {
			s.add(pkg, f.Validator(), fo)
		}
		if f.IsEnum() && !f.HasGoType() {
			s.add(pkg, trimPackage(f.Type.String(), t.Package()), fo)
			for _, e := range f.Enums {
				s.add(pkg, e.Name, fo)
			}
		}
		s.add(in(t.Name), sf, fo)

		// The mutation, in the schema's package, and the generated package's
		// that embeds it.
		mut := of("Mutation")
		s.add(mut, f.MutationSet(), fo)
		s.add(mut, f.MutationGet(), fo)
		if f.SupportsMutationAdd() {
			s.add(mut, f.MutationAdd(), fo)
			s.add(mut, f.MutationAdded(), fo)
		}
		if f.SupportsMutationAppend() {
			s.add(mut, f.MutationAppend(), fo)
			s.add(mut, f.MutationAppended(), fo)
		}
		if f.Optional {
			s.add(mut, f.MutationClear(), fo)
			s.add(mut, f.MutationCleared(), fo)
		}
		s.add(mut, f.MutationReset(), fo)
		if !f.IsEdgeField() {
			s.add(mut, f.BuilderField(), fo)
			if f.SupportsMutationAdd() {
				s.add(mut, "add"+f.BuilderField(), fo)
			}
			if f.SupportsMutationAppend() {
				s.add(mut, "append"+f.BuilderField(), fo)
			}
		}
		if t.HasOneFieldId() {
			s.add(in(t.MutationName()), f.MutationGetOld(), fo)
		}
		s.add(in(t.FilterName()), "Where"+sf, fo)
	}
	for _, f := range creates {
		fo := fields[f]
		sf := f.StructField()
		s.add(in(t.CreateName()), "Set"+sf, fo)
		if !f.Type.Nillable && (f.Optional || f.Default) && !setterTaken(creates, f) {
			s.add(in(t.CreateName()), "SetNillable"+sf, fo)
		}
	}
	for _, f := range mutable {
		fo := fields[f]
		sf := f.StructField()
		for _, b := range []string{t.UpdateName(), t.UpdateOneName()} {
			s.add(in(b), "Set"+sf, fo)
			if !f.Type.Nillable && !f.UpdateDefault && !setterTaken(mutable, f) {
				s.add(in(b), "SetNillable"+sf, fo)
			}
			if f.SupportsMutationAdd() {
				s.add(in(b), f.MutationAdd(), fo)
			}
			if f.SupportsMutationAppend() {
				s.add(in(b), f.MutationAppend(), fo)
			}
			if f.Optional {
				s.add(in(b), "Clear"+sf, fo)
			}
		}
		for _, b := range []string{t.Name + "Upsert", t.Name + "UpsertOne", t.Name + "UpsertBulk"} {
			s.add(in(b), "Set"+sf, fo)
			s.add(in(b), "Update"+sf, fo)
			if f.SupportsMutationAdd() {
				s.add(in(b), "Add"+sf, fo)
			}
			if f.Optional {
				s.add(in(b), "Clear"+sf, fo)
			}
		}
	}

	// The edges'.
	for _, e := range t.Edges {
		eo := edges[e]
		sf := e.StructField()
		s.add(pkg, e.Constant(), eo)
		s.add(pkg, e.TableConstant(), eo)
		if t.Table() != e.Type.Table() {
			s.add(pkg, e.InverseTableConstant(), eo)
		}
		if e.M2M() {
			s.add(pkg, e.PKConstant(), eo)
		} else {
			s.add(pkg, e.ColumnConstant(), eo)
		}
		s.add(pkg, "Has"+sf, eo)
		s.add(pkg, "Has"+sf+"With", eo)
		if e.Unique {
			n, _ := e.OrderFieldName()
			s.add(pkg, n, eo)
		} else {
			n, _ := e.OrderCountName()
			s.add(pkg, n, eo)
			n, _ = e.OrderTermsName()
			s.add(pkg, n, eo)
		}
		s.add(pkg, "new"+pascal(e.Name)+"Step", eo)

		s.add(in(t.Name), "Query"+sf, eo)
		s.add(in(t.Name+"Edges"), sf, eo)
		s.add(in(t.Name+"Edges"), sf+"OrErr", eo)
		s.add(in(t.QueryName()), e.EagerLoadField(), eo)
		s.add(in(t.QueryName()), "Query"+pascal(e.Name), eo)
		s.add(in(t.QueryName()), "With"+sf, eo)
		s.add(in(t.QueryName()), "load"+sf, eo)
		s.add(in(t.ClientName()), "Query"+pascal(e.Name), eo)
		s.add(in(t.FilterName()), "WhereHas"+sf, eo)
		s.add(in(t.FilterName()), "WhereHas"+sf+"With", eo)
		if !e.Unique {
			s.add(in(t.Name), "Named"+sf, eo)
			s.add(in(t.Name), "appendNamed"+sf, eo)
			s.add(in(t.Name+"Edges"), "named"+sf, eo)
			s.add(in(t.QueryName()), e.EagerLoadNamedField(), eo)
			s.add(in(t.QueryName()), "WithNamed"+sf, eo)
		}
		if e.M2M() && !e.IsInverse() {
			s.add("internal.SchemaConfig", t.Name+sf, eo)
		}
	}
	for _, e := range t.EdgesWithId() {
		eo := edges[e]
		sf := e.StructField()
		mut := of("Mutation")
		ids := e.MutationAdd()
		if e.Unique {
			ids = e.MutationSet()
		}
		setter := !e.HasFieldSetter()
		s.add(mut, e.BuilderField(), eo)
		s.add(mut, "cleared"+e.BuilderField(), eo)
		if setter {
			s.add(mut, ids, eo)
		}
		s.add(mut, e.MutationClear(), eo)
		s.add(mut, e.MutationCleared(), eo)
		if !e.Unique {
			s.add(mut, "removed"+e.BuilderField(), eo)
			s.add(mut, e.MutationRemove(), eo)
			s.add(mut, "Removed"+sf+"Ids", eo)
		} else if setter {
			s.add(mut, sf+"Id", eo)
		}
		s.add(mut, sf+"Ids", eo)
		s.add(mut, e.MutationReset(), eo)

		op := "Add"
		if e.Unique {
			op = "Set"
		}
		builders := []string{t.CreateName()}
		if !e.Immutable {
			builders = append(builders, t.UpdateName(), t.UpdateOneName())
		}
		for i, b := range builders {
			if setter {
				s.add(in(b), ids, eo)
			}
			if e.Unique && e.Optional && setter {
				s.add(in(b), "SetNillable"+sf+"Id", eo)
			}
			s.add(in(b), op+sf, eo)
			if i == 0 {
				continue
			}
			s.add(in(b), e.MutationClear(), eo)
			if !e.Unique {
				s.add(in(b), "Remove"+pascal(e.Name)+"Ids", eo)
				s.add(in(b), "Remove"+sf, eo)
			}
		}
	}
}

// opsOf are the predicates of a field, as Field.Ops says, and with the
// storage driver's though the graph was made without one: its names are
// what the code generated with one declares.
func opsOf(f *Field) []Op {
	ops := fieldOps(f)
	storage := drivers[0]
	if f.cfg != nil && f.cfg.Storage != nil {
		storage = f.cfg.Storage
	}
	if (f.Name != "id" || !f.HasGoType()) && storage.Ops != nil {
		ops = append(ops, storage.Ops(f)...)
	}
	return ops
}

// setterTaken reports whether another of the fields has the setter that
// would be the nillable setter of f, which the builders then leave out.
func setterTaken(fields []*Field, f *Field) bool {
	for _, o := range fields {
		if o.Name != f.Name && o.MutationSet() == "SetNillable"+f.StructField() {
			return true
		}
	}
	return false
}

// ownNames are the names ent's output declares of its own, by scope, read
// from the code generated for a probe. A scope of a schema's type has the
// schema's name as "{T}", and its package's as "{t}".
type ownNames struct {
	names map[string]map[string]bool
	// embeds are the types a type embeds, whose fields and methods are
	// promoted to it, by scope.
	embeds map[string][]string
	// used are the names the generated code selects on a value of a type, by
	// the type's scope: through the type, a name one of its embedded types
	// has, which a name of the type's own hides, is not reached.
	used map[string]map[string]bool
	// foreign are the embedded types of a package outside the generated code,
	// which knownForeign does not have the methods of.
	foreign []string
}

// knownForeign are the types from outside the generated code that a
// generated type embeds, and whose methods are promoted to it.
var knownForeign = map[string]reflect.Type{
	"github.com/protobuf-orm/ent/dialect/sql.UpdateSet": reflect.TypeOf(&sql.UpdateSet{}),
}

var (
	ownOnce sync.Once
	own     *ownNames
	ownErr  error
)

// ownNamesOf generates the code of the probe once, and reads ent's own names
// from it: some quarter of a second, the first time a graph is made in a
// process. It executes the templates as Gen does, in the package's set of
// them, which a Gen running at the same time in another goroutine would use
// too.
func ownNamesOf() (*ownNames, error) {
	ownOnce.Do(func() { own, ownErr = readOwnNames() })
	return own, ownErr
}

// The probe's schemas: every name in them starts with ownMarker, and so does
// every name the generated code declares for one of them.
const ownMarker = "zq"

// ownProbe is a schema of every kind of field and edge, with a peer and an
// edge schema between them, all named after ownMarker.
func ownProbe() []*load.Schema {
	str := &field.TypeInfo{Type: field.TypeString}
	num := &field.TypeInfo{Type: field.TypeInt}
	pos := func(i int) *load.Position { return &load.Position{Index: i} }
	return []*load.Schema{
		{
			Name: "Zqa",
			Fields: []*load.Field{
				{Name: "zqf_str", Info: str, Optional: true, Nillable: true, Default: true, DefaultValue: "", DefaultKind: reflect.String, Validators: 1, Position: pos(0)},
				{Name: "zqf_num", Info: num, Optional: true, Default: true, DefaultValue: 0, DefaultKind: reflect.Int, UpdateDefault: true, Position: pos(1)},
				{Name: "zqf_json", Info: &field.TypeInfo{Type: field.TypeJson, Ident: "[]string", RType: &field.RType{Kind: reflect.Slice, Ident: "[]string"}}, Optional: true},
				{Name: "zqf_enum", Info: &field.TypeInfo{Type: field.TypeEnum}, Enums: []struct{ N, V string }{{"zqv_on", "zqv_on"}}, Default: true, DefaultValue: "zqv_on", Position: pos(3)},
				{Name: "zqf_time", Info: &field.TypeInfo{Type: field.TypeTime}, Immutable: true},
				{Name: "zqf_uuid", Info: field.Uuid("zqf_uuid").Descriptor().Info, Unique: true},
				{Name: "zqb_id", Info: num, Optional: true},
			},
			Edges: []*load.Edge{
				{Name: "zqe_many", Type: "Zqb"},
				{Name: "zqe_one", Type: "Zqb", Unique: true, Field: "zqb_id"},
				{Name: "zqe_m2m", Type: "Zqb", Through: &struct{ N, T string }{"zqe_links", "Zqc"}},
				{Name: "zqe_self", Type: "Zqa"},
				{Name: "zqe_spouse", Type: "Zqa", Unique: true},
			},
			Hooks:        []*load.Position{pos(0)},
			Interceptors: []*load.Position{pos(0)},
			Policy:       []*load.Position{pos(0)},
		},
		{
			Name:   "Zqb",
			Fields: []*load.Field{{Name: "zqf_name", Info: str}},
			Edges: []*load.Edge{
				{Name: "zqe_back", Type: "Zqa", RefName: "zqe_many", Inverse: true, Unique: true},
				{Name: "zqe_crowd", Type: "Zqb"},
				{Name: "zqe_m2m_back", Type: "Zqa", RefName: "zqe_m2m", Inverse: true, Through: &struct{ N, T string }{"zqe_links_back", "Zqc"}},
			},
		},
		{
			Name:        "Zqc",
			Annotations: map[string]any{field.Annotation{}.Name(): map[string]any{"Id": []string{"zqa_id", "zqb_id"}}},
			Fields: []*load.Field{
				{Name: "zqa_id", Info: num},
				{Name: "zqb_id", Info: num},
			},
			Edges: []*load.Edge{
				{Name: "zqe_a", Type: "Zqa", Unique: true, Required: true, Field: "zqa_id"},
				{Name: "zqe_b", Type: "Zqb", Unique: true, Required: true, Field: "zqb_id"},
			},
		},
	}
}

// ownConfig is what the probe is generated with: every feature.
func ownConfig() *Config {
	return &Config{
		Package:  "zq.example/ent",
		Schema:   "zq.example/schema",
		Target:   "/zq.example/ent",
		Storage:  drivers[0],
		IdType:   &field.TypeInfo{Type: field.TypeInt},
		Features: AllFeatures,
	}
}

func readOwnNames() (*ownNames, error) {
	g, err := newGraph(ownConfig(), ownProbe()...)
	if err != nil {
		return nil, fmt.Errorf("the probe of ent's own names: %w", err)
	}
	declared, err := g.declaredNames()
	if err != nil {
		return nil, fmt.Errorf("the probe of ent's own names: %w", err)
	}
	computed := g.schemaNames()
	o := &ownNames{names: map[string]map[string]bool{}, embeds: map[string][]string{}, foreign: declared.foreign}
	for scope, names := range declared.names {
		key, ok := ownScope(g, scope)
		if !ok {
			continue
		}
		for name := range names {
			if strings.Contains(strings.ToLower(name), ownMarker) || len(computed[scope][name]) > 0 {
				continue
			}
			if o.names[key] == nil {
				o.names[key] = map[string]bool{}
			}
			o.names[key][name] = true
		}
	}
	for scope, es := range declared.embeds {
		key, ok := ownScope(g, scope)
		if !ok {
			continue
		}
		for _, e := range es {
			if ek, ok := ownScope(g, e); ok && !slices.Contains(o.embeds[key], ek) {
				o.embeds[key] = append(o.embeds[key], ek)
			}
		}
	}
	o.used = map[string]map[string]bool{}
	for scope, names := range declared.used {
		key, ok := ownScope(g, scope)
		if !ok {
			continue
		}
		for name := range names {
			if strings.Contains(strings.ToLower(name), ownMarker) {
				continue
			}
			if o.used[key] == nil {
				o.used[key] = map[string]bool{}
			}
			o.used[key][name] = true
		}
	}
	return o, nil
}

// ownScope is the scope of the probe's generated code as a pattern: the
// name of one of its schemas is "{T}", and its package's "{t}". A scope of a
// field's type, an enum's, is not one: nothing but the field declares in it.
func ownScope(g *Graph, scope string) (string, bool) {
	if strings.HasPrefix(scope, foreignScope) {
		return scope, true
	}
	dir, typ, _ := strings.Cut(scope, ".")
	for _, t := range g.Nodes {
		if dir == t.PackageDir() {
			dir = "{t}"
		}
		typ = strings.Replace(typ, t.Name, "{T}", 1)
	}
	key := dir
	if strings.Contains(scope, ".") {
		key += "." + typ
	}
	return key, !strings.Contains(strings.ToLower(key), ownMarker)
}

// instance is the scope pattern p for the schema t.
func instance(p string, t *Type) string {
	return strings.ReplaceAll(strings.ReplaceAll(p, "{T}", t.Name), "{t}", t.PackageDir())
}

// declared is what generated code declares, read from it.
type declared struct {
	names   map[string]map[string]bool
	embeds  map[string][]string
	used    map[string]map[string]bool
	foreign []string
}

// foreignScope starts the scope of a type from outside the generated code
// that a generated type embeds, which has the type's methods.
const foreignScope = "foreign:"

// declaredNames executes the templates for the graph, as generate does, and
// reads every name the code declares: in each package, and of each type,
// with the types it embeds.
func (g *Graph) declaredNames() (*declared, error) {
	templates, external := g.templates()
	a, err := g.execute(templates, external)
	if err != nil {
		return nil, err
	}
	d := &declared{names: map[string]map[string]bool{}, embeds: map[string][]string{}, used: map[string]map[string]bool{}}
	// The type of each field of a struct, by the struct's scope, and the files
	// with their packages and imports, to read what is selected on which type.
	fields := map[string]map[string]string{}
	type file struct {
		f       *ast.File
		dir     string
		imports map[string]string
	}
	var files []file
	// typeScope is the scope of the type an expression names in a file: one
	// of the generated code's, through a pointer and type parameters.
	typeScope := func(dir string, imports map[string]string, e ast.Expr) string {
		if s, ok := e.(*ast.StarExpr); ok {
			e = s.X
		}
		switch x := e.(type) {
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		}
		switch e := e.(type) {
		case *ast.Ident:
			return dir + "." + e.Name
		case *ast.SelectorExpr:
			if x, ok := e.X.(*ast.Ident); ok {
				if rest, ok := strings.CutPrefix(imports[x.Name], g.Package+"/"); ok {
					return rest + "." + e.Sel.Name
				}
			}
		}
		return ""
	}
	add := func(scope, name string) {
		if name == "_" {
			return
		}
		if d.names[scope] == nil {
			d.names[scope] = map[string]bool{}
		}
		d.names[scope][name] = true
	}
	paths := make([]string, 0, len(a.files))
	for p := range a.files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		if !strings.HasSuffix(p, ".go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, a.files[p], parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", p, err)
		}
		dir, err := filepath.Rel(g.Target, filepath.Dir(p))
		if err != nil {
			return nil, err
		}
		dir = filepath.ToSlash(dir)
		if dir == "." {
			dir = ""
		}
		// The generated packages this file imports, by the name it uses them by.
		imports := map[string]string{}
		for _, s := range f.Imports {
			ip, _ := strconv.Unquote(s.Path.Value)
			name := path.Base(ip)
			if s.Name != nil {
				name = s.Name.Name
			}
			imports[name] = ip
		}
		embed := func(scope string, e ast.Expr) {
			if s, ok := e.(*ast.StarExpr); ok {
				e = s.X
			}
			switch e := e.(type) {
			case *ast.Ident:
				add(scope, e.Name)
				d.embeds[scope] = append(d.embeds[scope], dir+"."+e.Name)
			case *ast.SelectorExpr:
				add(scope, e.Sel.Name)
				x, _ := e.X.(*ast.Ident)
				if x == nil {
					return
				}
				ip := imports[x.Name]
				if rest, ok := strings.CutPrefix(ip, g.Package+"/"); ok {
					d.embeds[scope] = append(d.embeds[scope], rest+"."+e.Sel.Name)
					return
				}
				if typ, ok := knownForeign[ip+"."+e.Sel.Name]; ok {
					fs := foreignScope + ip + "." + e.Sel.Name
					for i := 0; i < typ.NumMethod(); i++ {
						add(fs, typ.Method(i).Name)
					}
					d.embeds[scope] = append(d.embeds[scope], fs)
					return
				}
				d.foreign = append(d.foreign, ip+"."+e.Sel.Name)
			}
		}
		for _, decl := range f.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv == nil {
					add(dir, decl.Name.Name)
				} else {
					add(dir+"."+named(decl.Recv.List[0].Type), decl.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						add(dir, spec.Name.Name)
						scope := dir + "." + spec.Name.Name
						var members *ast.FieldList
						switch typ := spec.Type.(type) {
						case *ast.StructType:
							members = typ.Fields
						case *ast.InterfaceType:
							members = typ.Methods
						}
						if members == nil {
							continue
						}
						for _, m := range members.List {
							if len(m.Names) == 0 {
								embed(scope, m.Type)
							}
							for _, n := range m.Names {
								add(scope, n.Name)
								if fields[scope] == nil {
									fields[scope] = map[string]string{}
								}
								fields[scope][n.Name] = typeScope(dir, imports, m.Type)
							}
						}
					case *ast.ValueSpec:
						for _, n := range spec.Names {
							add(dir, n.Name)
						}
					}
				}
			}
		}
		files = append(files, file{f, dir, imports})
	}
	// What a method or a function selects on its receiver and its parameters,
	// and on their fields: m.Name and _c.mutation.Name.
	for _, f := range files {
		for _, decl := range f.f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			vars := map[string]string{}
			for _, l := range []*ast.FieldList{fn.Recv, fn.Type.Params} {
				if l == nil {
					continue
				}
				for _, p := range l.List {
					if ts := typeScope(f.dir, f.imports, p.Type); ts != "" {
						for _, n := range p.Names {
							vars[n.Name] = ts
						}
					}
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				var on string
				switch x := sel.X.(type) {
				case *ast.Ident:
					on = vars[x.Name]
				case *ast.SelectorExpr:
					if v, ok := x.X.(*ast.Ident); ok && vars[v.Name] != "" {
						on = fields[vars[v.Name]][x.Sel.Name]
					}
				}
				if on != "" {
					if d.used[on] == nil {
						d.used[on] = map[string]bool{}
					}
					d.used[on][sel.Sel.Name] = true
				}
				return true
			})
		}
	}
	return d, nil
}

// named is the name of a receiver's type, through its pointer and its type
// parameters.
func named(e ast.Expr) string {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	switch x := e.(type) {
	case *ast.IndexExpr:
		e = x.X
	case *ast.IndexListExpr:
		e = x.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// graphNames are the names the generated code of a graph declares, the
// schemas' and ent's own, by scope; the scopes each scope embeds; and the
// names of ent's own the code selects through each.
type graphNames struct {
	names  nameScopes
	embeds map[string][]string
	used   map[string]map[string]bool
}

// generatedNames are the names the generated code of the graph declares.
func (g *Graph) generatedNames() (*graphNames, error) {
	own, err := ownNamesOf()
	if err != nil {
		return nil, err
	}
	n := &graphNames{names: g.schemaNames(), embeds: map[string][]string{}, used: map[string]map[string]bool{}}
	// The scopes of a pattern: one for each schema, or the one it is.
	insts := func(p string) map[string]*Type {
		if !strings.Contains(p, "{") {
			return map[string]*Type{p: nil}
		}
		m := map[string]*Type{}
		for _, t := range g.Nodes {
			m[instance(p, t)] = t
		}
		return m
	}
	for p, names := range own.names {
		for scope := range insts(p) {
			for name := range names {
				n.names.add(scope, name, nil)
			}
		}
	}
	for p, es := range own.embeds {
		for scope, t := range insts(p) {
			for _, e := range es {
				if t != nil {
					e = instance(e, t)
				}
				n.embeds[scope] = append(n.embeds[scope], e)
			}
		}
	}
	for p, names := range own.used {
		for scope := range insts(p) {
			n.used[scope] = names
		}
	}
	return n, nil
}

// checkNames refuses every two names of the graph's generated code that
// meet in a scope: two of the schemas', or one of a schema's and one of
// ent's own.
func (g *Graph) checkNames() error {
	meets, err := g.nameMeets()
	if err != nil {
		return err
	}
	errs := make([]error, 0, len(meets))
	for _, m := range meets {
		other := "ent's own " + m.name
		if m.b != nil {
			other = m.b.String() + "'s " + m.name
		}
		errs = append(errs, fmt.Errorf("%s: its generated %s %s meets %s; name it otherwise", m.a, m.name, g.scopeName(m.scope), other))
	}
	return errors.Join(errs...)
}

// A nameMeet is a name of the generated code that two owners give one scope,
// or an owner and ent itself.
type nameMeet struct {
	a, b        *nameOwner // b is nil for ent's own, and declared before a
	scope, name string
}

// nameMeets are the names of the graph's generated code that meet, one for
// each two owners, in the order the owners are declared in.
func (g *Graph) nameMeets() ([]nameMeet, error) {
	n, err := g.generatedNames()
	if err != nil {
		return nil, err
	}
	// One meet for each two owners: where both are declared, if they are,
	// rather than in a type that embeds them.
	var meets []nameMeet
	depths := []int{}
	seen := map[[2]*nameOwner]int{}
	add := func(a, b member, scope, name string) {
		depth := max(a.depth, b.depth)
		k := [2]*nameOwner{a.o, b.o}
		if i, ok := seen[k]; ok {
			if depth < depths[i] {
				meets[i], depths[i] = nameMeet{a: a.o, b: b.o, scope: scope, name: name}, depth
			}
			return
		}
		seen[k] = len(meets)
		meets = append(meets, nameMeet{a: a.o, b: b.o, scope: scope, name: name})
		depths = append(depths, depth)
	}
	for _, scope := range slices.Sorted(maps.Keys(n.names)) {
		members := n.members(scope)
		for _, name := range slices.Sorted(maps.Keys(members)) {
			// The schemas' by family, each at its shallowest, and ent's own.
			var mine []member
			own := -1
			for _, m := range members[name] {
				if m.o == nil {
					if own < 0 || m.depth < own {
						own = m.depth
					}
					continue
				}
				if i := slices.IndexFunc(mine, func(x member) bool { return x.o.family == m.o.family }); i < 0 {
					mine = append(mine, m)
				} else if m.depth < mine[i].depth {
					mine[i] = m
				}
			}
			slices.SortFunc(mine, func(a, b member) int { return a.o.seq - b.o.seq })
			// Two names meet that are declared twice, or one hides the other
			// where the code reaches for it: a schema's always, as the code
			// calls each by its type; ent's own where the code selects it
			// through the scope.
			meet := func(a, b member) bool {
				if a.depth == 0 && b.depth == 0 {
					return true
				}
				hidden := []member{a, b}
				if a.depth < b.depth {
					hidden = hidden[1:]
				} else if b.depth < a.depth {
					hidden = hidden[:1]
				}
				for _, h := range hidden {
					if h.o != nil || n.used[scope][name] {
						return true
					}
				}
				return false
			}
			for i, a := range mine {
				if b := (member{depth: own}); own >= 0 && meet(a, b) {
					add(a, b, scope, name)
				}
				for _, b := range mine[:i] {
					if meet(a, b) {
						add(a, b, scope, name)
					}
				}
			}
		}
	}
	slices.SortStableFunc(meets, func(x, y nameMeet) int { return x.a.seq - y.a.seq })
	return meets, nil
}

// A member is a name of a scope, by its owner, as deep in the types the scope
// embeds as it is declared: 0 for the scope's own.
type member struct {
	o     *nameOwner
	depth int
}

// members are the names of a scope with those of the types it embeds. A type
// of another package promotes only its exported names.
func (n *graphNames) members(scope string) map[string][]member {
	m := map[string][]member{}
	var walk func(s string, depth int, exported bool, seen map[string]bool)
	walk = func(s string, depth int, exported bool, seen map[string]bool) {
		if seen[s] {
			return
		}
		seen[s] = true
		for name, os := range n.names[s] {
			if exported && !token.IsExported(name) {
				continue
			}
			for _, o := range os {
				m[name] = append(m[name], member{o, depth})
			}
		}
		for _, e := range n.embeds[s] {
			walk(e, depth+1, exported || scopeDir(e) != scopeDir(scope), seen)
		}
	}
	walk(scope, 0, false, map[string]bool{})
	return m
}

// scopeDir is the package of a scope.
func scopeDir(scope string) string {
	if strings.HasPrefix(scope, foreignScope) {
		return scope
	}
	dir, _, _ := strings.Cut(scope, ".")
	return dir
}

// scopeName says where a scope is, in a sentence.
func (g *Graph) scopeName(scope string) string {
	dir, typ, ok := strings.Cut(scope, ".")
	if dir == "" {
		dir = path.Base(g.Package)
	}
	if !ok {
		return "in package " + dir
	}
	if strings.HasPrefix(scope, ".") {
		return "on " + typ
	}
	return "on " + dir + "." + typ
}
