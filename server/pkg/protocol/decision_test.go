package protocol

import "testing"

func TestNormalizeDecisionRecommendedChoice(t *testing.T) {
	got, err := NormalizeDecisionRecommendedChoice("go_nogo", nil, "No-Go")
	if err != nil || got != "no_go" {
		t.Fatalf("go_nogo normalize: got=%q err=%v", got, err)
	}
	got, err = NormalizeDecisionRecommendedChoice("choice", []string{"Internal", "Partners"}, "partners")
	if err != nil || got != "Partners" {
		t.Fatalf("choice normalize: got=%q err=%v", got, err)
	}
	if _, err := NormalizeDecisionRecommendedChoice("choice", []string{"Internal", "Partners"}, "Everyone"); err == nil {
		t.Fatal("expected error for unknown choice")
	}
	if _, err := NormalizeDecisionRecommendedChoice("input", nil, "anything"); err == nil {
		t.Fatal("expected error for input recommended choice")
	}
}

func TestResolveRecommendedChoice(t *testing.T) {
	if got := ResolveRecommendedChoice("go_nogo", nil, "", "Go is unsafe; choose no-go"); got != "" {
		t.Fatalf("ambiguous prose must stay advisory, got %q", got)
	}
	if got := ResolveRecommendedChoice("go_nogo", nil, "", "Go — staging checks passed"); got != "" {
		t.Fatalf("prose without explicit recommended_choice must stay advisory, got %q", got)
	}
	if got := ResolveRecommendedChoice("go_nogo", nil, "", "No-go"); got != "no_go" {
		t.Fatalf("exact no-go should resolve, got %q", got)
	}
	if got := ResolveRecommendedChoice("go_nogo", nil, "go", "Go — staging checks passed"); got != "go" {
		t.Fatalf("explicit recommended_choice go should resolve, got %q", got)
	}
	if got := ResolveRecommendedChoice("choice", []string{"Internal", "Partners"}, "", "Partners: lower risk"); got != "" {
		t.Fatalf("choice prose without explicit recommended_choice must stay advisory, got %q", got)
	}
	if got := ResolveRecommendedChoice("choice", []string{"Internal", "Partners"}, "", "Partners"); got != "Partners" {
		t.Fatalf("exact choice label should resolve, got %q", got)
	}
	if got := ResolveRecommendedChoice("choice", []string{"Internal", "Partners"}, "Internal", "Partners: lower risk"); got != "Internal" {
		t.Fatalf("explicit recommended_choice should take precedence, got %q", got)
	}
	if got := ResolveRecommendedChoice("input", nil, "", "Free-form answer"); got != "" {
		t.Fatalf("input kind must never auto-resolve, got %q", got)
	}
}

func TestNormalizeAndValidateFormDecision(t *testing.T) {
	questions, err := NormalizeDecisionQuestions("form", []DecisionQuestion{
		{
			Title: "Escalation cadence",
			Options: []DecisionQuestionOption{
				{Label: "Auto-advance after 4h", Description: "Up to 3 rounds", Recommended: true},
				{Label: "Manual follow-up", Description: "Single ping per head"},
			},
		},
		{
			ID:    "scope",
			Title: "Rollout scope",
			Options: []DecisionQuestionOption{
				{Label: "Pilot only", Recommended: true},
				{Label: "All workspaces"},
			},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(questions) != 2 || questions[0].ID != "q1" || questions[1].ID != "scope" {
		t.Fatalf("unexpected normalized questions: %+v", questions)
	}
	if _, err := NormalizeDecisionQuestions("choice", questions); err == nil {
		t.Fatal("expected error when questions supplied for non-form kind")
	}
	if _, err := NormalizeDecisionQuestions("form", []DecisionQuestion{
		{
			Title: "Too many recommended",
			Options: []DecisionQuestionOption{
				{Label: "A", Recommended: true},
				{Label: "B", Recommended: true},
			},
		},
	}); err == nil {
		t.Fatal("expected error when multiple options marked recommended")
	}

	canonical, parsed, err := ValidateFormDecisionAnswer(questions, `{"q1":"Auto-advance after 4h","scope":"All workspaces"}`)
	if err != nil {
		t.Fatalf("valid form answer rejected: %v", err)
	}
	if parsed["q1"] != "Auto-advance after 4h" || parsed["scope"] != "All workspaces" || canonical == "" {
		t.Fatalf("unexpected canonical answer: %s %+v", canonical, parsed)
	}
	if _, _, err := ValidateFormDecisionAnswer(questions, `{"q1":"Auto-advance after 4h"}`); err == nil {
		t.Fatal("expected error for incomplete form answer")
	}
	if _, _, err := ValidateFormDecisionAnswer(questions, `{"q1":"Unlisted","scope":"Pilot only"}`); err == nil {
		t.Fatal("expected error for unlisted option in form answer")
	}
}
