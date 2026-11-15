package gitfetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// Cache is the history fetched so far, one go-git object store per source in <root>/<source id>
// (directories 0700). PerSource and Total are thresholds for cleaning up, not hard quotas: after
// each use, and at startup (Prune), a source's store over PerSource is emptied and fetched anew as
// needed, and when all of them together pass Total, whole stores are removed, least recently used
// first (never one in use). While fetches run, the cache can be over them by what those fetches
// bring (each bounded by the step limit). Nothing of it is in the database: it is a cache, losing it costs
// only fetching again.
type Cache struct {
	root      string
	perSource int64
	total     int64

	mu    sync.Mutex
	locks map[int64]*sync.Mutex // one per source: its calls run one at a time
}

const (
	DefaultPerSource = 256 << 20
	DefaultTotal     = 2 << 30
)

// OpenCache uses root (created 0700 if missing).
func OpenCache(root string, perSource, total int64) (*Cache, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return &Cache{root: root, perSource: perSource, total: total, locks: make(map[int64]*sync.Mutex)}, nil
}

// Remove deletes a source's store: the source was deleted, or its URL changed.
func (c *Cache) Remove(id int64) error {
	return c.remove(strconv.FormatInt(id, 10), c.sourceLock(id))
}

// Prune deletes the stores of sources not in keep (at startup: sources deleted while the server
// was down) and anything else in root that is not a store.
func (c *Cache) Prune(keep []int64) error {
	kept := make(map[int64]bool, len(keep))
	for _, id := range keep {
		kept[id] = true
	}
	entries, err := os.ReadDir(c.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		id, err := strconv.ParseInt(name, 10, 64)
		isStore := err == nil && name[0] >= '0' && name[0] <= '9'
		if isStore && entry.IsDir() && kept[id] {
			continue
		}
		var lock *sync.Mutex
		if isStore {
			lock = c.sourceLock(id)
		}
		if err := c.remove(name, lock); err != nil {
			return err
		}
	}
	// What a crash left over the limits goes now, not at the next fetch: a store over its own limit
	// is emptied, then the least recently used until the total fits.
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, err = os.ReadDir(c.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		dir := filepath.Join(c.root, entry.Name())
		if size, err := directorySize(dir); err == nil && size > c.perSource {
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
		}
	}
	return c.trim()
}

func (c *Cache) sourceLock(id int64) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	lock := c.locks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		c.locks[id] = lock
	}
	return lock
}

// use runs fn on a source's store, holding its lock; dir is the store's directory. Waiting for the
// lock ends with ctx: ErrBusy.
func (c *Cache) use(ctx context.Context, src Source, fn func(store *filesystem.Storage, dir string) error) (err error) {
	store, dir, release, err := c.open(ctx, src)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	return fn(store, dir)
}

// addressFile, in a store, holds the digest of the address its objects came from.
const addressFile = ".address"

func dirExists(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// ErrBusy: another request is reading the source's history and this one gave up waiting.
var ErrBusy = errors.New("another request is reading this source's history")

// lockCtx takes a source's lock, giving up with ctx.
func lockCtx(ctx context.Context, l *sync.Mutex) error {
	for !l.TryLock() {
		select {
		case <-ctx.Done():
			return ErrBusy
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

func (c *Cache) remove(name string, lock *sync.Mutex) error {
	if lock != nil {
		lock.Lock()
		defer lock.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return os.RemoveAll(filepath.Join(c.root, name))
}

// open holds the source lock until release closes the store and enforces both limits.
func (c *Cache) open(ctx context.Context, src Source) (*filesystem.Storage, string, func() error, error) {
	id := src.ID
	lock := c.sourceLock(id)
	if err := lockCtx(ctx, lock); err != nil {
		return nil, "", nil, err
	}
	dir := filepath.Join(c.root, strconv.FormatInt(id, 10))
	// A store holds the objects of one address. A request that read the source before it moved (or
	// one for the new address, after such a request) finds the other address's objects here: they
	// are dropped, so nothing fetched from one server answers for another.
	sum := sha256.Sum256([]byte(src.URL))
	want := hex.EncodeToString(sum[:])
	if have, err := os.ReadFile(filepath.Join(dir, addressFile)); (err == nil && string(have) != want) || (errors.Is(err, os.ErrNotExist) && dirExists(dir)) {
		if err := os.RemoveAll(dir); err != nil {
			lock.Unlock()
			return nil, "", nil, err
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		lock.Unlock()
		return nil, "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, addressFile), []byte(want), 0600); err != nil {
		lock.Unlock()
		return nil, "", nil, err
	}
	used := filepath.Join(dir, ".used")
	file, err := os.OpenFile(used, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		lock.Unlock()
		return nil, "", nil, err
	}
	now := time.Now()
	if err := errors.Join(file.Close(), os.Chtimes(used, now, now)); err != nil {
		lock.Unlock()
		return nil, "", nil, err
	}
	store := filesystem.NewStorage(osfs.New(dir), cache.NewObjectLRUDefault())
	return store, dir, func() error {
		err := store.Close()
		c.mu.Lock()
		defer c.mu.Unlock()
		size, sizeErr := directorySize(dir)
		if sizeErr == nil && size > c.perSource {
			err = errors.Join(err, os.RemoveAll(dir))
		}
		lock.Unlock()
		return errors.Join(err, sizeErr, c.trim())
	}, nil
}

// trim runs under mu; TryLock skips stores that are still being read or written.
func (c *Cache) trim() error {
	entries, err := os.ReadDir(c.root)
	if err != nil {
		return err
	}
	type storeSize struct {
		name string
		size int64
		used time.Time
	}
	var stores []storeSize
	var total int64
	for _, entry := range entries {
		dir := filepath.Join(c.root, entry.Name())
		size, err := directorySize(dir)
		if err != nil {
			return err
		}
		item := storeSize{name: entry.Name(), size: size}
		if entry.IsDir() {
			used, err := os.Stat(filepath.Join(dir, ".used"))
			if err == nil {
				item.used = used.ModTime()
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		stores = append(stores, item)
		total += size
	}
	sort.Slice(stores, func(i, j int) bool { return stores[i].used.Before(stores[j].used) })
	for _, store := range stores {
		if total <= c.total {
			break
		}
		var lock *sync.Mutex
		if id, err := strconv.ParseInt(store.name, 10, 64); err == nil {
			lock = c.locks[id]
		}
		if lock != nil && !lock.TryLock() {
			continue
		}
		err := os.RemoveAll(filepath.Join(c.root, store.name))
		if lock != nil {
			lock.Unlock()
		}
		if err != nil {
			return err
		}
		total -= store.size
	}
	return nil
}

func directorySize(dir string) (int64, error) {
	var size int64
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		// Another source may finish a pack while its size is being counted.
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			info, err := entry.Info()
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			size += info.Size()
		}
		return nil
	})
	return size, err
}
