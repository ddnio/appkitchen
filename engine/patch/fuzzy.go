package patch

import "math"

const anchorSimilarity = 0.92

func anchorMatches(source sourceLines, needle []string) []match {
	first, last := 0, len(needle)-1
	for first <= last && needle[first] == "" {
		first++
	}
	for last >= first && needle[last] == "" {
		last--
	}
	if last-first < 2 {
		return nil
	}
	middle := needle[first+1 : last]
	// The length difference alone costs one edit per line, limiting the
	// candidate spans that can reach the required similarity.
	shortest := int(math.Ceil(float64(len(middle)) * anchorSimilarity))
	longest := int(math.Floor(float64(len(middle)) / anchorSimilarity))
	var matches []match
	for start := first; start < len(source.trimmed); start++ {
		if source.trimmed[start] != needle[first] {
			continue
		}
		for end := start + shortest + 1; end <= start+longest+1 && end+len(needle)-last <= len(source.trimmed); end++ {
			if source.trimmed[end] != needle[last] ||
				!equalLines(source.trimmed[start-first:start], needle[:first]) ||
				!equalLines(source.trimmed[end+1:end+len(needle)-last], needle[last+1:]) {
				continue
			}
			if lineSimilarity(source.trimmed[start+1:end], middle) >= anchorSimilarity {
				matches = append(matches, source.span(start-first, end+len(needle)-last-1))
				if len(matches) > 1 {
					return matches
				}
			}
		}
	}
	return matches
}

// lineSimilarity uses edit distance on lines. Substituting similar lines
// costs less than substituting unrelated ones.
func lineSimilarity(a, b []string) float64 {
	row := make([]float64, len(b)+1)
	for j := range row {
		row[j] = float64(j)
	}
	for i, actual := range a {
		diagonal := row[0]
		row[0] = float64(i + 1)
		for j, expected := range b {
			distance := diagonal + 1 - textSimilarity(actual, expected)
			diagonal, row[j+1] = row[j+1], min(distance, row[j]+1, row[j+1]+1)
		}
	}
	return 1 - row[len(b)]/float64(max(len(a), len(b)))
}

// A common prefix and suffix give a cheap similarity score for source lines.
// This also distinguishes near matches when no whole line matches verbatim.
func textSimilarity(a, b string) float64 {
	if a == b {
		return 1
	}
	limit := min(len(a), len(b))
	prefix := 0
	for prefix < limit && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for prefix+suffix < limit && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	return float64(prefix+suffix) / float64(max(len(a), len(b)))
}

func nearest(source, search string) string {
	actual := splitLines(source)
	expected := splitLines(search).trimmed
	width := min(len(expected), len(actual.trimmed))
	best, score := 0, -1.0
	for i := 0; i+width <= len(actual.trimmed); i++ {
		// Pair corresponding lines to rank every candidate window in
		// linear time in its size, including windows with no exact line.
		candidate := 0.0
		for j, line := range actual.trimmed[i : i+width] {
			candidate += textSimilarity(line, expected[j])
		}
		if candidate > score {
			best, score = i, candidate
		}
	}
	span := actual.span(best, best+width-1)
	return source[span.start:span.end]
}
