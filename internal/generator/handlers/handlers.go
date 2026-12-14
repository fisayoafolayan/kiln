package handlers

import (
	"bytes"
	_ "embed"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"

	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/generator/genopt"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

type Generator struct {
	opts      genopt.Options
	tmpl      *template.Template
	helpers   *template.Template
	fakeStore *template.Template
	tests     *template.Template
}

func New(opts genopt.Options) (*Generator, error) {
	tmpl, err := template.New("handlers").Funcs(funcMap()).Parse(handlerTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing handler template: %w", err)
	}
	helpers, err := template.New("helpers").Parse(helpersTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing helpers template: %w", err)
	}
	fakeStore, err := template.New("fake").Funcs(funcMap()).Parse(fakeStoreTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing fake store template: %w", err)
	}
	tests, err := template.New("tests").Funcs(funcMap()).Parse(handlerTestTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing handler test template: %w", err)
	}
	return &Generator{opts: opts, tmpl: tmpl, helpers: helpers, fakeStore: fakeStore, tests: tests}, nil
}

func (g *Generator) Run() ([]string, error) {
	outDir := filepath.Join(g.opts.Config.Output.Dir, "handlers")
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
			return nil, fmt.Errorf("generating handler for %q: %w", t.Name, err)
		}
		written = append(written, path)

		if g.opts.Config.Generate.TestsEnabled() {
			files, err := g.writeTests(t, outDir)
			if err != nil {
				return nil, fmt.Errorf("generating handler tests for %q: %w", t.Name, err)
			}
			written = append(written, files...)
		}
	}

	helpersPath, skipped, err := g.writeHelpers(outDir)
	if err != nil {
		return nil, err
	}
	if !skipped {
		written = append(written, helpersPath)
	}

	return written, nil
}

func (g *Generator) Diff() []string {
	outDir := filepath.Join(g.opts.Config.Output.Dir, "handlers")
	var files []string
	for _, t := range g.opts.Schema.Tables {
		if !g.opts.Config.ShouldGenerateTable(t.Name) {
			continue
		}
		files = append(files, filepath.Join(outDir, t.Name+".go"))
	}
	if g.opts.Config.Generate.TestsEnabled() {
		for _, t := range g.opts.Schema.Tables {
			if !g.opts.Config.ShouldGenerateTable(t.Name) || !t.HasPK() || t.HasCompositePK() {
				continue
			}
			files = append(files, filepath.Join(outDir, t.Name+"_fake_test.go"))
			testPath := filepath.Join(outDir, t.Name+"_test.go")
			if _, err := os.Stat(testPath); os.IsNotExist(err) {
				files = append(files, testPath+" (write-once)")
			}
		}
	}
	helpersPath := filepath.Join(outDir, "helpers.go")
	if _, err := os.Stat(helpersPath); os.IsNotExist(err) {
		files = append(files, helpersPath+" (write-once)")
	}
	return files
}

// The fake store is regenerated so it tracks the store interface; the starter tests are write-once.
func (g *Generator) writeTests(t *ir.Table, outDir string) ([]string, error) {
	data := g.templateData(t)
	var written []string

	fakePath := filepath.Join(outDir, t.Name+"_fake_test.go")
	skipped, err := genopt.ExecuteAndWrite(g.fakeStore, data, fakePath, g.opts.Force)
	if err != nil {
		return nil, err
	}
	if !skipped {
		written = append(written, fakePath)
	}

	testPath := filepath.Join(outDir, t.Name+"_test.go")
	if _, err := os.Stat(testPath); err == nil {
		return written, nil
	}
	if _, err := genopt.ExecuteAndWrite(g.tests, data, testPath, true); err != nil {
		return nil, err
	}
	return append(written, testPath), nil
}

