package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// fetchTimeline issues a GET /timeline request and returns the decoded entries
// + HTTP status. The endpoint returns a flat array of TimelineEntry sorted by
// (created_at, id) ascending (oldest first); see ListTimeline / #1929.
func fetchTimeline(t *testing.T, issueID string) ([]TimelineEntry, int) {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("GET", "/api/issues/"+issueID+"/timeline", nil)
	req = withURLParam(req, "id", issueID)
	testHandler.ListTimeline(w, req)
	var entries []TimelineEntry
	if w.Code == http.StatusOK {
		json.NewDecoder(w.Body).Decode(&entries)
	}
	return entries, w.Code
}

// createIssueForTimeline returns a freshly-created issue id and registers a
// cleanup so its timeline rows are deleted after the test.
func createIssueForTimeline(t *testing.T, title string) string {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":  title,
		"status": "todo",
	})
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateIssue: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var issue IssueResponse
	json.NewDecoder(w.Body).Decode(&issue)
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM activity_log WHERE issue_id = $1`, issue.ID)
		testPool.Exec(ctx, `DELETE FROM comment WHERE issue_id = $1`, issue.ID)
		testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, issue.ID)
	})
	return issue.ID
}

// seedTimelineEntries inserts <commentN> comments + <activityN> activities for
// the given issue with ascending timestamps. Returns the inserted ids in the
// order they were inserted (chronologically ascending).
func seedTimelineEntries(t *testing.T, issueID string, commentN, activityN int) (commentIDs, activityIDs []string) {
	t.Helper()
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Duration(commentN+activityN) * time.Minute)

	for i := 0; i < commentN; i++ {
		var id string
		ts := base.Add(time.Duration(i) * time.Minute)
		if err := testPool.QueryRow(ctx, `
			INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at)
			VALUES ($1, $2, 'member', $3, $4, 'comment', $5, $5)
			RETURNING id
		`, issueID, testWorkspaceID, testUserID, fmt.Sprintf("comment %d", i), ts).Scan(&id); err != nil {
			t.Fatalf("seed comment %d: %v", i, err)
		}
		commentIDs = append(commentIDs, id)
	}
	for i := 0; i < activityN; i++ {
		var id string
		ts := base.Add(time.Duration(commentN+i) * time.Minute)
		if err := testPool.QueryRow(ctx, `
			INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
			VALUES ($1, $2, 'member', $3, 'status_changed', '{"from":"todo","to":"in_progress"}'::jsonb, $4)
			RETURNING id
		`, testWorkspaceID, issueID, testUserID, ts).Scan(&id); err != nil {
			t.Fatalf("seed activity %d: %v", i, err)
		}
		activityIDs = append(activityIDs, id)
	}
	return
}

func TestListTimeline_ReturnsAllEntriesAscending(t *testing.T) {
	issueID := createIssueForTimeline(t, "All entries test")
	commentIDs, _ := seedTimelineEntries(t, issueID, 5, 0)

	entries, status := fetchTimeline(t, issueID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	// Handler tests don't register the activity listener (that lives in
	// cmd/server), so issue creation does not seed an auto-activity here.
	// We assert directly on the seeded comments.
	commentEntries := []TimelineEntry{}
	for _, e := range entries {
		if e.Type == "comment" {
			commentEntries = append(commentEntries, e)
		}
	}
	if got, want := len(commentEntries), len(commentIDs); got != want {
		t.Fatalf("comment count = %d, want %d", got, want)
	}
	for i, e := range commentEntries {
		if e.ID != commentIDs[i] {
			t.Errorf("entry %d: id = %s, want %s", i, e.ID, commentIDs[i])
		}
	}
}

func TestListTimeline_CommentIncludesRevision(t *testing.T) {
	issueID := createIssueForTimeline(t, "Comment revision projection")
	commentIDs, _ := seedTimelineEntries(t, issueID, 1, 0)
	if _, err := testPool.Exec(context.Background(), `UPDATE comment SET revision = 7 WHERE id = $1`, commentIDs[0]); err != nil {
		t.Fatalf("set comment revision: %v", err)
	}

	entries, status := fetchTimeline(t, issueID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	for _, entry := range entries {
		if entry.ID == commentIDs[0] {
			if entry.Revision != 7 {
				t.Fatalf("comment revision = %d, want 7", entry.Revision)
			}
			return
		}
	}
	t.Fatalf("comment %s missing from timeline", commentIDs[0])
}

func TestListTimeline_MergesCommentsAndActivities(t *testing.T) {
	issueID := createIssueForTimeline(t, "Merged entries test")
	seedTimelineEntries(t, issueID, 3, 2)

	entries, status := fetchTimeline(t, issueID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	// Verify chronological non-decreasing order across types.
	for i := 1; i < len(entries); i++ {
		if entries[i-1].CreatedAt > entries[i].CreatedAt {
			t.Errorf("not chronological at %d: %q then %q",
				i, entries[i-1].CreatedAt, entries[i].CreatedAt)
		}
	}
	// 3 seeded comments + 2 seeded activities = 5. Handler tests don't
	// register the activity listener, so there is no auto issue-created row.
	if got, want := len(entries), 5; got != want {
		t.Fatalf("entries = %d, want %d", got, want)
	}
}

func TestListTimeline_HydratesDepartedMemberIdentity(t *testing.T) {
	const (
		name      = "Former Timeline Member"
		avatarURL = "https://profiles.example.com/former.png"
	)
	userID := dbfx.User(
		t,
		name,
		fmt.Sprintf("former-timeline-%d@example.com", time.Now().UnixNano()),
		testutil.Cols{"avatar_url": avatarURL},
	)
	memberID := dbfx.Member(t, testWorkspaceID, userID, "member")
	issueID := dbfx.Issue(t, "Departed member timeline identity")
	commentID := dbfx.Comment(t, issueID, "Authored before leaving", testutil.Cols{
		"author_id": userID,
	})
	activityID := dbfx.Insert(t, "activity_log", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"issue_id":     issueID,
		"actor_type":   "member",
		"actor_id":     userID,
		"action":       "description_updated",
		"details":      testutil.Raw("'{}'::jsonb"),
	})

	// Membership is current workspace state. Timeline attribution must keep
	// resolving through the global user row after that state is removed.
	dbfx.Exec(t, `DELETE FROM member WHERE id = $1`, memberID)

	entries, status := fetchTimeline(t, issueID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	wantIDs := map[string]bool{commentID: false, activityID: false}
	for _, entry := range entries {
		if _, ok := wantIDs[entry.ID]; !ok {
			continue
		}
		wantIDs[entry.ID] = true
		if entry.ActorName != name {
			t.Errorf("entry %s actor_name = %q, want %q", entry.ID, entry.ActorName, name)
		}
		if entry.ActorAvatarURL != avatarURL {
			t.Errorf("entry %s actor_avatar_url = %q, want %q", entry.ID, entry.ActorAvatarURL, avatarURL)
		}
	}
	for id, found := range wantIDs {
		if !found {
			t.Errorf("timeline entry %s missing", id)
		}
	}
}

// fetchTimelineWrapped exercises the legacy wrapped response shape that
// stale Multica.app v0.2.26+ builds still expect — sending any of
// limit/before/after/around makes the server emit a TimelinePage-style
// object (entries DESC, null cursors, has_more_*=false) instead of the new
// flat array. Used to verify the boundary-compat path doesn't regress.
func fetchTimelineWrapped(t *testing.T, issueID, query string) (timelinePaginatedResponse, int) {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("GET", "/api/issues/"+issueID+"/timeline?"+query, nil)
	req = withURLParam(req, "id", issueID)
	testHandler.ListTimeline(w, req)
	var resp timelinePaginatedResponse
	if w.Code == http.StatusOK {
		json.NewDecoder(w.Body).Decode(&resp)
	}
	return resp, w.Code
}

// Boundary-compat: a stale client between #2128 and #1929 sends ?limit=50
// and parses the response with TimelinePageSchema. The handler must keep
// returning the wrapped object so that path doesn't fall back to an empty
// timeline.
func TestListTimeline_LegacyWrappedShape_OnPaginationParams(t *testing.T) {
	issueID := createIssueForTimeline(t, "Legacy wrapped shape test")
	commentIDs, _ := seedTimelineEntries(t, issueID, 3, 0)

	resp, status := fetchTimelineWrapped(t, issueID, "limit=50")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if resp.HasMoreBefore || resp.HasMoreAfter {
		t.Errorf("has_more_*: want false/false, got before=%v after=%v",
			resp.HasMoreBefore, resp.HasMoreAfter)
	}
	if resp.NextCursor != nil || resp.PrevCursor != nil {
		t.Errorf("cursors: want nil/nil, got next=%v prev=%v", resp.NextCursor, resp.PrevCursor)
	}
	// DESC order: most recent comment first; activity from issue-creation
	// sits at the bottom.
	commentEntries := []TimelineEntry{}
	for _, e := range resp.Entries {
		if e.Type == "comment" {
			commentEntries = append(commentEntries, e)
		}
	}
	if got, want := len(commentEntries), len(commentIDs); got != want {
		t.Fatalf("comment count = %d, want %d", got, want)
	}
	for i, e := range commentEntries {
		want := commentIDs[len(commentIDs)-1-i]
		if e.ID != want {
			t.Errorf("DESC entry %d: id = %s, want %s", i, e.ID, want)
		}
	}
}

func TestListTimeline_LegacyWrappedShape_AroundFillsTargetIndex(t *testing.T) {
	issueID := createIssueForTimeline(t, "Around target index test")
	commentIDs, _ := seedTimelineEntries(t, issueID, 5, 0)
	anchor := commentIDs[2] // pick a middle comment

	resp, status := fetchTimelineWrapped(t, issueID, "around="+anchor)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if resp.TargetIndex == nil {
		t.Fatalf("target_index: want non-nil for around mode")
	}
	if got := resp.Entries[*resp.TargetIndex].ID; got != anchor {
		t.Errorf("target_index points at %s, want anchor %s", got, anchor)
	}
}

func TestListTimeline_EmptyIssue(t *testing.T) {
	issueID := createIssueForTimeline(t, "Empty timeline test")
	entries, status := fetchTimeline(t, issueID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	// Handler tests don't wire the activity listener, so a freshly-created
	// issue with no comments has an empty timeline.
	if got := len(entries); got != 0 {
		t.Fatalf("entries = %d, want 0", got)
	}
}

func TestListTimeline_RecentWindowThreadAwareAndKillSwitch(t *testing.T) {
	ctx := context.Background()
	issueID := createIssueForTimeline(t, "Recent window thread-aware test")
	base := time.Now().UTC().Add(-2 * time.Hour)

	insertComment := func(parentID *string, body string, at time.Time) string {
		t.Helper()
		var id string
		var err error
		if parentID == nil {
			err = testPool.QueryRow(ctx, `
				INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at)
				VALUES ($1, $2, 'member', $3, $4, 'comment', $5, $5)
				RETURNING id
			`, issueID, testWorkspaceID, testUserID, body, at).Scan(&id)
		} else {
			err = testPool.QueryRow(ctx, `
				INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id, created_at, updated_at)
				VALUES ($1, $2, 'member', $3, $4, 'comment', $5, $6, $6)
				RETURNING id
			`, issueID, testWorkspaceID, testUserID, body, *parentID, at).Scan(&id)
		}
		if err != nil {
			t.Fatalf("insert comment %q: %v", body, err)
		}
		return id
	}

	// Thread 1: 1 root + 50 replies (51 rows total).
	root1 := insertComment(nil, "root 1", base)
	for i := 1; i <= 50; i++ {
		insertComment(&root1, fmt.Sprintf("reply %d", i), base.Add(time.Duration(i)*time.Minute))
	}

	// With ?recent=50, 1 thread of 51 comments must NOT set X-Timeline-Has-Older.
	w := httptest.NewRecorder()
	req := newRequest("GET", "/api/issues/"+issueID+"/timeline?recent=50", nil)
	req = withURLParam(req, "id", issueID)
	testHandler.ListTimeline(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := w.Header().Get(HeaderTimelineHasOlder); got != "" {
		t.Fatalf("%s = %q, want empty when no thread was omitted", HeaderTimelineHasOlder, got)
	}
	var oneThreadEntries []TimelineEntry
	if err := json.NewDecoder(w.Body).Decode(&oneThreadEntries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(oneThreadEntries) != 51 {
		t.Fatalf("len(entries) = %d, want 51", len(oneThreadEntries))
	}

	// Add 2 more threads, then bump thread 1 with a newest reply.
	root2 := insertComment(nil, "root 2", base.Add(51*time.Minute))
	root3 := insertComment(nil, "root 3", base.Add(52*time.Minute))
	latestReply1 := insertComment(&root1, "latest reply on root 1", base.Add(53*time.Minute))

	// With ?recent=2, only the 2 most recently active threads (root1 + root3)
	// are returned and X-Timeline-Has-Older is set because root2 was omitted.
	w2 := httptest.NewRecorder()
	req2 := newRequest("GET", "/api/issues/"+issueID+"/timeline?recent=2", nil)
	req2 = withURLParam(req2, "id", issueID)
	testHandler.ListTimeline(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w2.Code)
	}
	if got := w2.Header().Get(HeaderTimelineHasOlder); got != "true" {
		t.Fatalf("%s = %q, want true", HeaderTimelineHasOlder, got)
	}
	var twoThreadEntries []TimelineEntry
	if err := json.NewDecoder(w2.Body).Decode(&twoThreadEntries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	ids := map[string]bool{}
	for _, e := range twoThreadEntries {
		ids[e.ID] = true
	}
	if !ids[root1] || !ids[latestReply1] || !ids[root3] || ids[root2] {
		t.Fatalf("expected root1+latestReply1+root3 without root2; got len=%d", len(twoThreadEntries))
	}
}
