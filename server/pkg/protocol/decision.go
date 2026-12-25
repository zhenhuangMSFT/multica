package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// DecisionQuestionOption represents one selectable radio card option inside a
// multi-question form decision.
type DecisionQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// DecisionQuestion represents one question block inside a kind="form" decision.
type DecisionQuestion struct {
	ID      string                   `json:"id"`
	Title   string                   `json:"title"`
	Options []DecisionQuestionOption `json:"options"`
}

// NormalizeDecisionOptions validates the ordered labels shared by the CLI and API.
func NormalizeDecisionOptions(kind string, options []string) ([]string, error) {
	switch kind {
	case "input", "go_nogo", "form":
		if len(options) != 0 {
			return nil, errors.New("options require kind choice")
		}
		return nil, nil
	case "choice":
		if len(options) < 2 || len(options) > 10 {
			return nil, errors.New("choice requires 2 to 10 options")
		}
	default:
		return nil, errors.New("kind must be go_nogo, input, choice or form")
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

// NormalizeDecisionQuestions validates multi-question form payloads shared by
// the CLI and API.
func NormalizeDecisionQuestions(kind string, questions []DecisionQuestion) ([]DecisionQuestion, error) {
	if kind != "form" {
		if len(questions) != 0 {
			return nil, errors.New("questions require kind form")
		}
		return nil, nil
	}
	if len(questions) < 1 || len(questions) > 8 {
		return nil, errors.New("form requires 1 to 8 questions")
	}
	normalized := make([]DecisionQuestion, 0, len(questions))
	seenIDs := make(map[string]struct{}, len(questions))
	for idx, q := range questions {
		id := strings.TrimSpace(q.ID)
		if id == "" {
			id = fmt.Sprintf("q%d", idx+1)
		}
		if len(id) > 64 || strings.ContainsAny(id, "\r\n\x00") {
			return nil, errors.New("each question id must be a single line of at most 64 bytes")
		}
		idKey := strings.ToLower(id)
		if _, dup := seenIDs[idKey]; dup {
			return nil, errors.New("question ids must be distinct")
		}
		seenIDs[idKey] = struct{}{}

		title := strings.TrimSpace(q.Title)
		if title == "" || len(title) > 240 || strings.ContainsAny(title, "\r\n\x00") {
			return nil, errors.New("each question title must be a nonempty single line of at most 240 bytes")
		}
		if len(q.Options) < 2 || len(q.Options) > 8 {
			return nil, errors.New("each question requires 2 to 8 options")
		}
		opts := make([]DecisionQuestionOption, 0, len(q.Options))
		recommendedCount := 0
		for _, opt := range q.Options {
			label := strings.TrimSpace(opt.Label)
			if label == "" || len(label) > 200 || strings.ContainsAny(label, "\r\n\x00") {
				return nil, errors.New("each option label must be a nonempty single line of at most 200 bytes")
			}
			for _, prev := range opts {
				if strings.EqualFold(prev.Label, label) {
					return nil, errors.New("options within a question must be distinct")
				}
			}
			desc := strings.TrimSpace(opt.Description)
			if len(desc) > 240 || strings.ContainsAny(desc, "\r\n\x00") {
				return nil, errors.New("each option description must be a single line of at most 240 bytes")
			}
			if opt.Recommended {
				recommendedCount++
				if recommendedCount > 1 {
					return nil, errors.New("each question may mark at most one recommended option")
				}
			}
			opts = append(opts, DecisionQuestionOption{
				Label:       label,
				Description: desc,
				Recommended: opt.Recommended,
			})
		}
		normalized = append(normalized, DecisionQuestion{
			ID:      id,
			Title:   title,
			Options: opts,
		})
	}
	return normalized, nil
}

// ParseDecisionQuestions decodes normalized questions stored in issue metadata.
func ParseDecisionQuestions(raw string) []DecisionQuestion {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var questions []DecisionQuestion
	if err := json.Unmarshal([]byte(raw), &questions); err != nil {
		return nil
	}
	normalized, err := NormalizeDecisionQuestions("form", questions)
	if err != nil {
		return nil
	}
	return normalized
}

// ValidateFormDecisionAnswer verifies that a JSON object answer provides one
// listed option for every question in the form and returns canonical JSON.
func ValidateFormDecisionAnswer(questions []DecisionQuestion, rawAnswer string) (string, map[string]string, error) {
	if len(questions) == 0 {
		return "", nil, errors.New("form decision has no questions")
	}
	var submitted map[string]string
	if err := json.Unmarshal([]byte(rawAnswer), &submitted); err != nil || submitted == nil {
		return "", nil, errors.New("form answer must be a JSON object mapping question ids to selected options")
	}
	if len(submitted) != len(questions) {
		return "", nil, errors.New("answer every question in the form before submitting")
	}
	canonical := make(map[string]string, len(questions))
	for _, q := range questions {
		chosen, ok := submitted[q.ID]
		if !ok {
			return "", nil, errors.New("answer every question in the form before submitting")
		}
		chosen = strings.TrimSpace(chosen)
		matched := ""
		for _, opt := range q.Options {
			if opt.Label == chosen {
				matched = opt.Label
				break
			}
		}
		if matched == "" {
			return "", nil, fmt.Errorf("invalid option for question %q", q.ID)
		}
		canonical[q.ID] = matched
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return "", nil, errors.New("failed to encode form answer")
	}
	return string(encoded), canonical, nil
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
	case "form":
		return "", errors.New("recommended_choice is not supported for form decisions; mark recommended on individual question options")
	default:
		return "", errors.New("kind must be go_nogo, input, choice or form")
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
