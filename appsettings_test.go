package appsettings_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/donatj/appsettings"
)

// memAdapter is an in-memory StorageAdapter.
type memAdapter struct {
	mu   sync.Mutex
	data []byte
}

func (m *memAdapter) Fetch(string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.data == nil {
		return []byte("{}"), appsettings.ErrorEmptyFetch
	}

	return append([]byte(nil), m.data...), nil
}

func (m *memAdapter) Persist(_ string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.data = append([]byte(nil), data...)

	return nil
}

func newTestSettings(t *testing.T, mem *memAdapter, opts ...appsettings.Option) *appsettings.AppSettings {
	t.Helper()

	opts = append(opts, appsettings.OptionStorageAdapter(mem))
	set, err := appsettings.NewAppSettings("test.json", opts...)
	if err != nil {
		t.Fatal(err)
	}

	return set
}

// The on-disk format must not change, existing files have to keep loading.
func TestPersistFormat(t *testing.T) {
	mem := &memAdapter{}
	set := newTestSettings(t, mem)

	set.SetString("a", "1")
	set.GetTree("b").SetString("k", "v")
	set.GetTree("b").GetTree("c")

	if err := set.Persist(); err != nil {
		t.Fatal(err)
	}

	want := `{"Branches":{"b":{"Branches":{"c":{"Branches":{},"Leaves":{}}},"Leaves":{"k":"v"}}},"Leaves":{"a":"1"}}`
	if got := string(mem.data); got != want {
		t.Errorf("persisted JSON:\n got %s\nwant %s", got, want)
	}

	pretty := &memAdapter{}
	ps := newTestSettings(t, pretty, appsettings.OptionPrettyPrint)
	ps.GetTree("b").SetString("k", "v")
	if err := ps.Persist(); err != nil {
		t.Fatal(err)
	}

	wantPretty := "{\n\t\"Branches\": {\n\t\t\"b\": {\n\t\t\t\"Branches\": {},\n\t\t\t\"Leaves\": {\n\t\t\t\t\"k\": \"v\"\n\t\t\t}\n\t\t}\n\t},\n\t\"Leaves\": {}\n}"
	if got := string(pretty.data); got != wantPretty {
		t.Errorf("pretty persisted JSON:\n got %q\nwant %q", got, wantPretty)
	}
}

func TestPersistRoundTrip(t *testing.T) {
	mem := &memAdapter{}
	set := newTestSettings(t, mem)

	set.SetInt("n", 42)
	set.GetTree("b").GetTree("c").SetString("deep", "value")
	if err := set.Persist(); err != nil {
		t.Fatal(err)
	}

	reloaded := newTestSettings(t, mem)

	if n, err := reloaded.GetInt("n"); err != nil || n != 42 {
		t.Errorf("GetInt(n) = %d, %v; want 42, nil", n, err)
	}
	if v, err := reloaded.GetTree("b").GetTree("c").GetString("deep"); err != nil || v != "value" {
		t.Errorf("GetString(deep) = %q, %v; want value, nil", v, err)
	}
}

// GetLeaves and GetTrees hand back snapshots, not the live backing maps.
func TestGetLeavesAndGetTreesAreSnapshots(t *testing.T) {
	set := newTestSettings(t, &memAdapter{})
	tree := set.GetTree("t")
	tree.SetString("a", "1")
	tree.GetTree("child")

	leaves := tree.GetLeaves()
	trees := tree.GetTrees()

	// later changes to the tree do not show up in an earlier snapshot
	tree.SetString("b", "2")
	tree.GetTree("later")
	if _, ok := leaves["b"]; ok {
		t.Error("GetLeaves() snapshot saw a leaf added afterwards")
	}
	if _, ok := trees["later"]; ok {
		t.Error("GetTrees() snapshot saw a tree added afterwards")
	}

	// changing a returned map does not change the tree
	leaves["injected"] = "x"
	delete(leaves, "a")
	if tree.HasLeaf("injected") {
		t.Error("writing to the GetLeaves() result changed the tree")
	}
	if !tree.HasLeaf("a") {
		t.Error("deleting from the GetLeaves() result changed the tree")
	}
	delete(trees, "child")
	if !tree.HasTree("child") {
		t.Error("deleting from the GetTrees() result changed the tree")
	}

	// the trees in the snapshot are still the live trees
	trees = tree.GetTrees()
	trees["child"].SetString("k", "v")
	if v, err := tree.GetTree("child").GetString("k"); err != nil || v != "v" {
		t.Errorf("tree from GetTrees() is not live: %q, %v", v, err)
	}
}

