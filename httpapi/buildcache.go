package httpapi

import (
	"container/list"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"sync"

	"appkitchen/harness"
	"appkitchen/store/cas"
)

// ArtifactStore persists built documents by build key (sqlitestore and memstore implement it).
type ArtifactStore interface {
	Artifact(hash string) (cas.Artifact, error)
	PutArtifact(cas.Artifact) error
}

// DefaultCacheBytes is the in-memory budget for compressed documents.
const DefaultCacheBytes = 64 << 20

// BuildCache resolves a build key through a byte-budgeted LRU, then the artifacts table, then a
// deduplicated build. Identical concurrent requests share one build: each waiter can give up on
// its own, and the build is canceled only when the last waiter leaves.
type BuildCache struct {
	store     ArtifactStore
	toolchain string
	budget    int64

	mu      sync.Mutex
	lru     *list.List // Front is most recent; values are *cacheEntry.
	entries map[string]*list.Element
	size    int64
	flights map[string]*flight
}

type cacheEntry struct{ artifact cas.Artifact }

type flight struct {
	key      string
	done     chan struct{}
	artifact cas.Artifact
	err      error
	waiters  int
	cancel   context.CancelFunc
}

// BuildFunc produces the final, injected HTML of a document.
type BuildFunc func(context.Context) ([]byte, error)

func NewBuildCache(store ArtifactStore, toolchainID string, budget int64) *BuildCache {
	if budget <= 0 {
		budget = DefaultCacheBytes
	}
	return &BuildCache{store: store, toolchain: toolchainID, budget: budget,
		lru: list.New(), entries: map[string]*list.Element{}, flights: map[string]*flight{}}
}

// ToolchainID is the fingerprint mixed into every build key.
func (c *BuildCache) ToolchainID() string { return c.toolchain }

// Key is the content address of one (engine, target, source) under the current toolchain.
func (c *BuildCache) Key(engine, target, sourceHash string) string {
	return cas.BuildKey(engine, c.toolchain, target, sourceHash)
}

// Lookup returns a cached or stored artifact without building.
func (c *BuildCache) Lookup(hash string) (cas.Artifact, error) {
	if a, ok := c.cached(hash); ok {
		return a, nil
	}
	if c.store == nil {
		return cas.Artifact{}, cas.ErrNotFound
	}
	a, err := c.store.Artifact(hash)
	if err == nil {
		c.remember(a)
	}
	return a, err
}

// Get returns the artifact for key, building it at most once across concurrent callers.
// persist stores a newly built artifact unpinned; publications pin theirs when they commit.
func (c *BuildCache) Get(ctx context.Context, key, target string, persist bool, build BuildFunc) (cas.Artifact, error) {
	c.mu.Lock()
	// Check the LRU under the same lock as the flights, so a build that just finished is reused.
	if element, ok := c.entries[key]; ok {
		c.lru.MoveToFront(element)
		a := element.Value.(*cacheEntry).artifact
		c.mu.Unlock()
		return a, nil
	}
	f := c.flights[key]
	if f == nil {
		buildCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{key: key, done: make(chan struct{}), cancel: cancel}
		c.flights[key] = f
		go c.fill(buildCtx, f, key, target, persist, build)
	}
	f.waiters++
	c.mu.Unlock()

	select {
	case <-f.done:
		c.leave(f)
		return f.artifact, f.err
	case <-ctx.Done():
		c.leave(f)
		return cas.Artifact{}, ctx.Err()
	}
}

func (c *BuildCache) leave(f *flight) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f.waiters--
	if f.waiters == 0 {
		// Nobody is waiting any more: stop the build (a no-op once it finished), and let the
		// next request start a fresh one instead of joining a canceled build.
		f.cancel()
		if c.flights[f.key] == f {
			delete(c.flights, f.key)
		}
	}
}

func (c *BuildCache) fill(ctx context.Context, f *flight, key, target string, persist bool, build BuildFunc) {
	defer f.cancel()
	defer func() {
		c.mu.Lock()
		if c.flights[key] == f {
			delete(c.flights, key)
		}
		c.mu.Unlock()
		close(f.done)
	}()
	if c.store != nil {
		if a, err := c.store.Artifact(key); err == nil {
			c.remember(a)
			f.artifact = a
			return
		} else if !errors.Is(err, cas.ErrNotFound) {
			f.err = err
			return
		}
	}
	html, err := build(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		f.err = err
		return
	}
	a, err := cas.New(key, target, html, false)
	if err != nil {
		f.err = err
		return
	}
	if persist && c.store != nil {
		if err := c.store.PutArtifact(a); err != nil {
			f.err = err
			return
		}
	}
	c.remember(a)
	f.artifact = a
}

func (c *BuildCache) cached(key string) (cas.Artifact, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.entries[key]; ok {
		c.lru.MoveToFront(element)
		return element.Value.(*cacheEntry).artifact, true
	}
	return cas.Artifact{}, false
}

// Remember records an artifact (for example one just pinned by a publication).
func (c *BuildCache) Remember(a cas.Artifact) { c.remember(a) }

func (c *BuildCache) remember(a cas.Artifact) {
	cost := int64(len(a.HTMLGzip))
	if cost > c.budget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.entries[a.Hash]; ok {
		entry := element.Value.(*cacheEntry)
		entry.artifact.Pinned = entry.artifact.Pinned || a.Pinned
		c.lru.MoveToFront(element)
		return
	}
	c.entries[a.Hash] = c.lru.PushFront(&cacheEntry{a})
	c.size += cost
	for c.size > c.budget {
		oldest := c.lru.Back()
		entry := oldest.Value.(*cacheEntry)
		c.lru.Remove(oldest)
		delete(c.entries, entry.artifact.Hash)
		c.size -= int64(len(entry.artifact.HTMLGzip))
	}
}

// Size reports the bytes held in memory.
func (c *BuildCache) Size() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size
}

// Evict drops every in-memory entry; stored artifacts are unaffected.
func (c *BuildCache) Evict() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lru.Init()
	c.entries = map[string]*list.Element{}
	c.size = 0
}

// assemblerVersion changes when the server-side document assembly changes.
const assemblerVersion = "atoms-doc/v1"

// ToolchainID fingerprints everything that shapes a built document: the runtime lockfile, kit and
// sidecar, the injected harness assets, the esbuild module version and the assembler.
// runtimeDir may be empty when React is unavailable.
func ToolchainID(runtimeDir string) (string, error) {
	fields := []string{assemblerVersion, esbuildVersion()}
	fields = append(fields, harness.Fingerprint()...)
	if runtimeDir != "" {
		for _, name := range []string{"package-lock.json", "tailwind-sidecar.mjs"} {
			raw, err := os.ReadFile(filepath.Join(runtimeDir, name))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
			fields = append(fields, name, string(raw))
		}
		kit := filepath.Join(runtimeDir, "kit")
		var paths []string
		err := filepath.WalkDir(kit, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.Type().IsRegular() {
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		sort.Strings(paths)
		for _, path := range paths {
			raw, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			rel, _ := filepath.Rel(kit, path)
			fields = append(fields, "kit/"+filepath.ToSlash(rel), string(raw))
		}
	}
	return cas.Digest(fields...)[:32], nil
}

func esbuildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/evanw/esbuild" {
				return "esbuild@" + dep.Version
			}
		}
	}
	return "esbuild@unknown"
}
