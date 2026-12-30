package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/mcpclient"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

// slowMCPServer answers tools/list after delay with one tool named tool.
func slowMCPServer(t *testing.T, delay time.Duration, tool string, lists *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "tools/list" {
			lists.Add(1)
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"` + tool + `","description":"slow tool","inputSchema":{"type":"object"}}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAgentToolListDoesNotWaitForSlowUpstreamMCP(t *testing.T) {
	resetAgentToolSessionsForTest()
	resetAgentToolCatalogCacheForTest()
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	user, ok := st.UserByLoginName("demo-owner")
	if !ok {
		t.Fatal("seed user")
	}
	var lists atomic.Int32
	slow := slowMCPServer(t, 1500*time.Millisecond, "search_docs", &lists)
	server := domain.MCPServerDefinition{ID: "agno-docs", Name: "Agno", ProjectID: "platform", Scope: "project", Transport: "http", URL: slow.URL}
	if err := st.PutMCPServer(server); err != nil {
		t.Fatal(err)
	}
	handler := New(st, engine.New(st, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "user", "pass")
	session := &AgentToolSession{
		UserID: user.ID, ProjectID: "platform", Mode: AgentToolScheduled,
		ExpiresAt: time.Now().Add(time.Minute), MCPServers: []domain.MCPServerDefinition{server},
		User: user, Final: make(chan AgentTerminalResult, 1),
	}
	if err := agentToolSessions.create(session); err != nil {
		t.Fatal(err)
	}
	list := func() (time.Duration, string) {
		req := httptest.NewRequest(http.MethodPost, "/internal/agent-tools/"+session.Token+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		started := time.Now()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("tools/list status=%d body=%s", rec.Code, rec.Body.String())
		}
		return time.Since(started), rec.Body.String()
	}

	elapsed, body := list()
	if elapsed > agentToolCatalogBudget+400*time.Millisecond {
		t.Fatalf("tools/list took %s, budget %s", elapsed, agentToolCatalogBudget)
	}
	if !strings.Contains(body, `"agentflow__`) {
		t.Fatalf("platform tools missing while the upstream is slow: %s", body)
	}
	if strings.Contains(body, "search_docs") {
		t.Fatalf("slow upstream answered within the budget, the test did not exercise the timeout")
	}

	// The fetch keeps running in the background; once it lands the next
	// tools/list includes the upstream tools without waiting again.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := agentToolUpstreamCache.get(server.ID + "|" + server.URL); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background upstream fetch never filled the cache")
		}
		time.Sleep(20 * time.Millisecond)
	}
	elapsed, body = list()
	if elapsed > agentToolCatalogBudget {
		t.Fatalf("cached tools/list took %s", elapsed)
	}
	if !strings.Contains(body, "search_docs") || !strings.Contains(body, `"agentflow__`) {
		t.Fatalf("second tools/list lacks the upstream or platform tools: %s", body)
	}
	if n := lists.Load(); n != 1 {
		t.Fatalf("upstream tools/list called %d times, want one shared fetch", n)
	}
}

func TestAgentToolUpstreamCacheServesStaleWhileRefreshing(t *testing.T) {
	c := &agentToolCatalogCache{items: map[string]agentToolCatalogCacheEntry{}}
	c.items["k"] = agentToolCatalogCacheEntry{tools: []mcpclient.Tool{{Name: "old"}}, expiresAt: time.Now().Add(-time.Second)}
	release := make(chan struct{})
	var calls atomic.Int32
	list := func() ([]mcpclient.Tool, error) {
		calls.Add(1)
		<-release
		return []mcpclient.Tool{{Name: "new"}}, nil
	}
	tools, pending, err := c.toolsWithin("k", 50*time.Millisecond, list)
	if err != nil || pending || len(tools) != 1 || tools[0].Name != "old" {
		t.Fatalf("stale lookup tools=%v pending=%v err=%v, want the stale tools at once", tools, pending, err)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got, ok := c.get("k"); ok && got[0].Name == "new" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stale entry was not refreshed in the background")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Fatalf("refresh calls=%d", calls.Load())
	}
}

// A Bot turn lists tools once, right after the CLI starts. Opening the
// session warms the upstream catalog so a slow MCP is not hidden that turn.
func TestOpenAssistantToolSessionWarmsSlowUpstream(t *testing.T) {
	resetAgentToolSessionsForTest()
	resetAgentToolCatalogCacheForTest()
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	user, ok := st.UserByLoginName("demo-owner")
	if !ok {
		t.Fatal("seed user")
	}
	var lists atomic.Int32
	slow := slowMCPServer(t, 1500*time.Millisecond, "browse_data", &lists)
	server := domain.MCPServerDefinition{ID: "metabase", Name: "Metabase", ProjectID: "platform", Scope: "project", Transport: "http", URL: slow.URL}
	if err := st.PutMCPServer(server); err != nil {
		t.Fatal(err)
	}
	h := &assistantHandlers{deps: &deps{repo: st}}
	session, files, err := h.openAssistantToolSession(t.Context(), user, "platform", assistantExecMode{}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close(); files.Cleanup() })
	if lists.Load() == 0 {
		time.Sleep(100 * time.Millisecond)
	}
	if lists.Load() != 1 {
		t.Fatalf("upstream tools/list calls=%d right after opening, want a warming fetch", lists.Load())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := agentToolUpstreamCache.get(server.ID + "|" + server.URL); ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("warming fetch never filled the cache")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
