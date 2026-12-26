package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// themedRect is a rectangle that keeps up with the theme.
type themedRect struct {
	widget.BaseWidget
	fill   fyne.ThemeColorName
	radius float32
}

func newThemedRect(fill fyne.ThemeColorName, radius float32) *themedRect {
	r := &themedRect{fill: fill, radius: radius}
	r.ExtendBaseWidget(r)
	return r
}

func (r *themedRect) CreateRenderer() fyne.WidgetRenderer {
	rect := canvas.NewRectangle(theme.Color(r.fill))
	rect.CornerRadius = r.radius
	return &themedRectRenderer{widget.NewSimpleRenderer(rect), r, rect}
}

type themedRectRenderer struct {
	fyne.WidgetRenderer
	r    *themedRect
	rect *canvas.Rectangle
}

func (r *themedRectRenderer) Refresh() {
	r.rect.FillColor = theme.Color(r.r.fill)
	r.rect.Refresh()
}

// newCard puts content on a rounded panel.
func newCard(padding float32, content fyne.CanvasObject) fyne.CanvasObject {
	return container.NewStack(newThemedRect(theme.ColorNameOverlayBackground, cardRadius),
		container.New(layout.NewCustomPaddedLayout(padding, padding, padding, padding), content))
}

// segmented lets one choose between a few options, all of them visible.
type segmented struct {
	widget.BaseWidget
	Options   []string
	Selected  string
	OnChanged func(string)

	focused bool
	ends    []float32 // right edge of every option, as last laid out
}

func newSegmented(options []string, onChanged func(string)) *segmented {
	s := &segmented{Options: options, Selected: options[0], OnChanged: onChanged}
	s.ExtendBaseWidget(s)
	return s
}

// SetSelected chooses an option as the user would.
func (s *segmented) SetSelected(option string) {
	if option == s.Selected {
		return
	}
	s.Selected = option
	s.Refresh()
	if s.OnChanged != nil {
		s.OnChanged(option)
	}
}

func (s *segmented) Tapped(ev *fyne.PointEvent) {
	for i, end := range s.ends {
		if ev.Position.X < end || i == len(s.ends)-1 {
			s.SetSelected(s.Options[i])
			return
		}
	}
}

func (s *segmented) FocusGained()   { s.focused = true; s.Refresh() }
func (s *segmented) FocusLost()     { s.focused = false; s.Refresh() }
func (s *segmented) TypedRune(rune) {}

func (s *segmented) TypedKey(ev *fyne.KeyEvent) {
	step := map[fyne.KeyName]int{fyne.KeyLeft: -1, fyne.KeyRight: 1}[ev.Name]
	for i, o := range s.Options {
		if o == s.Selected {
			s.SetSelected(s.Options[max(0, min(len(s.Options)-1, i+step))])
			return
		}
	}
}

func (s *segmented) CreateRenderer() fyne.WidgetRenderer {
	r := &segmentedRenderer{s: s, track: canvas.NewRectangle(nil), thumb: canvas.NewRectangle(nil)}
	r.track.CornerRadius, r.thumb.CornerRadius = 9, 7
	r.objs = []fyne.CanvasObject{r.track, r.thumb}
	for _, o := range s.Options {
		t := canvas.NewText(o, nil)
		t.TextStyle.Bold = true
		r.texts = append(r.texts, t)
		r.objs = append(r.objs, t)
	}
	r.style()
	return r
}

const (
	segmentInset  = 3
	segmentMargin = 9 // at each side of the text, at least
)

type segmentedRenderer struct {
	s            *segmented
	track, thumb *canvas.Rectangle
	texts        []*canvas.Text
	objs         []fyne.CanvasObject
}

func (r *segmentedRenderer) style() {
	r.track.FillColor = theme.Color(colorTrack)
	r.track.StrokeWidth = 0
	if r.s.focused {
		r.track.StrokeWidth = 2
		r.track.StrokeColor = theme.Color(theme.ColorNameFocus)
	}
	r.thumb.FillColor = theme.Color(colorThumb)
	for i, t := range r.texts {
		t.TextSize = theme.Size(theme.SizeNameCaptionText)
		t.Color = theme.Color(theme.ColorNamePlaceHolder)
		if r.s.Options[i] == r.s.Selected {
			t.Color = theme.Color(theme.ColorNameForeground)
		}
	}
}

func (r *segmentedRenderer) MinSize() fyne.Size {
	size := fyne.NewSize(2*segmentInset, 30)
	for _, t := range r.texts {
		size.Width += t.MinSize().Width + 2*segmentMargin
	}
	return size
}

