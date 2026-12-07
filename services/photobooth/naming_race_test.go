package photobooth

import (
	"strings"
	"sync"
	"testing"
)

// NameKey is called from concurrent requests; it once shared one transform.Chain and panicked.
func TestNameKeyIsSafeForConcurrentUse(t *testing.T) {
	names := []string{"Soirée Gala d'Été", "Week-end d’intégration à Brest — édition spéciale ✨", "Noël", strings.Repeat("Événement ", 20)}
	want := make([]string, len(names))
	for i, n := range names {
		want[i] = NameKey(n)
	}
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := i % len(names)
				if got := NameKey(names[k]); got != want[k] {
					t.Errorf("NameKey(%q) = %q, want %q", names[k], got, want[k])
					return
				}
			}
		}()
	}
	wg.Wait()
	if want[0] != "soiree gala d'ete" {
		t.Fatalf("NameKey: %q", want[0])
	}
}
