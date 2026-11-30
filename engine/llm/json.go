package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

func encodeJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

type ParseError struct{ Err error }

func (e *ParseError) Error() string { return e.Err.Error() }
func (e *ParseError) Unwrap() error { return e.Err }

// JSONRepair adjusts decoded JSON before schema and typed validation.
type JSONRepair func(decoded any)

func Structured[T any](ctx context.Context, client Client, req Req, validate func(T) error, onRetry func(error)) (T, error) {
	return StructuredWithRepair(ctx, client, req, nil, validate, onRetry)
}

func StructuredWithRepair[T any](ctx context.Context, client Client, req Req, repair JSONRepair, validate func(T) error, onRetry func(error)) (T, error) {
	return StructuredWithRequestRetry(ctx, client, req, repair, validate, nil, onRetry)
}

// StructuredWithRequestRetry allows one retry for invalid output or a request error accepted by retryRequest.
func StructuredWithRequestRetry[T any](ctx context.Context, client Client, req Req, repair JSONRepair, validate func(T) error, retryRequest func(error) bool, onRetry func(error)) (T, error) {
	req.Messages = append([]Message{}, req.Messages...)
	var zero T
	schema, err := compileResponseSchema(req.Schema)
	if err != nil {
		return zero, &ParseError{err}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		raw, err := client.Complete(ctx, req)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return zero, ctxErr
		}
		if err != nil {
			if attempt == 1 || retryRequest == nil || !retryRequest(err) {
				return zero, err
			}
			if onRetry != nil {
				onRetry(err)
			}
			continue
		}
		var out T
		err = extractJSON(raw, &out, schema, repair)
		if err == nil {
			err = validate(out)
		}
		if err == nil {
			return out, nil
		}
		if attempt == 1 {
			return zero, &ParseError{err}
		}
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		if onRetry != nil {
			onRetry(err)
		}
		req.Messages = append(req.Messages, Message{"assistant", raw}, Message{"user", fmt.Sprintf("上次输出不合格：%s。只输出修正后的完整 JSON，不要任何解释。", err)})
	}
	return zero, errors.New("无结构化回复")
}

func compileResponseSchema(definition any) (*jsonschema.Schema, error) {
	if definition == nil {
		return nil, nil
	}
	raw, err := encodeJSON(definition)
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.Draft = jsonschema.Draft2020
	const path = "https://appkitchen.invalid/llm-output.json"
	if err := c.AddResource(path, strings.NewReader(string(raw))); err != nil {
		return nil, err
	}
	return c.Compile(path)
}

func extractJSON(text string, out any, schema *jsonschema.Schema, repair JSONRepair) error {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		_, rest, ok := strings.Cut(text, "\n")
		if ok {
			text = strings.TrimSuffix(strings.TrimSpace(rest), "```")
		}
	}
	first, last := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if first < 0 || last < first {
		return errors.New("未找到 JSON 对象")
	}
	object := text[first : last+1]
	if schema != nil || repair != nil {
		var decoded any
		dec := json.NewDecoder(strings.NewReader(object))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			return err
		}
		if dec.InputOffset() != int64(len(object)) {
			return errors.New("只允许一个 JSON 对象")
		}
		if repair != nil {
			repair(decoded)
			raw, err := encodeJSON(decoded)
			if err != nil {
				return err
			}
			object = string(raw)
		}
		if schema != nil {
			if err := schema.Validate(decoded); err != nil {
				var validationErr *jsonschema.ValidationError
				if errors.As(err, &validationErr) {
					return formatValidationError(validationErr)
				}
				return err
			}
		}
	}
	dec := json.NewDecoder(strings.NewReader(object))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.InputOffset() != int64(len(object)) {
		return errors.New("只允许一个 JSON 对象")
	}
	return nil
}

func formatValidationError(err *jsonschema.ValidationError) error {
	var details []string
	var collect func(*jsonschema.ValidationError)
	collect = func(current *jsonschema.ValidationError) {
		if len(current.Causes) == 0 {
			path := "#" + current.InstanceLocation
			details = append(details, fmt.Sprintf("%s: %s", path, current.Message))
			return
		}
		for _, cause := range current.Causes {
			collect(cause)
		}
	}
	collect(err)
	sort.Strings(details)
	return fmt.Errorf("JSON Schema 校验失败：%s", strings.Join(details, "\n"))
}
