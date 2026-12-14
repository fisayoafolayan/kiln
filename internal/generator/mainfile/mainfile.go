package mainfile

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
	tmpl, err := template.New("main").Funcs(template.FuncMap{
		"isChi": func(f string) bool { return f == "chi" },
	}).Parse(mainTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing main template: %w", err)
	}
	return &Generator{opts: opts, tmpl: tmpl}, nil
}

// Paths are relative to the working directory. Skipped when ModulePath is empty (unit tests).
func (g *Generator) Run() ([]string, error) {
	if g.opts.ModulePath == "" {
		return nil, nil
	}

	path := filepath.Join("cmd", "server", "main.go")

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("creating cmd/server dir: %w", err)
	}

	if _, err := os.Stat(path); err == nil {
		return nil, nil
	}

	data := g.templateData()

	if _, err := genopt.ExecuteAndWrite(g.tmpl, data, path, true); err != nil {
		return nil, err
	}

	return []string{path}, nil
}

func (g *Generator) Diff() []string {
	if g.opts.ModulePath == "" {
		return nil
	}
	path := filepath.Join("cmd", "server", "main.go")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return []string{path + " (write-once)"}
}

type templateData struct {
	ImportPath   string
	BasePath     string
	Port         string
	DriverImport string
	DriverName   string
	Framework    string
	Tables       []*ir.Table
	AuthEnabled  bool
}

func (g *Generator) templateData() templateData {
	var tables []*ir.Table
	for _, t := range g.opts.Schema.Tables {
		if g.opts.Config.ShouldGenerateTable(t.Name) {
			tables = append(tables, t)
		}
	}
	outDir := strings.TrimPrefix(g.opts.Config.Output.Dir, "./")
	return templateData{
		ImportPath:   g.opts.ModulePath + "/" + outDir,
		BasePath:     g.opts.Config.API.BasePath,
		Port:         "8080",
		DriverImport: g.opts.Dialect.DriverImport,
		DriverName:   g.opts.Dialect.DriverName,
		Framework:    g.opts.Config.API.Framework,
		Tables:       tables,
		AuthEnabled:  g.opts.Config.Auth.Strategy != "none",
	}
}

//go:embed templates/main.go.tmpl
var mainTemplate string
