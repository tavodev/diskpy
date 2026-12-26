package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"golang.org/x/text/unicode/norm"

	"github.com/tavodev/diskpy/internal/scan"
)

const (
	maxRecent    = 4
	sidebarWidth = 220
	innerPadding = 6 // of the picker's widgets, less than usual to fit more rows
)

// scanShortcut accepts the picker from anywhere in it.
var scanShortcut = &desktop.CustomShortcut{KeyName: fyne.KeyReturn, Modifier: fyne.KeyModifierSuper}

// picker is the dialog to choose the folder to scan: either one selected in the
// list, or else the one it is showing.
type picker struct {
	win     fyne.Window
	async   func(func())                      // runs a function off the UI thread
	current func(dir string) map[string]int64 // sizes in the result on screen, or nil
	onPick  func(dir string)
	past    pastSizes

	dir       string
	all       []string // folders in dir
	sizes     map[string]int64
	rows      []string // the ones of all that match the filter
	selected  string   // one of rows, or empty
	back, fwd []string
	cancel    context.CancelFunc // stops reading dir
	lastTap   time.Time          // on selected
	diskName  string
	places    []place
	place     int // the one selected in the sidebar, or -1

	popup               *widget.PopUp
	backBtn, fwdBtn, up *widget.Button
	pathBar             *fyne.Container // holds the next three
	crumbs              *fyne.Container
	path                *keyEntry // in place of crumbs
	editPath            *widget.Button
	sidebar             *keyList
	filter              *keyEntry
	hidden              *widget.Check
	count               *widget.Label
	sizesTitle          *widget.Label
	list                *keyList
	hint                *widget.Label // over an empty list
	hintBox             *fyne.Container
	target              *widget.Label
	scan                *widget.Button
}

// place is a shortcut in the sidebar, or a heading if it has no path.
type place struct {
	name, note, path string
	icon             fyne.Resource
}

// showPicker opens the picker over win, showing dir.
func showPicker(win fyne.Window, dir string, async func(func()), current func(string) map[string]int64, onPick func(string)) *picker {
	p := &picker{win: win, async: async, current: current, onPick: onPick, place: -1}
	var volumes []place
	p.diskName, volumes = findVolumes()
	content := p.build()
	p.popup = widget.NewModalPopUp(container.NewThemeOverride(content, compactTheme{theme.Current()}), win.Canvas())
	size := win.Canvas().Size()
	p.popup.Resize(fyne.NewSize(min(size.Width-40, 960), min(size.Height-40, 760)))
	p.popup.Show()
	win.Canvas().AddShortcut(scanShortcut, func(fyne.Shortcut) { p.accept() })
	win.Canvas().SetOnTypedKey(p.list.TypedKey) // when a click left nothing focused

	p.async(func() {
		places := findPlaces(p.past.recent(), volumes, time.Now())
		fyne.Do(func() {
			p.places = places
			p.sidebar.Refresh()
			p.markPlace()
		})
	})
	p.load(dir, "")
	return p
}

