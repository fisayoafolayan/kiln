// Package gomod reads and updates the go.mod of the project being generated into.
package gomod

import (
	"fmt"
	"os"

	"golang.org/x/mod/modfile"
)

// ModulePath returns the module path declared in the go.mod file at path,
// or an empty string if the file is missing or declares no module.
func ModulePath(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return modfile.ModulePath(data)
}

// Requirement returns the version of module required by the go.mod at path,
// or an empty string if it is not required.
func Requirement(path, module string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	f, err := modfile.Parse(path, data, nil)
	if err != nil {
		return "", fmt.Errorf("parsing %s: %w", path, err)
	}
	for _, r := range f.Require {
		if r.Mod.Path == module {
			return r.Mod.Version, nil
		}
	}
	return "", nil
}

// MarkDirect removes the // indirect marker from module's requirement.
// `go get` adds the marker when the module isn't imported yet, but generated
// code imports it, so leaving the marker would misreport the dependency.
func MarkDirect(path, module string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f, err := modfile.Parse(path, data, nil)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	found := false
	for _, r := range f.Require {
		if r.Mod.Path == module && r.Indirect {
			r.Indirect = false
			found = true
		}
	}
	if !found {
		return nil
	}
	f.SetRequire(f.Require)
	out, err := f.Format()
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}
