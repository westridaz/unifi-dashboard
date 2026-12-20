package history

import (
	"compress/gzip"
	"encoding/gob"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Clients keeps 24 hours of per-minute traffic and signal for every client,
// in memory, saved to dir/clients.gob.gz now and then and on shutdown.
// 150 clients × 1440 minutes is a few MB at most.
type Clients struct {
	path string
	mu   sync.Mutex
	by   map[string]*clientRing
	last time.Time // last save
}

type clientRing struct {
	Mins []ClientMinute
	cur  ClientMinute
	n    int
	sig  int
	sigN int
}

// ClientMinute is one minute of one client.
type ClientMinute struct {
	T      int64   `json:"t"`
	Rx, Tx float64 // bits/s, averaged
	Signal int8    // dBm, 0: wired or unknown
}

// ClientPoint is what the chart gets.
type ClientPoint struct {
	T      int64   `json:"t"`
	Rx     float64 `json:"rx"`
	Tx     float64 `json:"tx"`
	Signal int     `json:"signal,omitempty"`
}

const clientWindow = 24 * time.Hour

func OpenClients(dir string) *Clients {
	c := &Clients{path: filepath.Join(dir, "clients.gob.gz"), by: map[string]*clientRing{}, last: time.Now()}
	if f, err := os.Open(c.path); err == nil {
		defer f.Close()
		if zr, err := gzip.NewReader(f); err == nil {
			var saved map[string][]ClientMinute
			if gob.NewDecoder(zr).Decode(&saved) == nil {
				cut := time.Now().Add(-clientWindow).Unix()
				for mac, ms := range saved {
					i := sort.Search(len(ms), func(i int) bool { return ms[i].T >= cut })
					if i < len(ms) {
						c.by[mac] = &clientRing{Mins: ms[i:]}
					}
				}
			}
		}
	}
	return c
}

// Add records one poll for one client.
func (c *Clients) Add(at time.Time, mac string, rx, tx float64, signal int) {
	if c == nil || mac == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.by[mac]
	if r == nil {
		r = &clientRing{}
		c.by[mac] = r
	}
	m := at.Unix() / 60 * 60
	if r.n > 0 && r.cur.T != m {
		r.flush()
	}
	if r.n == 0 {
		r.cur = ClientMinute{T: m}
	}
	r.n++
	r.cur.Rx += rx
	r.cur.Tx += tx
	if signal != 0 {
		r.sig += signal
		r.sigN++
	}
}

func (r *clientRing) flush() {
	if r.n == 0 {
		return
	}
	m := r.cur
	m.Rx /= float64(r.n)
	m.Tx /= float64(r.n)
	if r.sigN > 0 {
		m.Signal = int8(r.sig / r.sigN)
	}
	r.Mins = append(r.Mins, m)
	r.n, r.sig, r.sigN = 0, 0, 0
}

// Tick drops old minutes and forgotten clients, and saves every 10 minutes.
func (c *Clients) Tick(now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	cut := now.Add(-clientWindow).Unix()
	for mac, r := range c.by {
		i := sort.Search(len(r.Mins), func(i int) bool { return r.Mins[i].T >= cut })
		if i > 0 {
			r.Mins = append([]ClientMinute(nil), r.Mins[i:]...)
		}
		if len(r.Mins) == 0 && (r.n == 0 || r.cur.T < cut) {
			delete(c.by, mac)
		}
	}
	due := now.Sub(c.last) >= 10*time.Minute
	c.mu.Unlock()
	if due {
		c.Save()
	}
}

func (c *Clients) Save() {
	if c == nil {
		return
	}
	c.mu.Lock()
	snap := make(map[string][]ClientMinute, len(c.by))
	for mac, r := range c.by {
		snap[mac] = append([]ClientMinute(nil), r.Mins...)
	}
	c.last = time.Now()
	c.mu.Unlock()
	tmp := c.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	zw := gzip.NewWriter(f)
	err = gob.NewEncoder(zw).Encode(snap)
	if zw.Close() != nil || f.Close() != nil || err != nil {
		os.Remove(tmp)
		return
	}
	os.Rename(tmp, c.path)
}

// Query returns the client's last 24 h in at most n buckets.
func (c *Clients) Query(mac string, now time.Time, n int) (from, to, step int64, pts []ClientPoint) {
	to = now.Unix()
	from = now.Add(-clientWindow).Unix()
	step = max(60, ((to-from)/int64(max(1, n))+59)/60*60)
	if c == nil {
		return
	}
	c.mu.Lock()
	r := c.by[mac]
	var ms []ClientMinute
	if r != nil {
		ms = append(ms, r.Mins...)
		if r.n > 0 {
			cp := *r
			cp.Mins = nil
			cp.flush()
			ms = append(ms, cp.Mins...)
		}
	}
	c.mu.Unlock()
	var b ClientPoint
	cnt, sigN, sig := 0, 0, 0
	out := func() {
		if cnt > 0 {
			b.Rx /= float64(cnt)
			b.Tx /= float64(cnt)
			if sigN > 0 {
				b.Signal = sig / sigN
			}
			pts = append(pts, b)
		}
		cnt, sigN, sig = 0, 0, 0
	}
	for _, m := range ms {
		if m.T < from {
			continue
		}
		bt := from + (m.T-from)/step*step
		if cnt > 0 && bt != b.T {
			out()
		}
		if cnt == 0 {
			b = ClientPoint{T: bt}
		}
		cnt++
		b.Rx += m.Rx
		b.Tx += m.Tx
		if m.Signal != 0 {
			sig += int(m.Signal)
			sigN++
		}
	}
	out()
	return
}
