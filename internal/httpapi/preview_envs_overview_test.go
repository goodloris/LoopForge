package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
)

func TestPreviewEnvOverview(t *testing.T) {
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	users := map[string]domain.User{}
	for _, name := range []string{"ov-owner", "ov-viewer", "ov-outsider", "ov-admin"} {
		if err := st.PutUser(domain.User{LoginName: name}); err != nil {
			t.Fatal(err)
		}
		users[name], _ = st.UserByLoginName(name)
	}
	if _, err := st.GrantPlatformAdmin("ov-admin"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(domain.Project{ID: "ov-proj", Name: "Demo", OwnerID: users["ov-owner"].ID, Members: []domain.ProjectMember{{UserID: users["ov-viewer"].ID, Role: "viewer"}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(domain.Project{ID: "ov-other", Name: "Other", OwnerID: users["ov-admin"].ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutIssue(domain.Issue{ID: "ov-issue", ProjectID: "ov-proj", Title: "Checkout page", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutAssistantSession(users["ov-owner"].ID, domain.AssistantSession{ID: "ov-chat", Title: "Owner's private chat"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	envs := []domain.PreviewEnvironment{
		{ID: "pe-chat", ProjectID: "ov-proj", ConversationID: "ov-chat", Status: domain.PreviewEnvReady, AdminPassword: "chat-pw", DeployedAt: now},
		{ID: "pe-issue", ProjectID: "ov-proj", IssueID: "ov-issue", Status: domain.PreviewEnvReady, DeployedAt: now.Add(-time.Hour)},
		{ID: "pe-other", ProjectID: "ov-other", LastRunID: "r", Status: domain.PreviewEnvFailed, DeployedAt: now.Add(-2 * time.Hour)},
		{ID: "pe-gone", ProjectID: "ov-proj", Status: domain.PreviewEnvDestroyed},
	}
	for _, env := range envs {
		if err := repo.SeedPreviewEnvironment(st, env, ""); err != nil {
			t.Fatal(err)
		}
	}
	eng := engine.New(st, nil)
	h := &previewEnvHandlers{deps: &deps{repo: st, engine: eng}}
	list := func(user, query string) previewEnvOverview {
		c, rec := workbenchContext(users[user], http.MethodGet, "/api/preview-envs"+query, bytes.NewBuffer(nil))
		h.all(c)
		var out previewEnvOverview
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("list %s%s: %d %s", user, query, rec.Code, rec.Body.String())
		}
		return out
	}
	ids := func(out previewEnvOverview) []string {
		var got []string
		for _, item := range out.Items {
			got = append(got, item.ID)
		}
		return got
	}

	// Administrators see every live environment, newest deploy first.
	admin := list("ov-admin", "")
	if got := ids(admin); len(got) != 3 || got[0] != "pe-chat" || got[1] != "pe-issue" || got[2] != "pe-other" {
		t.Fatalf("admin ids = %v", got)
	}
	if admin.ConversationTTLSeconds != int64((72*time.Hour)/time.Second) {
		t.Fatalf("default ttl = %d", admin.ConversationTTLSeconds)
	}
	byID := map[string]previewEnvOverviewItem{}
	for _, item := range admin.Items {
		byID[item.ID] = item
	}
	chat := byID["pe-chat"]
	if chat.Source != "conversation" || chat.Retention.Rule != engine.PreviewRetentionConversationTTL || chat.Retention.ExpiresAt.IsZero() ||
		!chat.ConversationLive || chat.ConversationOwner != "ov-owner" || chat.ProjectName != "Demo" || !chat.CanDestroy {
		t.Fatalf("admin chat item = %+v", chat)
	}
	// A private conversation's title stays with its creator.
	if chat.ConversationTitle != "" {
		t.Fatalf("admin sees private title %q", chat.ConversationTitle)
	}
	if item := byID["pe-issue"]; item.Source != "issue" || item.IssueTitle != "Checkout page" || item.Retention.Rule != engine.PreviewRetentionRequirement {
		t.Fatalf("issue item = %+v", item)
	}
	if item := byID["pe-other"]; item.Source != "run" || item.Retention.Rule != engine.PreviewRetentionManual {
		t.Fatalf("run item = %+v", item)
	}

	// Project readers see their projects only; viewers cannot destroy.
	viewer := list("ov-viewer", "")
	if got := ids(viewer); len(got) != 2 {
		t.Fatalf("viewer ids = %v", got)
	}
	for _, item := range viewer.Items {
		if item.CanDestroy {
			t.Fatalf("viewer may destroy %s", item.ID)
		}
	}
	if got := list("ov-outsider", ""); len(got.Items) != 0 {
		t.Fatalf("outsider ids = %v", ids(got))
	}
	owner := list("ov-owner", "?source=conversation")
	if len(owner.Items) != 1 || owner.Items[0].ConversationTitle != "Owner's private chat" || owner.Items[0].AdminPassword != "chat-pw" || !owner.Items[0].CanDestroy {
		t.Fatalf("owner conversation list = %+v", owner.Items)
	}

	// Filters, and the conversation lifetime once the TTL is off.
	if got := ids(list("ov-admin", "?projectId=ov-other")); len(got) != 1 || got[0] != "pe-other" {
		t.Fatalf("project filter = %v", got)
	}
	eng.SetComposePreviewConversationTTL(0)
	noTTL := list("ov-admin", "?rule=conversation")
	if noTTL.ConversationTTLSeconds != 0 || len(noTTL.Items) != 1 || noTTL.Items[0].ID != "pe-chat" || !noTTL.Items[0].Retention.ExpiresAt.IsZero() {
		t.Fatalf("no TTL list = %+v", noTTL)
	}
}
