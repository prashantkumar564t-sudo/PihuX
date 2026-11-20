package indexer

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// StreamMatch represents a single matched line found during a memory-bounded streaming search.
type StreamMatch struct {
	LineNumber int    `json:"line_number"`
	LineText   string `json:"line_text"`
}

// StreamSearchLargeFile searches for a pattern within a large file (e.g., 100MB+ logs/CSVs)
// line-by-line using a streaming buffer. Peak RAM usage remains strictly bounded (< 15 MB).
func StreamSearchLargeFile(path string, pattern string, maxMatches int) ([]StreamMatch, error) {
	if maxMatches <= 0 {
		maxMatches = 50
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer f.Close()

	// Try compiling regex; if invalid, treat as literal substring
	re, regexErr := regexp.Compile("(?i)" + pattern)

	var matches []StreamMatch
	scanner := bufio.NewScanner(f)

	// Set buffer to 64KB max line length (prevents unbounded memory growth on long lines)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, 512*1024)

	lineNum := 0
	lowerPattern := strings.ToLower(pattern)

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()

		matched := false
		if regexErr == nil && re != nil {
			matched = re.MatchString(line)
		} else {
			matched = strings.Contains(strings.ToLower(line), lowerPattern)
		}

		if matched {
			// Trim line display if too long
			disp := line
			if len(disp) > 300 {
				disp = disp[:300] + "..."
			}
			matches = append(matches, StreamMatch{
				LineNumber: lineNum,
				LineText:   strings.TrimSpace(disp),
			})

			if len(matches) >= maxMatches {
				break
			}
		}
	}

	if err := scanner.Err(); err != nil && err != bufio.ErrTooLong {
		return matches, fmt.Errorf("stream scan error: %w", err)
	}

	return matches, nil
}
