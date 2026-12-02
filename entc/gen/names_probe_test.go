// Copyright 2026 Seunghyun Hwang. All rights reserved.
// This source code is licensed under the Apache 2.0 license found
// in the LICENSE file in the root directory of this source tree.

package gen

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"text/template"

	"github.com/protobuf-orm/ent/entc/load"
	"github.com/stretchr/testify/require"
)

// TestSchemaNames_probe finds the schema names whose generated code does not
// build, and fails if they are not the ones ValidSchemaName refuses for that
// reason (takenPackage). It is how that list was made, and how to make it
// again after a template changes:
//
//	ENT_PROBE_NAMES=1 go test -run TestSchemaNames_probe -v -timeout 5h ./entc/gen
//
// ENT_PROBE_NAMES=ctx,err tries those two names alone, which says what they
// meet; the list is then not compared.
//
// It is slow, up to seventeen builds for every candidate, three at a time
// (some three hours on four CPUs), and skipped unless ENT_PROBE_NAMES is
// set; CI does not run it.
//
// The generated code imports a schema's package by an alias, ent and the
// package's name, so a name the code declares or imports does not hide it.
// What can still meet a schema's name is what ent generates beside it -- a
// type, a directory -- or a name the code declares that is the alias. The
// candidates are every all-lower-case name the generated code imports, or
// declares at the top or in a function, in a package one of whose files
// imports an entity's package, and, for each of those that starts with
// "ent", the rest of it: read from every tree generated under
// entc/integration, and from the probe's own tree generated with every
// feature.
//
// Each candidate is given to the probe's schema with every construct it
// has -- a mixin, hooks, interceptors, a policy, validators, an enum, default
// functions, and edges of every relation to itself and to another schema,
// one through an edge schema -- and built with no feature, with each alone
// and with every one. A name that fails with any of them is refused, for
// every schema whatever the features: a schema's name is hard to change once
// it holds data, and one that is taken today and refused the day a feature
// is turned on is worse than either.
//
// It also builds the names protoc-gen-orm-ent's fixture of oddly named
// entities builds, in the plain shape that generator writes and with the
// features it turns on, and fails if one does not.
func TestSchemaNames_probe(t *testing.T) {
	if os.Getenv("ENT_PROBE_NAMES") == "" {
		t.Skip("slow; set ENT_PROBE_NAMES=1 to find the schema names the generated code cannot take")
	}
	p := newNameProbe(t)
	// What the probe finds is what takenPackage would refuse.
	refused := takenPackage
	takenPackage = nil
	defer func() { takenPackage = refused }()
	featureSets := [][]Feature{AllFeatures, nil}
	for _, f := range AllFeatures {
		featureSets = append(featureSets, []Feature{f})
	}
	for _, v := range p.variants() {
		for _, features := range featureSets {
			require.Empty(t, p.build(t, v, probeName, features), "the probe does not build as %s with %v and %s", probeName, v, featureNames(features))
		}
	}

	candidates := map[string]bool{}
	for _, f := range generatedFiles(t, "../integration") {
		maps.Copy(candidates, f)
	}
	for _, f := range generatedFiles(t, filepath.Join(p.generate(t, p.rich(), probeName, AllFeatures), "ent")) {
		maps.Copy(candidates, f)
	}
	for name := range candidates {
		if rest, ok := strings.CutPrefix(name, "ent"); ok && rest != "" && regexp.MustCompile(`^[a-z]`).MatchString(rest) {
			candidates[rest] = true
		}
	}
	names := slices.Sorted(maps.Keys(candidates))
	// ENT_PROBE_NAMES may name the candidates to try, to try a few again.
	if only := os.Getenv("ENT_PROBE_NAMES"); only != "1" {
		names = strings.Split(only, ",")
	}
	t.Logf("%d candidates: %s", len(names), strings.Join(names, " "))

	// Three builds at a time; they take turns to generate.
	var (
		mu    sync.Mutex
		found = map[string]bool{}
		wg    sync.WaitGroup
		slots = make(chan struct{}, 3)
	)
	try := func(v probeVariant, schema string, features []Feature, failed func(string)) {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			if out := p.build(t, v, schema, features); out != "" {
				failed(out)
			}
		}()
	}
	for _, name := range names {
		schema := strings.ToUpper(name[:1]) + name[1:]
		if err := ValidSchemaName(schema); err != nil {
			continue // refused for another reason already
		}
		if name == "peer" || name == "link" {
			continue // the probe's other schemas, which a schema of the name meets
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			// Every feature first, which fails a name the most often; a name
			// that fails once is not built again.
			for _, features := range featureSets {
				if out := p.build(t, p.rich(), schema, features); out != "" {
					t.Logf("%s, with %s:\n%s", schema, featureNames(features), out)
					mu.Lock()
					found[name] = true
					mu.Unlock()
					return
				}
			}
		}()
	}
	for _, schema := range builtByProtocGenOrmEnt {
		try(probeVariant{}, schema, []Feature{FeatureModifier, FeatureReturning}, func(out string) {
			t.Errorf("%s, plain with sql/modifier and sql/returning, does not build:\n%s", schema, out)
		})
	}
	wg.Wait()
	t.Logf("what the generated code cannot take: %q", slices.Sorted(maps.Keys(found)))
	if os.Getenv("ENT_PROBE_NAMES") == "1" {
		require.Equal(t, slices.Sorted(maps.Keys(refused)), slices.Sorted(maps.Keys(found)), "takenPackage is not what the generated code cannot take")
	}
}

