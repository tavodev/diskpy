package main

import (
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
