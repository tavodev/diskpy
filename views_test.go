package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/tavodev/diskpy/internal/scan"
)

// newTestUI shows a scan of files, given as paths and sizes. Everything runs on
// the test's goroutine, and nothing touches the real Trash or cache.
func newTestUI(t *testing.T, files map[string]int) *ui {
	t.Helper()
	useTempCache(t)
	test.NewTempApp(t).Settings().SetTheme(appTheme{})
	root := filepath.Join(tempRoot(t), "root")
	for path, size := range files {
		write(t, filepath.Join(root, path), size)
	}
	u := &ui{
		root:      root,
		async:     func(f func()) { f() },
		trashPath: os.RemoveAll,
	}
	u.win = test.NewTempWindow(t, nil)
	u.win.SetContent(u.build())
	u.win.Resize(fyne.NewSize(900, 650))
	u.rootNode = mustScan(t, root)
	u.navigate(u.rootNode.Root)
	return u
}

func (u *ui) choose(view string) { u.views.view.SetSelected(view) }

// shown lists the results as "name | detail | value".
func (u *ui) shown() []string {
	out := []string{}
	for _, r := range u.views.results {
		out = append(out, r.name+" | "+r.detail+" | "+r.value)
	}
	return out
}

func checkShown(t *testing.T, u *ui, when string, want ...string) {
	t.Helper()
	if got := u.shown(); !slices.Equal(got, want) {
		t.Errorf("%s:\ngot  %q\nwant %q", when, got, want)
	}
	if len(want) == 0 != u.views.hint.Visible() || len(want) > 0 != u.views.list.Visible() || u.list.Visible() {
		t.Errorf("%s: hint %v, results %v, contents %v", when, u.views.hint.Visible(), u.views.list.Visible(), u.list.Visible())
	}
}

// checkLayout checks that the controls on the list side don't overlap.
func checkLayout(t *testing.T, u *ui, when string) {
	t.Helper()
	v := &u.views
	bottom := float32(0)
	for _, o := range []fyne.CanvasObject{v.measure, v.view, v.day, u.list, v.list, v.trash} {
		if !o.Visible() {
			continue
		}
		y := fyne.CurrentApp().Driver().AbsolutePositionForObject(o).Y
		if y < bottom || o.Size().Height < o.MinSize().Height {
			t.Errorf("%s: %T at %v, %v high, below %v", when, o, y, o.Size().Height, bottom)
		}
		bottom = y + o.Size().Height
	}
}

const kb = 1024

func TestLargestAndSearch(t *testing.T) {
	u := newTestUI(t, map[string]int{"a/deep/film.mov": 800 * kb, "a/notes.txt": 100 * kb, "film.txt": 40 * kb})
	root := u.current
	a := child(t, root, "a")

	checkLayout(t, u, "contents")
	u.choose(viewLargest)
	checkShown(t, u, "largest", "film.mov | a/deep | 800.0 KB", "notes.txt | a | 100.0 KB", "film.txt | En esta carpeta | 40.0 KB")
	u.navigate(a)
	checkShown(t, u, "largest in a", "film.mov | deep | 800.0 KB", "notes.txt | En esta carpeta | 100.0 KB")

	u.navigate(root)
	u.views.search.SetText(" FILM ")
	checkShown(t, u, "search", "film.mov | a/deep | 800.0 KB", "film.txt | En esta carpeta | 40.0 KB")
	u.views.search.SetText("nope")
	checkShown(t, u, "search without matches")
	u.views.search.SetText("film")

	// A click goes to the containing folder and its contents.
	u.openResult(u.views.results[0])
	if u.current != child(t, a, "deep") || !u.list.Visible() || u.views.list.Visible() || u.views.search.Text != "" {
		t.Errorf("after a click: in %s, contents %v, search %q", u.current.Path(), u.list.Visible(), u.views.search.Text)
	}
}

func TestResultsWhileScanning(t *testing.T) {
	u := newTestUI(t, map[string]int{"x": 10 * kb})
	var pending []func()
	u.async = func(f func()) { pending = append(pending, f) }

	u.choose(viewLargest)
	u.setScanning(true) // as startScan does
	u.rootNode = nil
	u.showResults()
	checkShown(t, u, "scanning")
	for _, f := range pending {
		f()
	}
	checkShown(t, u, "a query from before the scan finished late")
}

