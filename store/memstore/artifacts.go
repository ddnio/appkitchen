package memstore

import (
	"sync"

	"appkitchen/store/cas"
)

// Artifacts mirrors the sqlitestore artifacts table in memory: content-addressed,
// immutable documents whose pinning is sticky.
type Artifacts struct {
	mu    sync.RWMutex
	items map[string]cas.Artifact
}

func NewArtifacts() *Artifacts { return &Artifacts{items: make(map[string]cas.Artifact)} }

func (a *Artifacts) Artifact(hash string) (cas.Artifact, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	item, ok := a.items[hash]
	if !ok {
		return cas.Artifact{}, cas.ErrNotFound
	}
	item.HTMLGzip = append([]byte(nil), item.HTMLGzip...)
	return item, nil
}

func (a *Artifacts) PutArtifact(item cas.Artifact) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if existing, ok := a.items[item.Hash]; ok {
		existing.Pinned = existing.Pinned || item.Pinned
		a.items[item.Hash] = existing
		return nil
	}
	item.HTMLGzip = append([]byte(nil), item.HTMLGzip...)
	a.items[item.Hash] = item
	return nil
}
