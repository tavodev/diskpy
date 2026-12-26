package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/tavodev/diskpy/internal/finder"
	"github.com/tavodev/diskpy/internal/scan"
	"github.com/tavodev/diskpy/internal/titlebar"
)

//go:embed packaging/Icon.png
var icon []byte

// lastRootKey is the preference holding the last folder scanned.
const lastRootKey = "root"

type ui struct {
	win      fyne.Window
	root     string
	current  *scan.Node
	items    []scan.SizedNode // current's children, largest first, as last refreshed
	total    int64            // current's size at the last refresh
	cancel   context.CancelFunc
	scanning bool
	rootNode *scan.Tree // last complete tree for root
	stamp    uint64     // FSEvents id rootNode is current as of

	order     map[*scan.Node]int // position of every one of items
	showEmpty bool               // list the entries that take up nothing
	hovered   *scan.Node         // the one of items under the pointer, in the list or the map

	diskName string
	path     string          // folder shown
	crumbs   *fyne.Container // the way to path
	run      *widget.Button
	status   *widget.Label
	activity *widget.ProgressBarInfinite // shown while scanning
	retry    *widget.Button              // full scan, offered when some entries could not be read
	bottom   *fyne.Container             // status bar
	title    *widget.Label               // what figure is
	figure   *widget.Label
	shares   *shareBar
	list     *widget.List
	back     *widget.Button
	tree     *Treemap
	welcome  *widget.Label // in place of the map before the first scan
	views    views
	summary  string

	// Replaced in tests.
	async     func(func())       // runs a function off the UI thread
	trashPath func(string) error // moves a path to the Trash
}

func main() {
	a := app.NewWithID("dev.tavo.diskpy")
	a.SetIcon(fyne.NewStaticResource("Icon.png", icon))
	a.Settings().SetTheme(appTheme{})
	w := a.NewWindow("diskpy")
	w.Resize(fyne.NewSize(1180, 760))
	blend := func() { titlebar.Blend(w, theme.Color(theme.ColorNameBackground)) }
	a.Lifecycle().SetOnStarted(blend)
	a.Settings().AddListener(func(fyne.Settings) { blend() }) // macOS can turn dark or light

	root, _ := os.UserHomeDir()
	if last := a.Preferences().String(lastRootKey); last != "" {
		if _, err := os.Stat(last); err == nil {
			root = last
		}
	}
	u := &ui{win: w, root: root, async: func(f func()) { go f() }, trashPath: finder.Trash}
	w.SetContent(u.build())
	// Finder used to pass -psn_… to apps it launched.
	arg := len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-psn")
	if arg {
		u.root = os.Args[1]
	}
	u.showPath()
	if arg || hasCache(u.root) {
		u.startScan(u.root)
	}
	w.ShowAndRun()
}

