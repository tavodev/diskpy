// Package regen finds folders that developer tools can create again: installed
// dependencies, build outputs and package manager caches.
package regen

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"github.com/tavodev/diskpy/internal/scan"
)

// rule describes one regenerable folder. Every condition set must hold.
type rule struct {
	kind string
	path string // the folder's name, or its last path components

	// siblings has patterns for files next to the folder, one of which must be
	// there. It tells a build output from a folder that happens to be called
	// "target" or "dist".
	siblings []string
	inside   string // a file the folder itself must contain

	// anywhere also looks inside hidden folders, apps and Library. Elsewhere
	// those are left alone: the dependencies of an installed app or editor
	// extension look like a project's, but nothing would put them back.
	anywhere bool
}

const (
	kindNode    = "Dependencias de Node.js"
	kindWeb     = "Compilaciones web"
	kindRust    = "Compilaciones de Rust"
	kindJava    = "Compilaciones de Java y Android"
	kindApple   = "Compilaciones de Xcode y Swift"
	kindPods    = "Dependencias de CocoaPods"
	kindVenv    = "Entornos virtuales de Python"
	kindPython  = "Cachés de Python"
	kindManager = "Cachés de gestores de paquetes"
)

var (
	npm    = []string{"package.json"}
	gradle = []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"}
	python = []string{"pyproject.toml", "setup.py", "setup.cfg", "requirements*.txt", "tox.ini", "pytest.ini", "*.py"}
)

// rules is checked in order. "build" next to a package.json is left out on
// purpose: some projects keep sources or packaging resources there.
var rules = []rule{
	{kind: kindNode, path: "node_modules", siblings: npm},

	{kind: kindWeb, path: "dist", siblings: npm},
	{kind: kindWeb, path: ".next", siblings: npm},
	{kind: kindWeb, path: ".nuxt", siblings: npm},
	{kind: kindWeb, path: ".svelte-kit", siblings: npm},
	{kind: kindWeb, path: ".turbo", siblings: npm},
	{kind: kindWeb, path: ".parcel-cache", siblings: npm},

	{kind: kindRust, path: "target", siblings: []string{"Cargo.toml"}},

	{kind: kindJava, path: "target", siblings: []string{"pom.xml"}},
	{kind: kindJava, path: "build", siblings: gradle},
	{kind: kindJava, path: ".gradle", siblings: gradle},

	{kind: kindApple, path: "Library/Developer/Xcode/DerivedData", anywhere: true},
	{kind: kindApple, path: "DerivedData", siblings: []string{"*.xcodeproj", "*.xcworkspace"}},
	{kind: kindApple, path: ".build", siblings: []string{"Package.swift"}},

	{kind: kindPods, path: "Pods", siblings: []string{"Podfile"}},

	{kind: kindVenv, path: ".venv", inside: "pyvenv.cfg"},
	{kind: kindVenv, path: "venv", inside: "pyvenv.cfg"},

	{kind: kindPython, path: "__pycache__", siblings: []string{"*.py"}},
	{kind: kindPython, path: ".pytest_cache", siblings: python},
	{kind: kindPython, path: ".mypy_cache", siblings: python},
	{kind: kindPython, path: ".ruff_cache", siblings: python},
	{kind: kindPython, path: ".tox", siblings: python},

	{kind: kindManager, path: "Library/Caches/Homebrew", anywhere: true},
	{kind: kindManager, path: "Library/Caches/Yarn", anywhere: true},
	{kind: kindManager, path: "Library/Caches/pnpm", anywhere: true},
	{kind: kindManager, path: "Library/Caches/pip", anywhere: true},
	{kind: kindManager, path: "Library/Caches/CocoaPods", anywhere: true},
	{kind: kindManager, path: "Library/Caches/org.swift.swiftpm", anywhere: true},
	{kind: kindManager, path: "Library/Caches/go-build", anywhere: true},
	{kind: kindManager, path: "Library/Caches/ms-playwright", anywhere: true},
	{kind: kindManager, path: "go/pkg/mod", anywhere: true},
	{kind: kindManager, path: ".npm/_cacache", anywhere: true},
	{kind: kindManager, path: ".cache/uv", anywhere: true},
	{kind: kindManager, path: ".cargo/registry", anywhere: true},
	{kind: kindManager, path: ".gradle/caches", anywhere: true},
}

var byName = func() map[string][]rule {
	m := map[string][]rule{}
	for _, r := range rules {
		name := path.Base(r.path)
		m[name] = append(m[name], r)
	}
	return m
}()

// Group is every folder found of one kind, largest first.
type Group struct {
	Kind    string
	Size    int64
	Folders []scan.SizedNode
}

// Find returns the regenerable folders below dir by kind, largest first. It
// doesn't look inside a match: a nested node_modules belongs to the outer one.
// Empty folders are left out.
func Find(ctx context.Context, dir *scan.Node) []Group {
	groups := map[string]*Group{}
	var walk func(dir *scan.Node, private bool)
	walk = func(dir *scan.Node, private bool) {
		if ctx.Err() != nil {
			return
		}
		for _, n := range dir.Children() {
			if !n.IsDir {
				continue
			}
			if kind := match(n, private); kind != "" {
				if size := n.Size(); size > 0 {
					g := groups[kind]
					if g == nil {
						g = &Group{Kind: kind}
						groups[kind] = g
					}
					g.Size += size
					g.Folders = append(g.Folders, scan.SizedNode{Node: n, Size: size})
				}
				continue
			}
			walk(n, private || isPrivate(n.Name))
		}
	}
	private := slices.ContainsFunc(strings.Split(dir.Path(), "/"), isPrivate)
	walk(dir, private)

	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		slices.SortStableFunc(g.Folders, func(a, b scan.SizedNode) int { return cmp.Compare(b.Size, a.Size) })
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b Group) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), strings.Compare(a.Kind, b.Kind))
	})
	return out
}

// isPrivate reports whether a folder called name belongs to an app or a tool
// rather than to the user's projects.
func isPrivate(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".app") || name == "Library"
}

// match returns the kind of n, or "" if no rule applies.
func match(n *scan.Node, private bool) string {
	for _, r := range byName[n.Name] {
		if private && !r.anywhere {
			continue
		}
		if strings.Contains(r.path, "/") && !strings.HasSuffix(n.Path(), "/"+r.path) {
			continue
		}
		if len(r.siblings) > 0 && !hasEntry(n.Parent, r.siblings...) {
			continue
		}
		if r.inside != "" && !hasEntry(n, r.inside) {
			continue
		}
		return r.kind
	}
	return ""
}

func hasEntry(dir *scan.Node, patterns ...string) bool {
	for _, c := range dir.Children() {
		for _, p := range patterns {
			if ok, _ := path.Match(p, c.Name); ok {
				return true
			}
		}
	}
	return false
}
