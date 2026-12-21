package handler

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
		{name: "small positive", raw: "3", want: 3, wantOK: true},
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

func makeTestComment(id uuid.UUID, parentID *uuid.UUID, at time.Time) db.Comment {
	c := db.Comment{
		ID:        pgtype.UUID{Bytes: id, Valid: true},
		CreatedAt: pgtype.Timestamptz{Time: at, Valid: true},
	}
	if parentID != nil {
		c.ParentID = pgtype.UUID{Bytes: *parentID, Valid: true}
	}
	return c
}

func TestSelectRecentCommentThreads(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	t.Run("one root plus 50 replies counts as one thread and reports omitted=false", func(t *testing.T) {
		rootID := uuid.New()
		comments := []db.Comment{makeTestComment(rootID, nil, base)}
		for i := 1; i <= 50; i++ {
			comments = append(comments, makeTestComment(uuid.New(), &rootID, base.Add(time.Duration(i)*time.Minute)))
		}
		got, omitted := selectRecentCommentThreads(comments, 50)
		if omitted {
			t.Fatal("expected omitted=false when all 51 comments belong to 1 thread")
		}
		if len(got) != 51 {
			t.Fatalf("len(got) = %d, want 51", len(got))
		}
	})

	t.Run("selects N most recently active distinct threads and keeps full subtrees", func(t *testing.T) {
		root1 := uuid.New()
		root2 := uuid.New()
		root3 := uuid.New()
		replyToRoot1 := uuid.New()
		comments := []db.Comment{
			makeTestComment(root1, nil, base),
			makeTestComment(root2, nil, base.Add(1*time.Minute)),
			makeTestComment(root3, nil, base.Add(2*time.Minute)),
			makeTestComment(replyToRoot1, &root1, base.Add(3*time.Minute)),
		}
		got, omitted := selectRecentCommentThreads(comments, 2)
		if !omitted {
			t.Fatal("expected omitted=true when 3rd thread is dropped")
		}
		if len(got) != 3 {
			t.Fatalf("len(got) = %d, want 3 (root1, root3, replyToRoot1)", len(got))
		}
		ids := map[string]bool{}
		for _, c := range got {
			ids[uuidToString(c.ID)] = true
		}
		if !ids[root1.String()] || !ids[replyToRoot1.String()] || !ids[root3.String()] || ids[root2.String()] {
			t.Fatalf("unexpected selected thread set: %v", ids)
		}
	})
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
