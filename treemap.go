package main

import (
	"image/color"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/tavodev/diskpy/internal/scan"
	"github.com/tavodev/diskpy/internal/treemap"
)

const (
	maxObjects   = 4000
	labelSize    = 12
	labelPad     = 8
	headerHeight = labelSize + 2*labelPad // fits a label, see fitLabel
	lineHeight   = labelSize + 3
	nestMinSide  = 70
	tileGap      = 4 // between entries of the folder; the ones inside are closer
)

// palette has the colors of the largest entries of a folder. White text can be
// read on all of them. The other entries have otherColor.
var (
	palette = []color.NRGBA{
		{0x4b, 0x5f, 0xd6, 0xff}, {0xb2, 0x56, 0x1b, 0xff}, {0xa2, 0x3f, 0x86, 0xff},
		{0x0e, 0x7a, 0x80, 0xff}, {0x3c, 0x7a, 0x3c, 0xff}, {0x7a, 0x4f, 0xc4, 0xff},
	}
	otherColor = color.NRGBA{0x5b, 0x65, 0x77, 0xff}
	inkColor   = color.NRGBA{0x17, 0x19, 0x1e, 0xff} // darkens the rest
)

// entryColor is the color of the entry of a folder in a position, both in the
// list and in the map.
func entryColor(i int) color.NRGBA {
	if i < len(palette) {
		return palette[i]
	}
	return otherColor
}

type hit struct {
	rect treemap.Rect
	node *scan.Node
}

// Treemap draws the children of a node as nested, size-proportional rectangles.
type Treemap struct {
	widget.BaseWidget

	// Entries returns what to draw inside a directory, largest first.
	Entries func(*scan.Node) ([]scan.SizedNode, int64)

	OnOpen  func(*scan.Node)                // a directory was clicked
	OnHover func(*scan.Node)                // nil when the pointer leaves
	OnMenu  func(*scan.Node, fyne.Position) // right click, at a canvas position

	node     *scan.Node
	children []scan.SizedNode
	total    int64
	hits     []hit // painted order: parents before their children

	highlighted *scan.Node // one of children, or nil
	veils       []veil
}

// veil covers an entry while another one is highlighted.
type veil struct {
	node *scan.Node
	rect *canvas.Rectangle
}

func NewTreemap() *Treemap {
	t := &Treemap{Entries: (*scan.Node).SortedEntries}
	t.ExtendBaseWidget(t)
	return t
}

func (t *Treemap) SetNode(n *scan.Node, children []scan.SizedNode, total int64) {
	t.node, t.children, t.total = n, children, total
	t.Refresh()
}

// Highlight makes the entry n of the folder stand out, or none if it is nil.
func (t *Treemap) Highlight(n *scan.Node) {
	if n == t.highlighted {
		return
	}
	t.highlighted = n
	t.updateVeils()
	canvas.Refresh(t)
}

func (t *Treemap) updateVeils() {
	painted := slices.ContainsFunc(t.veils, func(v veil) bool { return v.node == t.highlighted })
	for _, v := range t.veils {
		v.rect.Hidden = !painted || v.node == t.highlighted
	}
}

func (t *Treemap) CreateRenderer() fyne.WidgetRenderer {
	return &treemapRenderer{t: t}
}

func (t *Treemap) Tapped(ev *fyne.PointEvent) {
	n := t.nodeAt(ev.Position)
	for n != nil && n != t.node && !n.IsDir {
		n = n.Parent
	}
	if n != nil && n != t.node && t.OnOpen != nil {
		t.OnOpen(n)
	}
}

func (t *Treemap) TappedSecondary(ev *fyne.PointEvent) {
	if n := t.nodeAt(ev.Position); n != nil && t.OnMenu != nil {
		t.OnMenu(n, ev.AbsolutePosition)
	}
}

func (t *Treemap) MouseIn(ev *desktop.MouseEvent) { t.MouseMoved(ev) }

func (t *Treemap) MouseMoved(ev *desktop.MouseEvent) {
	if t.OnHover != nil {
		t.OnHover(t.nodeAt(ev.Position))
	}
}

