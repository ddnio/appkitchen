package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/engine/design"
	"appkitchen/harness"
	"appkitchen/store/cas"
	"appkitchen/store/seeddata"
	"appkitchen/store/sqlitestore"
)

// DocCSP is sent with every URL-served app document. Generated code may not open network
// connections; the sandbox directive keeps the document in an opaque origin even when it is
// opened directly instead of inside a sandboxed iframe.
const (
	DocCSP       = "default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; img-src https: data: blob:; media-src data: blob:; worker-src blob:; font-src data:; connect-src 'none'"
	docSandbox   = "sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-pointer-lock allow-downloads allow-modals"
	docTicketTTL = 5 * time.Minute
)

var errCompilerUnavailable = errors.New("React 编译器不可用")

// buildError is a compile failure of the app source, as opposed to an infrastructure error.
type buildError struct{ error }

func themeBuildInputs(eng string, src sqlitestore.VersionSource) (sourceHash, extraCSS string) {
	sourceHash = src.SourceHash
	if eng == engine.EngineReact && src.Theme != nil {
		extraCSS = design.RenderExtraCSS(src.Theme)
		if extraCSS != "" {
			sourceHash = cas.Digest(src.SourceHash, "theme", extraCSS)
		}
	}
	return sourceHash, extraCSS
}

// previewArtifact returns the preview document (bridge + probe) of a version.
func (p *platform) previewArtifact(ctx context.Context, eng string, src sqlitestore.VersionSource) (cas.Artifact, error) {
	sourceHash, extraCSS := themeBuildInputs(eng, src)
	key := p.cache.Key(eng, cas.TargetPreview, sourceHash)
	return p.cache.Get(ctx, key, cas.TargetPreview, true, func(ctx context.Context) ([]byte, error) {
		html := src.Code
		if eng == engine.EngineReact && len(src.Files) > 0 {
			out, err := p.compile(ctx, src.Files, extraCSS, bundle.ModeVerify)
			if err != nil {
				return nil, err
			}
			html = out
		}
		injected, _, _, _, err := harness.InjectFor(html, eng)
		return []byte(injected), sourceError(err)
	})
}

// publishArtifact builds the production document (bridge only). Publications pin it on commit.
func (p *platform) publishArtifact(ctx context.Context, eng string, src sqlitestore.VersionSource) (cas.Artifact, error) {
	sourceHash, extraCSS := themeBuildInputs(eng, src)
	key := p.cache.Key(eng, cas.TargetPublish, sourceHash)
	return p.cache.Get(ctx, key, cas.TargetPublish, false, func(ctx context.Context) ([]byte, error) {
		html, err := p.productionHTML(ctx, eng, src, extraCSS)
		if err != nil {
			return nil, err
		}
		injected, err := harness.InjectPublish(html, eng)
		return []byte(injected), sourceError(err)
	})
}

func (p *platform) exportArtifact(ctx context.Context, appID, eng string, src sqlitestore.VersionSource, seed map[string][]engine.Record) (cas.Artifact, error) {
	seedJSON, err := json.Marshal(seed)
	if err != nil {
		return cas.Artifact{}, err
	}
	sourceHash, extraCSS := themeBuildInputs(eng, src)
	key := p.cache.Key(eng, cas.TargetExport, cas.Digest(sourceHash, appID, string(seedJSON)))
	return p.cache.Get(ctx, key, cas.TargetExport, false, func(ctx context.Context) ([]byte, error) {
		rows, err := seeddata.Prepare(seed, func(collection string, index int) (string, error) {
			return "r_" + cas.Digest(appID, collection, strconv.Itoa(index))[:12], nil
		})
		if err != nil {
			return nil, sourceError(err)
		}
		html, err := p.productionHTML(ctx, eng, src, extraCSS)
		if err != nil {
			return nil, err
		}
		injected, err := harness.InjectExport(html, eng, appID, rows)
		return []byte(injected), sourceError(err)
	})
}

func (p *platform) productionHTML(ctx context.Context, eng string, src sqlitestore.VersionSource, extraCSS string) (string, error) {
	if eng != engine.EngineReact {
		return src.Code, nil
	}
	if len(src.Files) == 0 {
		return "", &buildError{errors.New("该 React 版本没有源码文件")}
	}
	return p.compile(ctx, src.Files, extraCSS, bundle.ModePublish)
}

// sourceError marks an injection failure (for example a document without <html>) as a source problem.
func sourceError(err error) error {
	if err != nil {
		return &buildError{err}
	}
	return nil
}

func (p *platform) compile(ctx context.Context, files map[string]string, extraCSS string, mode bundle.Mode) (string, error) {
	if p.Compiler == nil {
		return "", errCompilerUnavailable
	}
	out, err := p.Compiler.Build(ctx, bundle.BuildInput{Files: files, ExtraCSS: extraCSS, Mode: mode})
	if err == nil && (out == nil || out.HTML == "") {
		err = errors.New("编译器未返回 HTML")
	}
	if err != nil {
		if ctx.Err() == nil {
			err = &buildError{err}
		}
		return "", err
	}
	return out.HTML, nil
}

type docTicketClaims struct {
	ProjectID string `json:"project_id"`
	Version   int    `json:"version"`
	Expires   int64  `json:"exp"`
}