func (u *ui) build() fyne.CanvasObject {
	u.diskName, _ = findVolumes()
	u.crumbs = container.NewStack()
	u.status = widget.NewLabel("")
	u.status.Truncation = fyne.TextTruncateEllipsis

	u.back = widget.NewButtonWithIcon("", theme.NavigateBackIcon(), u.goUp)
	u.back.Importance = widget.LowImportance
	u.back.Disable()
	copyPath := widget.NewButtonWithIcon("", theme.ContentCopyIcon(), func() { u.copyPath(u.path) })
	copyPath.Importance = widget.LowImportance
	pick := widget.NewButton("Abrir carpeta…", u.pickFolder)
	u.run = widget.NewButtonWithIcon("Escanear", theme.ViewRefreshIcon(), func() { u.startScan(u.root) })
	u.run.Importance = widget.HighImportance
	var options *widget.Button
	options = widget.NewButtonWithIcon("", theme.MenuDropDownIcon(), func() { u.showScanMenu(options) })
	options.Importance = widget.HighImportance
	u.retry = widget.NewButton("Escaneo completo", u.fullScan)
	u.retry.Hide()

	u.list = widget.NewList(u.rowCount, u.newRow, u.updateRow)
	u.list.HideSeparators = true

	u.tree = NewTreemap()
	u.tree.Entries = u.entries
	u.tree.OnOpen = u.navigate
	u.tree.OnHover = u.hover
	u.tree.OnMenu = u.showMenu
	u.welcome = widget.NewLabel("Escanea esta carpeta, o abre otra, para ver qué ocupa espacio.")
	u.welcome.Importance = widget.LowImportance

	side := u.buildViews() // which also makes the search
	search := container.NewGridWrap(fyne.NewSize(230, u.views.search.MinSize().Height), u.views.search)
	scan := container.New(layout.NewCustomPaddedHBoxLayout(2), wide(u.run, 124), options)
	top := container.NewBorder(nil, nil, u.back,
		container.New(layout.NewCustomPaddedHBoxLayout(8), copyPath, search, wide(pick, 128), scan), u.crumbs)
	u.activity = widget.NewProgressBarInfinite()
	u.activity.Stop()
	u.activity.Hide()
	// Never shown at the same time, so they share the corner.
	corner := container.NewStack(container.NewCenter(container.NewGridWrap(fyne.NewSize(120, 6), u.activity)), u.retry)
	u.bottom = container.NewBorder(nil, nil, nil, corner, u.status)
	panes := newPanes(newCard(12, side), newCard(8, container.NewStack(u.tree, container.NewCenter(u.welcome))), 380)
	return container.New(layout.NewCustomPaddedLayout(4, 6, 12, 12),
		container.NewBorder(container.New(layout.NewCustomPaddedLayout(0, 8, 0, 0), top), u.bottom, nil, nil, panes))
}

// wide gives a button a width that its text doesn't change.
func wide(b *widget.Button, width float32) fyne.CanvasObject {
	return container.NewGridWrap(fyne.NewSize(width, b.MinSize().Height), b)
}

// showScanMenu offers less common ways to scan, below the button b.
func (u *ui) showScanMenu(b fyne.CanvasObject) {
	full := fyne.NewMenuItem("Escaneo completo", u.fullScan)
	full.Icon = theme.ViewRefreshIcon()
	disk := fyne.NewMenuItem("Escanear todo el disco", func() { u.startScan("/") })
	disk.Icon = theme.StorageIcon()
	menu := widget.NewPopUpMenu(fyne.NewMenu("", full, disk), u.win.Canvas())
	menu.ShowAtRelativePosition(fyne.NewPos(b.Size().Width-menu.MinSize().Width, b.Size().Height+4), b)
}

// showPath shows the way to the current folder.
func (u *ui) showPath() {
	path := u.root
	if u.current != nil {
		path = u.current.Path()
	}
	if path == u.path {
		return
	}
	u.path = path
	u.crumbs.Objects = []fyne.CanvasObject{newCrumbs(u.diskName, path, func(dir, _ string) { u.goTo(dir) })}
	u.crumbs.Refresh()
}

// goTo shows a folder on the way to the current one. Above the scanned folder,
// it scans that.
func (u *ui) goTo(dir string) {
	for n := u.current; n != nil; n = n.Parent {
		if n.Path() == dir {
			u.navigate(n)
			return
		}
	}
	u.startScan(dir)
}

func (u *ui) pickFolder() {
	showPicker(u.win, u.root, u.async, func(dir string) map[string]int64 {
		if u.rootNode == nil {
			return nil
		}
		return u.rootNode.FolderSizes(dir)
	}, u.startScan)
}

// startScan shows the most recent tree for dir at once, from memory or the
// on-disk cache, and brings it up to date with only the directories FSEvents
// reports as changed. Without a usable tree or history it does a full scan.
func (u *ui) startScan(dir string) { u.scan(dir, false) }

// fullScan reads the current folder again from scratch, ignoring the tree in
// memory and the on-disk cache.
func (u *ui) fullScan() { u.scan(u.root, true) }

