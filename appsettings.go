// Package appsettings provides simple key/value store functionality designed
// to be used for easily storing and recalling application runtime settings
package appsettings

import (
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"sync"
)

// DataTree is the host of key and branches of values.
//
// All methods are safe for concurrent use.
type DataTree interface {
	GetString(key string) (string, error)
	SetString(key string, val string)

	GetInt(key string) (int, error)
	SetInt(key string, val int)

	GetInt64(key string) (int64, error)
	SetInt64(key string, val int64)
	IncrInt64(key string) int64
	DecrInt64(key string) int64

	Delete(key string)
	DeleteTree(key string)
	GetTree(key string) DataTree

	HasTree(key string) bool
	HasLeaf(key string) bool

	// GetTrees returns a snapshot of the child trees by name. The map is a
	// copy and the trees in it are the live trees.
	GetTrees() map[string]DataTree
	// GetLeaves returns a snapshot of the leaves. The map is a copy, changing
	// it does not change the tree and later changes to the tree do not show up in it.
	GetLeaves() map[string]string
}

type tree struct {
	Branches map[string]*tree
	Leaves   map[string]string

	sync.Mutex
}

// AppSettings is the root most DataTree
type AppSettings struct {
	filename string
	pretty   bool

	storage StorageAdapter

	// persistMu serializes Persist so an older snapshot can not be written
	// over a newer one.
	persistMu sync.Mutex

	*tree
}

// Option sets an option of the passed AppSettings
type Option func(*AppSettings)

// OptionPrettyPrint configures AppSettings to pretty print the saved json
func OptionPrettyPrint(app *AppSettings) {
	app.pretty = true
}

// OptionStorageAdapter sets the storage adapter for the AppSettings
func OptionStorageAdapter(storage StorageAdapter) Option {
	return func(app *AppSettings) {
		app.storage = storage
	}
}

// NewAppSettings gets a new AppSettings struct
func NewAppSettings(dbFilename string, options ...Option) (*AppSettings, error) {
	a := &AppSettings{
		filename: dbFilename,
		pretty:   false,

		storage: NewFileSysPersister(),

		tree: &tree{
			Branches: make(map[string]*tree),
			Leaves:   make(map[string]string),
		},
	}

	for _, option := range options {
		option(a)
	}

	data, err := a.storage.Fetch(dbFilename)
	if errors.Is(err, ErrorEmptyFetch) {
		return a, nil
	} else if err != nil {
		return nil, err
	}

	err = json.Unmarshal(data, a)
	if err != nil {
		return nil, err
	}

	return a, nil
}

// ErrUndefinedKey is returned when the key requested from get is undefined.
var ErrUndefinedKey = errors.New("undefined key")

// GetString gets the give keys leaf as a string.
//
// Returns an ErrUndefinedKey if the key is not defined
func (a *tree) GetString(key string) (string, error) {
	a.Lock()
	defer a.Unlock()

	if _, ok := a.Leaves[key]; !ok {
		return "", ErrUndefinedKey
	}

	return a.Leaves[key], nil
}

// SetString sets the give key leaf as a string.
func (a *tree) SetString(key string, val string) {
	a.Lock()
	defer a.Unlock()

	a.Leaves[key] = val
}

// GetInt gets the give keys leaf as an int.
//
// Returns an ErrUndefinedKey if the key is not defined.
//
// Will return an error if ParseInt of the value of the leaf fails.
func (a *tree) GetInt(key string) (int, error) {
	str, err := a.GetString(key)
	if err != nil {
		return 0, err
	}

	i, err := strconv.Atoi(str)
	if err != nil {
		return 0, err
	}
	return i, nil
}

// SetInt sets the give key leaf as a int.
func (a *tree) SetInt(key string, val int) {
	a.Lock()
	defer a.Unlock()

	a.Leaves[key] = strconv.Itoa(val)
}

// GetInt64 gets the give keys leaf as an int64.
//
// Returns an ErrUndefinedKey if the key is not defined.
//
// Will return an error if ParseInt(...,10, 64) of the value of the leaf fails.
func (a *tree) GetInt64(key string) (int64, error) {
	str, err := a.GetString(key)
	if err != nil {
		return 0, err
	}

	i, err := strconv.ParseInt(str, 10, 64)
	if err != nil {
		return 0, err
	}
	return i, nil
}

