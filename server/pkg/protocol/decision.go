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