func (u *ui) scan(dir string, full bool) {
	root, err := filepath.EvalSymlinks(dir) // FSEvents reports real paths
	if err == nil {
		root, err = filepath.Abs(root)
	}
	if err != nil {
		u.status.SetText("Error: " + err.Error())
		return
	}
	if u.cancel != nil {
		u.cancel()
	}
	u.root = root
	fyne.CurrentApp().Preferences().SetString(lastRootKey, root)

	tree, stamp := u.rootNode, u.stamp
	if full || !reusable(tree, root, u.scanning) {
		tree = nil
		u.clearView()
	}
	u.rootNode = nil
	u.setScanning(true)
	u.offerRetry()
	u.showResults()
	u.summary = ""

	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	preview := make(chan struct{}, 1)
	p := scan.Progress{Preview: preview}
	var verb atomic.Pointer[string]
	setVerb := func(v string) { verb.Store(&v) }
	setVerb("Actualizando")
	start := time.Now()
	done := make(chan struct{})
	showProgressTree := func() {
		if root := p.Root.Load(); root != nil {
			if u.current == nil {
				u.navigate(root)
			} else {
				u.refreshView()
			}
		}
	}

	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		tick := 0
		earlyPreview := false
		for {
			select {
			case <-done:
				return
			case <-preview:
				earlyPreview = true
				fyne.Do(func() {
					if ctx.Err() == nil && u.scanning {
						showProgressTree()
					}
				})
			case <-t.C:
				tick++
				previewDue := tick == 1 && !earlyPreview || tick%5 == 0
				fyne.Do(func() {
					if ctx.Err() != nil || !u.scanning {
						return
					}
					u.status.SetText(fmt.Sprintf("%s… %d archivos · %s · %.1fs",
						*verb.Load(), p.Files.Load(), humanSize(p.Bytes.Load()), time.Since(start).Seconds()))
					if previewDue { // partial results right away, then every 500ms
						showProgressTree()
					}
				})
			}
		}
	}()

	go func() {
		defer close(done)
		plan := systemPlanner.fullScan()
		if !full {
			plan = systemPlanner.plan(root, tree, stamp, func(cached *scan.Tree) {
				fyne.Do(func() {
					if ctx.Err() == nil {
						u.navigate(cached.Root)
					}
				})
			})
		}
		if plan.full() {
			setVerb("Escaneando")
			fyne.Do(func() {
				if ctx.Err() == nil {
					u.clearView() // drop the stale cached view; the new tree shows up live
				}
			})
		}
		tree, err := plan.run(ctx, root, &p) // owned by this goroutine until it's done
		if ctx.Err() != nil {
			return // superseded by a newer run
		}
		elapsed := time.Since(start)
		treeChanged := plan.full() || p.Changed.Load()
		// A replay that leaves the tree intact can keep the existing snapshot.
		if err == nil && treeChanged {
			saveCache(tree, plan.stamp)
		}
		if err == nil {
			now := time.Now()
			touchCache(root, now)
			recordPast(tree, now)
			pruneCache(now)
		}
		fyne.Do(func() {
			if ctx.Err() != nil {
				return
			}
			u.setScanning(false)
			if err != nil {
				u.status.SetText("Error: " + err.Error())
				return
			}
			u.rootNode, u.stamp = tree, plan.stamp
			u.offerRetry()
			how := fmt.Sprintf("escaneo completo en %.2fs", elapsed.Seconds())
			if !plan.full() {
				how = fmt.Sprintf("actualizado en %.2fs (%d rutas cambiadas)", elapsed.Seconds(), len(plan.changes))
			}
			size := humanSize(tree.Root.Size())
			if real, differs := freedFrom(tree, tree.Root); differs {
				size += fmt.Sprintf(" (%s reales)", humanSize(real))
			}
			u.summary = fmt.Sprintf("%d archivos · %s · %s · %d sin acceso", tree.Root.Files(), size, how, tree.Errors())
			u.status.SetText(u.summary)
			if u.current == nil || !inTree(u.current, tree) {
				u.navigate(tree.Root)
			} else {
				u.refreshView() // keep wherever the user browsed to
			}
			u.showResults()
		})
	}()
}

