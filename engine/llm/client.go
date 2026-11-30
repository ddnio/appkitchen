package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type Client interface {
	Complete(context.Context, Req) (string, error)
	Stream(context.Context, Req, func(string)) (string, error)
}

type Kind string

const (
	Routing     Kind = "routing"
	Summarizing Kind = "summarizing"
	Planning    Kind = "planning"
	Coding      Kind = "coding"
	Answering   Kind = "answering"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Req struct {
	Kind       Kind
	Model      string
	Messages   []Message
	SchemaName string
	Schema     any
	MaxTokens  int
	Timeout    time.Duration
	// ResetStream lets a caller close an interrupted tool call before a transport retry.
	ResetStream func(error)
	// ResumeStream supplies conversation messages for the retry after ResetStream.
	// A nil result reuses the previous request.
	ResumeStream func() []Message
}

type Models struct{ Fast, Strong string }
type Config struct {
	BaseURL, APIKey string
	Models          Models
	JSONMode        string
	HTTP            *http.Client
}

func FromEnv() (Client, Models, error) {
	models := Models{os.Getenv("LLM_MODEL_FAST"), os.Getenv("LLM_MODEL_STRONG")}
	client, err := NewOpenAI(Config{
		BaseURL: os.Getenv("LLM_BASE_URL"), APIKey: os.Getenv("LLM_API_KEY"), Models: models, JSONMode: os.Getenv("LLM_JSON_MODE"),
	})
	return client, models, err
}

type openaiClient struct {
	cfg         Config
	idleTimeout time.Duration
}

// Remember format support for the lifetime of the process, per endpoint and model.
var unsupportedFormat sync.Map

func NewOpenAI(cfg Config) (Client, error) {
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil ||
		base.RawQuery != "" || base.Fragment != "" || !strings.HasSuffix(strings.TrimRight(base.Path, "/"), "/v1") {
		return nil, errors.New("LLM_BASE_URL 必须为以 /v1 结尾的 HTTP(S) 地址")
	}
	if cfg.APIKey == "" || cfg.Models.Fast == "" || cfg.Models.Strong == "" {
		return nil, errors.New("需要 LLM_API_KEY、LLM_MODEL_FAST 和 LLM_MODEL_STRONG")
	}
	if cfg.JSONMode == "" {
		cfg.JSONMode = "json_object"
	}
	switch cfg.JSONMode {
	case "json_object", "json_schema", "none":
	default:
		return nil, errors.New("LLM_JSON_MODE 必须为 json_object、json_schema 或 none")
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &openaiClient{cfg: cfg, idleTimeout: 45 * time.Second}, nil
}

type settings struct {
	temperature float64
	tokens      int
	timeout     time.Duration
}

func parameters(kind Kind) settings {
	switch kind {
	case Coding:
		return settings{0.2, 24000, 15 * time.Minute}
	case Planning:
		return settings{0.2, 8000, 120 * time.Second}
	case Summarizing, Answering:
		return settings{0.5, 800, 20 * time.Second}
	default:
		return settings{0, 800, 20 * time.Second}
	}
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireRequest struct {
	Model         string         `json:"model"`
	Messages      []Message      `json:"messages"`
	Temperature   float64        `json:"temperature"`
	MaxTokens     int            `json:"max_tokens"`
	Stream        bool           `json:"stream"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
	Format        any            `json:"response_format,omitempty"`
}

type tokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type response struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *tokenUsage `json:"usage,omitempty"`
}

type statusError struct {
	status int
	body   string
}

func (e *statusError) Error() string { return fmt.Sprintf("LLM HTTP %d", e.status) }

var errEmpty = errors.New("LLM 回复没有内容")
var ErrStreamIdle = errors.New("LLM 流式回复空闲超时")
var ErrStreamTruncated = errors.New("LLM 输出达到 token 上限")

func (c *openaiClient) Complete(ctx context.Context, req Req) (string, error) {
	return c.call(ctx, req, nil, false)
}

func (c *openaiClient) Stream(ctx context.Context, req Req, delta func(string)) (string, error) {
	return c.call(ctx, req, delta, true)
}

func estimateTokens(utf8Bytes int) int {
	if utf8Bytes <= 0 {
		return 0
	}
	return (utf8Bytes + 2) / 3
}

func recordCallUsage(ctx context.Context, model string, isFast bool, messages []Message, result string, usage *tokenUsage, dispatched bool, err error) {
	t := TrackerFromContext(ctx)
	if t == nil {
		return
	}
	if usage != nil && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		t.RecordLLM(model, isFast, usage.PromptTokens, usage.CompletionTokens)
		return
	}
	canceledMidFlight := dispatched && errors.Is(err, context.Canceled)
	if result != "" || err == nil || canceledMidFlight {
		totalBytes := 0
		for _, m := range messages {
			totalBytes += len(m.Content)
		}
		promptEst := estimateTokens(totalBytes)
		if promptEst < 1 {
			promptEst = 1
		}
		completionEst := estimateTokens(len(result))
		t.RecordLLM(model, isFast, promptEst, completionEst)
	}
}

func (c *openaiClient) call(ctx context.Context, req Req, delta func(string), stream bool) (string, error) {
	s := parameters(req.Kind)
	if req.MaxTokens > 0 {
		s.tokens = req.MaxTokens
	}
	if req.Timeout > 0 {
		s.timeout = req.Timeout
	}
	model := req.Model
	if model == "" {
		model = c.ModelFor(req.Kind)
	}
	isFast := req.Kind != Planning && req.Kind != Coding
	w := wireRequest{Model: model, Messages: req.Messages, Temperature: s.temperature, MaxTokens: s.tokens, Stream: stream}
	if stream {
		w.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	compatibilityKey := strings.TrimRight(c.cfg.BaseURL, "/") + "\x00" + model
	_, unsupported := unsupportedFormat.Load(compatibilityKey)
	if req.Schema != nil && !unsupported && !stream {
		switch c.cfg.JSONMode {
		case "json_object":
			w.Format = map[string]string{"type": "json_object"}
		case "json_schema":
			w.Format = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": req.SchemaName, "schema": req.Schema}}
		}
	}
	retried := false
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, s.timeout)
		result, usage, dispatched, err := c.send(attemptCtx, w, delta)
		cancel()
		if ctx.Err() != nil {
			recordCallUsage(ctx, model, isFast, w.Messages, result, usage, dispatched, ctx.Err())
			return result, ctx.Err()
		}
		if err == nil {
			recordCallUsage(ctx, model, isFast, w.Messages, result, usage, dispatched, nil)
			return result, nil
		}
		var status *statusError
		if errors.As(err, &status) {
			if status.status == 400 && w.Format != nil && strings.Contains(strings.ToLower(status.body), "response_format") {
				unsupportedFormat.Store(compatibilityKey, true)
				w.Format = nil
				continue
			}
			if w.Stream && w.StreamOptions != nil && (status.status == 400 || status.status == 422) && strings.Contains(strings.ToLower(status.body), "stream_options") {
				w.StreamOptions = nil
				continue
			}
			unsupportedStream := status.status == 400 || status.status == 422 || status.status == 501
			if w.Stream && unsupportedStream && strings.Contains(strings.ToLower(status.body), "stream") {
				w.Stream = false
				w.StreamOptions = nil
				continue
			}
			if status.status != 429 && status.status < 500 {
				return result, err
			}
		}
		if result != "" || usage != nil {
			recordCallUsage(ctx, model, isFast, w.Messages, result, usage, dispatched, err)
		}
		if retried || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errEmpty) ||
			errors.Is(err, ErrStreamIdle) || errors.Is(err, ErrStreamTruncated) {
			return result, err
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if result != "" {
			if req.ResetStream != nil {
				req.ResetStream(err)
			}
			if req.ResumeStream != nil {
				if messages := req.ResumeStream(); messages != nil {
					w.Messages = messages
				}
			}
		}
		retried = true
	}
}

func (c *openaiClient) send(ctx context.Context, w wireRequest, delta func(string)) (string, *tokenUsage, bool, error) {
	raw, err := encodeJSON(w)
	if err != nil {
		return "", nil, false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", nil, false, err
	}
	request.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	request.Header.Set("Content-Type", "application/json")
	if w.Stream {
		request.Header.Set("Accept", "text/event-stream")
	}
	if ctx.Err() != nil {
		return "", nil, false, ctx.Err()
	}
	res, err := c.cfg.HTTP.Do(request)
	if err != nil {
		return "", nil, true, SafeTransportError(err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 64*1024))
		return "", nil, true, &statusError{res.StatusCode, string(body)}
	}
	buffered := bufio.NewReader(res.Body)
	if w.Stream && !strings.Contains(res.Header.Get("Content-Type"), "application/json") {
		expired := make(chan struct{})
		idle := time.AfterFunc(c.idleTimeout, func() { close(expired); cancel() })
		defer idle.Stop()
		idleError := func(err error) error {
			if err == nil {
				return nil
			}
			select {
			case <-expired:
				return ErrStreamIdle
			default:
				return safeBodyError(err)
			}
		}
		for {
			b, err := buffered.Peek(1)
			if err != nil {
				return "", nil, true, idleError(err)
			}
			if !strings.ContainsRune(" \n\r\t", rune(b[0])) {
				break
			}
			_, _ = buffered.Discard(1)
		}
		b, _ := buffered.Peek(1)
		if b[0] != '{' {
			text, usage, err := readSSE(buffered, delta, func() {
				if idle.Stop() {
					idle.Reset(c.idleTimeout)
				}
			})
			return text, usage, true, idleError(err)
		}
		idle.Stop()
	}
	var decoded response
	if err := json.NewDecoder(io.LimitReader(buffered, 8<<20)).Decode(&decoded); err != nil {
		return "", nil, true, safeBodyError(err)
	}
	if len(decoded.Choices) == 0 || decoded.Choices[0].Message.Content == "" {
		return "", decoded.Usage, true, errEmpty
	}
	text := decoded.Choices[0].Message.Content
	if delta != nil {
		delta(text)
	}
	if decoded.Choices[0].FinishReason == "length" {
		return text, decoded.Usage, true, ErrStreamTruncated
	}
	return text, decoded.Usage, true, nil
}

func readSSE(reader io.Reader, delta func(string), received func()) (string, *tokenUsage, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 16*1024), 2*1024*1024)
	var out strings.Builder
	var usage *tokenUsage
	finish := false
	for scanner.Scan() {
		line := scanner.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		received()
		if data == "[DONE]" {
			finish = true
			break
		}
		var frame response
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			return out.String(), usage, errors.New("LLM SSE 数据解析失败")
		}
		if frame.Usage != nil && (frame.Usage.PromptTokens > 0 || frame.Usage.CompletionTokens > 0) {
			u := *frame.Usage
			usage = &u
		}
		if len(frame.Choices) == 0 {
			continue
		}
		choice := frame.Choices[0]
		if choice.Delta.Content != "" {
			out.WriteString(choice.Delta.Content)
			if delta != nil {
				delta(choice.Delta.Content)
			}
		}
		if choice.FinishReason == "length" {
			return out.String(), usage, ErrStreamTruncated
		}
		if choice.FinishReason != "" {
			finish = true
		}
	}
	if err := scanner.Err(); err != nil {
		return out.String(), usage, safeBodyError(err)
	}
	if !finish {
		return out.String(), usage, io.ErrUnexpectedEOF
	}
	if out.Len() == 0 {
		return "", usage, errEmpty
	}
	return out.String(), usage, nil
}

func safeBodyError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrStreamIdle) || errors.Is(err, ErrStreamTruncated) || errors.Is(err, errEmpty) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
		return errors.New("LLM 响应 JSON 解析失败")
	}
	if err.Error() == "LLM SSE 数据解析失败" {
		return err
	}
	return SafeTransportError(err)
}

type FakeReply struct {
	Kind             Kind
	Text             string
	Chunks           []string
	Err              error
	PromptTokens     int
	CompletionTokens int
}

type fakeClient struct {
	mu      sync.Mutex
	replies []FakeReply
}

func NewFake(script ...FakeReply) Client {
	return &fakeClient{replies: append([]FakeReply{}, script...)}
}

func (f *fakeClient) Complete(ctx context.Context, req Req) (string, error) {
	return f.Stream(ctx, req, nil)
}

func (f *fakeClient) Stream(ctx context.Context, req Req, delta func(string)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.mu.Lock()
	if len(f.replies) == 0 {
		f.mu.Unlock()
		return "", fmt.Errorf("fakeClient 无 %s 的预设回复", req.Kind)
	}
	reply := f.replies[0]
	f.replies = f.replies[1:]
	f.mu.Unlock()
	if reply.Kind != "" && reply.Kind != req.Kind {
		return "", fmt.Errorf("fakeClient 预期 %s，收到 %s", reply.Kind, req.Kind)
	}
	text := reply.Text
	if reply.Chunks != nil {
		text = strings.Join(reply.Chunks, "")
	}
	var usage *tokenUsage
	if reply.PromptTokens > 0 || reply.CompletionTokens > 0 {
		usage = &tokenUsage{PromptTokens: reply.PromptTokens, CompletionTokens: reply.CompletionTokens}
	}
	model := req.Model
	if model == "" {
		model = f.ModelFor(req.Kind)
	}
	isFast := req.Kind != Planning && req.Kind != Coding
	if delta != nil {
		if reply.Chunks == nil {
			delta(text)
		} else {
			var emitted strings.Builder
			for _, chunk := range reply.Chunks {
				if err := ctx.Err(); err != nil {
					recordCallUsage(ctx, model, isFast, req.Messages, emitted.String(), usage, true, err)
					return emitted.String(), err
				}
				emitted.WriteString(chunk)
				delta(chunk)
			}
		}
	}
	recordCallUsage(ctx, model, isFast, req.Messages, text, usage, true, reply.Err)
	return text, reply.Err
}