func (t *Treemap) MouseOut() {
	if t.OnHover != nil {
		t.OnHover(nil)
	}
}

// nodeAt returns the deepest node painted under p.
func (t *Treemap) nodeAt(p fyne.Position) *scan.Node {
	for i := len(t.hits) - 1; i >= 0; i-- {
		if t.hits[i].rect.Contains(float64(p.X), float64(p.Y)) {
			return t.hits[i].node
		}
	}
	return nil
}

func (t *Treemap) build(size fyne.Size) []fyne.CanvasObject {
	objs := []fyne.CanvasObject{}
	t.hits, t.veils = t.hits[:0], nil
	if t.node == nil {
		return objs
	}

	panel := color.NRGBAModel.Convert(theme.Color(theme.ColorNameOverlayBackground)).(color.NRGBA)
	foreground := theme.Color(theme.ColorNameForeground)
	// addRect leaves a gap after the rectangle, but the pointer finds n there too.
	addRect := func(r treemap.Rect, gap, radius float64, fill color.Color, n *scan.Node) treemap.Rect {
		side := min(r.W, r.H)
		gap = min(gap, side/4)
		painted := treemap.Rect{X: r.X, Y: r.Y, W: r.W - gap, H: r.H - gap}
		rect := newRect(painted, min(radius, side/4), fill)
		objs = append(objs, rect)
		r.W, r.H = min(r.W, float64(size.Width)-r.X), min(r.H, float64(size.Height)-r.Y)
		t.hits = append(t.hits, hit{r, n})
		return painted
	}
	addLabel := func(r treemap.Rect, text string, bold bool, c color.Color) float32 {
		if len(objs) >= maxObjects {
			return 0
		}
		lbl := fitLabel(text, r, fyne.TextStyle{Bold: bold})
		if lbl == nil {
			return 0
		}
		lbl.Color = c
		objs = append(objs, lbl)
		return lbl.MinSize().Width
	}
	// addSize adds a size only if all of it fits.
	addSize := func(r treemap.Rect, text string, c color.Color) {
		if float64(fyne.MeasureText(text, labelSize, fyne.TextStyle{}).Width) <= r.W-2*labelPad {
			addLabel(r, text, false, c)
		}
	}

	// The gaps after the last entries are outside.
	bounds := treemap.Rect{W: float64(size.Width) + tileGap, H: float64(size.Height) + tileGap}
	treemap.Walk(t.children, nodeWeight, float64(t.total), bounds, 1, func(i int, full treemap.Rect) bool {
		if len(objs) >= maxObjects {
			return false
		}
		if full.W < 1 || full.H < 1 {
			return true
		}
		entry := t.children[i]
		c := entry.Node
		base := entryColor(i)
		nested := c.IsDir && full.W >= nestMinSide && full.H >= nestMinSide && len(c.Children()) > 0
		fill, text := base, color.Color(color.White)
		if nested {
			fill, text = mix(base, panel, 0.28), foreground
		}
		r := addRect(full, tileGap, 12, fill, c)
		t.veils = append(t.veils, veil{c, newRect(r, min(12, min(full.W, full.H)/4), color.NRGBA{panel.R, panel.G, panel.B, 0x90})})
		if len(objs) >= maxObjects {
			return false
		}

		head := treemap.Rect{X: r.X, Y: r.Y, W: r.W, H: min(r.H, headerHeight)}
		if used := float64(addLabel(head, c.Name, true, text)); used > 0 {
			head.X, head.W = head.X+used+labelPad, head.W-used-labelPad
			below := treemap.Rect{X: r.X, Y: r.Y + lineHeight, W: r.W, H: r.H - lineHeight}
			if nested || below.H < headerHeight {
				addSize(head, humanSize(entry.Size), text)
			} else {
				addSize(below, humanSize(entry.Size), text)
			}
		}
		if !nested {
			return true
		}
		const border = 4
		inner := treemap.Rect{X: r.X + border, Y: r.Y + headerHeight, W: r.W - 2*border + 2, H: r.H - headerHeight - border + 2}
		grand, total := t.Entries(c)
		treemap.Walk(grand, nodeWeight, float64(total), inner, 4, func(j int, cr treemap.Rect) bool {
			if len(objs) >= maxObjects {
				return false
			}
			if cr.W < 2 || cr.H < 2 {
				return true
			}
			gc := grand[j]
			cr = addRect(cr, 2, 8, mix(base, inkColor, []float64{1, 0.84, 0.92}[j%3]), gc.Node)
			if addLabel(cr, gc.Node.Name, false, color.White) > 0 {
				addSize(treemap.Rect{X: cr.X, Y: cr.Y + lineHeight, W: cr.W, H: cr.H - lineHeight}, humanSize(gc.Size), color.White)
			}
			return true
		})
		return true
	})
	for _, v := range t.veils {
		objs = append(objs, v.rect)
	}
	t.updateVeils()
	return objs
}

