package featureflags

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestIssueLengthyNavigationKillSwitch(t *testing.T) {
	ctx := context.Background()

	// Default enabled when no service or env override is configured.
	if !IssueLengthyNavigationEnabled(ctx, nil) {
		t.Fatal("expected IssueLengthyNavigationEnabled to default to true when service is nil")
	}

	// Kill-switch off via env override.
	t.Setenv("FF_ISSUE_LENGTHY_NAVIGATION", "off")
	svc, err := featureflag.NewServiceFromEnv()
	if err != nil {
		t.Fatalf("NewServiceFromEnv() failed: %v", err)
	}
	if IssueLengthyNavigationEnabled(ctx, svc) {
		t.Fatal("expected FF_ISSUE_LENGTHY_NAVIGATION=off to disable IssueLengthyNavigationEnabled")
	}
	pub := EvaluateFrontendPublicFlags(ctx, svc)
	if v, ok := pub[IssueLengthyNavigation]; !ok || v {
		t.Fatalf("expected EvaluateFrontendPublicFlags[%q]=false, got %v (present=%v)", IssueLengthyNavigation, v, ok)
	}
}