func (r *segmentedRenderer) Layout(size fyne.Size) {
	r.track.Resize(size)
	spare := (size.Width - r.MinSize().Width) / float32(len(r.texts))
	x := float32(segmentInset)
	r.s.ends = r.s.ends[:0]
	for i, t := range r.texts {
		text := t.MinSize()
		width := text.Width + 2*segmentMargin + spare
		t.Move(fyne.NewPos(x+(width-text.Width)/2, (size.Height-text.Height)/2))
		t.Resize(text)
		if r.s.Options[i] == r.s.Selected {
			r.thumb.Move(fyne.NewPos(x, segmentInset))
			r.thumb.Resize(fyne.NewSize(width, size.Height-2*segmentInset))
		}
		x += width
		r.s.ends = append(r.s.ends, x)
	}
}

func (r *segmentedRenderer) Refresh() {
	r.style()
	r.Layout(r.s.Size())
	canvas.Refresh(r.s)
}

func (r *segmentedRenderer) Objects() []fyne.CanvasObject { return r.objs }
func (r *segmentedRenderer) Destroy()                     {}

// shareBar shows how much of a total each part is.
type shareBar struct {
	widget.BaseWidget
	parts []share
}

type share struct {
	part  float64 // of 1
	color color.Color
}

func newShareBar() *shareBar {
	b := &shareBar{}
	b.ExtendBaseWidget(b)
	return b
}

func (b *shareBar) CreateRenderer() fyne.WidgetRenderer { return &shareBarRenderer{b: b} }

type shareBarRenderer struct {
	b    *shareBar
	objs []fyne.CanvasObject
}

func (r *shareBarRenderer) MinSize() fyne.Size { return fyne.NewSize(100, 10) }

func (r *shareBarRenderer) Layout(size fyne.Size) {
	const gap, minWidth = 2, 2
	track := canvas.NewRectangle(theme.Color(colorTrack))
	track.CornerRadius = size.Height / 2
	track.Resize(size)
	r.objs = []fyne.CanvasObject{track}
	x := float32(0)
	for i, s := range r.b.parts {
		width := float32(s.part) * size.Width
		if width < minWidth+gap { // and so are the rest
			break
		}
		rect := canvas.NewRectangle(s.color)
		if i == 0 {
			rect.TopLeftCornerRadius, rect.BottomLeftCornerRadius = size.Height/2, size.Height/2
		}
		if x+width >= size.Width-1 {
			rect.TopRightCornerRadius, rect.BottomRightCornerRadius = size.Height/2, size.Height/2
		}
		rect.Move(fyne.NewPos(x, 0))
		rect.Resize(fyne.NewSize(width-gap, size.Height))
		r.objs = append(r.objs, rect)
		x += width
	}
}

func (r *shareBarRenderer) Refresh() {
	r.Layout(r.b.Size())
	canvas.Refresh(r.b)
}

func (r *shareBarRenderer) Objects() []fyne.CanvasObject { return r.objs }
func (r *shareBarRenderer) Destroy()                     {}

// newPanes puts two objects side by side. Dragging the gap between them changes
// the width of the first one.
func newPanes(left, right fyne.CanvasObject, width float32) *fyne.Container {
	l := &paneLayout{width: width}
	g := &gutter{layout: l}
	g.ExtendBaseWidget(g)
	g.panes = container.New(l, left, g, right)
	return g.panes
}

const gutterWidth = 12

type paneLayout struct{ width float32 }

func (l *paneLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	a, b := objs[0].MinSize(), objs[2].MinSize()
	return fyne.NewSize(a.Width+gutterWidth+b.Width, max(a.Height, b.Height))
}

func (l *paneLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	width := max(objs[0].MinSize().Width, min(l.width, size.Width-gutterWidth-objs[2].MinSize().Width))
	x := float32(0)
	for i, w := range []float32{width, gutterWidth, size.Width - width - gutterWidth} {
		objs[i].Move(fyne.NewPos(x, 0))
		objs[i].Resize(fyne.NewSize(w, size.Height))
		x += w
	}
}

type gutter struct {
	widget.BaseWidget
	layout *paneLayout
	panes  *fyne.Container
}

func (g *gutter) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}

func (g *gutter) Cursor() desktop.Cursor { return desktop.HResizeCursor }

func (g *gutter) Dragged(ev *fyne.DragEvent) {
	// The pointer can be past the ends of what the layout allows.
	g.layout.width = g.Position().X + ev.Position.X - gutterWidth/2
	g.panes.Layout.Layout(g.panes.Objects, g.panes.Size())
}

func (g *gutter) DragEnd() {}