func (p *picker) build() fyne.CanvasObject {
	p.backBtn = widget.NewButtonWithIcon("", theme.NavigateBackIcon(), func() { p.step(&p.back, &p.fwd) })
	p.fwdBtn = widget.NewButtonWithIcon("", theme.NavigateNextIcon(), func() { p.step(&p.fwd, &p.back) })
	p.up = widget.NewButtonWithIcon("", theme.MoveUpIcon(), p.goUp)

	p.crumbs = container.NewStack()
	p.path = newKeyEntry(p.accept, func(key fyne.KeyName) bool {
		if key != fyne.KeyEscape {
			return false
		}
		p.setEditing(false)
		p.focusList()
		return true
	})
	p.path.OnSubmitted = p.openPath
	p.path.Hide()
	p.editPath = widget.NewButton("", func() { p.setEditing(!p.path.Visible()) })
	p.editPath.Importance = widget.LowImportance
	bar := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	bar.CornerRadius = theme.InputRadiusSize()
	p.pathBar = container.NewBorder(nil, nil, nil, p.editPath, container.NewStack(p.crumbs, p.path))
	toolbar := container.NewBorder(nil, nil, container.NewHBox(p.backBtn, p.fwdBtn, p.up), nil, container.NewStack(bar, p.pathBar))

	p.sidebar = newKeyList(func() int { return len(p.places) }, newPlaceRow, p.updatePlaceRow, func(key fyne.KeyName) bool {
		switch key {
		case fyne.KeyEscape:
			p.close()
		case fyne.KeyReturn, fyne.KeyEnter:
			p.sidebar.List.TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace}) // selects
		default:
			return false
		}
		return true
	})
	p.sidebar.OnSelected = p.openPlace
	side := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	side.SetMinSize(fyne.NewSize(sidebarWidth, 0))

	p.filter = newKeyEntry(p.accept, p.filterKey)
	p.filter.SetIcon(theme.SearchIcon())
	p.filter.OnChanged = func(string) { p.applyFilter() }
	p.hidden = widget.NewCheck("Mostrar ocultas", func(bool) {
		p.applyFilter()
		p.focusList()
	})
	p.count = widget.NewLabel("")
	p.sizesTitle = widget.NewLabel("Tamaño al escanear")
	for _, l := range []*widget.Label{p.count, p.sizesTitle} {
		l.SizeName = theme.SizeNameCaptionText
	}
	p.list = newKeyList(func() int { return len(p.rows) }, p.newFolderRow, p.updateFolderRow, p.listKey)
	p.list.OnSelected = func(id widget.ListItemID) {
		p.selected = p.rows[id]
		p.showTarget()
	}
	p.list.onRune = func(r rune) { // typing in the list filters it
		if unicode.IsGraphic(r) && r != ' ' {
			p.focus(p.filter)
			p.filter.TypedRune(r)
		}
	}
	p.hint = widget.NewLabel("")
	p.hint.Alignment = fyne.TextAlignCenter
	p.hint.Wrapping = fyne.TextWrapWord
	p.hint.Hide()
	p.hintBox = container.NewVBox(p.hint)
	above := container.NewVBox(
		container.NewBorder(nil, nil, nil, p.hidden, p.filter),
		container.NewBorder(nil, nil, p.count, p.sizesTitle))
	folders := container.NewBorder(above, nil, nil, nil, container.NewStack(p.list, p.hintBox))

	caption := widget.NewLabel("Se escaneará")
	caption.SizeName = theme.SizeNameCaptionText
	p.target = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	p.target.Truncation = fyne.TextTruncateEllipsis
	p.scan = widget.NewButton("Escanear", p.accept)
	p.scan.Importance = widget.HighImportance
	sized := func(b *widget.Button) fyne.CanvasObject { return container.NewGridWrap(fyne.NewSize(104, 32), b) }
	buttons := container.NewCenter(container.NewHBox(sized(widget.NewButton("Cancelar", p.close)), sized(p.scan)))
	footer := container.NewBorder(nil, nil, nil, buttons,
		container.New(layout.NewCustomPaddedVBoxLayout(-2*innerPadding), caption, p.target))

	title := widget.NewLabelWithStyle("Elegir carpeta para escanear", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	pad := func(o fyne.CanvasObject) fyne.CanvasObject {
		return container.New(layout.NewCustomPaddedLayout(4, 8, 12, 12), o)
	}
	return container.NewBorder(pad(container.NewVBox(title, toolbar)), pad(footer), nil, nil,
		container.NewBorder(nil, nil, container.NewStack(side, container.NewPadded(p.sidebar)), nil, pad(folders)))
}

func (p *picker) close() {
	if p.cancel != nil {
		p.cancel()
	}
	p.win.Canvas().RemoveShortcut(scanShortcut)
	p.win.Canvas().SetOnTypedKey(nil)
	p.popup.Hide()
}

// accept scans the chosen folder.
func (p *picker) accept() {
	if p.scan.Disabled() {
		return
	}
	p.close()
	p.onPick(p.chosen())
}

func (p *picker) chosen() string {
	if p.selected != "" {
		return filepath.Join(p.dir, p.selected)
	}
	return p.dir
}

func (p *picker) focus(o fyne.Focusable) { p.win.Canvas().Focus(o) }

func (p *picker) focusList() { p.focus(p.list) }

