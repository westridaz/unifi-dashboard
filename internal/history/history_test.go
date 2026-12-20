package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAddQueryPersist(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Truncate(time.Minute).Add(-10 * time.Minute)
	// two samples in minute 0, one in minute 1 (on LTE), one in minute 2
	s.Add(base.Add(5*time.Second), 100, 10, false)
	s.Add(base.Add(15*time.Second), 300, 30, false)
	s.Add(base.Add(65*time.Second), 50, 5, true)
	s.Add(base.Add(125*time.Second), 10, 1, false)

	_, pts := s.Query(base, base.Add(5*time.Minute), 100)
	if len(pts) != 3 {
		t.Fatalf("got %d points: %+v", len(pts), pts)
	}
	if pts[0].Rx != 200 || pts[0].RxMax != 300 || pts[0].LTE || !pts[1].LTE {
		t.Fatalf("points %+v", pts)
	}
	// buckets of 2 minutes merge minute 0 and 1
	step, pts := s.Query(base, base.Add(4*time.Minute), 2)
	if step != 120 || len(pts) != 2 || pts[0].RxMax != 300 || !pts[0].LTE || pts[0].Rx != 125 {
		t.Fatalf("step %d points %+v", step, pts)
	}
	if rx, tx := s.Peak(base); rx != 300 || tx != 30 {
		t.Fatalf("peak %v %v", rx, tx)
	}
	s.Close()

	// reopen: finished minutes come back from the file
	s2, err := Open(dir, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	_, pts = s2.Query(base, base.Add(5*time.Minute), 100)
	if len(pts) != 3 || !pts[1].LTE {
		t.Fatalf("after reopen %+v", pts)
	}
}

func TestRetentionAndMigration(t *testing.T) {
	dir := t.TempDir()
	m := time.Now().Unix()/60*60 - 600 // start of a minute, 10 minutes ago
	old := `[{"t":` + itoa(m-3*86400) + `,"rx":8,"tx":1},{"t":` + itoa(m+5) + `,"rx":4,"tx":2},{"t":` + itoa(m+15) + `,"rx":6,"tx":2}]`
	os.WriteFile(filepath.Join(dir, "history.json"), []byte(old), 0o644)
	s, err := Open(dir, 2*24*time.Hour) // keep 2 days: the 3-day-old sample goes
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, pts := s.Query(time.Now().Add(-4*24*time.Hour), time.Now(), 10000)
	if len(pts) != 1 || pts[0].Rx != 5 || pts[0].RxMax != 6 {
		t.Fatalf("migrated %+v", pts)
	}
	if _, err := os.Stat(filepath.Join(dir, "history.json")); err == nil {
		t.Fatal("history.json should be renamed after migration")
	}
}

func TestAddMinutesOnlyBefore(t *testing.T) {
	s, _ := Open(t.TempDir(), 30*24*time.Hour)
	defer s.Close()
	now := time.Now().Truncate(time.Minute)
	s.Add(now, 1, 1, false)
	n := s.AddMinutes([]Minute{{T: now.Add(-10 * time.Minute).Unix(), Rx: 9}, {T: now.Unix(), Rx: 9}})
	if n != 1 {
		t.Fatalf("added %d, want 1", n)
	}
}

func itoa(n int64) string { return fmtInt(n) }

func fmtInt(n int64) string {
	b := []byte{}
	if n == 0 {
		return "0"
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
