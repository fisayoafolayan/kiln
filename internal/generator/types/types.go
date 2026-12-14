package types

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"text/template"

	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/generator/genopt"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

type Generator struct {
	opts genopt.Options
	tmpl *template.Template
}

func New(opts genopt.Options) (*Generator, error) {
	tmpl, err := template.New("types").Funcs(funcMap()).Parse(typesTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing types template: %w", err)
	}
	return &Generator{opts: opts, tmpl: tmpl}, nil
}

func (g *Generator) Run() ([]string, error) {
	outDir := filepath.Join(g.opts.Config.Output.Dir, "models")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, fmt.Errorf("creating output dir %q: %w", outDir, err)
	}

	var written []string
	for _, t := range g.opts.Schema.Tables {
		if !g.opts.Config.ShouldGenerateTable(t.Name) {
			continue
		}
		if !t.HasPK() || t.HasCompositePK() {
			continue
		}
		path, err := g.writeTable(t, outDir)
		if err != nil {
			return nil, fmt.Errorf("generating types for %q: %w", t.Name, err)
		}
		written = append(written, path)
	}
	return written, nil
}

func (g *Generator) Diff() []string {
	outDir := filepath.Join(g.opts.Config.Output.Dir, "models")
	var files []string
	for _, t := range g.opts.Schema.Tables {
		if !g.opts.Config.ShouldGenerateTable(t.Name) {
			continue
		}
		files = append(files, filepath.Join(outDir, t.Name+".go"))
	}
	return files
}

func (g *Generator) writeTable(t *ir.Table, outDir string) (string, error) {
	override := g.opts.Config.OverrideFor(t.Name)

	nullable := nullableUpdateCols(t, override)
	data := templateData{
		Package:            g.opts.Config.Output.Package,
		Table:              t,
		Override:           override,
		Imports:            resolveImports(t, override, len(nullable) > 0),
		NullableUpdateCols: nullable,
		CursorEnabled:      genopt.CursorEnabled(t, override),
	}

	path := filepath.Join(outDir, t.Name+".go")
	skipped, err := genopt.ExecuteAndWrite(g.tmpl, data, path, g.opts.Force)
	if err != nil {
		return "", err
	}
	if skipped {
		return "", nil
	}
	return path, nil
}

type templateData struct {
	Package  string
	Table    *ir.Table
	Override config.TableOverride
	Imports  []string
	// A *T field can't tell omitted from null, so PATCH records explicit nulls via these columns.
	NullableUpdateCols []*ir.Column
	CursorEnabled      bool
}

func nullableUpdateCols(t *ir.Table, override config.TableOverride) []*ir.Column {
	if override.IsOperationDisabled("update") {
		return nil
	}
	var cols []*ir.Column
	for _, c := range t.Columns {
		if c.Nullable && !c.IsReadOnly() && !override.IsFieldHidden(c.Name) && !override.IsFieldReadonly(c.Name) {
			cols = append(cols, c)
		}
	}
	return cols
}

func resolveImports(t *ir.Table, override config.TableOverride, needsJSON bool) []string {
	seen := map[string]bool{}
	var imports []string

	add := func(pkg string) {
		if pkg != "" && !seen[pkg] {
			seen[pkg] = true
			imports = append(imports, pkg)
		}
	}

	if needsJSON {
		add("encoding/json")
	}
	for _, c := range t.Columns {
		if override.IsFieldHidden(c.Name) {
			continue
		}
		add(c.GoType.Package)
	}
	for _, m2m := range t.ManyToMany {
		if m2m.TargetTable.HasPK() {
			for _, pk := range m2m.TargetTable.PrimaryKeys {
				add(pk.GoType.Package)
			}
		}
	}
	return imports
}

func funcMap() template.FuncMap {
	return template.FuncMap{
		"firstPK": func(t *ir.Table) *ir.Column {
			if len(t.PrimaryKeys) > 0 {
				return t.PrimaryKeys[0]
			}
			return nil
		},
		"isVisible": func(c *ir.Column, o config.TableOverride) bool {
			return !o.IsFieldHidden(c.Name) && !c.IsSoftDeleteColumn()
		},
		"isWritable": func(c *ir.Column, o config.TableOverride) bool {
			return !c.IsReadOnly() && !o.IsFieldHidden(c.Name) && !o.IsFieldReadonly(c.Name)
		},
		"isCreatable": func(c *ir.Column, o config.TableOverride) bool {
			return !c.IsReadOnly() && !o.IsFieldHidden(c.Name) && !o.IsFieldReadonly(c.Name)
		},
		"validationTag": func(c *ir.Column) string {
			return c.ValidationTag()
		},
		"updateValidationTag": func(c *ir.Column) string {
			return c.UpdateValidationTag()
		},
		"isOperationEnabled": func(op string, o config.TableOverride) bool {
			return !o.IsOperationDisabled(op)
		},
	}
}

//go:embed templates/types.go.tmpl
var typesTemplate string
