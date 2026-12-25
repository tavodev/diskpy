package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.ParseInLocation(dayFormat, s, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPast(t *testing.T) {
	useTempCache(t)
	root, other := tempRoot(t), tempRoot(t)
	write(t, filepath.Join(root, "x"), 3<<20)
	if got := pastDays(root); len(got) != 0 {
		t.Errorf("days before any scan: %v", got)
	}

	morning := day(t, "2026-12-18").Add(9 * time.Hour)
	recordPast(mustScan(t, root), morning)
	write(t, filepath.Join(root, "x"), 5<<20)
	recordPast(mustScan(t, root), morning.Add(6*time.Hour)) // the first one of the day stays
	recordPast(mustScan(t, root), morning.AddDate(0, 0, 3))
	recordPast(mustScan(t, other), morning.AddDate(0, 0, 4))

	want := []time.Time{day(t, "2026-12-21"), day(t, "2026-12-18")}
	if got := pastDays(root); !slices.EqualFunc(got, want, time.Time.Equal) {
		t.Fatalf("days = %v, want %v", got, want)
	}
	p, err := loadPast(root, want[1])
	if err != nil {
		t.Fatal(err)
	}
	if !p.Taken.Equal(morning) || p.Entry.Size != 3<<20 {
		t.Errorf("loaded %d bytes taken %v, want the first scan of the day", p.Entry.Size, p.Taken)
	}
	if _, err := loadPast(root, day(t, "2026-12-01")); err == nil {
		t.Error("loaded a day without a summary")
	}

	// Another folder's summary under this name, as after a hash collision.
	from, _ := pastPath(other, morning.AddDate(0, 0, 4))
	to, _ := pastPath(root, want[1])
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPast(root, want[1]); err == nil {
		t.Error("loaded the summary of another folder")
	}
}

func TestDefaultDay(t *testing.T) {
	now := day(t, "2026-12-25").Add(10 * time.Hour)
	for _, tc := range []struct {
		days []string
		want string
	}{
		{[]string{"2026-12-25"}, "2026-12-25"},
		{[]string{"2026-12-25", "2026-12-24", "2026-12-20"}, "2026-12-20"},
		{[]string{"2026-12-25", "2026-12-18", "2026-12-17", "2026-10-01"}, "2026-12-18"},
		{[]string{"2026-12-25", "2026-12-19", "2026-12-10", "2026-12-01"}, "2026-12-10"},
	} {
		var days []time.Time
		for _, d := range tc.days {
			days = append(days, day(t, d))
		}
		if got := defaultDay(days, now).Format(dayFormat); got != tc.want {
			t.Errorf("%v: got %s, want %s", tc.days, got, tc.want)
		}
	}
}

func TestPruneCache(t *testing.T) {
	useTempCache(t)
	now := day(t, "2026-12-25").Add(10 * time.Hour)
	dir := filepath.Dir(mustCachePath(t, "/"))
	add := func(name string, age time.Duration) {
		t.Helper()
		path := filepath.Join(dir, name)
		write(t, path, 1)
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	const days = 24 * time.Hour
	var want []string
	keep := func(name string, age time.Duration) { add(name, age); want = append(want, name) }

	for i := range maxPast + 5 {
		name := fmt.Sprintf("busy-%s.past", now.AddDate(0, 0, -i).Format(dayFormat))
		if i < maxPast {
			keep(name, 0)
		} else {
			add(name, 0)
		}
	}
	keep("rare-2026-10-01.past", 0)
	add("rare-2026-09-01.past", 0) // the day in the name counts, not when it was written
	keep("used.tree", 80*days)
	add("forgotten.tree", 100*days)
	keep("1.tmp", time.Hour) // may be another save going on
	add("2.tmp", 2*days)
	keep("unknown", 1000*days)

	pruneCache(now)
	var got []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("left\n%q\nwant\n%q", got, want)
	}
}
