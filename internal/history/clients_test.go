package history

import (
	"testing"
	"time"
)

func TestClientsAddQuerySave(t *testing.T) {
	dir := t.TempDir()
	c := OpenClients(dir)
	now := time.Now().Truncate(time.Minute)
	c.Add(now.Add(-5*time.Minute), "aa", 100, 10, -60)
	c.Add(now.Add(-5*time.Minute+10*time.Second), "aa", 300, 30, -70)
	c.Add(now.Add(-4*time.Minute), "aa", 50, 5, 0) // wired sample: no signal
	c.Add(now, "bb", 1, 1, 0)
	_, _, step, pts := c.Query("aa", now.Add(time.Second), 1440)
	if step != 60 || len(pts) != 2 || pts[0].Rx != 200 || pts[0].Signal != -65 || pts[1].Signal != 0 {
		t.Fatalf("step %d pts %+v", step, pts)
	}
	c.Save()
	c2 := OpenClients(dir)
	_, _, _, pts = c2.Query("aa", now.Add(time.Second), 1440)
	if len(pts) != 1 { // only finished minutes are saved... the open one was flushed by the next Add
		// minute -5 finished when minute -4 started; minute -4 is still open at save time
		t.Fatalf("after reload %+v", pts)
	}
	c2.Tick(now.Add(48 * time.Hour))
	if _, _, _, pts = c2.Query("aa", now.Add(48*time.Hour), 1440); len(pts) != 0 {
		t.Fatal("old minutes should be dropped")
	}
}
