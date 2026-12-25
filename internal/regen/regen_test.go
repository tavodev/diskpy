package regen

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tavodev/diskpy/internal/scan"
)

// tree creates files, each with some data, and scans them.
func tree(t *testing.T, files ...string) *scan.Node {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root") // the test's own path has no hidden folders
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := scan.Scan(context.Background(), root, &scan.Progress{})
	if err != nil {
		t.Fatal(err)
	}
	return got.Root
}

func found(root *scan.Node, groups []Group) []string {
	out := []string{}
	for _, g := range groups {
		for _, f := range g.Folders {
			out = append(out, g.Kind+": "+strings.TrimPrefix(f.Node.Path(), root.Path()+"/"))
		}
	}
	slices.Sort(out)
	return out
}

func TestFind(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  []string
	}{
		{"node", []string{"app/package.json", "app/node_modules/x/index.js"},
			[]string{kindNode + ": app/node_modules"}},
		{"nested node_modules", []string{"app/package.json", "app/node_modules/x/package.json", "app/node_modules/x/node_modules/y/a"},
			[]string{kindNode + ": app/node_modules"}},
		{"web", []string{"app/package.json", "app/dist/a.js", "app/.next/b"},
			[]string{kindWeb + ": app/.next", kindWeb + ": app/dist"}},
		{"rust", []string{"r/Cargo.toml", "r/target/debug/a"}, []string{kindRust + ": r/target"}},
		{"maven", []string{"m/pom.xml", "m/target/a.jar"}, []string{kindJava + ": m/target"}},
		{"gradle", []string{"g/build.gradle.kts", "g/build/a", "g/.gradle/b"},
			[]string{kindJava + ": g/.gradle", kindJava + ": g/build"}},
		{"xcode", []string{"Library/Developer/Xcode/DerivedData/App/a", "ios/App.xcodeproj/p", "ios/DerivedData/b"},
			[]string{kindApple + ": Library/Developer/Xcode/DerivedData", kindApple + ": ios/DerivedData"}},
		{"swift", []string{"s/Package.swift", "s/.build/a"}, []string{kindApple + ": s/.build"}},
		{"pods", []string{"ios/Podfile", "ios/Pods/a"}, []string{kindPods + ": ios/Pods"}},
		{"python", []string{"p/a.py", "p/__pycache__/a.pyc", "p/.venv/pyvenv.cfg", "p/.pytest_cache/x"},
			[]string{kindPython + ": p/.pytest_cache", kindPython + ": p/__pycache__", kindVenv + ": p/.venv"}},
		{"package managers", []string{"Library/Caches/Homebrew/a", ".npm/_cacache/b", ".cargo/registry/c", "go/pkg/mod/d"},
			[]string{kindManager + ": .cargo/registry", kindManager + ": .npm/_cacache", kindManager + ": Library/Caches/Homebrew", kindManager + ": go/pkg/mod"}},

		// Lookalikes.
		{"build output names on their own", []string{"photos/target/a", "music/dist/b", "house/build/c", "x/Pods/d", "x/.build/e", "x/DerivedData/f"}, nil},
		{"a file with the name", []string{"app/package.json", "app/node_modules"}, nil},
		{"build in a web project may be source", []string{"app/package.json", "app/build/icon.png"}, nil},
		{"venv without an environment", []string{"p/venv/notes.txt"}, nil},
		{"global node modules", []string{"lib/node_modules/npm/index.js"}, nil},
		{"inside an app", []string{"Tool.app/Contents/Resources/app/package.json", "Tool.app/Contents/Resources/app/node_modules/x"}, nil},
		{"inside an editor extension", []string{".vscode/extensions/e/package.json", ".vscode/extensions/e/node_modules/x"}, nil},
		{"inside Library", []string{"Library/Application Support/T/package.json", "Library/Application Support/T/dist/x"}, nil},
		{"another cache", []string{"Library/Caches/com.apple.Safari/a", "Caches/Homebrew/b", "pkg/mod/c"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tree(t, tc.files...)
			if got := found(root, Find(context.Background(), root)); !slices.Equal(got, tc.want) && len(got)+len(tc.want) > 0 {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFindGroups(t *testing.T) {
	root := tree(t, "a/package.json", "a/node_modules/1", "b/package.json", "b/node_modules/1", "b/node_modules/2",
		"r/Cargo.toml", "r/target/1", "e/package.json", "e/node_modules/sub/x")
	os.WriteFile(filepath.Join(root.Path(), "x"), nil, 0o644)
	groups := Find(context.Background(), root)
	if len(groups) != 2 || groups[0].Kind != kindNode || groups[1].Kind != kindRust {
		t.Fatalf("got %+v, want Node.js and then Rust", groups)
	}
	var sum int64
	for _, f := range groups[0].Folders {
		sum += f.Size
	}
	if sum != groups[0].Size || groups[0].Folders[0].Node.Parent.Name != "b" {
		t.Errorf("total %d for folders adding up to %d, largest in %s", groups[0].Size, sum, groups[0].Folders[0].Node.Parent.Name)
	}

	// Starting inside a tool's own folder is no different from reaching it.
	ext := tree(t, ".vscode/e/package.json", ".vscode/e/node_modules/x").Children()[0]
	if got := Find(context.Background(), ext); len(got) != 0 {
		t.Errorf("inside .vscode: got %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Find(ctx, root); len(got) != 0 {
		t.Errorf("cancelled: got %+v", got)
	}
}
