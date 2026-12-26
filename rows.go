package main

import (
	"fmt"
	"image/color"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/tavodev/diskpy/internal/scan"
)

const (
	tileSize  = 32
	moreWidth = 28 // room for the button with the menu, at the right end
)

// row is a list entry that opens its node on click, and offers a menu on right
// click or with the button at its end. Being tappable itself, it receives both
// kinds of click, so the list's own selection never sees them.
type row struct {
	widget.BaseWidget
	content *fyne.Container
	node    *scan.Node
	onOpen  func()
	onMenu  func(*scan.Node, fyne.Position)
	onHover func(*scan.Node) // nil when the pointer leaves

	under        *themedRect // while the pointer is on it, or on its place in the map
	hovered, lit bool
	tile         *canvas.Rectangle
	icon         *widget.Icon
	tileBox      *fyne.Container
	name, detail *widget.Label // detail is a second, smaller line
	value        *widget.Label
	more         *widget.Icon
}

func (r *row) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(r.content)
}

func (r *row) Tapped(ev *fyne.PointEvent) {
	if r.node != nil && ev.Position.X > r.Size().Width-moreWidth {
		r.onMenu(r.node, ev.AbsolutePosition)
		return
	}
	r.onOpen()
}

func (r *row) TappedSecondary(ev *fyne.PointEvent) {
	if r.node != nil {
		r.onMenu(r.node, ev.AbsolutePosition)
	}
}

func (r *row) MouseIn(*desktop.MouseEvent) {
	r.hovered = true
	r.showHover()
	r.onHover(r.node)
}

func (r *row) MouseMoved(*desktop.MouseEvent) {}

func (r *row) MouseOut() {
	r.hovered = false
	r.showHover()
	r.onHover(nil)
}

func (r *row) showHover() {
	setVisible(r.under, r.hovered || r.lit)
	setVisible(r.more, r.node != nil)
	if r.hovered {
		r.more.SetResource(theme.MoreHorizontalIcon())
	} else {
		r.more.SetResource(theme.NewColoredResource(theme.MoreHorizontalIcon(), theme.ColorNamePlaceHolder))
	}
}

// build lays the row out after another object, which may be nil.
func (r *row) build(left fyne.CanvasObject) {
	r.under = newThemedRect(theme.ColorNameHover, 10)
	r.under.Hide()
	r.tile = canvas.NewRectangle(otherColor)
	r.tile.CornerRadius = 9
	r.icon = widget.NewIcon(nil)
	r.tileBox = container.NewCenter(container.NewGridWrap(fyne.NewSquareSize(tileSize),
		container.NewStack(r.tile, container.New(layout.NewCustomPaddedLayout(7, 7, 7, 7), r.icon))))
	r.name = widget.NewLabel("")
	r.name.TextStyle.Bold = true
	r.name.Truncation = fyne.TextTruncateEllipsis
	r.detail = widget.NewLabel("")
	r.detail.Truncation = fyne.TextTruncateEllipsis
	r.detail.SizeName = theme.SizeNameCaptionText
	r.detail.Importance = widget.LowImportance
	r.value = widget.NewLabel("")
	r.value.Alignment = fyne.TextAlignTrailing
	r.more = widget.NewIcon(theme.MoreHorizontalIcon())
	more := container.NewCenter(container.NewGridWrap(fyne.NewSize(moreWidth, 18), r.more))

	text := container.New(layout.NewCustomPaddedVBoxLayout(-2*theme.InnerPadding()), layout.NewSpacer(), r.name, r.detail, layout.NewSpacer())
	start := container.NewHBox(r.tileBox)
	if left != nil {
		start.Objects = []fyne.CanvasObject{left, r.tileBox}
	}
	inside := container.NewBorder(nil, nil, start, container.New(layout.NewCustomPaddedHBoxLayout(0), centered(r.value), more), text)
	r.content = container.NewStack(r.under, container.New(layout.NewCustomPaddedLayout(1, 1, 8, 0), inside))
}

