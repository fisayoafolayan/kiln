package store

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/generator/genopt"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

// Generator writes generated/store/<table>.go on every run; the type mapper in
// store/mappers/ is write-once and never overwritten.
type Generator struct {
	opts       genopt.Options
	storeTmpl  *template.Template
	mapperTmpl *template.Template
}

func New(opts genopt.Options) (*Generator, error) {
	storeTmpl, err := template.New("store").Funcs(funcMap()).Parse(storeTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing store template: %w", err)
	}
	mapperTmpl, err := template.New("mapper").Funcs(funcMap()).Parse(mapperTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing mapper template: %w", err)
	}
	return &Generator{
		opts:       opts,
		storeTmpl:  storeTmpl,
		mapperTmpl: mapperTmpl,
	}, nil
}

func (g *Generator) Run() ([]string, error) {
	storeDir := filepath.Join(g.opts.Config.Output.Dir, "store")
	mapperDir := filepath.Join(storeDir, "mappers")

	for _, dir := range []string{storeDir, mapperDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("creating dir %q: %w", dir, err)
		}
	}

	var written []string
	for _, t := range g.opts.Schema.Tables {
		if !g.opts.Config.ShouldGenerateTable(t.Name) {
			continue
		}
		if !t.HasPK() || t.HasCompositePK() {
			continue
		}
		storePath, err := g.writeStore(t, storeDir)
		if err != nil {
			return nil, fmt.Errorf("generating store for %q: %w", t.Name, err)
		}
		written = append(written, storePath)

		mapperPath, skipped, err := g.writeMapper(t, mapperDir)
		if err != nil {
			return nil, fmt.Errorf("generating mapper for %q: %w", t.Name, err)
		}
		if !skipped {
			written = append(written, mapperPath)
		}
	}
	return written, nil
}

func (g *Generator) Diff() []string {
	storeDir := filepath.Join(g.opts.Config.Output.Dir, "store")
	mapperDir := filepath.Join(storeDir, "mappers")

	var files []string
	for _, t := range g.opts.Schema.Tables {
		if !g.opts.Config.ShouldGenerateTable(t.Name) {
			continue
		}
		files = append(files, filepath.Join(storeDir, t.Name+".go"))
		mapperPath := filepath.Join(mapperDir, t.Name+".go")
		if _, err := os.Stat(mapperPath); os.IsNotExist(err) {
			files = append(files, mapperPath+" (write-once)")
		}
	}
	return files
}

func (g *Generator) writeStore(t *ir.Table, outDir string) (string, error) {
	data := g.templateData(t)
	return g.writeFile(g.storeTmpl, data, filepath.Join(outDir, t.Name+".go"))
}

func (g *Generator) writeMapper(t *ir.Table, outDir string) (string, bool, error) {
	path := filepath.Join(outDir, t.Name+".go")
	if _, err := os.Stat(path); err == nil {
		return path, true, nil
	}
	data := g.templateData(t)
	written, err := g.writeFile(g.mapperTmpl, data, path)
	return written, false, err
}

func (g *Generator) writeFile(tmpl *template.Template, data templateData, path string) (string, error) {
	skipped, err := genopt.ExecuteAndWrite(tmpl, data, path, g.opts.Force)
	if err != nil {
		return "", err
	}
	if skipped {
		return "", nil
	}
	return path, nil
}

type templateData struct {
	ModulePath     string
	ImportPath     string
	ModelsPath     string
	OutputPkg      string
	SMImport       string
	BobPkg         string
	DialectImport  string
	NeedsGoUUID    bool // MySQL needs a key value to reload the inserted row
	Driver         string
	Table          *ir.Table
	Override       config.TableOverride
	WritableCols   []*ir.Column
	VisibleCols    []*ir.Column
	FilterableCols []*ir.Column
	SortableCols   []*ir.Column
	CursorEnabled  bool
}

func (g *Generator) templateData(t *ir.Table) templateData {
	override := g.opts.Config.OverrideFor(t.Name)

	modelsDir := strings.TrimPrefix(filepath.ToSlash(g.opts.Config.Bob.ModelsDir), "./")
	modelsPath := g.opts.ModulePath + "/" + modelsDir

	var writable, visible, filterable, sortable []*ir.Column
	var pkWritable bool
	for _, c := range t.Columns {
		if !override.IsFieldHidden(c.Name) && !c.IsSoftDeleteColumn() {
			visible = append(visible, c)
		}
		if !c.IsReadOnly() && !override.IsFieldHidden(c.Name) && !override.IsFieldReadonly(c.Name) {
			writable = append(writable, c)
			if c.IsPrimaryKey {
				pkWritable = true
			}
		}
		if override.IsFieldFilterable(c.Name) && c.GoType.IsFilterable() && !c.IsSoftDeleteColumn() {
			filterable = append(filterable, c)
		}
		if override.IsFieldSortable(c.Name) && c.GoType.IsFilterable() {
			sortable = append(sortable, c)
		}
	}

	return templateData{
		ModulePath:     g.opts.ModulePath,
		ImportPath:     g.opts.ImportPath,
		ModelsPath:     modelsPath,
		OutputPkg:      g.opts.Config.Output.Package,
		SMImport:       g.opts.Dialect.SMImport,
		BobPkg:         g.opts.Dialect.BobPkg,
		DialectImport:  g.opts.Dialect.DialectImport,
		Driver:         g.opts.Config.Database.Driver,
		Table:          t,
		Override:       override,
		WritableCols:   writable,
		VisibleCols:    visible,
		FilterableCols: filterable,
		SortableCols:   sortable,
		CursorEnabled:  genopt.CursorEnabled(t, override),
		NeedsGoUUID:    g.opts.Config.Database.Driver == "mysql" && !pkWritable && (t.PKTypeName() == "uuid.UUID" || t.PKTypeName() == "string"),
	}
}

func funcMap() template.FuncMap {
	return template.FuncMap{
		"isOperationEnabled": func(op string, o config.TableOverride) bool {
			return !o.IsOperationDisabled(op)
		},
		"needsRangeOps": func(gt ir.GoType) bool {
			return gt.SupportsRangeOps()
		},
		"hasNullableWritable": func(cols []*ir.Column) bool {
			for _, c := range cols {
				if c.Nullable || c.HasDefault {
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
		"filterNeedsTime": func(cols []*ir.Column) bool {
			for _, c := range cols {
				if c.GoType.Name == "time.Time" {
					return true
				}
			}
			return false
		},
		"hasSoftDelete": func(t *ir.Table) bool {
			return t.HasSoftDelete()
		},
		"filterNeedsUUID": func(cols []*ir.Column) bool {
			for _, c := range cols {
				if c.GoType.Name == "uuid.UUID" {
					return true
				}
			}
			return false
		},
		"m2mNeedsUUID": func(m2ms []*ir.ManyToMany, table *ir.Table) bool {
			if len(m2ms) == 0 {
				return false
			}
			for _, m2m := range m2ms {
				if m2m.TargetTable.PKIsUUID() {
					return true
				}
			}
			return false
		},
		"conflictClause": func(driver string) string {
			switch driver {
			case "mysql":
				return "INSERT IGNORE INTO"
			case "sqlite":
				return "INSERT OR IGNORE INTO"
			default:
				return "INSERT INTO"
			}
		},
		"conflictSuffix": func(driver string) string {
			if driver == "postgres" {
				return " ON CONFLICT DO NOTHING"
			}
			return ""
		},
	}
}

//go:embed templates/store.go.tmpl
var storeTemplate string

//go:embed templates/mapper.go.tmpl
var mapperTemplate string