func newRect(r treemap.Rect, radius float64, fill color.Color) *canvas.Rectangle {
	rect := canvas.NewRectangle(fill)
	rect.CornerRadius = float32(radius)
	rect.Move(fyne.NewPos(float32(r.X), float32(r.Y)))
	rect.Resize(fyne.NewSize(float32(r.W), float32(r.H)))
	return rect
}

func nodeWeight(n scan.SizedNode) float64 {
	return float64(n.Size)
}

// fitLabel returns a text object that fits inside r, or nil if none does.
// The text is cut with an ellipsis, finding the longest prefix by binary search.
func fitLabel(text string, r treemap.Rect, style fyne.TextStyle) *canvas.Text {
	const pad = labelPad
	if r.H < labelSize+2*pad || r.W < 30 {
		return nil
	}
	avail := float32(r.W) - 2*pad
	fits := func(s string) bool {
		return fyne.MeasureText(s, labelSize, style).Width <= avail
	}
	if !fits(text) {
		runes := []rune(text)
		lo, hi := 0, len(runes) // longest fitting prefix is in [lo, hi)
		for lo+1 < hi {
			mid := (lo + hi) / 2
			if fits(string(runes[:mid]) + "…") {
				lo = mid
			} else {
				hi = mid
			}
		}
		if lo == 0 {
			return nil
		}
		text = string(runes[:lo]) + "…"
	}
	lbl := canvas.NewText(text, color.White)
	lbl.TextSize = labelSize
	lbl.TextStyle = style
	lbl.Move(fyne.NewPos(float32(r.X)+pad, float32(r.Y)+pad-2))
	return lbl
}

// mix returns a color with a part of a, from 0 to 1, and the rest of b.
func mix(a, b color.NRGBA, part float64) color.NRGBA {
	m := func(x, y uint8) uint8 { return uint8(float64(x)*part + float64(y)*(1-part) + 0.5) }
	return color.NRGBA{m(a.R, b.R), m(a.G, b.G), m(a.B, b.B), 0xff}
}

type treemapRenderer struct {
	t    *Treemap
	objs []fyne.CanvasObject

	// what objs was built for; Layout is called often with no change
	builtNode *scan.Node
	builtSize fyne.Size
}

func (r *treemapRenderer) rebuild(size fyne.Size, force bool) {
	if !force && r.objs != nil && r.builtNode == r.t.node && r.builtSize == size {
		return
	}
	r.objs = r.t.build(size)
	r.builtNode, r.builtSize = r.t.node, size
}

func (r *treemapRenderer) Layout(size fyne.Size) { r.rebuild(size, false) }
func (r *treemapRenderer) MinSize() fyne.Size    { return fyne.NewSize(200, 200) }
func (r *treemapRenderer) Objects() []fyne.CanvasObject {
	return r.objs
}
func (r *treemapRenderer) Destroy() {}

// Refresh always rebuilds, so theme changes are picked up.
func (r *treemapRenderer) Refresh() {
	r.rebuild(r.t.Size(), true)
	canvas.Refresh(r.t)
}
