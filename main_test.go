package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/tavodev/diskpy/internal/scan"
)

func TestRetryOffered(t *testing.T) {
	test.NewTempApp(t)
	root := tempRoot(t)
	write(t, filepath.Join(root, "private", "x"), 100)
	readable := mustScan(t, root)
	lock(t, filepath.Join(root, "private"))
	unreadable := mustScan(t, root)

	u := &ui{root: root}
	test.NewTempWindow(t, u.build())
	check := func(when string, want bool) {
		t.Helper()
		u.offerRetry()
		if u.retry.Visible() != want {
			t.Errorf("%s: offered = %v, want %v", when, !want, want)
		}
		if got, need := u.retry.Size().Width, u.retry.MinSize().Width; want && got < need {
			t.Errorf("%s: the button gets %v of the %v it needs", when, got, need)
		}
	}
	check("before any scan", false)
	u.rootNode = unreadable
	check("something could not be read", true)
	u.rootNode = nil // a scan started
	check("while scanning", false)
	u.rootNode = readable
	check("everything was read", false)
}

func TestFreedText(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct {
		shown int64
		space scan.Space
		err   error
		want  string
	}{
		{200 * mib, scan.Space{Size: 200 * mib, Free: 200 * mib}, nil, "Borrarlo liberaría hasta 200.0 MB.\n"},
		{200 * mib, scan.Space{Size: 200 * mib, Free: 50 * mib}, nil, "Borrarlo liberaría hasta 50.0 MB.\nEl resto son datos compartidos entre copias."},
		{50 * mib, scan.Space{Size: 50 * mib}, nil, "Borrarlo no liberaría espacio:\notras copias comparten los mismos datos."},
		{0, scan.Space{}, nil, "Borrarlo liberaría hasta 0 B.\n"},
		{50 * mib, scan.Space{}, os.ErrNotExist, "No se pudo calcular cuánto espacio se liberaría.\n"},
		// It shrank since the scan, so shared data isn't the only reason.
		{88 * mib, scan.Space{Size: 36 * mib, Free: 29 * mib}, nil, "Cambió desde el escaneo: ahora ocupa 36.0 MB.\nBorrarlo liberaría hasta 29.0 MB."},
		{200 * mib, scan.Space{Size: 199 * mib, Free: 199 * mib}, nil, "Borrarlo liberaría hasta 199.0 MB.\n"},
		// Listed without the size of a file that is counted at another hard link.
		{10 * mib, scan.Space{Size: 60 * mib, Free: 10 * mib}, nil, "Borrarlo liberaría hasta 10.0 MB.\nEl resto son datos compartidos entre copias."},
	} {
		if got := freedText(ifDeleted, tc.shown, tc.space, tc.err); got != tc.want {
			t.Errorf("%+v shown as %d, %v: got %q, want %q", tc.space, tc.shown, tc.err, got, tc.want)
		}
	}
	if got, want := freedText(whenTrashed, mib, scan.Space{Size: mib}, nil), "Vaciar la Papelera no liberará espacio:\notras copias comparten los mismos datos."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestShowSpace(t *testing.T) {
	u := newTestUI(t, map[string]int{"a/x": 3 << 20})
	a := child(t, u.current, "a")
	write(t, filepath.Join(a.Path(), "x"), 1<<20) // shrinks after the scan
	u.showSpace(a)
	var texts []string
	for _, o := range test.LaidOutObjects(u.win.Canvas().Overlays().Top()) {
		if l, ok := o.(*widget.Label); ok {
			texts = append(texts, l.Text)
		}
	}
	if got, want := strings.Join(texts, "\n"), "«a»\nLa lista muestra 3.0 MB.\nCambió desde el escaneo: ahora ocupa 1.0 MB.\nBorrarlo liberaría hasta 1.0 MB."; !strings.Contains(got, want) {
		t.Errorf("dialog says %q, want %q", got, want)
	}
}