func (p *platform) docTicketMAC(payload string) []byte {
	mac := hmac.New(sha256.New, p.docSecret[:])
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (p *platform) mintDocTicket(claims docTicketClaims) string {
	raw, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(p.docTicketMAC(payload))
}

func (p *platform) validDocTicket(ticket, id string, n int) bool {
	payload, signature, ok := strings.Cut(ticket, ".")
	if !ok {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(sig, p.docTicketMAC(payload)) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var claims docTicketClaims
	return err == nil && json.Unmarshal(raw, &claims) == nil &&
		claims.ProjectID == id && claims.Version == n && time.Now().Unix() < claims.Expires
}

func (p *platform) docTicket(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	project, err := p.ownedProject(r.PathValue("id"), who)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	n, ok := versionNumber(w, r)
	if !ok {
		return
	}
	if _, err := p.Store.VersionSource(project.ID, n); err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	ticket := p.mintDocTicket(docTicketClaims{project.ID, n, time.Now().Add(docTicketTTL).Unix()})
	docURL := fmt.Sprintf("/api/projects/%s/versions/%d/doc?target=preview&ticket=%s", url.PathEscape(project.ID), n, ticket)
	send(w, 200, map[string]any{"ticket": ticket, "doc_url": docURL, "expires_in": int(docTicketTTL / time.Second)})
}

// doc serves owner previews and standalone exports of immutable versions.
func (p *platform) doc(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Has("owner") {
		failure(w, 403, "预览文档不接受 owner 查询参数")
		return
	}
	n, ok := versionNumber(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	target := query.Get("target")
	var project sqlitestore.Project
	var err error
	if target != cas.TargetExport && query.Has("ticket") {
		if !p.validDocTicket(query.Get("ticket"), id, n) {
			failure(w, 403, "预览票据无效或已过期")
			return
		}
		project, err = p.Store.Project(id)
	} else {
		who, _ := p.actor(r)
		project, err = p.ownedProject(id, who)
	}
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	if target != "" && target != cas.TargetPreview && target != cas.TargetExport {
		failure(w, 400, "target 必须为 preview 或 export")
		return
	}
	src, err := p.Store.VersionSource(project.ID, n)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	if target == cas.TargetExport {
		seed, err := p.Store.VersionSeed(project.ID, n)
		if err != nil {
			platformResponse(w, 200, nil, err)
			return
		}
		a, err := p.exportArtifact(r.Context(), project.ID, project.Engine, src, seed)
		if err != nil {
			docFailure(w, err)
			return
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-v%d.html\"", project.ID, n))
		serveArtifact(w, r, a, "private, no-store")
		return
	}
	a, err := p.previewArtifact(r.Context(), project.Engine, src)
	if err != nil {
		docFailure(w, err)
		return
	}
	serveArtifact(w, r, a, "private, no-cache")
}

func docFailure(w http.ResponseWriter, err error) {
	var failed *buildError
	switch {
	case errors.Is(err, errCompilerUnavailable):
		compilerUnavailable(w)
	case errors.As(err, &failed):
		// A readable page inside the preview iframe instead of raw JSON, plus a postMessage
		// signal so the parent workspace immediately surfaces the structured one-click repair UI.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", DocCSP+"; "+docSandbox)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusUnprocessableEntity)
		msgJSON, _ := json.Marshal(failed.Error())
		safeJSON := strings.ReplaceAll(string(msgJSON), "</", `<\/`)
		fmt.Fprintf(w, "<!doctype html><meta charset=\"utf-8\"><title>编译失败</title><pre>预览编译失败：%s</pre><script>try{parent.postMessage({ch:\"atoms-probe\",t:\"compile_error\",msg:%s},\"*\")}catch(e){}</script>",
			htmlEscaper.Replace(failed.Error()), safeJSON)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		failure(w, http.StatusServiceUnavailable, "预览构建已取消")
	default:
		failure(w, 500, "预览构建失败")
	}
}

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func etagMatches(r *http.Request, hash string) bool {
	want := `"` + hash + `"`
	for _, tag := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		tag = strings.TrimSpace(tag)
		if tag == want || tag == "W/"+want || tag == "*" {
			return true
		}
	}
	return false
}

func docHeaders(w http.ResponseWriter, hash, cacheControl string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("ETag", `"`+hash+`"`)
	h.Set("Cache-Control", cacheControl)
	h.Set("Content-Security-Policy", DocCSP+"; "+docSandbox)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Add("Vary", "Accept-Encoding")
}

// serveArtifact writes the stored gzip bytes as-is to clients that accept gzip.
func serveArtifact(w http.ResponseWriter, r *http.Request, a cas.Artifact, cacheControl string) {
	docHeaders(w, a.Hash, cacheControl)
	if etagMatches(r, a.Hash) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(a.HTMLGzip)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(a.HTMLGzip)
		}
		return
	}
	html, err := a.HTML()
	if err != nil {
		w.Header().Del("ETag")
		failure(w, 500, "产物读取失败")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(html)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(html)
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") && strings.ReplaceAll(params, " ", "") != "q=0" {
			return true
		}
	}
	return false
}

// injectionAt locates an injected asset in a built document using the harness's UTF-16 columns.
func injectionAt(doc, inserted string) (line, col, length int, ok bool) {
	index := strings.Index(doc, inserted)
	if index < 0 {
		return 0, 0, 0, false
	}
	prefix := doc[:index]
	line = strings.Count(prefix, "\n") + 1
	col = len(utf16.Encode([]rune(prefix[strings.LastIndexByte(prefix, '\n')+1:]))) + 1
	return line, col, len(utf16.Encode([]rune(inserted))), true
}

func serveHostJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	etag := `"` + cas.Digest(harness.HostJS())[:16] + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(harness.HostJS()))
	}
}
