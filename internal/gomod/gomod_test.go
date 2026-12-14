package gomod_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fisayoafolayan/kiln/internal/gomod"
)

func TestModulePath(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"plain", "module example.com/app\n\ngo 1.26\n", "example.com/app"},
		{"quoted", "module \"example.com/app\"\n", "example.com/app"},
		{"crlf", "module example.com/app\r\ngo 1.26\r\n", "example.com/app"},
		{"comment before", "// my module\n\nmodule example.com/app // trailing\n", "example.com/app"},
		{"module after many lines", "// a\n// b\n// c\n// d\n// e\n// f\n// g\n// h\n// i\n// j\nmodule example.com/late\n", "example.com/late"},
		{"no module", "go 1.26\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "go.mod")
			if err := os.WriteFile(path, []byte(tt.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := gomod.ModulePath(path); got != tt.want {
				t.Errorf("ModulePath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestModulePathMissingFile(t *testing.T) {
	if got := gomod.ModulePath(filepath.Join(t.TempDir(), "go.mod")); got != "" {
		t.Errorf("ModulePath() = %q, want empty", got)
	}
}
