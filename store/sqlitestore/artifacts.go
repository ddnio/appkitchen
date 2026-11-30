package sqlitestore

import (
	"database/sql"
	"errors"
	"time"

	"appkitchen/store/cas"
)

// artifactTime is fixed-width so created_at compares correctly as text.
const artifactTime = "2006-01-02T15:04:05.000000000Z"

// Artifact reads an immutable built document by its build key.
func (s *Store) Artifact(hash string) (cas.Artifact, error) {
	return getArtifact(s.db, hash)
}

func getArtifact(q queryer, hash string) (cas.Artifact, error) {
	a := cas.Artifact{Hash: hash}
	var created string
	err := q.QueryRow("SELECT target, html_gzip, bytes, created_at, pinned FROM artifacts WHERE hash = ?", hash).
		Scan(&a.Target, &a.HTMLGzip, &a.Bytes, &created, &a.Pinned)
	if errors.Is(err, sql.ErrNoRows) {
		return a, cas.ErrNotFound
	}
	if err != nil {
		return a, err
	}
	a.CreatedAt, _ = time.Parse(artifactTime, created)
	return a, nil
}

// PutArtifact stores an artifact once. Pinning is sticky: a later unpinned write never unpins it.
func (s *Store) PutArtifact(a cas.Artifact) error {
	return putArtifact(s.db, a)
}

func putArtifact(q queryer, a cas.Artifact) error {
	if a.Hash == "" || len(a.HTMLGzip) == 0 {
		return errors.New("artifact 缺少 hash 或内容")
	}
	created := a.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err := q.Exec(`
		INSERT INTO artifacts(hash, target, html_gzip, bytes, created_at, pinned) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(hash) DO UPDATE SET pinned = MAX(artifacts.pinned, excluded.pinned)`,
		a.Hash, a.Target, a.HTMLGzip, a.Bytes, created.UTC().Format(artifactTime), a.Pinned)
	return err
}

// DeleteUnpinnedArtifacts removes preview/verify artifacts created before the cutoff.
// Pinned rows back publications and are kept forever.
func (s *Store) DeleteUnpinnedArtifacts(before time.Time) (int64, error) {
	result, err := s.db.Exec("DELETE FROM artifacts WHERE pinned = 0 AND created_at < ?", before.UTC().Format(artifactTime))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
