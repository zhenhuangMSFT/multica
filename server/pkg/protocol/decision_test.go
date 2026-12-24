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
	if got := ResolveRecommendedChoice("go_nogo", nil, "", "Go — staging checks passed"); got != "go" {
		t.Fatalf("expected go, got %q", got)
	}
	if got := ResolveRecommendedChoice("go_nogo", nil, "", "No-go until rollback is tested"); got != "no_go" {
		t.Fatalf("expected no_go, got %q", got)
	}
	if got := ResolveRecommendedChoice("go_nogo", nil, "", "Going forward later"); got != "" {
		t.Fatalf("expected empty for non-token boundary, got %q", got)
	}
	if got := ResolveRecommendedChoice("choice", []string{"Internal", "Partners"}, "", "Partners: lower risk"); got != "Partners" {
		t.Fatalf("expected Partners, got %q", got)
	}
	if got := ResolveRecommendedChoice("choice", []string{"Internal", "Partners"}, "Internal", "Partners: lower risk"); got != "Internal" {
		t.Fatalf("explicit recommended_choice should take precedence, got %q", got)
	}
	if got := ResolveRecommendedChoice("input", nil, "", "Free-form answer"); got != "" {
		t.Fatalf("input kind must never auto-resolve, got %q", got)
	}
}