// open goes to dir and selects a folder in it, unless selected is empty.
func (p *picker) open(dir, selected string) {
	if dir != p.dir {
		p.back, p.fwd = append(p.back, p.dir), nil
	}
	p.load(dir, selected)
}

// goUp selects the folder it leaves, to keep one's bearings.
func (p *picker) goUp() {
	if p.dir != "/" {
		p.open(filepath.Dir(p.dir), filepath.Base(p.dir))
	}
}

// step goes to the last folder in from, and adds the one it leaves to to.
func (p *picker) step(from, to *[]string) {
	last := len(*from) - 1
	if last < 0 {
		return
	}
	dir := (*from)[last]
	*from, *to = (*from)[:last], append(*to, p.dir)
	p.load(dir, "")
}

// load shows the folders in dir. Reading it can take long, as with a network
// volume or while macOS asks for permission, so it doesn't block.
func (p *picker) load(dir, selected string) {
	if p.cancel != nil {
		p.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel

	p.dir, p.all, p.selected = dir, nil, ""
	p.sizes = p.current(dir)
	known := p.sizes != nil
	p.filter.Text = "" // without calling OnChanged
	p.filter.SetPlaceHolder("Filtrar en " + p.name(dir))
	p.setEditing(false)
	p.showCrumbs()
	setEnabled(p.backBtn, len(p.back) > 0)
	setEnabled(p.fwdBtn, len(p.fwd) > 0)
	setEnabled(p.up, dir != "/")
	p.scan.Enable()
	p.markPlace()
	p.showRows("")
	p.showHint("")
	p.count.SetText("Leyendo…")
	p.focusList()

	p.async(func() {
		folders, err := listFolders(dir)
		fyne.Do(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				p.scan.Disable()
				p.count.SetText("")
				p.showHint(readError(err))
				return
			}
			p.all = folders
			if strings.HasPrefix(selected, ".") {
				p.hidden.Checked = true
				p.hidden.Refresh()
			}
			p.showRows(selected)
		})
		if known || ctx.Err() != nil {
			return
		}
		sizes := p.past.in(dir)
		fyne.Do(func() {
			if ctx.Err() == nil && sizes != nil {
				p.sizes = sizes
				p.showSizes()
			}
		})
	})
}

func readError(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "diskpy no tiene permiso para leer esta carpeta."
	case errors.Is(err, fs.ErrNotExist):
		return "Esta carpeta ya no existe."
	default:
		return "No se pudo leer esta carpeta."
	}
}

// applyFilter shows the folders that match, keeping the selection if possible.
func (p *picker) applyFilter() { p.showRows(p.selected) }

// showRows lists the folders that match the filter, with one of them selected
// unless selected is empty or doesn't match.
func (p *picker) showRows(selected string) {
	text := foldText(strings.TrimSpace(p.filter.Text))
	hidden := p.hidden.Checked || strings.HasPrefix(text, ".")
	p.rows = nil
	for _, name := range p.all {
		if (hidden || name[0] != '.') && strings.Contains(foldText(name), text) {
			p.rows = append(p.rows, name)
		}
	}
	p.selected = ""
	p.list.UnselectAll()
	if i := slices.Index(p.rows, selected); i >= 0 {
		p.list.Select(i)
		p.list.Highlight(i)
	} else {
		p.list.Highlight(0)
		p.list.ScrollToTop()
	}
	p.showTarget()
	p.showSizes()

	p.count.Importance = widget.MediumImportance
	p.count.SetText(plural(len(p.rows), "carpeta", "carpetas"))
	switch {
	case len(p.rows) > 0:
		p.showHint("")
	case text != "":
		p.showHint(fmt.Sprintf("Ninguna carpeta de «%s» contiene «%s».", p.name(p.dir), strings.TrimSpace(p.filter.Text)))
	case len(p.all) > 0:
		p.showHint("Esta carpeta solo tiene carpetas ocultas. Puedes escanearla tal como está.")
	default:
		p.showHint("Esta carpeta no tiene subcarpetas. Puedes escanearla tal como está.")
	}
}

// showHint shows a text over the list, which has no rows then. The list stays
// visible, as it couldn't have the focus otherwise.
func (p *picker) showHint(text string) {
	p.hint.SetText(text)
	setVisible(p.hint, text != "")
	p.hintBox.Refresh() // what is shown changes the layout
}