// Meant to be run with -race. Without the fix this reports data races, and
// usually dies with "fatal error: concurrent map iteration and map write".
func TestConcurrentUse(t *testing.T) {
	set := newTestSettings(t, &memAdapter{})
	shared := set.GetTree("shared")

	const workers = 4
	const rounds = 300

	var wg sync.WaitGroup
	run := func(f func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				f(i)
			}
		}()
	}

	for w := 0; w < workers; w++ {
		run(func(i int) { // writers
			key := fmt.Sprintf("k%d", i%25)
			shared.SetString(key, "v")
			shared.IncrInt64("n")
			shared.Delete(key)
		})
		run(func(i int) { // iterating the leaves
			for range shared.GetLeaves() {
			}
		})
		run(func(i int) { // creating and iterating trees
			set.GetTree(fmt.Sprintf("t%d", i%25)).SetString("x", "y")
			for range set.GetTrees() {
			}
			set.DeleteTree(fmt.Sprintf("t%d", (i+7)%25))
		})
		run(func(i int) { // persisting everything
			if err := set.Persist(); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()
}

// Pins what IncrInt64 and DecrInt64 do with a missing or unusable value.
func TestIncrDecrInt64Semantics(t *testing.T) {
	set := newTestSettings(t, &memAdapter{})

	steps := []struct {
		name string
		do   func() int64
		want int64
	}{
		{"incr undefined", func() int64 { return set.IncrInt64("a") }, 1},
		{"incr again", func() int64 { return set.IncrInt64("a") }, 2},
		{"decr", func() int64 { return set.DecrInt64("a") }, 1},
		{"decr undefined", func() int64 { return set.DecrInt64("undefined") }, -1},
		{"incr non-integer", func() int64 {
			set.SetString("text", "not a number")
			return set.IncrInt64("text")
		}, 1},
		{"incr out of range", func() int64 {
			set.SetString("big", "99999999999999999999")
			return set.IncrInt64("big")
		}, 1},
	}
	for _, s := range steps {
		if got := s.do(); got != s.want {
			t.Errorf("%s = %d, want %d", s.name, got, s.want)
		}
	}

	if v, err := set.GetInt64("a"); err != nil || v != 1 {
		t.Errorf("GetInt64(a) = %d, %v; want 1, nil", v, err)
	}
}

// IncrInt64 and DecrInt64 must not lose updates when called concurrently.
func TestIncrDecrInt64AreAtomic(t *testing.T) {
	set := newTestSettings(t, &memAdapter{})
	tree := set.GetTree("counters")

	const workers = 8
	const rounds = 1000

	// every increment must return a value no other increment returned
	results := make([][]int64, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				results[w] = append(results[w], tree.IncrInt64("n"))
			}
		}(w)
	}
	wg.Wait()

	seen := make(map[int64]bool, workers*rounds)
	for _, rs := range results {
		for _, v := range rs {
			if seen[v] {
				t.Fatalf("IncrInt64 returned %d twice, an increment was lost", v)
			}
			seen[v] = true
		}
	}
	if got, err := tree.GetInt64("n"); err != nil || got != workers*rounds {
		t.Fatalf("after %d increments the value is %d, %v", workers*rounds, got, err)
	}

	// and back down to zero
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				tree.DecrInt64("n")
			}
		}()
	}
	wg.Wait()

	if got, err := tree.GetInt64("n"); err != nil || got != 0 {
		t.Errorf("after the same number of decrements the value is %d, %v; want 0", got, err)
	}
}