// centered keeps o in the middle of the height it gets.
func centered(o fyne.CanvasObject) fyne.CanvasObject {
	return container.NewVBox(layout.NewSpacer(), o, layout.NewSpacer())
}

func (r *row) setIcon(isDir bool, fill color.Color) {
	icon := theme.FileIcon()
	if isDir {
		icon = theme.FolderIcon()
	}
	r.icon.SetResource(theme.NewColoredResource(icon, theme.ColorNameForegroundOnError)) // white
	r.tile.FillColor = fill
	r.tile.Refresh()
}

func (u *ui) newRow() fyne.CanvasObject {
	r := &row{onMenu: u.showMenu, onHover: u.hover}
	r.build(nil)
	r.ExtendBaseWidget(r)
	return r
}

// listed returns how many of the folder's entries are listed. The ones that
// take up nothing come last, and are left out if there are several until the
// user asks for them.
func (u *ui) listed() (count, empty int) {
	first := slices.IndexFunc(u.items, func(e scan.SizedNode) bool { return e.Size == 0 })
	if first <= 0 || len(u.items)-first < 2 {
		return len(u.items), 0
	}
	empty = len(u.items) - first
	if u.showEmpty {
		return len(u.items), empty
	}
	return first, empty
}

func (u *ui) rowCount() int {
	count, empty := u.listed()
	if empty > 0 {
		count++ // to show or hide them
	}
	return count
}

func (u *ui) updateRow(id widget.ListItemID, o fyne.CanvasObject) {
	r := o.(*row)
	count, empty := u.listed()
	entry := id < count
	setVisible(r.tileBox, entry)
	r.name.TextStyle.Bold = entry
	if entry {
		e := u.items[id]
		n := e.Node
		r.node, r.onOpen = n, func() { u.open(n) }
		r.setIcon(n.IsDir, entryColor(id))
		r.name.Importance = widget.MediumImportance
		r.name.SetText(n.Name)
		r.value.SetText(humanSize(e.Size))
		r.detail.SetText(u.describe(e))
	} else {
		r.node, r.onOpen = nil, u.toggleEmpty
		r.name.Importance = widget.LowImportance
		r.name.SetText(emptyText(empty, u.showEmpty, u.byFree()))
		r.value.SetText("")
		r.detail.SetText("")
	}
	setVisible(r.detail, r.detail.Text != "")
	r.lit = r.node != nil && r.node == u.hovered
	r.showHover()
	r.content.Refresh() // what is shown changes its layout
}

func emptyText(n int, shown, byFree bool) string {
	what := "vacíos"
	if byFree {
		what = "que no liberan nada"
	}
	if shown {
		return "Ocultar los elementos " + what
	}
	return fmt.Sprintf("Mostrar %d elementos %s", n, what)
}

func (u *ui) toggleEmpty() {
	u.showEmpty = !u.showEmpty
	u.list.Refresh()
}

// describe tells the share of the folder that an entry is, and its other figure
// if it makes a difference.
func (u *ui) describe(e scan.SizedNode) string {
	if u.total <= 0 || e.Size <= 0 {
		return ""
	}
	text := "menos de 0.1 %"
	if share := 100 * float64(e.Size) / float64(u.total); share >= 0.1 {
		text = fmt.Sprintf("%.1f %%", min(100, share))
	}
	if free, differs := u.freed(e.Node); differs {
		if u.byFree() {
			return text + " · ocupa " + humanSize(e.Node.Size())
		}
		return text + " · libera " + humanSize(free)
	}
	return text
}

// topLevel returns the entry of the current folder that n is, or is in, or nil.
func (u *ui) topLevel(n *scan.Node) *scan.Node {
	for n != nil && n.Parent != u.current {
		n = n.Parent
	}
	return n
}

// colorOf returns the color that stands for n in the list and the map.
func (u *ui) colorOf(n *scan.Node) color.Color {
	if i, ok := u.order[u.topLevel(n)]; ok {
		return entryColor(i)
	}
	return otherColor
}