// builtByProtocGenOrmEnt are names protoc-gen-orm-ent's fixture of oddly
// named entities (internal/nametest) builds with this module, and some more
// the alias makes take.
var builtByProtocGenOrmEnt = strings.Fields("Context S U V P Q K R Ds Ps St Vs Req Ref Out Codes Status Images Stored Nametest Record Request Join Written Admission Previous Pred Doc Ctx Err Ok M I T Name Next")

func featureNames(fs []Feature) []string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.Name
	}
	return names
}

// probeName is the name the probe's schema is written and loaded with, and
// what is renamed to each candidate.
const probeName = "Probe"

// A probeVariant is the constructs (see probeConstructs) the probe's schema
// has beyond the plain shape.
type probeVariant map[string]bool

func (v probeVariant) key() string { return strings.Join(slices.Sorted(maps.Keys(v)), ",") }

// probeSchema is the probe's schemas: Probe, which is renamed, and Peer, and
// Link when Probe has an edge schema. Plain, Probe has what
// protoc-gen-orm-ent writes: fields of its kinds, the edge to another schema
// bound to a field (both ways), the edge to its own kind it writes as two,
// an index and a table annotation; and the constructs it is given.
var probeSchema = template.Must(template.New("schema").Parse(`package schema

import (
	"context"
	"time"

	"github.com/protobuf-orm/ent"
	"github.com/protobuf-orm/ent/dialect/entsql"
	"github.com/protobuf-orm/ent/privacy"
	"github.com/protobuf-orm/ent/schema"
	"github.com/protobuf-orm/ent/schema/edge"
	"github.com/protobuf-orm/ent/schema/field"
	"github.com/protobuf-orm/ent/schema/index"
	"github.com/protobuf-orm/ent/schema/mixin"
)

var (
	_ = context.Background
	_ = time.Now
	_ = privacy.Allow
	_ = mixin.Schema{}
)

type ProbeMixin struct{ mixin.Schema }

func (ProbeMixin) Fields() []ent.Field {
	return []ent.Field{field.String("mixed").Default("m")}
}

type Probe struct{ ent.Schema }

{{ if .mixin }}func (Probe) Mixin() []ent.Mixin { return []ent.Mixin{ProbeMixin{}} }{{ end }}

func (Probe) Fields() []ent.Field {
	return []ent.Field{
		field.Uuid("id").Unique().Immutable(),
		field.String("name").Optional().Default(""),
		field.Json("labels", map[string]string{}).Optional(),
		field.String("lock").Nillable().Optional(),
		field.Int32("i32").Optional().Default(0),
		field.Int64("i64").Nillable().Optional(),
		field.Uint32("u32").Optional().Default(0),
		field.Uint64("u64").Immutable().Optional(),
		field.Float("f64").Optional().Default(0),
		field.Float32("f32").Nillable().Optional(),
		field.Bool("flag").Optional().Default(false),
		field.Bytes("blob").Nillable().Optional(),
		field.Time("date_updated"),
		field.Time("date_created").Immutable().Optional(),
		field.Uuid("peer_id"),
		field.Uuid("follows_id").Optional(),
		{{- if .validators }}
		field.String("label").NotEmpty().Optional(),
		field.Int("count").Positive().Optional(),
		{{- end }}
		{{- if .enum }}
		field.Enum("status").Values("on", "off").Default("on"),
		{{- end }}
		{{- if index . "default-func" }}
		field.Time("date_touched").Default(time.Now).UpdateDefault(time.Now),
		{{- end }}
	}
}

func (Probe) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("peer", Peer.Type).Unique().Field("peer_id").Required(),
		edge.To("follows_inverse", Probe.Type).StorageKey(edge.Symbol("probe_probe_follows")),
		edge.From("follows", Probe.Type).Ref("follows_inverse").Unique().Field("follows_id"),
		{{- if .o2m }}
		edge.To("peers", Peer.Type),
		{{- end }}
		{{- if .m2m }}
		edge.To("friends", Probe.Type),
		edge.To("crowd", Peer.Type),
		{{- end }}
		{{- if .o2o }}
		edge.To("spouse", Probe.Type).Unique(),
		{{- end }}
		{{- if index . "edge-schema" }}
		edge.To("linked", Peer.Type).Through("links", Link.Type),
		{{- end }}
	}
}

func (Probe) Indexes() []ent.Index {
	return []ent.Index{index.Fields("name", "peer_id").StorageKey("probe_name").Unique()}
}

func (Probe) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "probe"}}
}

{{ if .hooks }}
func (Probe) Hooks() []ent.Hook {
	return []ent.Hook{func(next ent.Mutator) ent.Mutator { return next }}
}
{{ end }}

{{ if .interceptors }}
func (Probe) Interceptors() []ent.Interceptor {
	return []ent.Interceptor{ent.InterceptFunc(func(next ent.Querier) ent.Querier { return next })}
}
{{ end }}

{{ if .policy }}
func (Probe) Policy() ent.Policy {
	return privacy.Policy{
		Query:    privacy.QueryPolicy{privacy.AlwaysAllowRule()},
		Mutation: privacy.MutationPolicy{privacy.ContextQueryMutationRule(func(context.Context) error { return privacy.Allow })},
	}
}
{{ end }}

type Peer struct{ ent.Schema }

func (Peer) Fields() []ent.Field {
	return []ent.Field{
		field.Uuid("id").Unique().Immutable(),
		field.String("name").Optional().Default(""),
		field.Uuid("probe_id").Optional(),
	}
}

func (Peer) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("probe", Probe.Type).Unique().Field("probe_id").Annotations(entsql.OnDelete(entsql.Restrict)),
		{{- if .m2m }}
		edge.From("crowds", Probe.Type).Ref("crowd"),
		{{- end }}
		{{- if index . "edge-schema" }}
		edge.From("linkers", Probe.Type).Ref("linked").Through("links", Link.Type),
		{{- end }}
	}
}

{{ if index . "edge-schema" }}
type Link struct{ ent.Schema }

func (Link) Annotations() []schema.Annotation {
	return []schema.Annotation{field.Id("probe_id", "peer_id")}
}

func (Link) Fields() []ent.Field {
	return []ent.Field{
		field.Uuid("probe_id"),
		field.Uuid("peer_id"),
		field.Time("date_linked"),
	}
}

func (Link) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("probe", Probe.Type).Unique().Required().Field("probe_id"),
		edge.To("peer", Peer.Type).Unique().Required().Field("peer_id"),
	}
}
{{ end }}
`))