func TestTrashUpdatesResults(t *testing.T) {
	u := newTestUI(t, map[string]int{"a/big": 800 * kb, "b": 100 * kb})
	u.choose(viewLargest)
	u.moveToTrash([]*scan.Node{child(t, u.current, "a/big")})
	checkShown(t, u, "after moving one", "b | En esta carpeta | 100.0 KB")
	if got := u.rootNode.Root.Size(); got != 100*kb {
		t.Errorf("total = %d, want 100 KB", got)
	}
}

func TestRegenerable(t *testing.T) {
	u := newTestUI(t, map[string]int{
		"p/package.json": 0, "p/node_modules/x": 600 * kb,
		"q/package.json": 0, "q/node_modules/x": 400 * kb,
		"r/Cargo.toml": 0, "r/target/x": 200 * kb,
	})
	root := u.current
	p, q, target := child(t, root, "p/node_modules"), child(t, root, "q/node_modules"), child(t, root, "r/target")
	v := &u.views

	u.choose(viewRegen)
	checkShown(t, u, "found",
		"Dependencias de Node.js | 2 carpetas | 1000.0 KB", "node_modules | p | 600.0 KB", "node_modules | q | 400.0 KB",
		"Compilaciones de Rust | 1 carpeta | 200.0 KB", "target | r | 200.0 KB")
	if len(u.markedNodes()) != 0 || !v.trash.Visible() || !v.trash.Disabled() {
		t.Error("something is marked from the start")
	}

	checkLayout(t, u, "regenerable")
	v.search.SetText("x")
	if v.trash.Visible() {
		t.Error("search results can be marked")
	}
	v.search.SetText("")

	u.openResult(v.results[4])
	if got := u.markedNodes(); !slices.Equal(got, []*scan.Node{target}) || v.trash.Disabled() {
		t.Errorf("a click marked %d folders", len(got))
	}
	u.openResult(v.results[0]) // the heading marks its group
	if got := u.markedNodes(); !slices.Equal(got, []*scan.Node{p, q, target}) {
		t.Errorf("%d folders marked, want 3", len(got))
	}
	if !strings.Contains(v.trash.Text, "3 carpetas") || !strings.Contains(v.trash.Text, "1.2 MB") {
		t.Errorf("button says %q", v.trash.Text)
	}

	// One can't be moved: it stays, marked, and is reported.
	u.trashPath = func(path string) error {
		if path == q.Path() {
			return errors.New("busy")
		}
		return os.RemoveAll(path)
	}
	u.moveToTrash(u.markedNodes())
	checkShown(t, u, "after a partial failure", "Dependencias de Node.js | 1 carpeta | 400.0 KB", "node_modules | q | 400.0 KB")
	if got := u.markedNodes(); !slices.Equal(got, []*scan.Node{q}) {
		t.Errorf("%d folders marked, want the one that failed", len(got))
	}
	if got := u.rootNode.Root.Size(); got != 400*kb {
		t.Errorf("total = %d, want 400 KB", got)
	}
	if u.win.Canvas().Overlays().Top() == nil {
		t.Error("the failure was not reported")
	}

	u.choose(viewContents)
	if v.trash.Visible() || len(v.marked) != 0 || !u.list.Visible() {
		t.Error("the folder's contents still show the marks")
	}
}

func TestTrashError(t *testing.T) {
	root := &scan.Node{Name: "/r", IsDir: true}
	var nodes []*scan.Node
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		nodes = append(nodes, &scan.Node{Name: name, Parent: root})
	}
	busy := errors.New("busy")
	if err := trashError(nodes, make([]error, 8)); err != nil {
		t.Errorf("nothing failed: %v", err)
	}
	if err := trashError(nodes[:1], []error{busy}); err != busy {
		t.Errorf("single failure: %v", err)
	}
	got := trashError(nodes, []error{busy, busy, busy, nil, busy, busy, busy, busy}).Error()
	if !strings.HasPrefix(got, "No se pudieron mover 7 de 8:\n«/r/a»: busy\n") || !strings.HasSuffix(got, "«/r/f»: busy\ny 2 más") || strings.Contains(got, "/r/d") {
		t.Errorf("got %q", got)
	}
}