func (g *Generator) writeTable(t *ir.Table, outDir string) (string, error) {
	data := g.templateData(t)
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

func (g *Generator) writeHelpers(outDir string) (string, bool, error) {
	path := filepath.Join(outDir, "helpers.go")
	if _, err := os.Stat(path); err == nil {
		return path, true, nil
	}
	var buf bytes.Buffer
	if err := g.helpers.Execute(&buf, struct{ Driver string }{g.opts.Config.Database.Driver}); err != nil {
		return "", false, fmt.Errorf("executing helpers template: %w", err)
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		formatted = buf.Bytes()
	}
	if err := os.WriteFile(path, formatted, 0644); err != nil {
		return "", false, fmt.Errorf("writing helpers: %w", err)
	}
	return path, false, nil
}

type templateData struct {
	ModulePath     string
	ImportPath     string
	OutputPkg      string
	Table          *ir.Table
	Override       config.TableOverride
	ForeignKeys    []*ir.ForeignKey
	FilterableCols []*ir.Column
	SortableCols   []*ir.Column
	CursorEnabled  bool // list supports ?cursor= keyset pagination

	SamplePK       string
	RequiredCreate bool
	SampleOK       bool // SampleBody is known to pass Create validation
	SampleBody     string
}

func (g *Generator) templateData(t *ir.Table) templateData {
	override := g.opts.Config.OverrideFor(t.Name)

	sampleBody, requiredCreate, sampleOK := createSample(t, override)

	var filterable, sortable []*ir.Column
	for _, c := range t.Columns {
		if override.IsFieldFilterable(c.Name) && c.GoType.IsFilterable() && !c.IsSoftDeleteColumn() {
			filterable = append(filterable, c)
		}
		if override.IsFieldSortable(c.Name) && c.GoType.IsFilterable() && !c.IsSoftDeleteColumn() {
			sortable = append(sortable, c)
		}
	}

	return templateData{
		ModulePath:     g.opts.ModulePath,
		ImportPath:     g.opts.ImportPath,
		OutputPkg:      g.opts.Config.Output.Package,
		Table:          t,
		Override:       override,
		ForeignKeys:    t.ForeignKeys,
		FilterableCols: filterable,
		SortableCols:   sortable,
		CursorEnabled:  genopt.CursorEnabled(t, override),
		SamplePK:       samplePK(t),
		RequiredCreate: requiredCreate,
		SampleOK:       sampleOK,
		SampleBody:     sampleBody,
	}
}

func samplePK(t *ir.Table) string {
	switch t.PKTypeName() {
	case "uuid.UUID":
		return "00000000-0000-4000-8000-000000000001"
	case "string":
		return "sample-id"
	default:
		return "1"
	}
}

// Returns false if kiln has no sample for the column's type.
func sampleValue(c *ir.Column) (string, bool) {
	if len(c.EnumValues) > 0 {
		return strconv.Quote(c.EnumValues[0]), true
	}
	switch c.GoType.Name {
	case "string":
		return `"a"`, true
	case "uuid.UUID":
		return `"00000000-0000-4000-8000-000000000001"`, true
	case "int32", "int64":
		return "1", true
	case "float64":
		return "1.5", true
	case "bool":
		return "true", true
	case "time.Time":
		return `"2024-01-01T00:00:00Z"`, true
	case "json.RawMessage":
		return "{}", true
	case "[]byte":
		return `"AA=="`, true
	}
	return "", false
}

func createSample(t *ir.Table, override config.TableOverride) (body string, required, ok bool) {
	ok = true
	var parts []string
	for _, c := range t.Columns {
		if c.IsReadOnly() || override.IsFieldHidden(c.Name) || override.IsFieldReadonly(c.Name) {
			continue
		}
		if c.Nullable || c.HasDefault || c.IsPrimaryKey {
			continue
		}
		required = true
		v, known := sampleValue(c)
		if !known {
			ok = false // can't build a valid body; skip the create-succeeds test
			continue
		}
		parts = append(parts, strconv.Quote(c.JSONName())+": "+v)
	}
	return "{" + strings.Join(parts, ", ") + "}", required, ok
}

func funcMap() template.FuncMap {
	return template.FuncMap{
		"isOperationEnabled": func(op string, o config.TableOverride) bool {
			return !o.IsOperationDisabled(op)
		},
		"pkIsStringLike": func(t *ir.Table) bool {
			return t.PKIsStringLike()
		},
		"needsRangeOps": func(gt ir.GoType) bool {
			return gt.SupportsRangeOps()
		},
		"filterNeedsStrconv": func(cols []*ir.Column) bool {
			for _, c := range cols {
				switch c.GoType.Name {
				case "int32", "int64", "float64", "bool":
					return true
				}
			}
			return false
		},
		"filterNeedsTime": func(cols []*ir.Column) bool {
			for _, c := range cols {
				if c.GoType.Name == "time.Time" {
					return true
				}
			}
			return false
		},
		"filterNeedsUUID": func(cols []*ir.Column) bool {
			for _, c := range cols {
				if c.GoType.Name == "uuid.UUID" {
					return true
				}
			}
			return false
		},
		"pkIsUUID": func(t *ir.Table) bool {
			return t.PKTypeName() == "uuid.UUID"
		},
		"handlerNeedsUUID": func(t *ir.Table, filterCols []*ir.Column, fks []*ir.ForeignKey) bool {
			if t.PKTypeName() == "uuid.UUID" {
				return true
			}
			for _, c := range filterCols {
				if c.GoType.Name == "uuid.UUID" {
					return true
				}
			}
			for _, fk := range fks {
				if fk.TargetTable.PKTypeName() == "uuid.UUID" {
					return true
				}
			}
			for _, m2m := range t.ManyToMany {
				if m2m.TargetTable.PKTypeName() == "uuid.UUID" {
					return true
				}
			}
			return false
		},
		"storeNeedsUUID": func(t *ir.Table, fks []*ir.ForeignKey) bool {
			if t.PKTypeName() == "uuid.UUID" {
				return true
			}
			for _, fk := range fks {
				if fk.TargetTable.PKTypeName() == "uuid.UUID" {
					return true
				}
			}
			for _, m := range t.ManyToMany {
				if m.TargetTable.PKTypeName() == "uuid.UUID" {
					return true
				}
			}
			return false
		},
		"firstPK": func(t *ir.Table) *ir.Column {
			if len(t.PrimaryKeys) > 0 {
				return t.PrimaryKeys[0]
			}
			return nil
		},
		"m2mTargetParamName": func(m2m *ir.ManyToMany) string {
			singular := m2m.TargetTable.GoName()
			if len(singular) == 0 {
				return "targetId"
			}
			return strings.ToLower(singular[:1]) + singular[1:] + "Id"
		},
		// Emits Go code that parses query value v into a *T target, writing 400 on failure.
		"filterParseSnippet": func(c *ir.Column, target string, paramName string) string {
			switch c.GoType.Name {
			case "string":
				return "{ val := v; " + target + " = &val }"
			case "uuid.UUID":
				return "if parsed, err := uuid.FromString(v); err != nil { writeError(w, http.StatusBadRequest, \"invalid value for " + paramName + "\"); return } else { " + target + " = &parsed }"
			case "int32":
				return "if n, err := strconv.ParseInt(v, 10, 32); err != nil { writeError(w, http.StatusBadRequest, \"invalid value for " + paramName + "\"); return } else { val := int32(n); " + target + " = &val }"
			case "int64":
				return "if n, err := strconv.ParseInt(v, 10, 64); err != nil { writeError(w, http.StatusBadRequest, \"invalid value for " + paramName + "\"); return } else { " + target + " = &n }"
			case "float64":
				return "if n, err := strconv.ParseFloat(v, 64); err != nil { writeError(w, http.StatusBadRequest, \"invalid value for " + paramName + "\"); return } else { " + target + " = &n }"
			case "bool":
				return "if b, err := strconv.ParseBool(v); err != nil { writeError(w, http.StatusBadRequest, \"invalid value for " + paramName + "\"); return } else { " + target + " = &b }"
			case "time.Time":
				return "if t, err := time.Parse(time.RFC3339, v); err != nil { writeError(w, http.StatusBadRequest, \"invalid value for " + paramName + ": expected RFC3339 format\"); return } else { " + target + " = &t }"
			default:
				return "// unsupported filter type: " + c.GoType.Name
			}
		},
	}
}

//go:embed templates/handler.go.tmpl
var handlerTemplate string

//go:embed templates/helpers.go.tmpl
var helpersTemplate string

//go:embed templates/fake_test.go.tmpl
var fakeStoreTemplate string

//go:embed templates/handler_test.go.tmpl
var handlerTestTemplate string