var probeWord = regexp.MustCompile(`\b` + probeName + `\b`)

type nameProbe struct {
	root    string
	gosum   []byte
	schemas map[string][]*load.Schema
	n       atomic.Int64
	// gen is held while a graph is generated: generation keeps its templates
	// in a package variable, and two at once write each other's code.
	gen sync.Mutex
	// cache is the Go build cache the probe builds with, a directory of its
	// own: every build adds the probe's packages to it, some forty megabytes,
	// and thousands of builds would fill a disk. It is emptied every
	// cacheBuilds builds, while none is running (builds holds them off).
	cache  string
	builds sync.RWMutex
	built  atomic.Int64
}

const cacheBuilds = 100

// probeConstructs are what the probe's schema may have beyond the plain
// shape.
var probeConstructs = []string{"mixin", "hooks", "interceptors", "policy", "validators", "enum", "default-func", "o2m", "m2m", "o2o", "edge-schema"}

// variants are the plain probe and the probe with every construct.
func (p *nameProbe) variants() []probeVariant { return []probeVariant{{}, p.rich()} }

// rich is the probe with every construct.
func (p *nameProbe) rich() probeVariant {
	v := probeVariant{}
	for _, c := range probeConstructs {
		v[c] = true
	}
	return v
}

// newNameProbe loads each variant of the probe's schemas once, in a module
// of its own.
func newNameProbe(t *testing.T) *nameProbe {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	gosum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	require.NoError(t, err)
	p := &nameProbe{root: root, gosum: gosum, schemas: map[string][]*load.Schema{}, cache: t.TempDir()}
	wd, err := os.Getwd()
	require.NoError(t, err)
	flags := os.Getenv("GOFLAGS")
	defer func() {
		require.NoError(t, os.Setenv("GOFLAGS", flags))
		require.NoError(t, os.Chdir(wd))
	}()
	// The loader loads the package from the working directory's module, whose
	// go.sum is this module's and lacks what the probe's module needs beside.
	require.NoError(t, os.Setenv("GOFLAGS", strings.TrimSpace(flags+" -mod=mod")))
	for _, v := range p.variants() {
		require.NoError(t, os.Chdir(p.module(t, v, probeName)))
		spec, err := (&load.Config{Path: "./schema"}).Load()
		require.NoError(t, err, "load %v", v)
		p.schemas[v.key()] = spec.Schemas
	}
	return p
}

