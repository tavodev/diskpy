package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tavodev/diskpy/internal/scan"
)

// Summaries of earlier scans are kept next to the cached trees, one per folder
// and day, to show what grew since then.
const (
	maxPast    = 30                  // summaries per folder
	maxPastAge = 90 * 24 * time.Hour // also for the trees of folders no longer scanned
	pastExt    = ".past"
	dayFormat  = "2006-01-02"
)

// pastPath returns where the summary of root for a day is stored.
func pastPath(root string, day time.Time) (string, error) {
	tree, err := cachePath(root)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(tree, treeExt) + "-" + day.Format(dayFormat) + pastExt, nil
}

// recordPast keeps a summary of t if it is the first scan of the day. Failures
// only leave a gap in the history, so they're ignored.
func recordPast(t *scan.Tree, now time.Time) {
	path, err := pastPath(t.Root.Name, now)
	if err != nil {
		return
	}
	if _, err := os.Stat(path); err == nil {
		return
	}
	writeCache(path, func(w io.Writer) error { return scan.Summarize(t, now).Save(w) })
}

// pastDays returns the days with a summary of root, newest first.
func pastDays(root string) []time.Time {
	tree, err := cachePath(root)
	if err != nil {
		return nil
	}
	prefix := strings.TrimSuffix(tree, treeExt) + "-"
	paths, _ := filepath.Glob(prefix + "*" + pastExt)
	var days []time.Time
	for _, p := range paths {
		if day, err := pastDay(p); err == nil {
			days = append(days, day)
		}
	}
	slices.SortFunc(days, func(a, b time.Time) int { return b.Compare(a) })
	return days
}

// pastDay reads the day in the name of a summary.
func pastDay(path string) (time.Time, error) {
	name := strings.TrimSuffix(filepath.Base(path), pastExt)
	_, day, _ := strings.Cut(name, "-")
	return time.ParseInLocation(dayFormat, day, time.Local)
}

// defaultDay picks what to compare with: the newest day at least a week ago, or
// else the oldest there is. days must not be empty.
func defaultDay(days []time.Time, now time.Time) time.Time {
	week := now.AddDate(0, 0, -7)
	for _, d := range days {
		if !d.After(week) {
			return d
		}
	}
	return days[len(days)-1]
}

func loadPast(root string, day time.Time) (*scan.Past, error) {
	path, err := pastPath(root, day)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	p, err := scan.LoadPast(f)
	if err == nil && p.Root != root {
		return nil, os.ErrNotExist // hash collision
	}
	return p, err
}

// pruneCache removes summaries that are too old or too many, trees of folders
// that haven't been scanned for long, and files left by an interrupted save.
func pruneCache(now time.Time) {
	path, err := cachePath("/")
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir) // sorted, so the days of a folder are in order
	if err != nil {
		return
	}
	perRoot := map[string]int{}
	for _, e := range slices.Backward(entries) {
		file := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		var stale bool
		switch filepath.Ext(file) {
		case pastExt:
			day, err := pastDay(file)
			if err != nil {
				continue
			}
			root, _, _ := strings.Cut(e.Name(), "-")
			perRoot[root]++
			stale = perRoot[root] > maxPast || now.Sub(day) > maxPastAge
		case treeExt:
			stale = now.Sub(info.ModTime()) > maxPastAge
		case tempExt:
			stale = now.Sub(info.ModTime()) > 24*time.Hour
		}
		if stale {
			os.Remove(file)
		}
	}
}

var months = [...]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}

func formatDay(t time.Time) string {
	return fmt.Sprintf("%d %s %d", t.Day(), months[t.Month()-1], t.Year())
}
