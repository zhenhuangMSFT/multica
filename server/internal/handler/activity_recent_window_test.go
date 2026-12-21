package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestParseRecentLimit(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		want   int
		wantOK bool
	}{
		{name: "empty", raw: "", want: 0, wantOK: false},
		{name: "invalid", raw: "abc", want: 0, wantOK: false},
		{name: "zero", raw: "0", want: 0, wantOK: false},
		{name: "negative", raw: "-5", want: 0, wantOK: false},
		{name: "clamps below min", raw: "3", want: timelineRecentMin, wantOK: true},
		{name: "within bounds", raw: "50", want: 50, wantOK: true},
		{name: "clamps above hard cap", raw: "999999", want: timelineHardCap, wantOK: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseRecentLimit(tc.raw)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseRecentLimit(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestTakeNewestLimit(t *testing.T) {
	rows := []int{1, 2, 3, 4, 5}
	got, cut := takeNewestLimit(rows, 5)
	if cut || len(got) != 5 {
		t.Fatalf("expected uncut 5 rows, got len=%d cut=%v", len(got), cut)
	}

	got, cut = takeNewestLimit(rows, 3)
	if !cut || len(got) != 3 || got[0] != 3 || got[2] != 5 {
		t.Fatalf("expected newest 3 rows [3 4 5] with cut=true, got %v cut=%v", got, cut)
	}
}

func TestIssueLengthyNavigationKillSwitch(t *testing.T) {
	ctx := context.Background()

	// Default: enabled (nil service falls back to default=true).
	if !featureflags.IssueLengthyNavigationEnabled(ctx, nil) {
		t.Fatal("expected IssueLengthyNavigationEnabled to default to true")
	}
	pubDefault := featureflags.EvaluateFrontendPublicFlags(ctx, nil)
	if !pubDefault[featureflags.IssueLengthyNavigation] {
		t.Fatal("expected EvaluateFrontendPublicFlags to publish issue_lengthy_navigation=true by default")
	}

	// Kill-switch off via env override.
	t.Setenv("FF_ISSUE_LENGTHY_NAVIGATION", "off")
	svc, err := featureflag.NewServiceFromEnv()
	if err != nil {
		t.Fatalf("NewServiceFromEnv() failed: %v", err)
	}
	if featureflags.IssueLengthyNavigationEnabled(ctx, svc) {
		t.Fatal("expected FF_ISSUE_LENGTHY_NAVIGATION=off to disable IssueLengthyNavigationEnabled")
	}
	pubOff := featureflags.EvaluateFrontendPublicFlags(ctx, svc)
	if pubOff[featureflags.IssueLengthyNavigation] {
		t.Fatal("expected EvaluateFrontendPublicFlags to publish issue_lengthy_navigation=false when kill-switch is off")
	}
}
