package dbt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/oversire/arbor/codemap"
)

// matTree maps a folder of a model path ("" for all, "marts", "marts/finance") to its materialization.
type matTree map[string]string

// projectYAML is the part of dbt_project.yml that the front end reads.
type projectYAML struct {
	Name         string               `yaml:"name"`
	Profile      string               `yaml:"profile"`
	ModelPaths   []string             `yaml:"model-paths"`
	SourcePaths  []string             `yaml:"source-paths"`
	MacroPaths   []string             `yaml:"macro-paths"`
	SeedPaths    []string             `yaml:"seed-paths"`
	PackagesPath string               `yaml:"packages-install-path"`
	TargetPath   string               `yaml:"target-path"`
	Vars         map[string]yaml.Node `yaml:"vars"`
	Models       yaml.Node            `yaml:"models"`
}

// schemaFile is what a schema file (.yml) declares: source tables and exposures.
type schemaFile struct {
	sources   []schemaNode
	exposures []exposure
}

// schemaNode is one named YAML node with its line and the hash of its text.
type schemaNode struct {
	name string
	line int
	hash string
}

// exposure is one exposure of a schema file. deps holds the ref('x') and source('s', 't') strings.
type exposure struct {
	schemaNode
	url  string
	deps []schemaNode
}

// configNames are the dbt config files of a project root. They go in the unit of dbt_project.yml.
var configNames = map[string]bool{ //nolint:gochecknoglobals // a fixed set of names
	"dbt_project.yml": true, "packages.yml": true, "dependencies.yml": true, "package-lock.yml": true,
}

var (
	depRef    = regexp.MustCompile(`^\s*ref\(\s*(?:['"][^'"]+['"]\s*,\s*)?['"]([^'"]+)['"]`)
	depSource = regexp.MustCompile(`^\s*source\(\s*['"]([^'"]+)['"]\s*,\s*['"]([^'"]+)['"]`)
)

// AdapterType gives the adapter type of a profile in a profiles.yml: the type of all its outputs when they agree,
// else the type of the output that target names. Else it gives ErrProfiles. It reads only the type keys and the
// target key. It keeps, returns, wraps and logs no other value of the file.
func AdapterType(profilesYAML []byte, profile string) (string, error) {
	var doc yaml.Node
	if profile == "" || yaml.Unmarshal(profilesYAML, &doc) != nil || len(doc.Content) == 0 {
		return "", ErrProfiles
	}
	prof := value(doc.Content[0], profile)
	outputs := value(prof, "outputs")
	if outputs == nil || outputs.Kind != yaml.MappingNode {
		return "", ErrProfiles
	}
	types := map[string]string{}
	same := ""
	for i := 0; i+1 < len(outputs.Content); i += 2 {
		typ := scalar(outputs.Content[i+1], "type")
		types[outputs.Content[i].Value] = typ
		if i == 0 {
			same = typ
		} else if typ != same {
			same = ""
		}
	}
	if same != "" {
		return same, nil
	}
	if typ := types[scalar(prof, "target")]; typ != "" {
		return typ, nil
	}
	return "", ErrProfiles
}

// parseProject reads dbt_project.yml. A value with Jinja stays a string. A file that does not parse gives the
// defaults and the error.
func parseProject(b []byte) (project, error) {
	p := project{
		modelPaths: []string{"models"}, macroPaths: []string{"macros"}, seedPaths: []string{"seeds"},
		packagesDir: "dbt_packages", targetDir: "target", vars: map[string]string{}, mats: matTree{},
	}
	var f projectYAML
	if err := yaml.Unmarshal(b, &f); err != nil {
		return p, err //nolint:wrapcheck // the caller adds the file name
	}
	p.name, p.profile = f.Name, f.Profile
	if len(f.ModelPaths) == 0 {
		f.ModelPaths = f.SourcePaths
	}
	for dst, src := range map[*[]string][]string{&p.modelPaths: f.ModelPaths, &p.macroPaths: f.MacroPaths, &p.seedPaths: f.SeedPaths} {
		if len(src) > 0 {
			*dst = cleanPaths(src)
		}
	}
	if f.PackagesPath != "" {
		p.packagesDir = path.Clean(f.PackagesPath)
	}
	if f.TargetPath != "" {
		p.targetDir = path.Clean(f.TargetPath)
	}
	for k, v := range f.Vars {
		if v.Kind == yaml.ScalarNode {
			p.vars[k] = v.Value
		}
	}
	p.mats.read(&f.Models, f.Name, "", false)
	return p, nil
}

func cleanPaths(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, path.Clean(strings.TrimSuffix(s, "/")))
	}
	return out
}

