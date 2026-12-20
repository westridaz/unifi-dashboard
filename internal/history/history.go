// Package history keeps WAN throughput per minute for up to N days, in
// memory and in an append-only file. 30 days is about 43,000 lines, so no
// database is needed.
package history

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Minute is one minute of WAN traffic, in bits per second.
type Minute struct {
	T     int64   // start of the minute, unix seconds
	Rx    float64 // average download
	Tx    float64 // average upload
	RxMax float64 // highest download sample
	TxMax float64
	LTE   bool // traffic went over the mobile backup in this minute
}

// Point is what the chart gets: one bucket of one or more minutes.
type Point struct {
	T     int64   `json:"t"`
	Rx    float64 `json:"rx"`
	Tx    float64 `json:"tx"`
	RxMax float64 `json:"rxMax"`
	TxMax float64 `json:"txMax"`
	LTE   bool    `json:"lte,omitempty"`
}

type Store struct {
	path string
	keep time.Duration

	mu      sync.RWMutex
	minutes []Minute // sorted by T, finished minutes only
	cur     acc      // the minute being filled
	f       *os.File
	lastGC  time.Time
}

type acc struct {
	t            int64
	n            int
	rx, tx       float64
	rxMax, txMax float64
	lte          bool
}

// Open loads dir/history.csv (and migrates an old history.json once).
func Open(dir string, keep time.Duration) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "history.csv"), keep: keep}
	s.load()
	s.migrateJSON(filepath.Join(dir, "history.json"))
	s.compact(time.Now())
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	s.f = f
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked(time.Now().Unix()/60*60 + 60)
	if s.f != nil {
		return s.f.Close()
	}
	return nil
}

// Add records one sample.
func (s *Store) Add(at time.Time, rx, tx float64, lte bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := at.Unix() / 60 * 60
	if s.cur.n > 0 && m != s.cur.t {
		s.flushLocked(m)
	}
	if s.cur.n == 0 {
		s.cur = acc{t: m}
	}
	c := &s.cur
	c.n++
	c.rx += rx
	c.tx += tx
	c.rxMax = max(c.rxMax, rx)
	c.txMax = max(c.txMax, tx)
	c.lte = c.lte || lte
	if time.Since(s.lastGC) > time.Hour {
		s.lastGC = time.Now()
		s.trimLocked(at)
	}
}

// AddMinutes inserts older minutes (e.g. from the console's reports) that
// precede what is stored.
func (s *Store) AddMinutes(ms []Minute) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := int64(1<<62 - 1)
	if len(s.minutes) > 0 {
		first = s.minutes[0].T
	} else if s.cur.n > 0 {
		first = s.cur.t
	}
	var older []Minute
	for _, m := range ms {
		if m.T < first {
			older = append(older, m)
		}
	}
	sort.Slice(older, func(i, j int) bool { return older[i].T < older[j].T })
	s.minutes = append(older, s.minutes...)
	s.rewriteLocked()
	return len(older)
}

// Oldest is the start of the stored history (zero when empty).
func (s *Store) Oldest() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch {
	case len(s.minutes) > 0:
		return time.Unix(s.minutes[0].T, 0)
	case s.cur.n > 0:
		return time.Unix(s.cur.t, 0)
	}
	return time.Time{}
}

// Peak returns the highest download and upload since t.
func (s *Store) Peak(since time.Time) (rx, tx float64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	from := since.Unix()
	for i := len(s.minutes) - 1; i >= 0 && s.minutes[i].T >= from; i-- {
		rx, tx = max(rx, s.minutes[i].RxMax), max(tx, s.minutes[i].TxMax)
	}
	if s.cur.n > 0 && s.cur.t >= from {
		rx, tx = max(rx, s.cur.rxMax), max(tx, s.cur.txMax)
	}
	return
}

// Query returns the range [from, to] in at most n buckets.
func (s *Store) Query(from, to time.Time, n int) (step int64, pts []Point) {
	if n < 1 {
		n = 1
	}
	span := to.Unix() - from.Unix()
	step = max(60, (span/int64(n)+59)/60*60)
	s.mu.RLock()
	all := s.minutes
	if s.cur.n > 0 {
		all = append(all[:len(all):len(all)], s.cur.minute())
	}
	s.mu.RUnlock()

	i := sort.Search(len(all), func(i int) bool { return all[i].T >= from.Unix() })
	var b Point
	cnt := 0
	flush := func() {
		if cnt > 0 {
			b.Rx /= float64(cnt)
			b.Tx /= float64(cnt)
			pts = append(pts, b)
		}
		cnt = 0
	}
	for ; i < len(all) && all[i].T <= to.Unix(); i++ {
		m := all[i]
		bt := from.Unix() + (m.T-from.Unix())/step*step
		if cnt > 0 && bt != b.T {
			flush()
		}
		if cnt == 0 {
			b = Point{T: bt}
		}
		cnt++
		b.Rx += m.Rx
		b.Tx += m.Tx
		b.RxMax = max(b.RxMax, m.RxMax)
		b.TxMax = max(b.TxMax, m.TxMax)
		b.LTE = b.LTE || m.LTE
	}
	flush()
	return step, pts
}

