package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/tavodev/diskpy/internal/regen"
	"github.com/tavodev/diskpy/internal/scan"
)

// What the list can show about the current folder, besides search results.
const (
	viewContents = "Contenido"
	viewLargest  = "Grandes"
	viewRegen    = "Regenerables"
	viewChanges  = "Cambios"
)

// What sizes stand for.
const (
	measureSize = "Ocupa"
	measureFree = "Libera"
)

const (
	maxLargest = 200
	maxMatches = 500
)

// result is a row of a view other than the folder's contents.
type result struct {
	node   *scan.Node // nil for a heading, or for something that is gone
	name   string
	detail string // second line
	value  string // size or change
	isDir  bool
	tone   widget.Importance // of value
	group  []*scan.Node      // what a heading stands for, in viewRegen
}

// request is what a view needs to compute its results, off the UI thread.
type request struct {
	view   string
	search string // takes precedence over view
	tree   *scan.Tree
	dir    *scan.Node // in tree
	day    time.Time  // to compare with, in viewChanges
	past   *scan.Past
}

// views is the list side of the window, and the search.
type views struct {
	search  *widget.Entry // at the top of the window
	view    *segmented
	day     *widget.Select // only in viewChanges
	measure *segmented
	days    []time.Time     // options of day
	side    *fyne.Container // holds all but search
	list    *widget.List
	hint    *widget.Label  // in place of an empty list
	trash   *widget.Button // only in viewRegen
	results []result
	marked  map[*scan.Node]bool
	past    *scan.Past // last one compared with
	pastDay time.Time
	cancel  context.CancelFunc
}

// buildViews returns the list side of the window.
func (u *ui) buildViews() fyne.CanvasObject {
	v := &u.views
	v.marked = map[*scan.Node]bool{}
	v.search = widget.NewEntry()
	v.search.SetPlaceHolder("Buscar por nombre")
	v.search.SetIcon(theme.SearchIcon())
	v.search.OnChanged = func(string) { u.showResults() }
	v.view = newSegmented([]string{viewContents, viewLargest, viewRegen, viewChanges}, func(string) { u.showResults() })
	v.day = widget.NewSelect(nil, nil)
	v.day.OnChanged = func(string) { u.showResults() }
	v.day.Hide()
	v.measure = newSegmented([]string{measureSize, measureFree}, func(string) {
		if u.current != nil {
			u.refreshView()
			u.views.list.Refresh() // colors follow the order
		}
	})
	u.title = widget.NewLabel("")
	u.title.Importance = widget.LowImportance
	u.title.Truncation = fyne.TextTruncateEllipsis
	u.figure = widget.NewLabel("")
	u.figure.SizeName = theme.SizeNameHeadingText
	u.figure.TextStyle.Bold = true
	u.shares = newShareBar()

	v.list = widget.NewList(func() int { return len(v.results) }, u.newResultRow, u.updateResultRow)
	v.list.HideSeparators = true
	v.list.Hide()
	v.hint = widget.NewLabel("")
	v.hint.Alignment = fyne.TextAlignCenter
	v.hint.Wrapping = fyne.TextWrapWord
	v.hint.Hide()
	v.trash = widget.NewButtonWithIcon("", theme.DeleteIcon(), func() { u.confirmTrash(u.markedNodes()...) })
	v.trash.Importance = widget.HighImportance
	v.trash.Hide()

	total := container.NewBorder(nil, nil, nil, centered(v.measure),
		container.New(layout.NewCustomPaddedVBoxLayout(-2*theme.InnerPadding()+2), u.title, u.figure))
	inset := func(o fyne.CanvasObject) fyne.CanvasObject {
		return container.New(layout.NewCustomPaddedLayout(0, 0, 8, 8), o)
	}
	top := container.New(layout.NewCustomPaddedVBoxLayout(8), container.New(layout.NewCustomPaddedLayout(0, 0, 0, 8), total), inset(u.shares), inset(v.view), v.day)
	v.side = container.NewBorder(top, v.trash, nil, nil, container.NewStack(u.list, v.list, container.NewVBox(v.hint)))
	return v.side
}