func (p *picker) showSizes() {
	setVisible(p.sizesTitle, slices.ContainsFunc(p.rows, func(name string) bool { return p.sizes[name] > 0 }))
	p.list.Refresh()
}

func (p *picker) showTarget() { p.target.SetText(shortenPath(p.chosen(), 80)) }

func setEnabled(b *widget.Button, enabled bool) {
	if enabled {
		b.Enable()
	} else {
		b.Disable()
	}
}

// name is what a folder is called: the start-up disk has no name in its path.
func (p *picker) name(dir string) string { return diskOrBase(p.diskName, dir) }

func diskOrBase(diskName, dir string) string {
	if dir == "/" {
		return diskName
	}
	return filepath.Base(dir)
}

// showCrumbs offers every folder on the way to the current one.
func (p *picker) showCrumbs() {
	// Objects added later don't get the theme of the rest of the picker.
	p.crumbs.Objects = []fyne.CanvasObject{container.NewThemeOverride(newCrumbs(p.diskName, p.dir, p.open), compactTheme{theme.Current()})}
	p.crumbs.Refresh()
}

// newCrumbs returns buttons for every folder on the way to dir. For any but the
// last, open is called with the folder and the name of the next one.
func newCrumbs(diskName, dir string, open func(dir, next string)) fyne.CanvasObject {
	var dirs []string
	for d := dir; d != "/"; d = filepath.Dir(d) {
		dirs = append(dirs, d)
	}
	slices.Reverse(dirs)
	crumb := func(text, to string) *widget.Button {
		b := widget.NewButton(text, func() {
			if to != dir {
				rest := strings.TrimPrefix(strings.TrimPrefix(dir, to), "/")
				next, _, _ := strings.Cut(rest, "/")
				open(to, next)
			}
		})
		b.Importance = widget.LowImportance
		return b
	}
	arrow := func(o fyne.CanvasObject) fyne.CanvasObject {
		return container.New(layout.NewCustomPaddedHBoxLayout(0), widget.NewIcon(theme.MenuExpandIcon()), o)
	}
	l := &crumbLayout{}
	more := crumb("…", "/")
	more.OnTapped = func() {
		if l.hidden > 0 {
			open(dirs[l.hidden-1], filepath.Base(dirs[l.hidden]))
		}
	}
	objs := []fyne.CanvasObject{crumb(diskName, "/"), arrow(more)}
	for _, d := range dirs {
		objs = append(objs, arrow(crumb(shorten(filepath.Base(d), 32), d)))
	}
	return container.New(l, objs...)
}

// setEditing switches between the folders on the path and typing it.
func (p *picker) setEditing(on bool) {
	setVisible(p.path, on)
	setVisible(p.crumbs, !on)
	p.editPath.SetText("Escribir ruta")
	if on {
		p.editPath.SetText("Cerrar")
	}
	p.pathBar.Refresh() // make room for the text
	if !on {
		return
	}
	p.path.SetText(p.chosen())
	p.focus(p.path)
	p.path.TypedShortcut(&fyne.ShortcutSelectAll{})
}

// openPath goes to a path that was typed.
func (p *picker) openPath(text string) {
	dir := expandPath(text)
	from := p.dir
	p.async(func() {
		ok := filepath.IsAbs(dir) && isDir(dir)
		fyne.Do(func() {
			switch {
			case p.dir != from || !p.path.Visible(): // went somewhere else meanwhile
			case ok:
				p.open(dir, "")
			default:
				p.count.Importance = widget.DangerImportance
				p.count.SetText("No existe ninguna carpeta en esa ruta.")
			}
		})
	})
}

func expandPath(text string) string {
	text = strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(text, "~"); ok && (rest == "" || rest[0] == '/') {
		if home, err := os.UserHomeDir(); err == nil {
			text = home + rest
		}
	}
	return filepath.Clean(text)
}

func (p *picker) filterKey(key fyne.KeyName) bool {
	switch key {
	case fyne.KeyEscape:
		if p.filter.Text == "" {
			p.close()
		} else {
			p.filter.SetText("")
		}
	case fyne.KeyDown:
		if len(p.rows) > 0 {
			p.focusList()
			if p.selected == "" {
				p.list.Select(0)
			}
		}
	case fyne.KeyReturn, fyne.KeyEnter:
		if p.filter.Text != "" && len(p.rows) > 0 {
			p.enter(cmp.Or(p.selected, p.rows[0]))
		}
	default:
		return false
	}
	return true
}