func (u *ui) setScanning(on bool) {
	u.scanning = on
	setEnabled(u.run, !on)
	u.showRun()
	if on {
		u.activity.Show()
		u.activity.Start()
	} else {
		u.activity.Stop()
		u.activity.Hide()
	}
}

// offerRetry shows the full scan next to the count of unreadable entries, if
// the last result has any.
func (u *ui) offerRetry() {
	if u.rootNode != nil && u.rootNode.Errors() > 0 {
		u.retry.Show()
	} else {
		u.retry.Hide()
	}
	u.bottom.Refresh() // make room for it
}

func (u *ui) clearView() {
	u.current, u.items, u.total, u.order, u.hovered = nil, nil, 0, nil, nil
	u.back.Disable()
	u.list.UnselectAll()
	u.list.Refresh()
	u.tree.Highlight(nil)
	u.tree.SetNode(nil, nil, 0)
	u.showPath()
	u.showTotal()
}

func (u *ui) open(n *scan.Node) {
	if !n.IsDir || (!u.scanning && len(n.Children()) == 0) {
		return
	}
	u.navigate(n)
}

// goUp shows the parent folder. Above the scanned folder, it scans the parent.
func (u *ui) goUp() {
	switch {
	case u.current == nil:
	case u.current.Parent != nil:
		u.navigate(u.current.Parent)
	case u.current.Name != "/":
		u.startScan(filepath.Dir(u.current.Name))
	}
}

func (u *ui) navigate(n *scan.Node) {
	if n != u.current {
		u.showEmpty = false
	}
	u.current = n
	u.highlight(nil)
	if n.Parent != nil || n.Name != "/" {
		u.back.Enable()
	} else {
		u.back.Disable()
	}
	u.showPath()
	u.refreshView()
	u.list.ScrollToTop()
	u.showResults()
}

// refreshView re-reads the current node, which grows while a scan runs.
func (u *ui) refreshView() {
	u.items, u.total = u.entries(u.current)
	u.order = make(map[*scan.Node]int, len(u.items))
	for i, e := range u.items {
		u.order[e.Node] = i
	}
	u.showTotal()
	u.list.Refresh()
	u.tree.SetNode(u.current, u.items, u.total)
}

// showTotal puts what the folder takes up at the top of the list side.
func (u *ui) showTotal() {
	u.showRun()
	if u.current == nil {
		u.title.SetText("Ocupado")
		u.figure.SetText("—")
		u.shares.parts = nil
		u.shares.Refresh()
		return
	}
	name := u.current.Name
	if u.current.Parent == nil {
		name = diskOrBase(u.diskName, name)
	}
	title := "Ocupado en " + name
	if u.byFree() {
		title = "Se liberaría de " + name
	}
	u.title.SetText(title)
	u.figure.SetText(humanSize(u.total))
	u.shares.parts = u.shares.parts[:0]
	for i, e := range u.items {
		if e.Size <= 0 || u.total <= 0 || i >= 100 { // too thin to be drawn anyway
			break
		}
		u.shares.parts = append(u.shares.parts, share{float64(e.Size) / float64(u.total), entryColor(i)})
	}
	u.shares.Refresh()
}

// showRun says what the main button does, and what to do if there is nothing yet.
func (u *ui) showRun() {
	setVisible(u.welcome, u.current == nil && !u.scanning)
	text := "Actualizar"
	switch {
	case u.scanning:
		text = "Escaneando"
	case u.current == nil:
		text = "Escanear"
	}
	u.run.SetText(text)
}

// highlight makes an entry of the folder stand out in the list and in the map.
func (u *ui) highlight(n *scan.Node) {
	if n == u.hovered {
		return
	}
	u.hovered = n
	u.tree.Highlight(n)
	u.list.Refresh()
}

// hover tells about what is under the pointer, or nil if nothing is.
func (u *ui) hover(n *scan.Node) {
	u.highlight(u.topLevel(n))
	if n == nil {
		u.status.SetText(u.summary)
		return
	}
	size := humanSize(n.Size())
	if free, differs := u.freed(n); differs {
		size += ", libera " + humanSize(free)
	}
	u.status.SetText(fmt.Sprintf("%s · %s · %d archivos", n.Path(), size, n.Files()))
}