// showResults brings the list side up to date with the view, the search and the
// current folder. Whatever it was computing before is dropped.
func (u *ui) showResults() {
	v := &u.views
	if v.cancel != nil {
		v.cancel()
		v.cancel = nil
	}
	search := strings.TrimSpace(v.search.Text)
	view := v.view.Selected
	setVisible(v.day, view == viewChanges && search == "")
	if view == viewContents && search == "" {
		v.results = nil
		clear(v.marked)
		v.list.Hide()
		v.hint.Hide()
		v.trash.Hide()
		u.list.Show()
		v.side.Refresh() // what is shown changes the layout
		return
	}
	u.list.Hide()

	if u.scanning || u.rootNode == nil || u.current == nil {
		hint := "Escanea una carpeta para ver esto."
		if u.scanning {
			hint = "Disponible cuando termine el escaneo."
		}
		u.setResults(nil, hint)
		return
	}
	req := request{view: view, search: search, tree: u.rootNode, dir: u.current}
	if v.day.Visible() {
		if !u.updateDays() {
			u.setResults(nil, "Todavía no hay un escaneo anterior con el que comparar.")
			return
		}
		req.day = v.days[v.day.SelectedIndex()]
		if v.past != nil && v.past.Root == req.tree.Root.Name && v.pastDay.Equal(req.day) {
			req.past = v.past
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	u.async(func() {
		results, past, hint := req.run(ctx)
		fyne.Do(func() {
			if ctx.Err() != nil {
				return
			}
			if past != nil {
				v.past, v.pastDay = past, req.day
			}
			u.setResults(results, hint)
		})
	})
}

// setResults shows results, or hint if there are none.
func (u *ui) setResults(results []result, hint string) {
	v := &u.views
	v.results = results
	left := map[*scan.Node]bool{}
	for _, r := range results {
		if v.marked[r.node] {
			left[r.node] = true
		}
	}
	v.marked = left
	v.hint.SetText(hint)
	setVisible(v.hint, len(results) == 0)
	setVisible(v.list, len(results) > 0)
	u.updateMarked()
	v.side.Refresh() // what is shown changes the layout
}

func setVisible(o fyne.CanvasObject, visible bool) {
	if visible {
		o.Show()
	} else {
		o.Hide()
	}
}

// updateDays offers the days there is a summary for, keeping the chosen one,
// and reports whether there is any.
func (u *ui) updateDays() bool {
	v := &u.views
	v.days = pastDays(u.rootNode.Root.Name)
	if len(v.days) == 0 {
		return false
	}
	chosen := v.day.Selected
	options := make([]string, len(v.days))
	known := false
	for i, d := range v.days {
		options[i] = "Desde el " + formatDay(d)
		known = known || options[i] == chosen
	}
	if !known {
		chosen = "Desde el " + formatDay(defaultDay(v.days, time.Now()))
	}
	v.day.Options, v.day.Selected = options, chosen // without calling OnChanged
	v.day.Refresh()
	return true
}

// run computes the results, or a hint if there are none. The summary it
// compared with is returned to be used again.
func (r request) run(ctx context.Context) (results []result, past *scan.Past, hint string) {
	switch {
	case r.search != "":
		for _, e := range scan.Search(ctx, r.dir, r.search, maxMatches) {
			results = append(results, r.entry(e))
		}
		return results, nil, "Nada en esta carpeta tiene ese nombre."
	case r.view == viewLargest:
		for _, e := range scan.Largest(ctx, r.dir, maxLargest) {
			results = append(results, r.entry(e))
		}
		return results, nil, "No hay archivos en esta carpeta."
	case r.view == viewRegen:
		for _, g := range regen.Find(ctx, r.dir) {
			heading := result{name: g.Kind, detail: plural(len(g.Folders), "carpeta", "carpetas"), value: humanSize(g.Size)}
			var folders []result
			for _, e := range g.Folders {
				heading.group = append(heading.group, e.Node)
				folders = append(folders, r.entry(e))
			}
			if free := r.tree.FreeTogether(heading.group...); worthTelling(g.Size, free) {
				heading.detail = "Libera " + humanSize(free) + " · " + heading.detail
			}
			results = append(append(results, heading), folders...)
		}
		return results, nil, "No hay carpetas regenerables aquí."
	default:
		past = r.past
		if past == nil {
			var err error
			if past, err = loadPast(r.tree.Root.Name, r.day); err != nil {
				return nil, nil, "No se pudo leer el escaneo de ese día."
			}
		}
		return r.changes(past), past, "Nada cambió 1 MB o más en esta carpeta."
	}
}

func (r request) entry(e scan.SizedNode) result {
	where := strings.TrimPrefix(strings.TrimPrefix(e.Node.Parent.Path(), r.dir.Path()), "/")
	if where == "" {
		where = "En esta carpeta"
	}
	if free, differs := freedFrom(r.tree, e.Node); differs {
		where = "Libera " + humanSize(free) + " · " + where
	}
	return result{node: e.Node, name: e.Node.Name, detail: where, value: humanSize(e.Size), isDir: e.Node.IsDir}
}

func (r request) changes(past *scan.Past) []result {
	diffs := past.Compare(r.dir)
	if len(diffs) == 0 {
		return nil
	}
	results := []result{{
		name:   "Total de la carpeta",
		detail: "Desde el " + formatDay(past.Taken) + past.Taken.Format(" a las 15:04"),
		value:  signedSize(r.dir.Size() - past.Then(r.dir)),
		tone:   changeTone(r.dir.Size() - past.Then(r.dir)),
	}}
	for _, d := range diffs {
		detail := "Antes " + humanSize(d.Then)
		switch {
		case d.Node == nil:
			detail += ", ya no está"
		case d.Then == 0:
			detail = "Antes no estaba o era menor de 1 MB"
		}
		results = append(results, result{node: d.Node, name: d.Name, detail: detail, value: signedSize(d.Delta()), isDir: d.IsDir, tone: changeTone(d.Delta())})
	}
	return results
}

func changeTone(delta int64) widget.Importance {
	switch {
	case delta > 0:
		return widget.WarningImportance
	case delta < 0:
		return widget.SuccessImportance
	default:
		return widget.MediumImportance
	}
}

func signedSize(b int64) string {
	if b < 0 {
		return "−" + humanSize(-b)
	}
	return "+" + humanSize(b)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// openResult is a click on a result: in viewRegen it marks the folder, and
// otherwise it goes to where the entry is.
func (u *ui) openResult(r result) {
	v := &u.views
	switch {
	case v.trash.Visible():
		u.mark(r, !u.isMarked(r))
	case r.node == nil:
	case v.search.Text == "" && v.view.Selected == viewChanges && r.node.IsDir:
		u.navigate(r.node) // to see what changed inside
	default:
		u.showInFolder(r.node)
	}
}

// showInFolder goes to the folder that contains n.
func (u *ui) showInFolder(n *scan.Node) {
	u.views.search.Text = ""
	u.views.search.Refresh()
	u.views.view.Selected = viewContents
	u.views.view.Refresh()
	u.navigate(n.Parent)
}

func (r result) nodes() []*scan.Node {
	if r.node != nil {
		return []*scan.Node{r.node}
	}
	return r.group
}

func (u *ui) isMarked(r result) bool {
	for _, n := range r.nodes() {
		if !u.views.marked[n] {
			return false
		}
	}
	return len(r.nodes()) > 0
}

func (u *ui) mark(r result, on bool) {
	for _, n := range r.nodes() {
		if on {
			u.views.marked[n] = true
		} else {
			delete(u.views.marked, n)
		}
	}
	u.updateMarked()
	u.views.list.Refresh()
}

// markedNodes returns what is marked, in the order shown.
func (u *ui) markedNodes() []*scan.Node {
	var nodes []*scan.Node
	for _, r := range u.views.results {
		if r.node != nil && u.views.marked[r.node] {
			nodes = append(nodes, r.node)
		}
	}
	return nodes
}

func (u *ui) updateMarked() {
	v := &u.views
	setVisible(v.trash, v.view.Selected == viewRegen && strings.TrimSpace(v.search.Text) == "" && len(v.results) > 0)
	nodes := u.markedNodes()
	if len(nodes) == 0 {
		v.trash.SetText("Marca las carpetas que quieras mover")
		v.trash.Disable()
		return
	}
	var size int64
	for _, n := range nodes {
		size += n.Size()
	}
	figure := humanSize(size)
	if free := u.rootNode.FreeTogether(nodes...); worthTelling(size, free) {
		figure = "libera " + humanSize(free)
	}
	v.trash.SetText(fmt.Sprintf("Mover %s a la Papelera… (%s)", plural(len(nodes), "carpeta", "carpetas"), figure))
	v.trash.Enable()
}

// resultRow is a row of the other views, with a checkbox in viewRegen.
type resultRow struct {
	row
	check  *widget.Check
	result result
}

func (u *ui) newResultRow() fyne.CanvasObject {
	r := &resultRow{check: widget.NewCheck("", nil)}
	r.build(r.check)
	r.onOpen = func() { u.openResult(r.result) }
	r.onMenu, r.onHover = u.showMenu, u.hover
	r.ExtendBaseWidget(r)
	return r
}

func (u *ui) updateResultRow(id widget.ListItemID, o fyne.CanvasObject) {
	res := u.views.results[id]
	r := o.(*resultRow)
	r.result, r.node = res, res.node

	heading := res.node == nil && (res.group != nil || id == 0)
	r.check.OnChanged = nil // recycled from another row
	r.check.SetChecked(u.isMarked(res))
	r.check.OnChanged = func(on bool) { u.mark(res, on) }
	setVisible(r.check, u.views.trash.Visible())
	setVisible(r.tileBox, !heading)
	r.setIcon(res.isDir, u.colorOf(res.node))
	r.value.TextStyle.Bold = heading
	r.value.Importance = res.tone
	r.name.SetText(res.name)
	r.detail.SetText(res.detail)
	r.value.SetText(res.value)
	r.showHover()       // it may be another one now
	r.content.Refresh() // the texts and icons shown change its layout
}

// moveToTrash moves nodes to the Trash, off the UI thread, and takes the ones
// that got there out of the tree. Meanwhile a dialog keeps the tree from being
// used for anything else.
func (u *ui) moveToTrash(nodes []*scan.Node) {
	tree := u.rootNode
	paths := make([]string, len(nodes))
	for i, n := range nodes {
		paths[i] = n.Path()
	}
	busy := dialog.NewCustomWithoutButtons("Moviendo a la Papelera…", widget.NewLabel(plural(len(nodes), "elemento", "elementos")), u.win)
	busy.Show()
	u.async(func() {
		errs := make([]error, len(paths))
		for i, p := range paths {
			errs[i] = u.trashPath(p)
		}
		var size int64
		var moved []*scan.Node
		for i, n := range nodes {
			if errs[i] == nil {
				size += n.Size()
				moved = append(moved, n)
			}
		}
		tree.Remove(moved...)
		fyne.Do(func() {
			busy.Hide()
			if len(moved) > 0 {
				what := fmt.Sprintf("«%s» movido", moved[0].Name)
				if len(moved) > 1 {
					what = fmt.Sprintf("%d elementos movidos", len(moved))
				}
				u.summary = fmt.Sprintf("%s a la Papelera (%s) · total %s", what, humanSize(size), humanSize(tree.Root.Size()))
				u.status.SetText(u.summary)
				u.refreshView()
				u.offerRetry()
				u.showResults()
			}
			if err := trashError(nodes, errs); err != nil {
				dialog.ShowError(err, u.win)
			}
		})
	})
}

// trashError describes what could not be moved, or returns nil if all was.
func trashError(nodes []*scan.Node, errs []error) error {
	if len(nodes) == 1 {
		return errs[0]
	}
	const maxShown = 5
	var lines []string
	failed := 0
	for i, err := range errs {
		if err == nil {
			continue
		}
		if failed++; failed <= maxShown {
			lines = append(lines, fmt.Sprintf("«%s»: %v", nodes[i].Path(), err))
		}
	}
	if failed == 0 {
		return nil
	}
	if failed > maxShown {
		lines = append(lines, fmt.Sprintf("y %d más", failed-maxShown))
	}
	return errors.New(fmt.Sprintf("No se pudieron mover %d de %d:\n", failed, len(nodes)) + strings.Join(lines, "\n"))
}
