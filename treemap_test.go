package main

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"

	"github.com/tavodev/diskpy/internal/scan"
	"github.com/tavodev/diskpy/internal/treemap"
)

// newTestTreemap shows a folder with a big directory, "dir", holding a file and
// a directory, next to a file.
func newTestTreemap(t *testing.T) (*Treemap, *scan.Node) {
	t.Helper()
	test.NewTempApp(t)
	root := tempRoot(t)
	write(t, filepath.Join(root, "dir", "inner"), 400_000)
	write(t, filepath.Join(root, "dir", "sub", "deep"), 300_000)
	write(t, filepath.Join(root, "file"), 300_000)
	n := mustScan(t, root).Root

	tm := NewTreemap()
	test.NewTempWindow(t, tm)
	tm.Resize(fyne.NewSize(600, 400))
	children, total := n.SortedEntries()
	tm.SetNode(n, children, total)
	return tm, n
}

// child finds a node by its path below n.
func child(t *testing.T, n *scan.Node, path string) *scan.Node {
	t.Helper()
next:
	for name := range strings.SplitSeq(path, "/") {
		for _, c := range n.Children() {
			if c.Name == name {
				n = c
				continue next
			}
		}
		t.Fatalf("no %s in %s", name, n.Path())
	}
	return n
}

// rectOf returns where n was painted.
func rectOf(t *testing.T, tm *Treemap, n *scan.Node) treemap.Rect {
	t.Helper()
	for _, h := range tm.hits {
		if h.node == n {
			return h.rect
		}
	}
	t.Fatalf("%s was not painted", n.Path())
	return treemap.Rect{}
}

func center(r treemap.Rect) fyne.Position {
	return fyne.NewPos(float32(r.X+r.W/2), float32(r.Y+r.H/2))
}

// header is a point in the strip with the name of a directory.
func header(r treemap.Rect) fyne.Position {
	return fyne.NewPos(float32(r.X+r.W/2), float32(r.Y+headerHeight/2))
}

func TestTreemapNodeAt(t *testing.T) {
	tm, root := newTestTreemap(t)
	dir := child(t, root, "dir")
	for _, tc := range []struct {
		name string
		at   fyne.Position
		want *scan.Node
	}{
		{"file", center(rectOf(t, tm, child(t, root, "file"))), child(t, root, "file")},
		{"directory header", header(rectOf(t, tm, dir)), dir},
		{"file in a directory", center(rectOf(t, tm, child(t, dir, "inner"))), child(t, dir, "inner")},
		{"directory in a directory", center(rectOf(t, tm, child(t, dir, "sub"))), child(t, dir, "sub")},
		{"left of the map", fyne.NewPos(-1, 10), nil},
		{"below the map", fyne.NewPos(10, 401), nil},
	} {
		if got := tm.nodeAt(tc.at); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, nodeName(got), nodeName(tc.want))
		}
	}

	tm.SetNode(nil, nil, 0)
	if got := tm.nodeAt(fyne.NewPos(300, 200)); got != nil {
		t.Errorf("empty map: got %s", got.Name)
	}
}

func nodeName(n *scan.Node) string {
	if n == nil {
		return "nothing"
	}
	return n.Name
}

func TestTreemapEvents(t *testing.T) {
	tm, root := newTestTreemap(t)
	dir := child(t, root, "dir")
	inner, sub, file := child(t, dir, "inner"), child(t, dir, "sub"), child(t, root, "file")

	var opened *scan.Node
	tm.OnOpen = func(n *scan.Node) { opened = n }
	for _, tc := range []struct {
		name string
		at   fyne.Position
		want *scan.Node
	}{
		{"directory", header(rectOf(t, tm, dir)), dir},
		{"directory in a directory", center(rectOf(t, tm, sub)), sub},
		{"file opens its directory", center(rectOf(t, tm, inner)), dir},
		{"file in the folder already shown", center(rectOf(t, tm, file)), nil},
	} {
		opened = nil
		tm.Tapped(&fyne.PointEvent{Position: tc.at})
		if opened != tc.want {
			t.Errorf("click on %s: opened %s, want %s", tc.name, nodeName(opened), nodeName(tc.want))
		}
	}

	// The menu is for the entry itself, not for its directory.
	at, onCanvas := center(rectOf(t, tm, inner)), fyne.NewPos(7, 9)
	var menuFor *scan.Node
	var menuAt fyne.Position
	tm.OnMenu = func(n *scan.Node, pos fyne.Position) { menuFor, menuAt = n, pos }
	tm.TappedSecondary(&fyne.PointEvent{Position: at, AbsolutePosition: onCanvas})
	if menuFor != inner || menuAt != onCanvas {
		t.Errorf("menu for %s at %v, want inner at %v", nodeName(menuFor), menuAt, onCanvas)
	}

	hovered := root
	tm.OnHover = func(n *scan.Node) { hovered = n }
	tm.MouseMoved(&desktop.MouseEvent{PointEvent: fyne.PointEvent{Position: at}})
	if hovered != inner {
		t.Errorf("hover over %s, want inner", nodeName(hovered))
	}
	tm.MouseOut()
	if hovered != nil {
		t.Errorf("hover over %s after leaving", nodeName(hovered))
	}
}

func TestFitLabel(t *testing.T) {
	test.NewTempApp(t)
	style := fyne.TextStyle{Bold: true}
	width := func(s string) float64 { return float64(fyne.MeasureText(s, labelSize, style).Width) }

	const short = "Música"
	wide := treemap.Rect{X: 5, Y: 7, W: width(short) + 2*labelPad + 1, H: headerHeight}
	lbl := fitLabel(short, wide, style)
	if lbl == nil || lbl.Text != short {
		t.Fatalf("a label that fits was changed: %+v", lbl)
	}
	if lbl.Position().X != 5+labelPad {
		t.Errorf("label at %v, want it inside the rectangle", lbl.Position())
	}

	// Names with multi-byte characters are cut between characters, as late as
	// possible.
	const long = "Año de grabación — sesión número uno 🎧🎧🎧.aiff"
	for w := 40.0; w < width(long); w += 7 {
		lbl := fitLabel(long, treemap.Rect{W: w, H: headerHeight}, style)
		if lbl == nil {
			t.Fatalf("no label in %v", w)
		}
		prefix, cut := strings.CutSuffix(lbl.Text, "…")
		if !cut || !strings.HasPrefix(long, prefix) || !utf8.ValidString(prefix) {
			t.Fatalf("width %v: %q is not a cut of the name", w, lbl.Text)
		}
		avail := w - 2*labelPad
		if got := width(lbl.Text); got > avail {
			t.Errorf("width %v: %q takes %v of %v", w, lbl.Text, got, avail)
		}
		next, _ := utf8.DecodeRuneInString(long[len(prefix):])
		if longer := prefix + string(next) + "…"; width(longer) <= avail {
			t.Errorf("width %v: %q also fits, got %q", w, longer, lbl.Text)
		}
	}

	for _, r := range []treemap.Rect{{W: 29, H: 100}, {W: 100, H: labelSize + 2*labelPad - 1}} {
		if lbl := fitLabel("a", r, style); lbl != nil {
			t.Errorf("a label in %+v, which is too small", r)
		}
	}
}