// showMenu offers what can be done with n, at pos on the window's canvas.
func (u *ui) showMenu(n *scan.Node, pos fyne.Position) {
	path := n.Path()
	report := func(err error) {
		if err != nil {
			dialog.ShowError(err, u.win)
		}
	}
	reveal := fyne.NewMenuItem("Mostrar en Finder", func() { report(finder.Reveal(path)) })
	reveal.Icon = theme.SearchIcon()
	open := fyne.NewMenuItem("Abrir", func() { report(finder.Open(path)) })
	open.Icon = theme.FileApplicationIcon()
	copyPath := fyne.NewMenuItem("Copiar ruta", func() { u.copyPath(path) })
	copyPath.Icon = theme.ContentCopyIcon()
	space := fyne.NewMenuItem("Calcular espacio real", func() { u.showSpace(n) })
	space.Icon = theme.StorageIcon()
	trash := fyne.NewMenuItem("Mover a la Papelera…", func() { u.confirmTrash(n) })
	trash.Icon = theme.DeleteIcon()
	// While a scan runs the tree belongs to it; and the root has no parent to
	// be removed from.
	trash.Disabled = u.scanning || u.rootNode == nil || n.Parent == nil
	menu := fyne.NewMenu("", reveal, open, copyPath, space, fyne.NewMenuItemSeparator(), trash)
	if u.views.list.Visible() && n.Parent != nil {
		goTo := fyne.NewMenuItem("Ir a su carpeta", func() { u.showInFolder(n) })
		goTo.Icon = theme.FolderOpenIcon()
		menu.Items = append([]*fyne.MenuItem{goTo}, menu.Items...)
	}
	widget.ShowPopUpMenuAtPosition(menu, u.win.Canvas(), pos)
}

func (u *ui) copyPath(path string) {
	fyne.CurrentApp().Clipboard().SetContent(path)
	u.status.SetText("Ruta copiada: " + path)
}

// confirmTrash asks before moving nodes, none inside another, to the Trash.
func (u *ui) confirmTrash(nodes ...*scan.Node) {
	var size int64
	paths := make([]string, len(nodes))
	for i, n := range nodes {
		size += n.Size()
		paths[i] = n.Path()
	}
	what := fmt.Sprintf("Se moverán %d carpetas a la Papelera.\nOcupan", len(nodes))
	if len(nodes) == 1 {
		kind := "el archivo"
		if nodes[0].IsDir {
			kind = fmt.Sprintf("la carpeta (%d archivos)", nodes[0].Files())
		}
		what = fmt.Sprintf("Se moverá %s «%s» a la Papelera.\nOcupa", kind, nodes[0].Name)
	}
	msg := widget.NewLabel(fmt.Sprintf("%s %s.", what, humanSize(size)))
	msg.Alignment = fyne.TextAlignCenter
	msg.Wrapping = fyne.TextWrapWord // names can be long
	freed := widget.NewLabel("Calculando cuánto espacio se liberará…\n")
	freed.Alignment = fyne.TextAlignCenter
	ctx, cancel := context.WithCancel(context.Background())
	confirm := dialog.NewCustomConfirm("¿Mover a la Papelera?", "Mover", "Cancelar", container.NewVBox(msg, freed), func(ok bool) {
		cancel()
		if !ok {
			return
		}
		tree := u.rootNode
		if u.scanning || tree == nil || slices.ContainsFunc(nodes, func(n *scan.Node) bool { return !inTree(n, tree) }) {
			dialog.ShowInformation("No se movió nada", "El escaneo cambió mientras confirmabas. Inténtalo de nuevo cuando termine.", u.win)
			return
		}
		u.moveToTrash(nodes)
	}, u.win)
	confirm.Resize(fyne.NewSize(480, 0)) // as tall as it needs
	confirm.Show()
	u.measure(ctx, freed, whenTrashed, size, paths...)
}

