package httpapi

import (
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"appkitchen/engine"
	"appkitchen/harness"
	"appkitchen/store/cas"
	"appkitchen/store/sqlitestore"
)

//go:embed published.html
var publishedHTML string

var publishedPage = template.Must(template.New("published").Parse(publishedHTML))

// publishedDetail serves public read-only metadata for a live published app.
func (p *platform) publishedDetail(w http.ResponseWriter, r *http.Request) {
	project, err := p.Store.PublishedProject(r.PathValue("slug"))
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"project": project.ProjectSummary})
}

// publishedApp serves the shell page; the app itself loads from /app/{slug}/doc.
func (p *platform) publishedApp(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	doc, artifact, err := p.livePublication(r.Context(), slug, nil)
	if err != nil {
		publicationFailure(w, doc, err)
		return
	}
	summary := strings.TrimSpace(doc.Summary)
	if summary == "" {
		summary = doc.Name + " — 由 AppKitchen 构建"
	}
	escapedSlug := url.PathEscape(slug)
	canonicalURL := ""
	ogImageURL := "/app/" + escapedSlug + "/screenshot"
	if p.PublicBaseURL != "" {
		canonicalURL = p.PublicBaseURL + "/app/" + escapedSlug
		ogImageURL = p.PublicBaseURL + ogImageURL
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_ = publishedPage.Execute(w, struct {
		Name, Summary, CanonicalURL, OGImageURL, DocURL, ID, AppID string
		Embedded                                                   bool
	}{
		Name:         doc.Name,
		Summary:      summary,
		CanonicalURL: canonicalURL,
		OGImageURL:   ogImageURL,
		DocURL:       "/app/" + escapedSlug + "/doc?h=" + url.QueryEscape(artifact.Hash),
		ID:           doc.ProjectID,
		AppID:        "live_" + slug,
		Embedded:     r.URL.Query().Get("embed") == "1",
	})
}

// publishedDoc serves the pinned artifact after checking the publication is still live.
func (p *platform) publishedDoc(w http.ResponseWriter, r *http.Request) {
	const cacheControl = "public, no-cache"
	w.Header().Set("Cache-Control", cacheControl)
	query := r.URL.Query()
	var expectedHash *string
	if query.Has("h") {
		hash := query.Get("h")
		expectedHash = &hash
	}
	doc, artifact, err := p.livePublication(r.Context(), r.PathValue("slug"), expectedHash)
	if err != nil {
		publicationFailure(w, doc, err)
		return
	}
	serveArtifact(w, r, artifact, cacheControl)
}

// publishedScreenshot serves the desktop screenshot of the currently published version.
func (p *platform) publishedScreenshot(w http.ResponseWriter, r *http.Request) {
	doc, err := p.Store.PublishedDocument(r.PathValue("slug"))
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	png, err := p.Store.VersionScreenshot(doc.ProjectID, doc.VersionN, sqlitestore.DesktopViewport)
	if errors.Is(err, engine.ErrNotFound) {
		failure(w, http.StatusNotFound, "该版本没有截图")
		return
	}
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, no-cache")
	_, _ = w.Write(png)
}

func publicationFailure(w http.ResponseWriter, doc sqlitestore.PublishedDocument, err error) {
	var failed *buildError
	switch {
	case errors.Is(err, errCompilerUnavailable):
		compilerUnavailable(w)
	case errors.As(err, &failed):
		slog.Warn("publish compilation failed", "project_id", doc.ProjectID, "version", doc.VersionN, "error", err)
		failure(w, 500, "发布编译失败: "+failed.Error())
	case errors.Is(err, cas.ErrNotFound):
		slog.Error("published artifact missing", "project_id", doc.ProjectID, "hash", doc.Hash)
		failure(w, 500, "已发布的产物丢失")
	default:
		platformResponse(w, 200, nil, err)
	}
}

// livePublication resolves a slug to its pinned artifact. Publications made before artifacts
// existed are built once from their stored source and pinned in place, fenced by the revision.
func (p *platform) livePublication(ctx context.Context, slug string, expectedHash *string) (sqlitestore.PublishedDocument, cas.Artifact, error) {
	for attempt := 0; ; attempt++ {
		doc, err := p.Store.PublishedDocument(slug)
		if err != nil {
			return doc, cas.Artifact{}, err
		}
		if expectedHash != nil && (*expectedHash == "" || *expectedHash != doc.Hash) {
			return doc, cas.Artifact{}, engine.ErrNotFound
		}
		if doc.Hash != "" {
			artifact, err := p.cache.Lookup(doc.Hash)
			return doc, artifact, err
		}
		artifact, err := p.legacyArtifact(ctx, doc)
		if err != nil {
			return doc, artifact, err
		}
		err = p.Store.PinLegacyPublication(doc.ProjectID, doc.VersionN, doc.Revision, artifact)
		if errors.Is(err, sqlitestore.ErrPublicationConflict) && attempt == 0 {
			continue // Published or unpublished meanwhile: resolve again.
		}
		if err == nil {
			artifact.Pinned = true
			p.cache.Remember(artifact)
		}
		return doc, artifact, err
	}
}

func (p *platform) legacyArtifact(ctx context.Context, doc sqlitestore.PublishedDocument) (cas.Artifact, error) {
	legacy := doc.Legacy
	if legacy.PublishCode == "" {
		if doc.Engine == engine.EngineReact && p.Compiler == nil {
			return cas.Artifact{}, errCompilerUnavailable
		}
		return p.publishArtifact(ctx, doc.Engine, legacy.Source)
	}
	// A production build cached by the pre-artifact publish path.
	key := p.cache.Key(doc.Engine, "legacy-"+cas.TargetPublish, cas.Digest(legacy.PublishCode))
	return p.cache.Get(ctx, key, cas.TargetPublish, false, func(context.Context) ([]byte, error) {
		html, err := harness.InjectPublish(legacy.PublishCode, doc.Engine)
		return []byte(html), err
	})
}