func (p *picker) listKey(key fyne.KeyName) bool {
	i := slices.Index(p.rows, p.selected) // -1 if none is
	switch key {
	case fyne.KeyDown:
		p.choose(min(i+1, len(p.rows)-1))
	case fyne.KeyUp:
		if i <= 0 {
			p.focus(p.filter)
		} else {
			p.choose(i - 1)
		}
	case fyne.KeyRight, fyne.KeyReturn, fyne.KeyEnter:
		if i >= 0 {
			p.enter(p.selected)
		}
	case fyne.KeyLeft, fyne.KeyBackspace:
		p.goUp()
	case fyne.KeyEscape:
		p.close()
	default:
		return false
	}
	return true
}

// choose selects a row, if there is such one.
func (p *picker) choose(i int) {
	if i >= 0 && i < len(p.rows) {
		p.list.Select(i)
		p.list.Highlight(i)
	}
}

func (p *picker) enter(name string) { p.open(filepath.Join(p.dir, name), "") }

// tapFolder selects a folder, and goes into it on the second click. A widget
// that is told about double clicks gets the single ones late, so this doesn't
// rely on that.
func (p *picker) tapFolder(name string) {
	now := time.Now()
	if name == p.selected && now.Sub(p.lastTap) < fyne.CurrentApp().Driver().DoubleTapDelay() {
		p.enter(name)
		return
	}
	p.lastTap = now
	p.focusList()
	p.choose(slices.Index(p.rows, name))
}

// folderRow is a folder in the list, with a button to go into it.
type folderRow struct {
	widget.BaseWidget
	content    *fyne.Container
	name, size *widget.Label
	folder     string
	onTap      func(string)
}

func (p *picker) newFolderRow() fyne.CanvasObject {
	r := &folderRow{name: widget.NewLabel(""), size: widget.NewLabel(""), onTap: p.tapFolder}
	r.name.Truncation = fyne.TextTruncateEllipsis
	enter := widget.NewButtonWithIcon("", theme.MenuExpandIcon(), func() { p.enter(r.folder) })
	enter.Importance = widget.LowImportance
	r.content = container.NewBorder(nil, nil, widget.NewIcon(theme.FolderIcon()), container.NewHBox(r.size, enter), r.name)
	r.ExtendBaseWidget(r)
	return r
}

func (r *folderRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.New(layout.NewCustomPaddedLayout(0, 0, 8, 0), r.content))
}

func (r *folderRow) Tapped(*fyne.PointEvent) { r.onTap(r.folder) }

func (p *picker) updateFolderRow(id widget.ListItemID, o fyne.CanvasObject) {
	r := o.(*folderRow)
	r.folder = p.rows[id]
	r.name.SetText(r.folder)
	size := ""
	if n := p.sizes[r.folder]; n > 0 {
		size = humanSize(n)
	}
	r.size.SetText(size)
	r.content.Refresh() // the width of the size changes its layout
}

// openPlace goes to a place that was selected, either by the user or to show
// where the picker is.
func (p *picker) openPlace(id widget.ListItemID) {
	if dir := p.places[id].path; dir == "" {
		p.markPlace()
	} else {
		p.place = id
		if dir != p.dir {
			p.open(dir, "")
		}
	}
}

// markPlace selects the current folder in the sidebar, if it is there.
func (p *picker) markPlace() {
	here := func(pl place) bool { return pl.path == p.dir }
	if p.place < 0 || p.place >= len(p.places) || !here(p.places[p.place]) {
		p.place = slices.IndexFunc(p.places, here)
	}
	if p.place < 0 {
		p.sidebar.UnselectAll()
	} else {
		p.sidebar.Select(p.place)
	}
}

func newPlaceRow() fyne.CanvasObject {
	name, note := widget.NewLabel(""), widget.NewLabel("")
	name.Truncation = fyne.TextTruncateEllipsis
	note.SizeName = theme.SizeNameCaptionText
	icon := container.New(layout.NewCustomPaddedLayout(0, 0, 4, 0), widget.NewIcon(nil))
	return container.NewBorder(nil, nil, icon, note, name)
}

