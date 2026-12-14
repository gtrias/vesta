package cookbook

import (
	"sync"
	"testing"
)

func TestLiveSwapIsSeenByLaterReads(t *testing.T) {
	a, b := &Catalog{}, &Catalog{}
	l := NewLive(a)
	if l.Current() != a {
		t.Fatal("Current is not the Catalog NewLive got")
	}
	l.Swap(b)
	if l.Current() != b {
		t.Fatal("Current is not the swapped-in Catalog")
	}
}

func TestLiveReadersSeeOneCatalogOrTheOther(t *testing.T) {
	a, b := &Catalog{}, &Catalog{}
	l := NewLive(a)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				if c := l.Current(); c != a && c != b {
					t.Error("Current returned neither Catalog")
					return
				}
			}
		}()
	}
	for i := range 1000 {
		if i%2 == 0 {
			l.Swap(b)
		} else {
			l.Swap(a)
		}
	}
	wg.Wait()
}