// read walks the models: tree. Under models:, the first level names a project; only the own project counts.
// A key with a + or a known config name is a config; another key with a mapping is a folder.
func (m matTree) read(n *yaml.Node, project, folder string, inProject bool) {
	if n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i].Value, n.Content[i+1]
		switch {
		case key == "+materialized" || key == "materialized":
			if val.Kind == yaml.ScalarNode && (inProject || folder == "") {
				m[folder] = val.Value
			}
		case strings.HasPrefix(key, "+") || val.Kind != yaml.MappingNode:
		case !inProject:
			if key == project {
				m.read(val, project, "", true)
			}
		default:
			m.read(val, project, path.Join(folder, key), true)
		}
	}
}

// of gives the materialization of a model folder (relative to its model path): the deepest folder wins.
func (m matTree) of(folder string) (string, bool) {
	for d := folder; ; d = path.Dir(d) {
		if d == "." {
			d = ""
		}
		if v, ok := m[d]; ok {
			return v, true
		}
		if d == "" {
			return "", false
		}
	}
}

// parseSchema reads the source tables and the exposures of a schema file.
func parseSchema(b []byte) (schemaFile, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return schemaFile{}, err //nolint:wrapcheck // the caller adds the file name
	}
	var out schemaFile
	if len(doc.Content) == 0 {
		return out, nil
	}
	top := doc.Content[0]
	for _, src := range seq(value(top, "sources")) {
		name := scalar(src, "name")
		for _, tb := range seq(value(src, "tables")) {
			if tn := scalar(tb, "name"); name != "" && tn != "" {
				out.sources = append(out.sources, nodeOf(name+"."+tn, tb))
			}
		}
	}
	for _, ex := range seq(value(top, "exposures")) {
		name := scalar(ex, "name")
		if name == "" {
			continue
		}
		e := exposure{schemaNode: nodeOf(name, ex), url: scalar(ex, "url")}
		for _, d := range seq(value(ex, "depends_on")) {
			if d.Kind == yaml.ScalarNode {
				e.deps = append(e.deps, schemaNode{name: d.Value, line: d.Line})
			}
		}
		out.exposures = append(out.exposures, e)
	}
	return out, nil
}

func nodeOf(name string, n *yaml.Node) schemaNode {
	text, err := yaml.Marshal(n)
	if err != nil {
		text = []byte(name)
	}
	sum := sha256.Sum256(text)
	return schemaNode{name: name, line: n.Line, hash: hex.EncodeToString(sum[:])[:16]}
}

// value gives the value of key in a mapping node, or nil.
func value(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func scalar(n *yaml.Node, key string) string {
	if v := value(n, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

func seq(n *yaml.Node) []*yaml.Node {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	return n.Content
}

// dialectOf maps a dbt adapter type to a polyglot dialect.
func dialectOf(adapter string) string {
	switch adapter {
	case "postgres":
		return "postgresql"
	case "snowflake", "bigquery", "redshift", "databricks", "duckdb", "mysql", "sqlite":
		return adapter
	case "spark":
		return "databricks" // not checked: the syntax is near
	}
	return "generic"
}

// dialect gives the adapter type and where it comes from: the manifest, then profiles.yml (the dbt order of
// the folders), then none. It logs no value of profiles.yml.
func (f *Frontend) dialect(ctx context.Context, t codemap.Tree, p *project) (adapter, from string) {
	out, _ := t.(codemap.Outside)
	if out != nil {
		if b, err := out.ReadOutside(ctx, path.Join(p.root, p.targetDir, "manifest.json")); err == nil {
			if a := manifestAdapter(b); a != "" {
				return a, "manifest"
			}
		}
	}
	var places []func() ([]byte, error)
	if f.o.EnvProfilesDir != "" {
		places = append(places, func() ([]byte, error) { return os.ReadFile(filepath.Join(f.o.EnvProfilesDir, "profiles.yml")) })
	}
	inProject := path.Join(p.root, "profiles.yml")
	places = append(places, func() ([]byte, error) { return t.Read(ctx, inProject) })
	if out != nil {
		places = append(places, func() ([]byte, error) { return out.ReadOutside(ctx, inProject) })
	}
	if f.o.HomeProfilesDir != "" {
		places = append(places, func() ([]byte, error) { return os.ReadFile(filepath.Join(f.o.HomeProfilesDir, "profiles.yml")) })
	}
	for _, read := range places {
		b, err := read()
		if err != nil {
			continue
		}
		if a, err := AdapterType(b, p.profile); err == nil {
			return a, "profiles"
		}
	}
	return "", "default"
}

// manifestAdapter reads metadata.adapter_type of a manifest. It stops after the metadata object.
func manifestAdapter(b []byte) string {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if key, _ := tok.(string); key == "metadata" {
			var meta struct {
				AdapterType string `json:"adapter_type"`
			}
			if dec.Decode(&meta) != nil {
				return ""
			}
			return meta.AdapterType
		}
		if skipValue(dec) != nil {
			return ""
		}
	}
	return ""
}

// skipValue reads one JSON value token by token.
func skipValue(dec *json.Decoder) error {
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			return err //nolint:wrapcheck // the caller drops it
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}
