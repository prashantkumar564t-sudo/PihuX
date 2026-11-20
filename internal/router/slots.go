package router

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"pihux/internal/db"
)

var (
	// Regex matching HTTP/HTTPS URLs
	urlPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

	// Regex matching Windows, Unix, and common file extensions
	filePathPattern = regexp.MustCompile(`(?:[a-zA-Z]:[\\/][^\s"'<>]+|(?:~|\.|\.\.)[\\/][^\s"'<>]+|/(?:home|usr|var|tmp|etc|data|workspace|downloads)[^\s"'<>]+|\b[\w\.-]+\.(?:pdf|docx?|txt|xlsx?|csv|json|ya?ml|py|go|html|zip|tar\.gz|png|jpe?g|mp4)\b)`)

	// Compact index action syntax like action_name[0, 1] or action[0]
	compactActionPattern = regexp.MustCompile(`^([a-zA-Z0-9_]+)\[([\d,\s]+)\]$`)
)

// SlotExtractor pre-extracts file paths and URLs into indexed slots [0, 1, ...].
type SlotExtractor struct{}

// NewSlotExtractor constructs a new slot extractor.
func NewSlotExtractor() *SlotExtractor {
	return &SlotExtractor{}
}

// ExtractSlots scans input query, replaces extracted paths and URLs with [0], [1], etc.,
// and returns the slotted query alongside the extracted slots slice.
func (e *SlotExtractor) ExtractSlots(input string) (string, []string) {
	var slots []string
	slotIndex := 0

	// 1. Extract URLs first to prevent URL paths from splitting
	slotted := urlPattern.ReplaceAllStringFunc(input, func(m string) string {
		slots = append(slots, m)
		token := fmt.Sprintf("[%d]", slotIndex)
		slotIndex++
		return token
	})

	// 2. Extract file paths
	slotted = filePathPattern.ReplaceAllStringFunc(slotted, func(m string) string {
		// Avoid replacing already slotted tokens like [0]
		if strings.HasPrefix(m, "[") && strings.HasSuffix(m, "]") {
			return m
		}
		slots = append(slots, m)
		token := fmt.Sprintf("[%d]", slotIndex)
		slotIndex++
		return token
	})

	return slotted, slots
}

// ResolveSlots injects extracted paths and URLs back into the RouteDecision.
func (e *SlotExtractor) ResolveSlots(decision *RouteDecision, slots []string) *RouteDecision {
	if decision == nil || len(slots) == 0 {
		return decision
	}

	// 1. Check if Action is in compact index notation: file_move[0, 1]
	if match := compactActionPattern.FindStringSubmatch(strings.TrimSpace(decision.Action)); len(match) == 3 {
		decision.Action = match[1]
		indicesStr := strings.Split(match[2], ",")
		if decision.Params == nil {
			decision.Params = make(map[string]any)
		}
		for i, idxStr := range indicesStr {
			idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
			if err == nil && idx >= 0 && idx < len(slots) {
				key := fmt.Sprintf("arg_%d", i)
				if i == 0 {
					decision.Target = slots[idx]
					key = "target"
				}
				decision.Params[key] = slots[idx]
			}
		}
	}

	// 2. Resolve Target slot [N]
	decision.Target = replaceSlotTokens(decision.Target, slots)

	// 3. Resolve Params slots
	if decision.Params != nil {
		for k, v := range decision.Params {
			if s, ok := v.(string); ok {
				decision.Params[k] = replaceSlotTokens(s, slots)
			}
		}
	}

	return decision
}

func replaceSlotTokens(text string, slots []string) string {
	for i, slot := range slots {
		token := fmt.Sprintf("[%d]", i)
		text = strings.ReplaceAll(text, token, slot)
	}
	return text
}

// ResolvePronouns resolves $file, $url, $recipe or pronouns like 'that file' using the Entity Frame.
func ResolvePronouns(query string, frame *db.SessionState) string {
	if frame == nil {
		return query
	}

	res := query
	if frame.LastFile != "" {
		res = strings.ReplaceAll(res, "$file", frame.LastFile)
		res = strings.ReplaceAll(res, "that file", frame.LastFile)
		res = strings.ReplaceAll(res, "the file", frame.LastFile)
	}
	if frame.LastURL != "" {
		res = strings.ReplaceAll(res, "$url", frame.LastURL)
		res = strings.ReplaceAll(res, "that url", frame.LastURL)
		res = strings.ReplaceAll(res, "the link", frame.LastURL)
	}
	if frame.LastRecipe != "" {
		res = strings.ReplaceAll(res, "$recipe", frame.LastRecipe)
		res = strings.ReplaceAll(res, "that recipe", frame.LastRecipe)
		res = strings.ReplaceAll(res, "the recipe", frame.LastRecipe)
	}

	return res
}
