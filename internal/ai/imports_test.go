package ai

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestAIPackageImportBoundaries(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob failed: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no .go files found in internal/ai")
	}

	forbidden := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/lipgloss",
		"charm.land/glamour",
		"github.com/charmbracelet/bubbletea",
		"github.com/charmbracelet/bubbles",
		"github.com/charmbracelet/lipgloss",
		"github.com/charmbracelet/glamour",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
		"github.com/aminshahid573/tracepipe/internal/ui",
	}

	fset := token.NewFileSet()
	for _, name := range files {
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if p == bad || strings.HasPrefix(p, bad+"/") {
					t.Errorf("%s imports forbidden package %q", name, p)
				}
			}
			// Enforce stdlib + charm.land/fantasy (and subpackages) only.
			if strings.Contains(p, ".") && p != "charm.land/fantasy" && !strings.HasPrefix(p, "charm.land/fantasy/") {
				t.Errorf("%s imports disallowed third-party package %q (only stdlib and charm.land/fantasy allowed)", name, p)
			}
		}
	}
}
