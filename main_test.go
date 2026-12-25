package main

import (
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2/test"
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
		size, free int64
		err        error
		want       string
	}{
		{200 * mib, 200 * mib, nil, "Al vaciar la Papelera se liberarán hasta 200.0 MB.\n"},
		{200 * mib, 50 * mib, nil, "Al vaciar la Papelera se liberarán hasta 50.0 MB.\nEl resto son datos compartidos entre copias."},
		{50 * mib, 0, nil, "Vaciar la Papelera no liberará espacio:\notras copias comparten los mismos datos."},
		{0, 0, nil, "Al vaciar la Papelera se liberarán hasta 0 B.\n"},
		{50 * mib, 0, os.ErrNotExist, "No se pudo calcular cuánto espacio se liberará.\n"},
	} {
		if got := freedText(tc.size, tc.free, tc.err); got != tc.want {
			t.Errorf("%d of %d, %v: got %q, want %q", tc.free, tc.size, tc.err, got, tc.want)
		}
	}
}