// SetInt64 sets the give key leaf as a int64.
func (a *tree) SetInt64(key string, val int64) {
	a.Lock()
	defer a.Unlock()

	a.Leaves[key] = strconv.FormatInt(val, 10)
}

// IncrInt64 increments an int or int64 leaf and returns the new value as int64.
//
// If the key is undefined or non-integer, this will initialize it to 0 and increment it to 1.
// The read and the write are one atomic step, so concurrent calls never lose an update.
func (a *tree) IncrInt64(key string) int64 {
	return a.addInt64(key, 1)
}

// DecrInt64 decrements an int or int64 leaf and returns the new value as int64.
//
// If the key is undefined or non-integer, this will initialize it to 0 and decrement it to -1.
// The read and the write are one atomic step, so concurrent calls never lose an update.
func (a *tree) DecrInt64(key string) int64 {
	return a.addInt64(key, -1)
}

// addInt64 adds delta to the int64 leaf and returns the new value, reading and
// writing under a single lock. A leaf that is undefined or does not parse as
// an int64 counts as 0.
func (a *tree) addInt64(key string, delta int64) int64 {
	a.Lock()
	defer a.Unlock()

	v, err := strconv.ParseInt(a.Leaves[key], 10, 64)
	if err != nil {
		// ParseInt hands back a clamped value on out of range input, we want 0
		v = 0
	}

	v += delta
	a.Leaves[key] = strconv.FormatInt(v, 10)

	return v
}

// Delete removes the given leaf from the branch.
func (a *tree) Delete(key string) {
	a.Lock()
	defer a.Unlock()

	delete(a.Leaves, key)
}

// DeleteTree removes the given tree from the branch.
func (a *tree) DeleteTree(key string) {
	a.Lock()
	defer a.Unlock()

	delete(a.Branches, key)
}

// GetLeaves returns a snapshot of the leaves. The map is a copy, changing it
// does not change the tree and later changes to the tree do not show up in it.
func (a *tree) GetLeaves() map[string]string {
	a.Lock()
	defer a.Unlock()

	return maps.Clone(a.Leaves)
}

// GetTrees returns a snapshot of the child trees by name. The map is a copy
// and the trees in it are the live trees.
func (a *tree) GetTrees() map[string]DataTree {
	a.Lock()
	defer a.Unlock()

	out := make(map[string]DataTree, len(a.Branches))
	for k, b := range a.Branches {
		out[k] = b
	}

	return out
}

// GetTree fetches a tree for app setting storage
func (a *tree) GetTree(key string) DataTree {
	a.Lock()
	defer a.Unlock()

	if _, ok := a.Branches[key]; !ok {
		a.Branches[key] = &tree{
			Branches: make(map[string]*tree),
			Leaves:   make(map[string]string),
		}
	}

	return a.Branches[key]
}

// HasTree checks if the given key is defined as a tree
func (a *tree) HasTree(key string) bool {
	a.Lock()
	defer a.Unlock()

	_, ok := a.Branches[key]
	return ok
}

// HasLeaf checks if the given key is defined as a leaf value
func (a *tree) HasLeaf(key string) bool {
	a.Lock()
	defer a.Unlock()

	_, ok := a.Leaves[key]
	return ok
}

// snapshot returns a deep copy of the tree. Each node is copied while holding
// that node's lock, and no two node locks are ever held at once.
func (a *tree) snapshot() *tree {
	a.Lock()
	out := &tree{
		Branches: maps.Clone(a.Branches),
		Leaves:   maps.Clone(a.Leaves),
	}
	a.Unlock()

	// out.Branches is our own copy, replacing its values as we go is safe
	for name, child := range out.Branches {
		out.Branches[name] = child.snapshot()
	}

	return out
}

// Persist causes the current state of the app settings to be persisted.
//
// It is safe to call while other goroutines are using the tree. What is
// written is a copy taken as Persist runs, so a change made while it runs may
// or may not be included. Calls to Persist are serialized.
func (a *AppSettings) Persist() error {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()

	var err error
	var d1 []byte

	snap := a.tree.snapshot()

	if a.pretty {
		d1, err = json.MarshalIndent(snap, "", "\t")
	} else {
		d1, err = json.Marshal(snap)
	}
	if err != nil {
		return err
	}

	return a.storage.Persist(a.filename, d1)
}
