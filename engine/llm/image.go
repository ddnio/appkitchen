package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	DefaultImageModel        = "gpt-image-2.6-flare"
	FallbackImageModel       = "gpt-image-2.6-sunburst"
	defaultImageTimeout      = 85 * time.Second
	defaultImageTotalTimeout = 115 * time.Second
	maxImageBytes            = 12 << 20 // 12 MiB
	maxImageResponseBytes    = 24 << 20 // Covers 12 MiB base64-encoded JSON payload.
	maxImageDimension        = 4096
	maxImagePixels           = 16_000_000
)

// ImageClient generates concept mood images from a text prompt.
type ImageClient interface {
	Generate(ctx context.Context, prompt string) ([]byte, error)
}

type ImageConfig struct {
	BaseURL       string
	APIKey        string
	Model         string
	FallbackModel string
	HTTP          *http.Client
	Timeout       time.Duration
	TotalTimeout  time.Duration
}

type OpenAIImageClient struct {
	cfg ImageConfig
}

func validateBaseURL(raw string) error {
	base, err := url.Parse(raw)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil ||
		base.RawQuery != "" || base.Fragment != "" || !strings.HasSuffix(strings.TrimRight(base.Path, "/"), "/v1") {
		return errors.New("LLM_BASE_URL 必须为以 /v1 结尾的 HTTP(S) 地址")
	}
	return nil
}

// NewOpenAIImageClient creates an OpenAI-compatible /images/generations client.
func NewOpenAIImageClient(cfg ImageConfig) (*OpenAIImageClient, error) {
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.FallbackModel = strings.TrimSpace(cfg.FallbackModel)
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	if cfg.APIKey == "" {
		return nil, errors.New("需要 LLM_API_KEY")
	}
	if cfg.Model == "" {
		cfg.Model = DefaultImageModel
	}
	if cfg.Model == DefaultImageModel && cfg.FallbackModel == "" {
		cfg.FallbackModel = FallbackImageModel
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultImageTimeout
	}
	if cfg.TotalTimeout <= 0 {
		cfg.TotalTimeout = defaultImageTotalTimeout
		if cfg.Timeout > cfg.TotalTimeout {
			cfg.TotalTimeout = cfg.Timeout
		}
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &OpenAIImageClient{cfg: cfg}, nil
}

// ImageClientFromEnv builds an ImageClient from LLM_BASE_URL, LLM_API_KEY, and LLM_IMAGE_MODEL.
// Returns nil when credentials are missing/invalid or LLM_IMAGE_MODEL is off/none/disabled.
func ImageClientFromEnv() ImageClient {
	model := strings.TrimSpace(os.Getenv("LLM_IMAGE_MODEL"))
	switch strings.ToLower(model) {
	case "off", "none", "disabled":
		return nil
	}
	baseURL := strings.TrimSpace(os.Getenv("LLM_BASE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("LLM_API_KEY"))
	if baseURL == "" || apiKey == "" {
		return nil
	}
	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Model:   model,
	})
	if err != nil {
		return nil
	}
	return client
}

type imageGenRequest struct {
	Model   string `json:"model"`
	Prompt  string `json:"prompt"`
	Size    string `json:"size"`
	Quality string `json:"quality"`
	N       int    `json:"n"`
}

type imageGenResponse struct {
	Data []struct {
		B64JSON string `json:"b64_json"`
	} `json:"data"`
}

func isImageFallbackEligible(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var se *statusError
	if errors.As(err, &se) {
		return se.status == http.StatusNotFound || se.status >= 500
	}
	return true
}

func (c *OpenAIImageClient) Generate(ctx context.Context, prompt string) ([]byte, error) {
	if c == nil {
		return nil, errors.New("图像生成未启用")
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, errors.New("图像提示词不能为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	totalCtx, totalCancel := context.WithTimeout(ctx, c.cfg.TotalTimeout)
	defer totalCancel()

	img, err := c.generateWithModel(totalCtx, c.cfg.Model, prompt)
	if err == nil {
		return img, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !isImageFallbackEligible(err) || totalCtx.Err() != nil {
		return nil, err
	}
	if c.cfg.FallbackModel != "" && c.cfg.FallbackModel != c.cfg.Model {
		fallbackImg, fallbackErr := c.generateWithModel(totalCtx, c.cfg.FallbackModel, prompt)
		if fallbackErr == nil {
			return fallbackImg, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("主模型 %s 失败(%v)，回退模型 %s 失败: %w", c.cfg.Model, err, c.cfg.FallbackModel, fallbackErr)
	}
	return nil, err
}

func (c *OpenAIImageClient) generateWithModel(ctx context.Context, model, prompt string) ([]byte, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()

	rawReq, err := encodeJSON(imageGenRequest{
		Model:   model,
		Prompt:  prompt,
		Size:    "1536x1024",
		Quality: "low",
		N:       1,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, strings.TrimRight(c.cfg.BaseURL, "/")+"/images/generations", bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "appkitchen/1.0")

	res, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return nil, SafeTransportError(err)
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, readErr := io.ReadAll(io.LimitReader(res.Body, 64*1024))
		if readErr != nil && (errors.Is(readErr, context.DeadlineExceeded) || errors.Is(readErr, context.Canceled) || attemptCtx.Err() != nil) {
			if attemptCtx.Err() != nil {
				return nil, attemptCtx.Err()
			}
			return nil, readErr
		}
		return nil, &statusError{status: res.StatusCode, body: string(body)}
	}
	var decoded imageGenResponse
	if err := decodeJSONLimited(res.Body, maxImageResponseBytes, &decoded); err != nil {
		return nil, fmt.Errorf("解析生图响应失败: %w", err)
	}
	if len(decoded.Data) == 0 {
		return nil, errors.New("生图响应缺少图片数据")
	}
	b64 := strings.TrimSpace(decoded.Data[0].B64JSON)
	if b64 == "" {
		return nil, errors.New("生图响应未包含 b64_json")
	}
	raw, err := decodeImageBase64(b64)
	if err != nil {
		return nil, fmt.Errorf("解码生图 base64 失败: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("生图数据为空")
	}
	if len(raw) > maxImageBytes {
		return nil, fmt.Errorf("生图大小超过 %d 字节上限", maxImageBytes)
	}
	if err := validateImageBytes(raw); err != nil {
		return nil, err
	}
	if t := TrackerFromContext(ctx); t != nil {
		t.RecordImage(model, 1)
	}
	return raw, nil
}

func decodeJSONLimited(r io.Reader, limit int64, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return SafeTransportError(err)
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("响应体超过 %d 字节上限", limit)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("JSON 格式无效")
	}
	return nil
}

func decodeImageBase64(raw string) ([]byte, error) {
	cleaned := strings.NewReplacer("\r", "", "\n", "", " ", "").Replace(raw)
	if len(cleaned) > base64.StdEncoding.EncodedLen(maxImageBytes)+4 {
		return nil, fmt.Errorf("base64 数据超过 %d 字节上限", maxImageBytes)
	}
	out, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		out, err = base64.RawStdEncoding.DecodeString(cleaned)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func validateImageBytes(data []byte) error {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("生成的图片格式无效: %w", err)
	}
	if format != "png" && format != "jpeg" {
		return fmt.Errorf("不支持的图片格式: %s", format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return errors.New("生成的图片尺寸无效")
	}
	if cfg.Width > maxImageDimension || cfg.Height > maxImageDimension || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return fmt.Errorf("生成的图片尺寸超限: %dx%d", cfg.Width, cfg.Height)
	}
	return nil
}
