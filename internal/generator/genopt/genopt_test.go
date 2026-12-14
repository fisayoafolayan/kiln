package genopt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComputeChecksum(t *testing.T) {
	content := []byte("hello world")
	sum := computeChecksum(content)
	if len(sum) != 64 {
		t.Fatalf("expected 64-char hex digest, got %d chars: %s", len(sum), sum)
	}
	if computeChecksum(content) != sum {
		t.Fatal("checksum is not deterministic")
	}
	if computeChecksum([]byte("hello world!")) == sum {
		t.Fatal("different content produced same checksum")
	}
}

func TestEmbedChecksum(t *testing.T) {
	content := []byte("// kiln:checksum=__CHECKSUM__\npackage foo\n")
	result := embedChecksum(content)

	if string(result) == string(content) {
		t.Fatal("placeholder was not replaced")
	}

	m := checksumRe.FindSubmatch(result)
	if m == nil {
		t.Fatal("result does not contain a valid checksum")
	}
	if len(m[1]) != 64 {
		t.Fatalf("expected 64-char digest, got %d", len(m[1]))
	}
}

func TestFileIsUserModified_NonExistent(t *testing.T) {
	modified, err := FileIsUserModified("/nonexistent/path/file.go")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if modified {
		t.Fatal("nonexistent file should not be reported as modified")
	}
}

func TestFileIsUserModified_NoChecksum(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.go")
	if err := os.WriteFile(path, []byte("package foo\n"), 0644); err != nil {
		t.Fatal(err)
	}

	modified, err := FileIsUserModified(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if modified {
		t.Fatal("file without checksum should not be reported as modified")
	}
}

func TestFileIsUserModified_Unmodified(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.go")

	content := []byte("// kiln:checksum=__CHECKSUM__\npackage foo\n")
	final := embedChecksum(content)
	if err := os.WriteFile(path, final, 0644); err != nil {
		t.Fatal(err)
	}

	modified, err := FileIsUserModified(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if modified {
		t.Fatal("unmodified file should not be reported as modified")
	}
}

func TestFileIsUserModified_Modified(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.go")

	content := []byte("// kiln:checksum=__CHECKSUM__\npackage foo\n")
	final := embedChecksum(content)
	final = append(final, []byte("// user edit\n")...)
	if err := os.WriteFile(path, final, 0644); err != nil {
		t.Fatal(err)
	}

	modified, err := FileIsUserModified(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !modified {
		t.Fatal("modified file should be reported as modified")
	}
}

func TestFileIsUserModified_LiteralPlaceholder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.go")

	if err := os.WriteFile(path, []byte("// kiln:checksum=__CHECKSUM__\npackage foo\n"), 0644); err != nil {
		t.Fatal(err)
	}

	modified, err := FileIsUserModified(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if modified {
		t.Fatal("file with literal placeholder should not be reported as modified (no valid hex digest)")
	}
}