func (p *picker) updatePlaceRow(id widget.ListItemID, o fyne.CanvasObject) {
	pl, row := p.places[id], o.(*fyne.Container)
	name, icon, note := row.Objects[0].(*widget.Label), row.Objects[1].(*fyne.Container), row.Objects[2].(*widget.Label)
	heading := pl.path == ""
	setVisible(icon, !heading)
	icon.Objects[0].(*widget.Icon).SetResource(pl.icon)
	name.SizeName = theme.SizeNameText
	if heading {
		name.SizeName = theme.SizeNameCaptionText
	}
	name.TextStyle.Bold = heading
	name.SetText(pl.name)
	note.SetText(pl.note)
	row.Refresh() // the texts and icons shown change its layout
}

// findPlaces lists the shortcuts of the sidebar.
func findPlaces(recent []scanned, volumes []place, now time.Time) []place {
	var places []place
	if len(recent) > 0 {
		places = append(places, place{name: "Escaneadas hace poco"})
	}
	for _, s := range recent[:min(len(recent), maxRecent)] {
		i := slices.IndexFunc(volumes, func(v place) bool { return v.path == s.root })
		name := filepath.Base(s.root)
		if i >= 0 {
			name = volumes[i].name
		}
		places = append(places, place{name: name, note: daysAgo(s.at, now), path: s.root, icon: theme.HistoryIcon()})
	}
	if home, err := os.UserHomeDir(); err == nil {
		places = append(places, place{name: "Ubicaciones"}, place{name: "Inicio", path: home, icon: theme.HomeIcon()})
		for _, pl := range []place{
			{name: "Escritorio", path: "Desktop", icon: theme.DesktopIcon()},
			{name: "Documentos", path: "Documents", icon: theme.DocumentIcon()},
			{name: "Descargas", path: "Downloads", icon: theme.DownloadIcon()},
		} {
			if pl.path = filepath.Join(home, pl.path); isDir(pl.path) {
				places = append(places, pl)
			}
		}
	}
	return append(append(places, place{name: "Discos"}), volumes...)
}

// findVolumes returns the name of the start-up disk, and all the mounted ones.
func findVolumes() (diskName string, volumes []place) {
	const dir = "/Volumes"
	diskName = "Disco"
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case strings.HasPrefix(e.Name(), "."):
		case e.IsDir():
			volumes = append(volumes, place{name: e.Name(), path: path, icon: theme.StorageIcon()})
		case e.Type()&fs.ModeSymlink != 0: // macOS links the start-up disk here
			if to, err := os.Readlink(path); err == nil && to == "/" {
				diskName = e.Name()
			}
		}
	}
	return diskName, append([]place{{name: diskName, path: "/", icon: theme.StorageIcon()}}, volumes...)
}

func daysAgo(t, now time.Time) string {
	// Days with a clock change don't have 24 hours.
	date := func(t time.Time) time.Time {
		y, m, d := t.Local().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	switch days := int(date(now).Sub(date(t)).Hours() / 24); {
	case days <= 0:
		return "hoy"
	case days == 1:
		return "ayer"
	default:
		return fmt.Sprintf("hace %d días", days)
	}
}

// listFolders returns the names of the folders in dir. Symlinks are left out,
// as scans don't follow them.
func listFolders(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { return strings.Compare(foldText(a), foldText(b)) })
	return names, nil
}

// foldText makes texts comparable without regard to case or accents.
func foldText(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}

// shorten cuts the middle of long names, as both ends can tell them apart.
func shorten(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit/2]) + "…" + string(r[len(r)-(limit-limit/2-1):])
}

// shortenPath cuts the start of long paths, as the end is what matters.
func shortenPath(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return "…" + string(r[len(r)-limit+1:])
}

// pastSizes looks up sizes in the summaries of earlier scans, which are loaded
// once. It can be used from several goroutines.
type pastSizes struct {
	mu     sync.Mutex
	listed bool
	scans  []scanned
	loaded map[string]*scan.Past // by root, nil if it has none
}

// recent returns the folders scanned, the last one first.
func (s *pastSizes) recent() []scanned {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list()
}

