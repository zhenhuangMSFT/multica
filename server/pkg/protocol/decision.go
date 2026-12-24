package protocol

import (
	"errors"
	"strings"
)

// NormalizeDecisionOptions validates the ordered labels shared by the CLI and API.
func NormalizeDecisionOptions(kind string, options []string) ([]string, error) {
	switch kind {
	case "input", "go_nogo":
		if len(options) != 0 {
			return nil, errors.New("options require kind choice")
		}
		return nil, nil
	case "choice":
		if len(options) < 2 || len(options) > 10 {
			return nil, errors.New("choice requires 2 to 10 options")
		}
	default:
		return nil, errors.New("kind must be go_nogo, input or choice")
	}
	labels := make([]string, 0, len(options))
	for _, option := range options {
		label := strings.TrimSpace(option)
		if label == "" || len(label) > 200 || strings.ContainsAny(label, "\r\n\x00") {
			return nil, errors.New("each option must be a nonempty single line of at most 200 bytes")
		}
		for _, previous := range labels {
			if strings.EqualFold(previous, label) {
				return nil, errors.New("options must be distinct")
			}
		}
		labels = append(labels, label)
	}
	return labels, nil
}

// NormalizeDecisionRecommendedChoice validates an optional structured choice
// paired with a decision request so agent-review consensus can compare exact
// choices without fragile prose matching.
func NormalizeDecisionRecommendedChoice(kind string, options []string, choice string) (string, error) {
	trimmed := strings.TrimSpace(choice)
	if trimmed == "" {
		return "", nil
	}
	switch kind {
	case "go_nogo":
		switch strings.ToLower(trimmed) {
		case "go":
			return "go", nil
		case "no_go", "no-go", "no go":
			return "no_go", nil
		default:
			return "", errors.New("recommended_choice for go_nogo must be go or no_go")
		}
	case "choice":
		for _, option := range options {
			if strings.EqualFold(option, trimmed) {
				return option, nil
			}
		}
		return "", errors.New("recommended_choice must match one of the listed options")
	case "input":
		return "", errors.New("recommended_choice is not supported for input decisions")
	default:
		return "", errors.New("kind must be go_nogo, input or choice")
	}
}

func hasTokenBoundary(s string, prefixLen int) bool {
	if len(s) == prefixLen {
		return true
	}
	switch s[prefixLen] {
	case ' ', '\t', '\r', '\n', ':', '-', '.', ',', '(', ';':
		return true
	}
	// Handle UTF-8 em-dash (—) or en-dash (–)
	rest := s[prefixLen:]
	return strings.HasPrefix(rest, "—") || strings.HasPrefix(rest, "–")
}

// ResolveRecommendedChoice returns the canonical recommended choice for
// deterministic consensus comparison, or "" if no unambiguous choice exists.
func ResolveRecommendedChoice(kind string, options []string, recommendedChoice, recommendation string) string {
	if normalized, err := NormalizeDecisionRecommendedChoice(kind, options, recommendedChoice); err == nil && normalized != "" {
		return normalized
	}
	rec := strings.TrimSpace(recommendation)
	if rec == "" {
		return ""
	}
	switch kind {
	case "go_nogo":
		lower := strings.ToLower(rec)
		for _, prefix := range []string{"no_go", "no-go", "no go"} {
			if strings.HasPrefix(lower, prefix) && hasTokenBoundary(lower, len(prefix)) {
				return "no_go"
			}
		}
		if strings.HasPrefix(lower, "go") && hasTokenBoundary(lower, len("go")) {
			return "go"
		}
		return ""
	case "choice":
		for _, option := range options {
			if strings.EqualFold(rec, option) {
				return option
			}
		}
		lowerRec := strings.ToLower(rec)
		matched := ""
		for _, option := range options {
			lowerOpt := strings.ToLower(option)
			if strings.HasPrefix(lowerRec, lowerOpt) && hasTokenBoundary(lowerRec, len(lowerOpt)) {
				if matched != "" {
					return ""
				}
				matched = option
			}
		}
		return matched
	default:
		return ""
	}
}
