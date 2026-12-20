package history

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Signal keeps LTE signal readings, one every 5 minutes, in dir/lte.csv.
type Signal struct {
	path string
	keep time.Duration
	mu   sync.Mutex
	pts  []SignalPoint
	f    *os.File
}

type SignalPoint struct {
	T    int64   `json:"t"`
	RSRP float64 `json:"rsrp"`
	RSRQ float64 `json:"rsrq"`
	RSSI float64 `json:"rssi"`
	SINR float64 `json:"sinr"`
	Has  uint8   `json:"has"` // bit 0 rsrp, 1 rsrq, 2 rssi, 3 sinr
}

const signalEvery = 5 * 60

func OpenSignal(dir string, keep time.Duration) *Signal {
	s := &Signal{path: filepath.Join(dir, "lte.csv"), keep: keep}
	if f, err := os.Open(s.path); err == nil {
		sc := bufio.NewScanner(f)
		cut := time.Now().Add(-keep).Unix()
		for sc.Scan() {
			p := strings.Split(sc.Text(), ",")
			if len(p) != 6 {
				continue
			}
			var v [6]float64
			ok := true
			for i := range p {
				if v[i], err = strconv.ParseFloat(p[i], 64); err != nil {
					ok = false
				}
			}
			if ok && int64(v[0]) >= cut {
				s.pts = append(s.pts, SignalPoint{T: int64(v[0]), RSRP: v[1], RSRQ: v[2], RSSI: v[3], SINR: v[4], Has: uint8(v[5])})
			}
		}
		f.Close()
	}
	s.rewrite()
	s.f, _ = os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	return s
}

// Add stores a reading if 5 minutes have passed since the last one.
func (s *Signal) Add(at time.Time, p SignalPoint) {
	if s == nil || p.Has == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := at.Unix() / signalEvery * signalEvery
	if len(s.pts) > 0 && s.pts[len(s.pts)-1].T >= t {
		return
	}
	p.T = t
	s.pts = append(s.pts, p)
	if s.f != nil {
		fmt.Fprintf(s.f, "%d,%g,%g,%g,%g,%d\n", p.T, p.RSRP, p.RSRQ, p.RSSI, p.SINR, p.Has)
	}
	if cut := at.Add(-s.keep).Unix(); s.pts[0].T < cut-86400 { // trim about daily
		i := sort.Search(len(s.pts), func(i int) bool { return s.pts[i].T >= cut })
		s.pts = append([]SignalPoint(nil), s.pts[i:]...)
		s.rewrite()
	}
}

func (s *Signal) rewrite() {
	tmp := s.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, p := range s.pts {
		fmt.Fprintf(w, "%d,%g,%g,%g,%g,%d\n", p.T, p.RSRP, p.RSRQ, p.RSSI, p.SINR, p.Has)
	}
	if w.Flush() != nil || f.Close() != nil {
		os.Remove(tmp)
		return
	}
	if s.f != nil {
		s.f.Close()
	}
	os.Rename(tmp, s.path)
	if s.f != nil {
		s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_WRONLY, 0o644)
	}
}

// Since returns the readings from t on.
func (s *Signal) Since(t time.Time) []SignalPoint {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := sort.Search(len(s.pts), func(i int) bool { return s.pts[i].T >= t.Unix() })
	return append([]SignalPoint(nil), s.pts[i:]...)
}

func (s *Signal) Close() {
	if s != nil && s.f != nil {
		s.f.Close()
	}
}

// Period is a stretch of time on the LTE backup.
type Period struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"` // exclusive; equals now while it lasts
	Open  bool  `json:"open"`
}

// LTEPeriods lists the stretches on LTE between from and to, newest first.
// Minutes less than 3 apart are joined: a missed poll doesn't split one.
func (s *Store) LTEPeriods(from, to time.Time) []Period {
	s.mu.RLock()
	all := s.minutes
	if s.cur.n > 0 {
		all = append(all[:len(all):len(all)], s.cur.minute())
	}
	s.mu.RUnlock()
	var out []Period
	var p *Period
	for _, m := range all {
		if m.T < from.Unix() || m.T > to.Unix() || !m.LTE {
			continue
		}
		if p != nil && m.T-p.End <= 180 {
			p.End = m.T + 60
			continue
		}
		out = append(out, Period{Start: m.T, End: m.T + 60})
		p = &out[len(out)-1]
	}
	if n := len(out); n > 0 && to.Unix()-out[n-1].End < 120 && s.cur.n > 0 && s.cur.lte {
		out[n-1].Open = true
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
