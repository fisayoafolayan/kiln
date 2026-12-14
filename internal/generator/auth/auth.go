package auth

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"text/template"

	"github.com/fisayoafolayan/kiln/internal/generator/genopt"
)

type Generator struct {
	opts genopt.Options
	tmpl *template.Template
}

func New(opts genopt.Options) (*Generator, error) {
	strategy := opts.Config.Auth.Strategy
	src, ok := strategyTemplates[strategy]
	if !ok {
		return nil, fmt.Errorf("unknown auth strategy: %q", strategy)
	}
	tmpl, err := template.New("auth").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("parsing auth template: %w", err)
	}
	return &Generator{opts: opts, tmpl: tmpl}, nil
}

type templateData struct {
	OutputPkg string
	Header    string
}

func (g *Generator) Run() ([]string, error) {
	outDir := filepath.Join(g.opts.Config.Output.Dir, "auth")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, fmt.Errorf("creating auth dir: %w", err)
	}

	path := filepath.Join(outDir, "middleware.go")

	if _, err := os.Stat(path); err == nil {
		return []string{path + " (write-once, skipped)"}, nil
	}

	data := templateData{
		OutputPkg: "auth",
		Header:    g.opts.Config.Auth.Header,
	}
	if _, err := genopt.ExecuteAndWrite(g.tmpl, data, path, true); err != nil {
		return nil, err
	}

	mainPath := filepath.Join("cmd", "server", "main.go")
	if _, err := os.Stat(mainPath); err == nil {
		fmt.Fprintf(os.Stderr, `
  ⚠ Auth middleware generated, but %s already exists (write-once).
  Add the following to your main.go manually:

    import "%s/auth"

    // After RegisterRoutes:
    handler := auth.Middleware(mux)
    http.ListenAndServe(addr, handler)

`, mainPath, g.opts.ImportPath)
	}

	return []string{path}, nil
}

func (g *Generator) Diff() []string {
	path := filepath.Join(g.opts.Config.Output.Dir, "auth", "middleware.go")
	return []string{path + " (write-once)"}
}

var strategyTemplates = map[string]string{
	"jwt":     jwtTemplate,
	"api_key": apiKeyTemplate,
}

//go:embed templates/jwt.go.tmpl
var jwtTemplate string

//go:embed templates/apikey.go.tmpl
var apiKeyTemplate string
