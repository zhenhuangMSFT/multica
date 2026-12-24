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

// ResolveRecommendedChoice returns the canonical recommended choice for
// deterministic consensus comparison, or "" if no explicit unambiguous choice
// exists. Free-form prose with commentary stays advisory to avoid false
// consensus (e.g. "Go is unsafe; choose no-go" must never match "go").
func ResolveRecommendedChoice(kind string, options []string, recommendedChoice, recommendation string) string {
	if normalized, err := NormalizeDecisionRecommendedChoice(kind, options, recommendedChoice); err == nil && normalized != "" {
		return normalized
	}
	if normalized, err := NormalizeDecisionRecommendedChoice(kind, options, recommendation); err == nil && normalized != "" {
		return normalized
	}
	return ""
}