func (s *pastSizes) list() []scanned {
	if !s.listed {
		s.scans, s.listed, s.loaded = recentScans(), true, map[string]*scan.Past{}
	}
	return s.scans
}

// in returns the sizes of the folders in dir as of the last scan that covers
// it, or nil if none does.
func (s *pastSizes) in(dir string) map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range s.list() {
		if rel, err := filepath.Rel(sc.root, dir); err != nil || !filepath.IsLocal(rel) {
			continue
		}
		past, ok := s.loaded[sc.root]
		if !ok {
			if days := pastDays(sc.root); len(days) > 0 {
				past, _ = loadPast(sc.root, days[0])
			}
			s.loaded[sc.root] = past
		}
		if past == nil {
			continue
		}
		if sizes := past.FolderSizes(dir); sizes != nil {
			return sizes
		}
	}
	return nil
}

// crumbLayout puts folders in a row. Its objects are the first folder, what to
// show in place of the ones that don't fit, and the rest.
type crumbLayout struct {
	hidden int // how many of the rest don't fit
}

func (l *crumbLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(0, objs[0].MinSize().Height)
}

func (l *crumbLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	first, more, rest := objs[0], objs[1], objs[2:]
	width := first.MinSize().Width
	for _, o := range rest {
		width += o.MinSize().Width
	}
	l.hidden = 0
	if width > size.Width {
		width += more.MinSize().Width
		for ; l.hidden < len(rest)-1 && width > size.Width; l.hidden++ {
			width -= rest[l.hidden].MinSize().Width
		}
	}
	setVisible(more, l.hidden > 0)
	x := float32(0)
	for i, o := range objs {
		if i >= 2 {
			setVisible(o, i-2 >= l.hidden)
		}
		if o.Visible() {
			o.Move(fyne.NewPos(x, 0))
			o.Resize(fyne.NewSize(o.MinSize().Width, size.Height))
			x += o.MinSize().Width
		}
	}
}

// compactTheme is a theme with innerPadding.
type compactTheme struct{ fyne.Theme }

func (t compactTheme) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameInnerPadding {
		return innerPadding
	}
	return t.Theme.Size(name)
}

// keyList is a list without lines between its rows that offers its keys to
// onKey first, and what is typed to onRune.
type keyList struct {
	widget.List
	onKey  func(fyne.KeyName) bool
	onRune func(rune)
}

func newKeyList(length func() int, create func() fyne.CanvasObject, update func(widget.ListItemID, fyne.CanvasObject), onKey func(fyne.KeyName) bool) *keyList {
	l := &keyList{onKey: onKey}
	l.Length, l.HideSeparators = length, true
	// The rows of a list that is part of another widget don't get its theme.
	l.CreateItem = func() fyne.CanvasObject {
		return container.NewThemeOverride(create(), compactTheme{theme.Current()})
	}
	l.UpdateItem = func(id widget.ListItemID, o fyne.CanvasObject) { update(id, o.(*container.ThemeOverride).Content) }
	l.ExtendBaseWidget(l)
	return l
}

func (l *keyList) TypedKey(e *fyne.KeyEvent) {
	if !l.onKey(e.Name) {
		l.List.TypedKey(e)
	}
}

func (l *keyList) TypedRune(r rune) {
	if l.onRune != nil {
		l.onRune(r)
	}
}

// keyEntry is an entry that offers its keys to onKey first. Entries keep
// shortcuts from the window, so it also has to handle scanShortcut.
type keyEntry struct {
	widget.Entry
	onKey  func(fyne.KeyName) bool
	onScan func()
}

func newKeyEntry(onScan func(), onKey func(fyne.KeyName) bool) *keyEntry {
	e := &keyEntry{onKey: onKey, onScan: onScan}
	e.ExtendBaseWidget(e)
	return e
}

func (e *keyEntry) TypedKey(key *fyne.KeyEvent) {
	if !e.onKey(key.Name) {
		e.Entry.TypedKey(key)
	}
}

func (e *keyEntry) TypedShortcut(s fyne.Shortcut) {
	if s.ShortcutName() == scanShortcut.ShortcutName() {
		e.onScan()
		return
	}
	e.Entry.TypedShortcut(s)
}
