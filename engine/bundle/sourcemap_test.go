package bundle

import (
	"testing"
)

func TestSourceMapVLQ(t *testing.T) {
	raw := []byte(`{"version":3,"sources":["project:./src/App.tsx","project:/src/components/TaskBoard.tsx"],"names":["task"],"mappings":"AACI,KAAI,E,GCEN;;GDDGA,oBAAiB"}`)
	sm, err := ParseSourceMap(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		line, col int
		want      MappedLocation
	}{
		{1, 1, MappedLocation{"src/App.tsx", 2, 5}},
		{1, 7, MappedLocation{"src/App.tsx", 2, 9}},
		{1, 8, MappedLocation{}}, // Generated-only segment.
		{1, 11, MappedLocation{"src/components/TaskBoard.tsx", 4, 3}},
		{2, 1, MappedLocation{}}, // No mapping on an empty line.
		{3, 3, MappedLocation{}}, // Before the first mapping.
		{3, 4, MappedLocation{"src/App.tsx", 3, 6}},
		{3, 24, MappedLocation{"src/App.tsx", 3, 23}},
		{4, 1, MappedLocation{}},
	} {
		got, ok := sm.Map(tc.line, tc.col)
		if got != tc.want || ok != (tc.want.File != "") {
			t.Errorf("Map(%d, %d) = %+v, %v; want %+v", tc.line, tc.col, got, ok, tc.want)
		}
	}

	out := &BuildOutput{SourceMap: raw, JSLineOffset: 20}
	want := MappedLocation{"src/App.tsx", 2, 5}
	for _, tc := range []struct {
		line, col int
		url       string
	}{
		{1, 1, "app.js"},
		{20, len(scriptTag) + 1, "about:srcdoc"},
	} {
		if got, ok := MapRuntimeError(out, tc.line, tc.col, tc.url); !ok || got != want {
			t.Errorf("MapRuntimeError(%+v) = %+v, %v; want %+v", tc, got, ok, want)
		}
	}
}

func TestSourceMapRejectsInvalidSegments(t *testing.T) {
	for _, m := range []string{"g", "AA", "ACAA", "AADA", "A,", "AA@A", "/////////////////////////////////A"} {
		raw := `{"version":3,"sources":["src/App.tsx"],"mappings":"` + m + `"}`
		if _, err := ParseSourceMap([]byte(raw)); err == nil {
			t.Errorf("accepted invalid mappings %q", m)
		}
	}
}