func TestChanges(t *testing.T) {
	const mb = 1 << 20
	u := newTestUI(t, map[string]int{"grows/sub/x": 2 * mb, "goes/x": 3 * mb, "same": 2 * mb})
	u.choose(viewChanges)
	checkShown(t, u, "no earlier scan")
	if !u.views.day.Visible() {
		t.Error("no way to choose the day")
	}

	now := time.Now()
	taken := time.Date(now.Year(), now.Month(), now.Day(), 9, 30, 0, 0, time.Local).AddDate(0, 0, -8)
	recordPast(u.rootNode, taken)
	recordPast(u.rootNode, taken.AddDate(0, 0, 5))
	write(t, filepath.Join(u.root, "grows/sub/x"), 7*mb)
	write(t, filepath.Join(u.root, "new"), 4*mb)
	os.RemoveAll(filepath.Join(u.root, "goes"))
	u.rootNode = mustScan(t, u.root)
	u.navigate(u.rootNode.Root)

	since := "Desde el " + formatDay(taken)
	if u.views.day.Selected != since || len(u.views.day.Options) != 2 {
		t.Errorf("comparing %q of %q", u.views.day.Selected, u.views.day.Options)
	}
	checkShown(t, u, "root", "Total de la carpeta | "+since+" a las 09:30 | +6.0 MB",
		"grows | Antes 2.0 MB | +5.0 MB", "new | Antes no estaba o era menor de 1 MB | +4.0 MB", "goes | Antes 3.0 MB, ya no está | −3.0 MB")

	checkLayout(t, u, "changes")
	u.openResult(u.views.results[3]) // gone: nowhere to go
	if u.current != u.rootNode.Root {
		t.Error("a click on something gone went somewhere")
	}
	u.openResult(u.views.results[1])
	checkShown(t, u, "in grows", "Total de la carpeta | "+since+" a las 09:30 | +5.0 MB", "sub | Antes 2.0 MB | +5.0 MB")

	u.navigate(u.rootNode.Root)
	u.views.day.SetSelectedIndex(0)
	if got := u.shown()[0]; !strings.Contains(got, formatDay(taken.AddDate(0, 0, 5))) {
		t.Errorf("after choosing another day: %q", got)
	}
}

// Copies on APFS share their data, so what a folder frees isn't its size.
func TestRealSpace(t *testing.T) {
	const mb = 1 << 20
	u := newTestUI(t, map[string]int{"copies/a": 4 * mb, "plain": 6 * mb, "p/package.json": 0, "p/node_modules/x": 3 * mb})
	for _, c := range [][2]string{{"copies/a", "copies/b"}, {"copies/a", "copies/c"}, {"p/node_modules/x", "kept"}} {
		if out, err := exec.Command("cp", "-c", filepath.Join(u.root, c[0]), filepath.Join(u.root, c[1])).CombinedOutput(); err != nil {
			t.Skipf("no clones here: %s", out)
		}
	}
	u.rootNode = mustScan(t, u.root)
	u.navigate(u.rootNode.Root)
	copies := child(t, u.current, "copies")

	rowOf := func(name string) (value, detail string) {
		t.Helper()
		for i, e := range u.items {
			if e.Node.Name == name {
				r := u.newRow().(*row)
				u.updateRow(i, r)
				return r.value.Text, r.detail.Text
			}
		}
		t.Fatalf("no row for %s", name)
		return "", ""
	}
	const size = "12.0 MB"
	if value, detail := rowOf("copies"); value != size || !strings.HasSuffix(detail, " % · libera 4.0 MB") {
		t.Errorf("copies: %q, %q", value, detail)
	}
	if value, detail := rowOf("plain"); value != "6.0 MB" || !strings.HasSuffix(detail, " %") {
		t.Errorf("plain: %q, %q", value, detail)
	}
	if u.items[0].Node != copies {
		t.Errorf("first is %s, want the largest", u.items[0].Node.Name)
	}

	u.views.measure.SetSelected(measureFree)
	if value, detail := rowOf("copies"); value != "4.0 MB" || !strings.HasSuffix(detail, " % · ocupa "+size) {
		t.Errorf("copies by what it frees: %q, %q", value, detail)
	}
	if u.items[0].Node.Name != "plain" || u.tree.children[0].Node.Name != "plain" {
		t.Errorf("first are %s and %s, want what frees the most", u.items[0].Node.Name, u.tree.children[0].Node.Name)
	}

	u.choose(viewRegen)
	checkShown(t, u, "regenerable", "Dependencias de Node.js | Libera 0 B · 1 carpeta | 3.0 MB", "node_modules | Libera 0 B · p | 3.0 MB")
	u.openResult(u.views.results[0])
	if got, want := u.views.trash.Text, "Mover 1 carpeta a la Papelera… (libera 0 B)"; got != want {
		t.Errorf("button says %q, want %q", got, want)
	}

	// Sizes come back while a scan runs, as the rest isn't known yet.
	u.choose(viewContents)
	u.rootNode = nil
	u.refreshView()
	if value, detail := rowOf("copies"); value != size || strings.Contains(detail, "libera") {
		t.Errorf("while scanning: %q, %q", value, detail)
	}
}