// module writes a module whose schema package names the probe name.
func (p *nameProbe) module(t *testing.T, v probeVariant, name string) string {
	dir := filepath.Join(t.TempDir(), strconv.FormatInt(p.n.Add(1), 10))
	var src strings.Builder
	require.NoError(t, probeSchema.Execute(&src, map[string]bool(v)))
	for path, b := range map[string][]byte{
		"go.mod": []byte("module probe\n\ngo 1.27\n\nrequire github.com/protobuf-orm/ent v0.0.0\n\n" +
			"replace github.com/protobuf-orm/ent => " + p.root + "\n"),
		"go.sum":           p.gosum,
		"schema/schema.go": []byte(probeWord.ReplaceAllString(src.String(), name)),
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, path), b, 0o644))
	}
	return dir
}

// generate generates the probe's schemas, Probe named name, with the given
// features, in a module of its own, and returns the module's directory.
func (p *nameProbe) generate(t *testing.T, v probeVariant, name string, features []Feature) string {
	dir, err := p.tryGenerate(t, v, name, features)
	require.NoError(t, err)
	return dir
}

// tryGenerate is generate, which says why it could not.
func (p *nameProbe) tryGenerate(t *testing.T, v probeVariant, name string, features []Feature) (string, error) {
	dir := p.module(t, v, name)
	b, err := json.Marshal(p.schemas[v.key()])
	if err != nil {
		return dir, err
	}
	b = bytes.ReplaceAll(b, []byte(strconv.Quote(probeName)), []byte(strconv.Quote(name)))
	var schemas []*load.Schema
	if err := json.Unmarshal(b, &schemas); err != nil {
		return dir, err
	}
	p.gen.Lock()
	defer p.gen.Unlock()
	graph, err := NewGraph(&Config{
		Package:  "probe/ent",
		Schema:   "probe/schema",
		Target:   filepath.Join(dir, "ent"),
		Storage:  drivers[0],
		Features: features,
	}, schemas...)
	if err != nil {
		return dir, err
	}
	return dir, graph.Gen()
}

