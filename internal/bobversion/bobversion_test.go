package bobversion_test

import (
	"testing"

	"github.com/fisayoafolayan/kiln/internal/bobversion"
	"github.com/fisayoafolayan/kiln/internal/gomod"
)

func TestSupportedMatchesKilnsGoMod(t *testing.T) {
	got, err := gomod.Requirement("../../go.mod", bobversion.Module)
	if err != nil {
		t.Fatal(err)
	}
	if got != bobversion.Supported {
		t.Fatalf("go.mod requires bob %s, bobversion.Supported is %s", got, bobversion.Supported)
	}
}
