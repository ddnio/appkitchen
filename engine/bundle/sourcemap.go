package bundle

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

// MappedLocation identifies a source position using 1-based lines and UTF-16 columns.
type MappedLocation struct {
	File string
	Line int
	Col  int
}

type SourceMap struct {
	sources []string
	lines   [][]mapping
}

type mapping struct {
	generatedCol int
	source       int // -1 denotes a segment with no original position.
	originalLine int
	originalCol  int
}

// ParseSourceMap parses a regular Source Map v3 document, as emitted by esbuild.
func ParseSourceMap(data []byte) (*SourceMap, error) {
	var raw struct {
		Version    int      `json:"version"`
		SourceRoot string   `json:"sourceRoot"`
		Sources    []string `json:"sources"`
		Names      []string `json:"names"`
		Mappings   *string  `json:"mappings"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse source map: %w", err)
	}
	if raw.Version != 3 || raw.Mappings == nil {
		return nil, fmt.Errorf("expected Source Map v3 with mappings, got version %d", raw.Version)
	}
	sm := &SourceMap{sources: make([]string, len(raw.Sources))}
	for index, name := range raw.Sources {
		if raw.SourceRoot != "" && !strings.Contains(name, ":") && !strings.HasPrefix(name, "/") {
			name = strings.TrimRight(raw.SourceRoot, "/") + "/" + name
		}
		sm.sources[index] = sourcePath(name)
	}

	var source, originalLine, originalCol, nameIndex int
	for index, line := range strings.Split(*raw.Mappings, ";") {
		var mappings []mapping
		generatedCol := 0
		for part := line; part != ""; {
			segment, rest, separator := strings.Cut(part, ",")
			values, count, ok := decodeSegment(segment)
			if !ok || (separator && rest == "") {
				return nil, fmt.Errorf("invalid source map segment %q on generated line %d", segment, index+1)
			}
			if values[0] < 0 || !applyDelta(&generatedCol, values[0]) {
				return nil, fmt.Errorf("invalid generated column on line %d", index+1)
			}
			item := mapping{generatedCol: generatedCol, source: -1}
			if count >= 4 {
				if !applyDelta(&source, values[1]) || source >= len(sm.sources) ||
					!applyDelta(&originalLine, values[2]) || !applyDelta(&originalCol, values[3]) {
					return nil, fmt.Errorf("invalid original position on generated line %d", index+1)
				}
				item.source, item.originalLine, item.originalCol = source, originalLine, originalCol
			}
			if count == 5 && (!applyDelta(&nameIndex, values[4]) || nameIndex >= len(raw.Names)) {
				return nil, fmt.Errorf("invalid source map name on generated line %d", index+1)
			}
			mappings = append(mappings, item)
			part = rest
		}
		sm.lines = append(sm.lines, mappings)
	}
	return sm, nil
}

const base64Digits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
const maxInt = int(^uint(0) >> 1)

func decodeSegment(segment string) (values [5]int, count int, ok bool) {
	var magnitude uint
	var shift uint
	for i := 0; i < len(segment); i++ {
		digit := strings.IndexByte(base64Digits, segment[i])
		if digit < 0 || count == len(values) || shift >= strconv.IntSize {
			return values, 0, false
		}
		bits := uint(digit & 31)
		if bits > ^uint(0)>>shift {
			return values, 0, false
		}
		magnitude |= bits << shift
		if digit&32 != 0 {
			shift += 5
			continue
		}
		values[count] = int(magnitude >> 1)
		if magnitude&1 != 0 {
			values[count] = -values[count]
		}
		magnitude, shift = 0, 0
		count++
	}
	return values, count, shift == 0 && (count == 1 || count == 4 || count == 5)
}

func applyDelta(value *int, delta int) bool {
	// Keep both the zero-based position and its 1-based representation in range.
	if delta < -*value || (delta > 0 && *value >= maxInt-delta) {
		return false
	}
	*value += delta
	return true
}

func sourcePath(name string) string {
	for _, namespace := range []string{projectNamespace, kitNamespace} {
		if relative, ok := strings.CutPrefix(name, namespace+":"); ok {
			return cleanPath(relative)
		}
	}
	if name == "" || strings.Contains(name, "://") {
		return name
	}
	return path.Clean(strings.ReplaceAll(name, "\\", "/"))
}

// Map resolves a 1-based generated line and column to the nearest preceding
// segment on the same line.
func (sm *SourceMap) Map(bundleLine, bundleCol int) (MappedLocation, bool) {
	if bundleLine < 1 || bundleLine > len(sm.lines) || bundleCol < 1 {
		return MappedLocation{}, false
	}
	line := sm.lines[bundleLine-1]
	index := sort.Search(len(line), func(i int) bool { return line[i].generatedCol >= bundleCol }) - 1
	if index < 0 || line[index].source < 0 {
		return MappedLocation{}, false
	}
	m := line[index]
	return MappedLocation{File: sm.sources[m.source], Line: m.originalLine + 1, Col: m.originalCol + 1}, true
}

// MapRuntimeError accepts script-relative app.js coordinates and document-relative
// about:srcdoc coordinates. An empty sourceURL denotes the document coordinates
// from the harness probe, which omits the URL. The bootstrap occupies one earlier
// line without adding a newline, so it does not shift the script's coordinates.
func MapRuntimeError(out *BuildOutput, rawLine, rawCol int, sourceURL string) (MappedLocation, bool) {
	if out == nil || rawLine < 1 || rawCol < 1 {
		return MappedLocation{}, false
	}
	switch sourceURL {
	case scriptURL:
	case "", "about:srcdoc":
		if out.JSLineOffset < 1 || rawLine < out.JSLineOffset {
			return MappedLocation{}, false
		}
		rawLine -= out.JSLineOffset - 1
		if rawLine == 1 {
			rawCol -= len(scriptTag)
		}
	default:
		return MappedLocation{}, false
	}
	sm, err := ParseSourceMap(out.SourceMap)
	if err != nil {
		return MappedLocation{}, false
	}
	return sm.Map(rawLine, rawCol)
}