// showSpace tells how much space deleting n would really free, as the size in
// the list counts every APFS clone in full.
func (u *ui) showSpace(n *scan.Node) {
	size := n.Size()
	msg := widget.NewLabel(fmt.Sprintf("«%s»\nLa lista muestra %s.", n.Name, humanSize(size)))
	msg.Alignment = fyne.TextAlignCenter
	msg.Wrapping = fyne.TextWrapWord
	freed := widget.NewLabel("Calculando el espacio real…\n")
	freed.Alignment = fyne.TextAlignCenter
	ctx, cancel := context.WithCancel(context.Background())
	d := dialog.NewCustom("Espacio real", "Cerrar", container.NewVBox(msg, freed), u.win)
	d.SetOnClosed(cancel)
	d.Resize(fyne.NewSize(480, 0)) // as tall as it needs
	d.Show()
	u.measure(ctx, freed, ifDeleted, size, n.Path())
}

// measure works out what deleting paths frees, off the UI thread, and puts it in
// label unless ctx is cancelled first. shown is their size in the list.
func (u *ui) measure(ctx context.Context, label *widget.Label, w wording, shown int64, paths ...string) {
	u.async(func() {
		space, err := scan.Measure(ctx, paths...)
		fyne.Do(func() {
			if ctx.Err() == nil {
				label.SetText(freedText(w, shown, space, err))
			}
		})
	})
}

// wording is how freedText refers to deleting something.
type wording struct{ frees, freesNothing string }

var (
	whenTrashed = wording{"Al vaciar la Papelera se liberarán hasta %s.", "Vaciar la Papelera no liberará espacio"}
	ifDeleted   = wording{"Borrarlo liberaría hasta %s.", "Borrarlo no liberaría espacio"}
)

// freedText tells how much space deleting something frees, and why that isn't
// the size shown. It always has two lines, so the dialog keeps its size.
func freedText(w wording, shown int64, space scan.Space, err error) string {
	frees := fmt.Sprintf(w.frees, humanSize(space.Free))
	// Hard links can make the size in the list smaller, but never larger.
	outdated := shown-space.Size > max(1<<20, shown/100)
	switch {
	case err != nil:
		return "No se pudo calcular cuánto espacio se liberaría.\n"
	case outdated:
		return fmt.Sprintf("Cambió desde el escaneo: ahora ocupa %s.\n%s", humanSize(space.Size), frees)
	case space.Free >= space.Size:
		return frees + "\n"
	case space.Free == 0:
		return w.freesNothing + ":\notras copias comparten los mismos datos."
	default:
		return frees + "\nEl resto son datos compartidos entre copias."
	}
}

// inTree reports whether n is still part of t.
func inTree(n *scan.Node, t *scan.Tree) bool {
	for n.Parent != nil {
		if !slices.Contains(n.Parent.Children(), n) {
			return false
		}
		n = n.Parent
	}
	return n == t.Root
}

// freed returns what deleting n would free, and whether that is worth telling
// apart from its size. It isn't known while a scan runs.
func (u *ui) freed(n *scan.Node) (free int64, differs bool) {
	if u.rootNode == nil {
		return 0, false
	}
	return freedFrom(u.rootNode, n)
}

func freedFrom(t *scan.Tree, n *scan.Node) (free int64, differs bool) {
	free = t.Free(n)
	return free, worthTelling(n.Size(), free)
}

// worthTelling reports whether what something frees is different enough from
// its size to show both.
func worthTelling(size, free int64) bool { return size-free >= max(1<<20, size/100) }

// byFree reports whether entries are measured by what they free.
func (u *ui) byFree() bool { return u.views.measure.Selected == measureFree && u.rootNode != nil }

// entries returns what is in n, largest first, measured as chosen.
func (u *ui) entries(n *scan.Node) ([]scan.SizedNode, int64) {
	if u.byFree() {
		return u.rootNode.FreeEntries(n)
	}
	return n.SortedEntries()
}

func humanSize(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
