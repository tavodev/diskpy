package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

// newTestPicker opens a picker on dev, a folder with some others in it.
func newTestPicker(t *testing.T) (p *picker, dev string, picked *string) {
	t.Helper()
	useTempCache(t)
	test.NewTempApp(t)
	dev = filepath.Join(tempRoot(t), "dev")
	for _, dir := range []string{"blender/escenas", "Diseño", "apuntes", ".oculta", "blender/texturas"} {
		if err := os.MkdirAll(filepath.Join(dev, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dev, "archivo.txt"), 10)
	if err := os.Symlink(filepath.Join(dev, "blender"), filepath.Join(dev, "enlace")); err != nil {
		t.Fatal(err)
	}
	win := test.NewTempWindow(t, widget.NewLabel(""))
	win.Resize(fyne.NewSize(900, 650))
	picked = new(string)
	p = showPicker(win, dev, func(f func()) { f() }, func(string) map[string]int64 { return nil }, func(dir string) { *picked = dir })
	return p, dev, picked
}

func (p *picker) press(keys ...fyne.KeyName) {
	for _, k := range keys {
		p.win.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: k})
	}
}

func checkPicker(t *testing.T, p *picker, when, dir, selected string, rows ...string) {
	t.Helper()
	if p.dir != dir || p.selected != selected || !slices.Equal(p.rows, rows) {
		t.Errorf("%s: %q selected of %q in %s, want %q of %q in %s", when, p.selected, p.rows, p.dir, selected, rows, dir)
	}
	if p.hint.Visible() != (len(rows) == 0) {
		t.Errorf("%s: hint %v", when, p.hint.Visible())
	}
}

func TestPickerKeyboard(t *testing.T) {
	p, dev, picked := newTestPicker(t)
	all := []string{"apuntes", "blender", "Diseño"}
	checkPicker(t, p, "open", dev, "", all...)
	p.press(fyne.KeyDown, fyne.KeyDown)
	checkPicker(t, p, "down", dev, "blender", all...)
	p.press(fyne.KeyRight, fyne.KeyDown)
	blender := filepath.Join(dev, "blender")
	checkPicker(t, p, "right", blender, "escenas", "escenas", "texturas")
	p.press(fyne.KeyReturn)
	checkPicker(t, p, "without folders", filepath.Join(blender, "escenas"), "")
	p.press(fyne.KeyLeft, fyne.KeyLeft)
	checkPicker(t, p, "left", dev, "blender", all...)

	// Typing filters, without regard to case or accents.
	for _, r := range "DISEN" {
		p.win.Canvas().Focused().TypedRune(r)
	}
	checkPicker(t, p, "filter", dev, "", "Diseño")
	p.press(fyne.KeyDown)
	if want := filepath.Join(dev, "Diseño"); p.chosen() != want || p.target.Text != shortenPath(want, 80) {
		t.Errorf("would scan %s, says %s, want %s", p.chosen(), p.target.Text, want)
	}
	p.win.Canvas().Focus(p.filter)
	p.filter.SetText("nada")
	checkPicker(t, p, "no matches", dev, "")
	p.press(fyne.KeyEscape)
	checkPicker(t, p, "filter cleared", dev, "", all...)

	p.filter.TypedShortcut(scanShortcut)
	if *picked != dev || p.win.Canvas().Overlays().Top() != nil {
		t.Errorf("picked %q, want %q and the picker closed", *picked, dev)
	}
}

func TestPickerMouse(t *testing.T) {
	p, dev, picked := newTestPicker(t)
	blender := filepath.Join(dev, "blender")
	p.tapFolder("blender")
	checkPicker(t, p, "click", dev, "blender", "apuntes", "blender", "Diseño")
	p.tapFolder("blender")
	checkPicker(t, p, "double click", blender, "", "escenas", "texturas")
	if p.fwdBtn.Disabled() == false || p.backBtn.Disabled() {
		t.Error("only going back should be possible")
	}
	test.Tap(p.backBtn)
	checkPicker(t, p, "back", dev, "", "apuntes", "blender", "Diseño")
	test.Tap(p.fwdBtn)
	checkPicker(t, p, "forward", blender, "", "escenas", "texturas")
	test.Tap(p.up)
	checkPicker(t, p, "up", dev, "blender", "apuntes", "blender", "Diseño")

	p.tapFolder("apuntes")
	p.lastTap = p.lastTap.Add(-time.Minute)
	p.tapFolder("apuntes")
	checkPicker(t, p, "two slow clicks", dev, "apuntes", "apuntes", "blender", "Diseño")

	p.hidden.SetChecked(true)
	checkPicker(t, p, "hidden shown", dev, "apuntes", ".oculta", "apuntes", "blender", "Diseño")
	test.Tap(p.scan)
	if want := filepath.Join(dev, "apuntes"); *picked != want {
		t.Errorf("picked %q, want %q", *picked, want)
	}
}

