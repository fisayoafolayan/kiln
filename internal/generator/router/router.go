package router

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/fisayoafolayan/kiln/internal/generator/genopt"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

type Generator struct {
	opts genopt.Options
	tmpl *template.Template
}

func New(opts genopt.Options) (*Generator, error) {
	tmpl, err := template.New("router").Funcs(funcMap()).Parse(routerTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing router template: %w", err)
	}
	return &Generator{opts: opts, tmpl: tmpl}, nil
}

func (g *Generator) Run() ([]string, error) {
	outDir := g.opts.Config.Output.Dir
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, fmt.Errorf("creating output dir %q: %w", outDir, err)
	}

	path, err := g.writeRouter(outDir)
	if err != nil {
		return nil, err
	}
	return []string{path}, nil
}

func (g *Generator) Diff() []string {
	return []string{filepath.Join(g.opts.Config.Output.Dir, "router.go")}
}

func (g *Generator) writeRouter(outDir string) (string, error) {
	data := g.templateData()
	path := filepath.Join(outDir, "router.go")
	skipped, err := genopt.ExecuteAndWrite(g.tmpl, data, path, g.opts.Force)
	if err != nil {
		return "", err
	}
	if skipped {
		return "", nil
	}
	return path, nil
}

type route struct {
	Method  string
	Path    string
	Handler string
}

type tableRoutes struct {
	Table   *ir.Table
	Handler string
	Routes  []route
}

type templateData struct {
	OutputPkg  string
	ModulePath string
	ImportPath string
	BasePath   string
	Framework  string
	Tables     []tableRoutes
}

func (g *Generator) templateData() templateData {
	base := g.opts.Config.API.BasePath
	data := templateData{
		OutputPkg:  g.opts.Config.Output.Package,
		ModulePath: g.opts.ModulePath,
		ImportPath: g.opts.ImportPath,
		BasePath:   base,
		Framework:  g.opts.Config.API.Framework,
	}

	for _, t := range g.opts.Schema.Tables {
		if !g.opts.Config.ShouldGenerateTable(t.Name) {
			continue
		}
		if !t.HasPK() || t.HasCompositePK() {
			continue
		}

		override := g.opts.Config.OverrideFor(t.Name)
		endpoint := t.Endpoint()
		if override.Endpoint != "" {
			endpoint = override.Endpoint
		}

		handlerVar := t.Name
		tr := tableRoutes{
			Table:   t,
			Handler: handlerVar,
		}

		if !override.IsOperationDisabled("list") {
			tr.Routes = append(tr.Routes, route{
				Method:  "GET",
				Path:    fmt.Sprintf("%s/%s", base, endpoint),
				Handler: fmt.Sprintf("%s.List", handlerVar),
			})
		}
		if !override.IsOperationDisabled("create") {
			tr.Routes = append(tr.Routes, route{
				Method:  "POST",
				Path:    fmt.Sprintf("%s/%s", base, endpoint),
				Handler: fmt.Sprintf("%s.Create", handlerVar),
			})
		}
		if !override.IsOperationDisabled("get") {
			tr.Routes = append(tr.Routes, route{
				Method:  "GET",
				Path:    fmt.Sprintf("%s/%s/{id}", base, endpoint),
				Handler: fmt.Sprintf("%s.Get", handlerVar),
			})
		}
		if !override.IsOperationDisabled("update") {
			tr.Routes = append(tr.Routes, route{
				Method:  "PATCH",
				Path:    fmt.Sprintf("%s/%s/{id}", base, endpoint),
				Handler: fmt.Sprintf("%s.Update", handlerVar),
			})
		}
		if !override.IsOperationDisabled("delete") {
			tr.Routes = append(tr.Routes, route{
				Method:  "DELETE",
				Path:    fmt.Sprintf("%s/%s/{id}", base, endpoint),
				Handler: fmt.Sprintf("%s.Delete", handlerVar),
			})
		}

		// e.g. posts.user_id → users.id generates GET /users/{id}/posts
		for _, fk := range t.ForeignKeys {
			parentTable := fk.TargetTable
			parentOverride := g.opts.Config.OverrideFor(parentTable.Name)
			parentEndpoint := parentTable.Endpoint()
			if parentOverride.Endpoint != "" {
				parentEndpoint = parentOverride.Endpoint
			}
			tr.Routes = append(tr.Routes, route{
				Method:  "GET",
				Path:    fmt.Sprintf("%s/%s/{id}/%s", base, parentEndpoint, endpoint),
				Handler: fmt.Sprintf("%s.ListBy%s", handlerVar, parentTable.GoName()),
			})
		}

		for _, m2m := range t.ManyToMany {
			targetEndpoint := m2m.TargetTable.Endpoint()
			targetOverride := g.opts.Config.OverrideFor(m2m.TargetTable.Name)
			if targetOverride.Endpoint != "" {
				targetEndpoint = targetOverride.Endpoint
			}

			targetGoName := m2m.TargetTable.GoName()
			targetParamName := strings.ToLower(targetGoName[:1]) + targetGoName[1:] + "Id"

			if !override.IsOperationDisabled("link") {
				tr.Routes = append(tr.Routes, route{
					Method:  "POST",
					Path:    fmt.Sprintf("%s/%s/{id}/%s", base, endpoint, targetEndpoint),
					Handler: fmt.Sprintf("%s.Link%s", handlerVar, targetGoName),
				})
			}
			if !override.IsOperationDisabled("unlink") {
				tr.Routes = append(tr.Routes, route{
					Method:  "DELETE",
					Path:    fmt.Sprintf("%s/%s/{id}/%s/{%s}", base, endpoint, targetEndpoint, targetParamName),
					Handler: fmt.Sprintf("%s.Unlink%s", handlerVar, targetGoName),
				})
			}
			// ListLinked - always generated
			tr.Routes = append(tr.Routes, route{
				Method:  "GET",
				Path:    fmt.Sprintf("%s/%s/{id}/%s", base, endpoint, targetEndpoint),
				Handler: fmt.Sprintf("%s.ListLinked%s", handlerVar, m2m.TargetTable.GoNamePlural()),
			})
		}

		data.Tables = append(data.Tables, tr)
	}

	return data
}

func funcMap() template.FuncMap {
	return template.FuncMap{
		"isStdlib": func(framework string) bool {
			return framework == "stdlib" || framework == ""
		},
		"isChi": func(framework string) bool {
			return framework == "chi"
		},
		"chiMethod": func(method string) string {
			if len(method) == 0 {
				return method
			}
			return strings.ToUpper(method[:1]) + strings.ToLower(method[1:])
		},
	}
}

//go:embed templates/router.go.tmpl
var routerTemplate string