// build generates the probe with Probe named name and builds it, and returns
// what the compiler said, or nothing if it built.
func (p *nameProbe) build(t *testing.T, v probeVariant, name string, features []Feature) string {
	dir, err := p.tryGenerate(t, v, name, features)
	defer os.RemoveAll(dir)
	if err != nil {
		return "generate: " + err.Error()
	}
	// The probe's own packages are compiled without optimizations: what is
	// asked is whether they build, and that is half the time.
	if p.built.Add(1)%cacheBuilds == 0 {
		p.builds.Lock()
		entries, _ := os.ReadDir(p.cache)
		for _, e := range entries {
			os.RemoveAll(filepath.Join(p.cache, e.Name()))
		}
		p.builds.Unlock()
	}
	cmd := exec.Command("go", "build", "-gcflags=probe/...=-N -l", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -mod=mod"), "GOPROXY=off", "GOCACHE="+p.cache)
	p.builds.RLock()
	out, err := cmd.CombinedOutput()
	p.builds.RUnlock()
	if err == nil {
		return ""
	}
	if _, ok := err.(*exec.ExitError); !ok {
		t.Errorf("go build: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// generatedFiles reads the code ent generated under dir, and returns, for
// each package that imports an entity's package somewhere, the all-lower-case
// names that could hide that import: the names its files import, and every
// name they declare, at the top or in a function, but for methods and
// fields, which are reached through a selector. An entity's package is a
// directory with a where.go.
//
// And the names an entity's own files would take beside what ent generates:
// the directories ent writes beside the entities' (an entity's package is a
// directory of its name), and the files it writes in the package that holds
// them (an entity's type is in a file of its name).
func generatedFiles(t *testing.T, dir string) map[string]map[string]bool {
	entities := map[string]bool{}
	files := map[string][]*ast.File{}
	generated := map[string]bool{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(src, []byte("// Code generated by ent, DO NOT EDIT.")) {
			return err
		}
		if filepath.Base(path) == "where.go" {
			entities[filepath.Dir(path)] = true
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files[filepath.Dir(path)] = append(files[filepath.Dir(path)], f)
		generated[path] = true
		return nil
	}))
	layout := map[string]bool{}
	for e := range entities {
		root := filepath.Dir(e)
		for path := range generated {
			rel, _ := filepath.Rel(root, path)
			parts := strings.Split(filepath.ToSlash(rel), "/")
			name := strings.TrimSuffix(parts[0], ".go")
			if strings.HasPrefix(rel, "..") || entities[filepath.Join(root, name)] {
				continue
			}
			if regexp.MustCompile(`^[a-z][a-z0-9]*$`).MatchString(name) {
				layout[name] = true
			}
		}
	}
	imports := func(f *ast.File) bool {
		for _, s := range f.Imports {
			p, _ := strconv.Unquote(s.Path.Value)
			for e := range entities {
				if strings.HasSuffix(p, "/"+filepath.Base(filepath.Dir(e))+"/"+filepath.Base(e)) {
					return true
				}
			}
		}
		return false
	}
	found := map[string]map[string]bool{}
	for pkg, fs := range files {
		if !slices.ContainsFunc(fs, imports) {
			continue
		}
		names := map[string]bool{}
		add := func(id *ast.Ident) {
			if id != nil && regexp.MustCompile(`^[a-z][a-z0-9]*$`).MatchString(id.Name) {
				names[id.Name] = true
			}
		}
		fields := func(l *ast.FieldList) {
			if l == nil {
				return
			}
			for _, f := range l.List {
				for _, n := range f.Names {
					add(n)
				}
			}
		}
		for _, f := range fs {
			for _, s := range f.Imports {
				if s.Name != nil && imports(&ast.File{Imports: []*ast.ImportSpec{s}}) {
					continue // an entity's package, by its alias
				}
				if s.Name != nil {
					add(s.Name)
				} else if p, err := strconv.Unquote(s.Path.Value); err == nil {
					add(ast.NewIdent(pathBase(p)))
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.FuncDecl:
					if n.Recv == nil {
						add(n.Name)
					}
					fields(n.Recv)
					fields(n.Type.TypeParams)
					fields(n.Type.Params)
					fields(n.Type.Results)
				case *ast.FuncLit:
					fields(n.Type.Params)
					fields(n.Type.Results)
				case *ast.AssignStmt:
					if n.Tok == token.DEFINE {
						for _, e := range n.Lhs {
							if id, ok := e.(*ast.Ident); ok {
								add(id)
							}
						}
					}
				case *ast.RangeStmt:
					if n.Tok == token.DEFINE {
						for _, e := range []ast.Expr{n.Key, n.Value} {
							if id, ok := e.(*ast.Ident); ok {
								add(id)
							}
						}
					}
				case *ast.ValueSpec:
					for _, id := range n.Names {
						add(id)
					}
				case *ast.TypeSpec:
					add(n.Name)
					fields(n.TypeParams)
				case *ast.LabeledStmt:
					add(n.Label)
				}
				return true
			})
		}
		found[pkg] = names
	}
	found[dir+"#layout"] = layout
	return found
}

// pathBase is the name a package of the import path is used by, when the
// import does not name it: the last element, but for a major version suffix.
func pathBase(p string) string {
	base := filepath.Base(p)
	if regexp.MustCompile(`^v[0-9]+$`).MatchString(base) {
		base = filepath.Base(filepath.Dir(p))
	}
	return strings.ReplaceAll(base, "-", "")
}
