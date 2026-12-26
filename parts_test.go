package main

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

func TestSegmented(t *testing.T) {
	test.NewTempApp(t)
	var chosen []string
	s := newSegmented([]string{"uno", "dos", "tres"}, func(o string) { chosen = append(chosen, o) })
	test.NewTempWindow(t, s)
	s.Resize(fyne.NewSize(300, 30))

	s.Tapped(&fyne.PointEvent{Position: fyne.NewPos(299, 10)})
	s.Tapped(&fyne.PointEvent{Position: fyne.NewPos(299, 10)}) // already chosen
	s.Tapped(&fyne.PointEvent{Position: fyne.NewPos(1, 10)})
	s.Tapped(&fyne.PointEvent{Position: fyne.NewPos(s.ends[0]+1, 10)})
	s.TypedKey(&fyne.KeyEvent{Name: fyne.KeyRight})
	s.TypedKey(&fyne.KeyEvent{Name: fyne.KeyRight}) // the last one
	s.TypedKey(&fyne.KeyEvent{Name: fyne.KeyLeft})
	s.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
	if got, want := strings.Join(chosen, " "), "tres uno dos tres dos"; got != want {
		t.Errorf("chose %q, want %q", got, want)
	}
}

func TestPanes(t *testing.T) {
	test.NewTempApp(t)
	left, right := newThemedRect(theme.ColorNameHover, 0), NewTreemap()
	panes := newPanes(left, right, 300)
	test.NewTempWindow(t, panes)
	panes.Resize(fyne.NewSize(800, 400))
	g := panes.Objects[1].(*gutter)
	for _, tc := range []struct{ to, want float32 }{{0, 300}, {50, 350}, {900, 800 - gutterWidth - 200}, {-900, left.MinSize().Width}} {
		g.Dragged(&fyne.DragEvent{PointEvent: fyne.PointEvent{Position: fyne.NewPos(tc.to+gutterWidth/2, 0)}})
		if got := left.Size().Width; got != tc.want {
			t.Errorf("moved by %v: %v wide, want %v", tc.to, got, tc.want)
		}
		if got := right.Position().X + right.Size().Width; got != 800 {
			t.Errorf("moved by %v: the right one ends at %v", tc.to, got)
		}
	}
}

func TestEmptyEntries(t *testing.T) {
	u := newTestUI(t, map[string]int{"a": 8 * kb, "dir/x": 4 * kb, "dir/only": 0, "e1": 0, "e2": 0, "e3": 0})
	last := func() *row {
		r := u.newRow().(*row)
		u.updateRow(u.rowCount()-1, r)
		return r
	}
	if r := last(); u.rowCount() != 3 || r.node != nil || r.name.Text != "Mostrar 3 elementos vacíos" {
		t.Errorf("%d rows, the last one %q", u.rowCount(), r.name.Text)
	}
	last().Tapped(&fyne.PointEvent{})
	if r := last(); u.rowCount() != 6 || r.name.Text != "Ocultar los elementos vacíos" {
		t.Errorf("shown: %d rows, the last one %q", u.rowCount(), r.name.Text)
	}
	u.navigate(child(t, u.current, "dir")) // one alone isn't worth hiding
	if r := last(); u.rowCount() != 2 || r.name.Text != "only" {
		t.Errorf("in dir: %d rows, the last one %q", u.rowCount(), r.name.Text)
	}
}

// Pointing at something marks the entry of the folder it is in, in the list and
// in the map.
func TestHighlight(t *testing.T) {
	u := newTestUI(t, map[string]int{"big/sub/x": 800 * kb, "other": 400 * kb})
	big, other := child(t, u.current, "big"), child(t, u.current, "other")
	lit := func(i int) bool {
		r := u.newRow().(*row)
		u.updateRow(i, r)
		return r.under.Visible()
	}
	check := func(when string, first, veils bool) {
		t.Helper()
		if lit(0) != first || lit(1) {
			t.Errorf("%s: rows marked: %v, %v", when, lit(0), lit(1))
		}
		for _, v := range u.tree.veils {
			if want := veils && v.node == other; v.rect.Visible() != want {
				t.Errorf("%s: %s dimmed = %v", when, v.node.Name, !want)
			}
		}
	}
	if len(u.tree.veils) != 2 {
		t.Fatalf("%d entries drawn", len(u.tree.veils))
	}
	check("at first", false, false)
	u.tree.OnHover(child(t, big, "sub"))
	check("over a folder inside", true, true)
	u.tree.OnHover(nil)
	check("after leaving", false, false)
	if u.colorOf(child(t, big, "sub/x")) != entryColor(0) || u.colorOf(other) != entryColor(1) {
		t.Error("the colors aren't those of the list")
	}
}

func TestGoTo(t *testing.T) {
	u := newTestUI(t, map[string]int{"a/b/x": 8 * kb})
	a := child(t, u.current, "a")
	u.navigate(child(t, a, "b"))
	u.goTo(a.Path())
	if u.current != a || u.path != a.Path() || u.scanning {
		t.Errorf("at %s, path %s", u.current.Path(), u.path)
	}
}

func TestThemeColors(t *testing.T) {
	for name, c := range themeColors {
		if c[0].A == 0 || c[1].A == 0 {
			t.Errorf("%s has no color in one of the variants", name)
		}
	}
}