func (a acc) minute() Minute {
	return Minute{T: a.t, Rx: a.rx / float64(a.n), Tx: a.tx / float64(a.n), RxMax: a.rxMax, TxMax: a.txMax, LTE: a.lte}
}

func (s *Store) flushLocked(next int64) {
	if s.cur.n == 0 {
		return
	}
	m := s.cur.minute()
	s.cur = acc{t: next}
	if len(s.minutes) > 0 && s.minutes[len(s.minutes)-1].T >= m.T {
		return // clock went back: drop rather than disorder
	}
	s.minutes = append(s.minutes, m)
	if s.f != nil {
		fmt.Fprintln(s.f, line(m))
	}
}

func (s *Store) trimLocked(now time.Time) {
	cut := now.Add(-s.keep).Unix()
	i := sort.Search(len(s.minutes), func(i int) bool { return s.minutes[i].T >= cut })
	if i > 0 {
		s.minutes = append([]Minute(nil), s.minutes[i:]...)
		s.rewriteLocked()
	}
}

func (s *Store) compact(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := now.Add(-s.keep).Unix()
	i := sort.Search(len(s.minutes), func(i int) bool { return s.minutes[i].T >= cut })
	s.minutes = s.minutes[i:]
	s.rewriteLocked()
}

// rewriteLocked replaces the file with the minutes in memory.
func (s *Store) rewriteLocked() {
	tmp := s.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, m := range s.minutes {
		fmt.Fprintln(w, line(m))
	}
	if w.Flush() != nil || f.Close() != nil {
		os.Remove(tmp)
		return
	}
	if s.f != nil {
		s.f.Close()
	}
	if os.Rename(tmp, s.path) != nil {
		return
	}
	if s.f != nil {
		s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_WRONLY, 0o644)
	}
}

func line(m Minute) string {
	l := 0
	if m.LTE {
		l = 1
	}
	return fmt.Sprintf("%d,%.0f,%.0f,%.0f,%.0f,%d", m.T, m.Rx, m.Tx, m.RxMax, m.TxMax, l)
}

func (s *Store) load() {
	f, err := os.Open(s.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(sc.Text(), ",")
		if len(p) != 6 {
			continue
		}
		var v [5]float64
		ok := true
		for i := 0; i < 5; i++ {
			if v[i], err = strconv.ParseFloat(p[i], 64); err != nil {
				ok = false
			}
		}
		if !ok {
			continue
		}
		m := Minute{T: int64(v[0]), Rx: v[1], Tx: v[2], RxMax: v[3], TxMax: v[4], LTE: p[5] == "1"}
		if len(s.minutes) == 0 || m.T > s.minutes[len(s.minutes)-1].T {
			s.minutes = append(s.minutes, m)
		}
	}
}

// migrateJSON folds the v0.1 history.json (raw samples) into minutes, once.
func (s *Store) migrateJSON(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	type sample struct{ T, Rx, Tx float64 }
	var pts []sample
	var raw []map[string]float64
	if json.Unmarshal(b, &raw) == nil {
		for _, r := range raw {
			pts = append(pts, sample{r["t"], r["rx"], r["tx"]})
		}
	}
	byMin := map[int64]*acc{}
	for _, p := range pts {
		m := int64(p.T) / 60 * 60
		a := byMin[m]
		if a == nil {
			a = &acc{t: m}
			byMin[m] = a
		}
		a.n++
		a.rx += p.Rx
		a.tx += p.Tx
		a.rxMax, a.txMax = max(a.rxMax, p.Rx), max(a.txMax, p.Tx)
	}
	var ms []Minute
	for _, a := range byMin {
		ms = append(ms, a.minute())
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].T < ms[j].T })
	// keep anything already in the CSV, add older migrated minutes before it
	first := int64(1<<62 - 1)
	if len(s.minutes) > 0 {
		first = s.minutes[0].T
	}
	var older []Minute
	for _, m := range ms {
		if m.T < first {
			older = append(older, m)
		}
	}
	s.minutes = append(older, s.minutes...)
	os.Rename(path, path+".migrated")
}