func TestPickerPath(t *testing.T) {
	p, dev, picked := newTestPicker(t)
	test.Tap(p.editPath)
	if p.path.Text != dev || !p.path.Visible() || p.win.Canvas().Focused() != p.path {
		t.Fatalf("editing %q, visible %v", p.path.Text, p.path.Visible())
	}
	p.path.SetText(dev + "/nada")
	p.press(fyne.KeyReturn)
	if p.dir != dev || !strings.Contains(p.count.Text, "No existe") {
		t.Errorf("in %s after a wrong path, says %q", p.dir, p.count.Text)
	}
	p.path.SetText(dev + "/blender/")
	p.press(fyne.KeyReturn)
	checkPicker(t, p, "path typed", filepath.Join(dev, "blender"), "", "escenas", "texturas")
	if p.path.Visible() || !p.crumbs.Visible() {
		t.Error("still editing the path")
	}

	lock(t, filepath.Join(dev, "apuntes"))
	p.open(filepath.Join(dev, "apuntes"), "")
	if !strings.Contains(p.hint.Text, "permiso") || !p.scan.Disabled() {
		t.Errorf("unreadable folder: says %q, can be scanned: %v", p.hint.Text, !p.scan.Disabled())
	}
	p.accept()
	if *picked != "" {
		t.Errorf("picked %q", *picked)
	}
	p.goUp()
	if p.scan.Disabled() {
		t.Error("a readable folder can't be scanned")
	}

	home, _ := os.UserHomeDir()
	for text, want := range map[string]string{" ~ ": home, "~/x/": home + "/x", "~x": "~x", "/a/../b": "/b"} {
		if got := expandPath(text); got != want {
			t.Errorf("%q expands to %q, want %q", text, got, want)
		}
	}
}

// TestPickerStale checks that a folder read late doesn't replace a newer one.
func TestPickerStale(t *testing.T) {
	p, dev, _ := newTestPicker(t)
	var pending []func()
	p.async = func(f func()) { pending = append(pending, f) }
	p.enter("apuntes")
	p.open(filepath.Join(dev, "blender"), "")
	slices.Reverse(pending)
	for _, f := range pending {
		f()
	}
	checkPicker(t, p, "late", filepath.Join(dev, "blender"), "", "escenas", "texturas")
}

func TestPickerSizesAndPlaces(t *testing.T) {
	p, dev, _ := newTestPicker(t)
	write(t, filepath.Join(dev, "blender/escenas/x"), 3<<20)
	tree := mustScan(t, dev)
	now := time.Now()
	saveCache(tree, 1)
	recordPast(tree, now)
	p.close()

	p = showPicker(p.win, filepath.Join(dev, "blender"), p.async, p.current, p.onPick)
	if got := p.sizes["escenas"]; got != 3<<20 || !p.sizesTitle.Visible() {
		t.Errorf("escenas has %d from the last scan, column shown: %v", got, p.sizesTitle.Visible())
	}
	i := slices.IndexFunc(p.places, func(pl place) bool { return pl.path == dev })
	if i < 0 || p.places[i].note != "hoy" || p.place != -1 {
		t.Fatalf("places %v, at %d", p.places, p.place)
	}
	p.sidebar.Select(i)
	checkPicker(t, p, "recent folder", dev, "", "apuntes", "blender", "Diseño")
	p.sidebar.Select(0) // a heading
	if p.dir != dev || p.place != i {
		t.Errorf("in %s at place %d after a heading, want %d", p.dir, p.place, i)
	}
	p.enter("blender")
	if p.place != -1 {
		t.Errorf("at place %d, want none", p.place)
	}

	// The result on screen is newer.
	p.current = func(dir string) map[string]int64 { return map[string]int64{"escenas": 5} }
	p.load(p.dir, "")
	if got := p.sizes["escenas"]; got != 5 {
		t.Errorf("escenas has %d, want the one on screen", got)
	}
}

func TestCrumbLayout(t *testing.T) {
	test.NewTempApp(t)
	objs := make([]fyne.CanvasObject, 6)
	for i := range objs {
		objs[i] = container.NewGridWrap(fyne.NewSize(100, 20))
	}
	l := &crumbLayout{}
	for _, tc := range []struct {
		width  float32
		hidden int
	}{{500, 0}, {499, 2}, {500, 0}, {400, 2}, {300, 3}, {50, 3}} {
		l.Layout(objs, fyne.NewSize(tc.width, 20))
		if l.hidden != tc.hidden || objs[1].Visible() != (tc.hidden > 0) || !objs[5].Visible() {
			t.Errorf("in %v: %d hidden, want %d", tc.width, l.hidden, tc.hidden)
		}
	}
}

func TestDaysAgo(t *testing.T) {
	now := day(t, "2026-12-25").Add(time.Hour)
	for _, tc := range []struct {
		ago  time.Duration
		want string
	}{{0, "hoy"}, {2 * time.Hour, "ayer"}, {26 * time.Hour, "hace 2 días"}, {-time.Hour, "hoy"}} {
		if got := daysAgo(now.Add(-tc.ago), now); got != tc.want {
			t.Errorf("%v: %s, want %s", tc.ago, got, tc.want)
		}
	}
}
