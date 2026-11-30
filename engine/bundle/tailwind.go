package bundle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type tailwindFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type tailwindRequest struct {
	ID       uint64         `json:"id"`
	Files    []tailwindFile `json:"files"`
	ExtraCSS string         `json:"extraCss"`
	Minify   bool           `json:"minify"`
}

type tailwindResponse struct {
	ID    uint64 `json:"id"`
	CSS   string `json:"css"`
	MS    int64  `json:"ms"`
	Error string `json:"error"`
}

// tailwindClient is a small pool of sidecars. Each worker owns at most one Node process and
// handles one request at a time, so a wedged build only stalls (and recycles) its own worker.
type tailwindClient struct {
	dir     string
	workers []*tailwindWorker
	slots   chan struct{} // One token per idle worker; waiting for a token is cancelable.
	idleMu  sync.Mutex
	idle    []*tailwindWorker // LIFO, so sequential builds keep reusing one warm process.
	id      atomic.Uint64
	closed  chan struct{}
	once    sync.Once
}

type tailwindWorker struct {
	client  *tailwindClient
	mu      sync.Mutex
	process *tailwindProcess // Guarded by mu; replaced independently on crash or timeout.
}

type tailwindProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *os.File
	decoder *json.Decoder
	done    chan struct{}
	stop    sync.Once
}

var (
	errCompilerClosed = errors.New("bundle: compiler is closed")
	errSidecarTimeout = errors.New("bundle: tailwind sidecar did not answer in time")
)

// sidecarTimeout bounds one request/response exchange. A sidecar that misses it
// is killed and its worker starts a fresh one on the next build, so a wedged Node
// process cannot block later builds, and the other worker keeps serving meanwhile. It is a variable so tests can shorten it.
var sidecarTimeout = 10 * time.Second

// tailwindPoolSize bounds concurrent Tailwind builds (and Node processes) per compiler.
const tailwindPoolSize = 2

func newTailwindClient(dir string) *tailwindClient {
	c := &tailwindClient{dir: dir, slots: make(chan struct{}, tailwindPoolSize), closed: make(chan struct{})}
	for range tailwindPoolSize {
		w := &tailwindWorker{client: c}
		c.workers = append(c.workers, w)
		c.release(w)
	}
	return c
}

func (c *tailwindClient) acquire(ctx context.Context) (*tailwindWorker, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closed:
		return nil, errCompilerClosed
	case <-c.slots:
	}
	c.idleMu.Lock()
	defer c.idleMu.Unlock()
	w := c.idle[len(c.idle)-1]
	c.idle = c.idle[:len(c.idle)-1]
	return w, nil
}

func (c *tailwindClient) release(w *tailwindWorker) {
	c.idleMu.Lock()
	c.idle = append(c.idle, w)
	c.idleMu.Unlock()
	c.slots <- struct{}{}
}

func (c *tailwindClient) checkOpen() error {
	select {
	case <-c.closed:
		return errCompilerClosed
	default:
		return nil
	}
}

func (c *tailwindClient) compile(ctx context.Context, request tailwindRequest) (tailwindResponse, error) {
	w, err := c.acquire(ctx)
	if err != nil {
		return tailwindResponse{}, err
	}
	defer c.release(w)
	request.ID = c.id.Add(1)
	return w.compile(ctx, request)
}

func (w *tailwindWorker) compile(ctx context.Context, request tailwindRequest) (tailwindResponse, error) {
	c := w.client
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return tailwindResponse{}, err
		}
		p, err := w.getProcess()
		if err != nil {
			return tailwindResponse{}, err
		}
		response, err := p.exchange(ctx, c.closed, request)
		if err == nil {
			if response.Error != "" {
				return tailwindResponse{}, fmt.Errorf("tailwind: %s", response.Error)
			}
			return response, nil
		}
		w.discard(p)
		if ctx.Err() != nil {
			return tailwindResponse{}, ctx.Err()
		}
		if err := c.checkOpen(); err != nil {
			return tailwindResponse{}, err
		}
		if errors.Is(err, errSidecarTimeout) {
			// The same input would likely time out again; do not double the wait.
			return tailwindResponse{}, err
		}
		if attempt == 1 {
			return tailwindResponse{}, fmt.Errorf("tailwind sidecar after restart: %w", err)
		}
	}
}

func (w *tailwindWorker) getProcess() (*tailwindProcess, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.client.checkOpen(); err != nil {
		return nil, err
	}
	if w.process == nil {
		cmd := exec.Command("node", filepath.Join(w.client.dir, "tailwind-sidecar.mjs"))
		cmd.Dir = w.client.dir
		cmd.Stderr = os.Stderr
		p, err := startTailwind(cmd)
		if err != nil {
			return nil, fmt.Errorf("start tailwind sidecar: %w", err)
		}
		w.process = p
	}
	return w.process, nil
}

func (w *tailwindWorker) current() *tailwindProcess {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.process
}

func (w *tailwindWorker) setProcess(p *tailwindProcess) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.process = p
}

func (w *tailwindWorker) discard(p *tailwindProcess) {
	p.close()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.process == p {
		w.process = nil
	}
}

func (c *tailwindClient) close() error {
	c.once.Do(func() { close(c.closed) })
	for _, w := range c.workers {
		// A worker mid-request sees closed and returns; its process is killed here either way.
		if p := w.current(); p != nil {
			w.discard(p)
		}
	}
	return nil
}

func startTailwind(cmd *exec.Cmd) (*tailwindProcess, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Own the read end so Wait cannot close it while the decoder is reading.
	stdout, writer, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	defer writer.Close()
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	p := &tailwindProcess{cmd: cmd, stdin: stdin, stdout: stdout, decoder: json.NewDecoder(stdout), done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *tailwindProcess) exchange(ctx context.Context, closed <-chan struct{}, request tailwindRequest) (tailwindResponse, error) {
	type result struct {
		response tailwindResponse
		err      error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		if r.err = json.NewEncoder(p.stdin).Encode(request); r.err == nil {
			r.err = p.decoder.Decode(&r.response)
		}
		if r.err == nil && r.response.ID != request.ID && !(r.response.ID == 0 && r.response.Error != "") {
			r.err = fmt.Errorf("received response ID %d for request %d", r.response.ID, request.ID)
		}
		done <- r
	}()
	timer := time.NewTimer(sidecarTimeout)
	defer timer.Stop()
	select {
	case <-timer.C:
		return tailwindResponse{}, fmt.Errorf("%w (%s)", errSidecarTimeout, sidecarTimeout)
	case <-ctx.Done():
		return tailwindResponse{}, ctx.Err()
	case <-closed:
		return tailwindResponse{}, errCompilerClosed
	case r := <-done:
		return r.response, r.err
	}
}

func (p *tailwindProcess) close() {
	p.stop.Do(func() {
		_ = p.stdin.Close()
		_ = p.cmd.Process.Kill()
		_ = p.stdout.Close()
		<-p.done
	})
}
