package openapi

import (
	"bytes"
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

type Generator struct {
	opts genopt.Options
	tmpl *template.Template
}

func New(opts genopt.Options) (*Generator, error) {
	tmpl, err := template.New("openapi").Funcs(funcMap()).Parse(openapiTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing openapi template: %w", err)
	}
	return &Generator{opts: opts, tmpl: tmpl}, nil
}

func (g *Generator) Run() ([]string, error) {
	cfg := g.opts.Config
	outPath := cfg.OpenAPI.Output
	if outPath == "" {
		outPath = "./docs/openapi.yaml"
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return nil, fmt.Errorf("creating docs dir: %w", err)
	}

	data := g.templateData()

	var buf bytes.Buffer
	if err := g.tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("executing openapi template: %w", err)
	}

	skipped, err := genopt.WriteRawWithChecksum(buf.Bytes(), outPath, g.opts.Force)
	if err != nil {
		return nil, err
	}
	if skipped {
		return nil, nil
	}
	return []string{outPath}, nil
}

func (g *Generator) Diff() []string {
	out := g.opts.Config.OpenAPI.Output
	if out == "" {
		out = "./docs/openapi.yaml"
	}
	return []string{out}
}

type templateData struct {
	Title        string
	Version      string
	Description  string
	BasePath     string
	Tables       []tableData
	AuthStrategy string // "none", "jwt", "api_key"
	AuthHeader   string
}

type tableData struct {
	Table         *ir.Table
	Endpoint      string
	Override      config.TableOverride
	Fields        []fieldData
	CreateFields  []fieldData
	UpdateFields  []fieldData
	FilterFields  []fieldData
	SortableNames []string
	CursorEnabled bool // list supports ?cursor= keyset pagination
	NestedRoutes  []nestedRoute
	M2MRoutes     []m2mRoute
}

type nestedRoute struct {
	ParentTable    *ir.Table
	ParentEndpoint string
}

type m2mRoute struct {
	M2M             *ir.ManyToMany
	TargetEndpoint  string
	TargetParamName string
}

type fieldData struct {
	Name        string
	JSONName    string
	OAPIType    string // OpenAPI type: string, integer, number, boolean, array
	OAPIFormat  string // OpenAPI format: uuid, date-time, int64 etc.
	OAPIItems   string // element type for arrays
	Nullable    bool
	Required    bool
	Description string
}

func (g *Generator) templateData() templateData {
	cfg := g.opts.Config
	data := templateData{
		Title:        cfg.OpenAPI.Title,
		Version:      cfg.OpenAPI.Version,
		Description:  cfg.OpenAPI.Description,
		BasePath:     cfg.API.BasePath,
		AuthStrategy: cfg.Auth.Strategy,
		AuthHeader:   cfg.Auth.Header,
	}

	for _, t := range g.opts.Schema.Tables {
		if !cfg.ShouldGenerateTable(t.Name) {
			continue
		}

		override := cfg.OverrideFor(t.Name)
		endpoint := t.Endpoint()
		if override.Endpoint != "" {
			endpoint = override.Endpoint
		}

		td := tableData{
			Table:         t,
			Endpoint:      endpoint,
			Override:      override,
			CursorEnabled: genopt.CursorEnabled(t, override),
		}

		for _, c := range t.Columns {
			if override.IsFieldHidden(c.Name) || c.IsSoftDeleteColumn() {
				continue
			}
			fd := toFieldData(c)
			td.Fields = append(td.Fields, fd)

			if !c.IsReadOnly() && !override.IsFieldReadonly(c.Name) {
				createFD := fd
				createFD.Required = !c.Nullable && !c.HasDefault
				td.CreateFields = append(td.CreateFields, createFD)

				updateFD := fd
				updateFD.Required = false // all fields optional on update
				td.UpdateFields = append(td.UpdateFields, updateFD)
			}
		}

		for _, c := range t.Columns {
			if override.IsFieldFilterable(c.Name) && c.GoType.IsFilterable() {
				td.FilterFields = append(td.FilterFields, toFieldData(c))
			}
			if override.IsFieldSortable(c.Name) && c.GoType.IsFilterable() {
				td.SortableNames = append(td.SortableNames, c.JSONName())
			}
		}

		for _, fk := range t.ForeignKeys {
			parentOverride := cfg.OverrideFor(fk.TargetTable.Name)
			parentEndpoint := fk.TargetTable.Endpoint()
			if parentOverride.Endpoint != "" {
				parentEndpoint = parentOverride.Endpoint
			}
			td.NestedRoutes = append(td.NestedRoutes, nestedRoute{
				ParentTable:    fk.TargetTable,
				ParentEndpoint: parentEndpoint,
			})
		}

		for _, m2m := range t.ManyToMany {
			targetEndpoint := m2m.TargetTable.Endpoint()
			targetOverride := cfg.OverrideFor(m2m.TargetTable.Name)
			if targetOverride.Endpoint != "" {
				targetEndpoint = targetOverride.Endpoint
			}
			targetGoName := m2m.TargetTable.GoName()
			targetParamName := strings.ToLower(targetGoName[:1]) + targetGoName[1:] + "Id"
			td.M2MRoutes = append(td.M2MRoutes, m2mRoute{
				M2M:             m2m,
				TargetEndpoint:  targetEndpoint,
				TargetParamName: targetParamName,
			})
		}

		data.Tables = append(data.Tables, td)
	}

	return data
}

func toFieldData(c *ir.Column) fieldData {
	oapiType, oapiFormat, oapiItems := goTypeToOAPI(c.GoType)
	return fieldData{
		Name:       c.GoName(),
		JSONName:   c.JSONName(),
		OAPIType:   oapiType,
		OAPIFormat: oapiFormat,
		OAPIItems:  oapiItems,
		Nullable:   c.Nullable,
		Required:   !c.Nullable && !c.HasDefault && !c.IsPrimaryKey,
	}
}

func goTypeToOAPI(t ir.GoType) (oapiType, oapiFormat, oapiItems string) {
	if elem, ok := strings.CutPrefix(t.Name, "[]"); ok && elem != "byte" {
		typ, _, _ := goTypeToOAPI(ir.GoType{Name: elem})
		return "array", "", typ
	}
	switch t.Name {
	case "string":
		return "string", "", ""
	case "int32":
		return "integer", "int32", ""
	case "int64":
		return "integer", "int64", ""
	case "float32", "float64":
		return "number", "float", ""
	case "bool":
		return "boolean", "", ""
	case "time.Time":
		return "string", "date-time", ""
	case "uuid.UUID":
		return "string", "uuid", ""
	case "json.RawMessage":
		return "object", "", ""
	case "[]byte":
		return "string", "byte", ""
	default:
		return "string", "", ""
	}
}

func funcMap() template.FuncMap {
	return template.FuncMap{
		"firstPK": func(t *ir.Table) *ir.Column {
			if len(t.PrimaryKeys) > 0 {
				return t.PrimaryKeys[0]
			}
			return nil
		},
		"isOperationEnabled": func(op string, o config.TableOverride) bool {
			return !o.IsOperationDisabled(op)
		},
		"hasFormat": func(f string) bool {
			return f != ""
		},
		"isLast": func(i, total int) bool {
			return i == total-1
		},
		"needsRangeOps": func(f fieldData) bool {
			switch f.OAPIType {
			case "integer", "number":
				return true
			}
			return f.OAPIFormat == "date-time"
		},
	}
}

//go:embed templates/openapi.yaml.tmpl
var openapiTemplate string
