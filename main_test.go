package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sseDelta(content string, finishReason any) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"delta": map[string]any{"content": content}, "finish_reason": finishReason},
		},
	})
	return "data: " + string(b) + "\n\n"
}

func TestFinalAnswer(t *testing.T) {
	// Strips <think> blocks and outer code fences for code_only
	got, err := finalAnswer("<think>secret</think>\n```go\nfunc f() {}\n```", "code_only", "")
	if err != nil || got != "func f() {}" {
		t.Fatalf("expected stripped code, got %q err=%v", got, err)
	}
	// Keeps markdown fences when output_format != code_only
	md := "```go\nfunc f() {}\n```"
	got, err = finalAnswer(md, "markdown", "")
	if err != nil || got != md {
		t.Fatalf("expected markdown preserved, got %q err=%v", got, err)
	}
	// Rejects hallucinated raw tool calls
	if _, err := finalAnswer("Let me check.\n<function_calls>\n<invoke name=\"grep\">", "markdown", "export const x = 1;"); err == nil {
		t.Fatalf("expected raw <function_calls> to be rejected")
	}
	if _, err := finalAnswer("<tool_call>\n{\"name\":\"grep\"}", "markdown", "export const x = 1;"); err == nil {
		t.Fatalf("expected raw <tool_call> to be rejected")
	}
	// Allows tool-call markup if context itself contains it
	markup := "<function_calls>\n<invoke name=\"grep\">\n</invoke>"
	got, err = finalAnswer(markup, "markdown", markup)
	if err != nil || got != markup {
		t.Fatalf("expected markup allowed when present in context, got %q err=%v", got, err)
	}
}

func TestWorkspaceSecurityAndGather(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "app.ts"), []byte("line1\nmatch_here\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink must be rejected
	_ = os.Symlink(filepath.Join(srcDir, "app.ts"), filepath.Join(srcDir, "link.ts"))
	if _, err := Gather(root, []Source{{Path: "src/link.ts"}}, nil, false); err == nil {
		t.Fatalf("expected symlink to be rejected")
	}
	// Traversal must be rejected
	if _, err := Gather(root, []Source{{Path: "../etc/passwd"}}, nil, false); err == nil {
		t.Fatalf("expected traversal to be rejected")
	}
	// Literal search filter
	needle := "match_here"
	out, err := Gather(root, []Source{{Path: "src/app.ts", Start: 1}}, &needle, false)
	if err != nil || out != "src/app.ts:2:match_here" {
		t.Fatalf("unexpected gather output: %q err=%v", out, err)
	}
	// Scratch file in OS temp dir
	tmpLog := filepath.Join(t.TempDir(), "build.log")
	if err := os.WriteFile(tmpLog, []byte("ERR: failed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = Gather("", []Source{{Path: tmpLog}}, nil, true)
	if err != nil || !strings.Contains(out, "ERR: failed") {
		t.Fatalf("expected scratch temp log read, got %q err=%v", out, err)
	}
	// Oversized gather must report per-file char and line counts sorted largest first
	bigLine := strings.Repeat("x", 100) + "\n"
	if err := os.WriteFile(filepath.Join(srcDir, "huge.ts"), []byte(strings.Repeat(bigLine, 2500)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "small.ts"), []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Gather(root, []Source{{Path: "src/small.ts"}, {Path: "src/huge.ts"}}, nil, false)
	if err == nil {
		t.Fatalf("expected overflow error for oversized sources")
	}
	errMsg := err.Error()
	if !strings.Contains(errMsg, "262144-character limit") ||
		!strings.Contains(errMsg, "src/huge.ts") ||
		!strings.Contains(errMsg, "2500 lines") ||
		!strings.Contains(errMsg, "src/small.ts") ||
		!strings.Contains(errMsg, "3 lines") {
		t.Fatalf("expected per-file size/line breakdown, got: %s", errMsg)
	}
	if strings.Index(errMsg, "src/huge.ts") > strings.Index(errMsg, "src/small.ts") {
		t.Fatalf("expected largest file listed first, got: %s", errMsg)
	}
}

func TestEngineStreamingSQLiteDashboardAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "delegate_log.db")
	store, err := OpenLogStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var active int32
	var peak int32
	mode := "ok"
	var modeMu sync.Mutex
	slowGate := make(chan struct{})
	slowStarted := make(chan struct{}, 1)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(&active, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if cur <= p || atomic.CompareAndSwapInt32(&peak, p, cur) {
				break
			}
		}
		defer atomic.AddInt32(&active, -1)

		modeMu.Lock()
		m := mode
		modeMu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		switch m {
		case "slow":
			_, _ = io.WriteString(w, sseDelta("live partial", nil))
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case slowStarted <- struct{}{}:
			default:
			}
			<-slowGate
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":" — complete"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1500,"completion_tokens":50}}`+"\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case "fail":
			_, _ = io.WriteString(w, sseDelta("<function_calls>\n<invoke name=\"grep\">", "stop"))
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case "503":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			time.Sleep(40 * time.Millisecond)
			_, _ = io.WriteString(w, sseDelta("ok", "stop"))
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}
	}))
	defer backend.Close()

	cfg := Config{
		HelperURL:      backend.URL,
		ModelAlias:     "test-model",
		TimeoutSec:     10,
		MaxConcurrency: 2,
		CooldownSec:    0.4,
	}
	engine := NewEngine(cfg, store)
	dash := httptest.NewServer(newDashboardMux(store))
	defer dash.Close()

	// 1. Live in-flight call appears in /api/calls active viewer
	modeMu.Lock()
	mode = "slow"
	modeMu.Unlock()

	var okOut string
	var okErr error
	done := make(chan struct{})
	go func() {
		okOut, okErr = engine.Run(context.Background(), DelegateArgs{
			TaskType:     "repo_scout",
			Instructions: "Map exports",
			Context:      "export const a = 1;",
			OutputFormat: "markdown",
			Report:       true,
		})
		close(done)
	}()
	<-slowStarted
	time.Sleep(80 * time.Millisecond)

	resp, err := http.Get(dash.URL + "/api/calls")
	if err != nil {
		t.Fatal(err)
	}
	var liveList CallsListResponse
	if err := json.NewDecoder(resp.Body).Decode(&liveList); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(liveList.Active) != 1 || liveList.Active[0].Status != "running" {
		t.Fatalf("expected 1 running active call, got %+v", liveList.Active)
	}

	close(slowGate)
	<-done
	if okErr != nil {
		t.Fatalf("slow call failed: %v", okErr)
	}
	var reportMap map[string]any
	if err := json.Unmarshal([]byte(okOut), &reportMap); err != nil {
		t.Fatal(err)
	}
	callID := reportMap["call_id"].(string)

	// 2. Failed call logged with error_message
	modeMu.Lock()
	mode = "fail"
	modeMu.Unlock()
	if _, err := engine.Run(context.Background(), DelegateArgs{
		TaskType:     "trace_flow",
		Instructions: "Trace",
		Context:      "fn main() {}",
		OutputFormat: "markdown",
	}); err == nil {
		t.Fatalf("expected hallucinated tool call error")
	}

	// 3. Dashboard HTML + /api/stats + /api/calls/<id>
	htmlResp, err := http.Get(dash.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(htmlResp.Body)
	htmlResp.Body.Close()
	if !strings.Contains(string(htmlBytes), "Delegate MCP Monitor") {
		t.Fatalf("dashboard HTML missing title")
	}

	statsResp, _ := http.Get(dash.URL + "/api/stats")
	var stats StatsResponse
	_ = json.NewDecoder(statsResp.Body).Decode(&stats)
	statsResp.Body.Close()
	if stats.TotalCalls != 2 || stats.OKCalls != 1 || stats.FailedCalls != 1 || stats.PromptTokens != 1500 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	detailResp, _ := http.Get(dash.URL + "/api/calls/" + callID)
	var detail CallRow
	_ = json.NewDecoder(detailResp.Body).Decode(&detail)
	detailResp.Body.Close()
	if detail.ResponseText == nil || *detail.ResponseText != "live partial — complete" {
		t.Fatalf("unexpected detail response: %+v", detail)
	}

	// 4. Cross-process concurrency cap via two Engine instances sharing the same SQLite store
	modeMu.Lock()
	mode = "ok"
	modeMu.Unlock()
	atomic.StoreInt32(&peak, 0)
	engine2 := NewEngine(cfg, store)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		eng := engine
		if i%2 == 1 {
			eng = engine2
		}
		go func(e *Engine) {
			defer wg.Done()
			if _, err := e.Run(context.Background(), DelegateArgs{
				TaskType:     "grep_summary",
				Instructions: "Summarize",
				Context:      "a.go:1:x",
			}); err != nil {
				t.Errorf("concurrent call failed: %v", err)
			}
		}(eng)
	}
	wg.Wait()
	if p := atomic.LoadInt32(&peak); p > 2 {
		t.Fatalf("expected shared cross-engine concurrency <= 2, got peak=%d", p)
	}

	// 5. Shared cooldown across Engine instances
	modeMu.Lock()
	mode = "503"
	modeMu.Unlock()
	if _, err := engine.Run(context.Background(), DelegateArgs{
		TaskType: "grep_summary", Instructions: "x", Context: "y",
	}); err == nil {
		t.Fatalf("expected 503 error")
	}
	// engine2 should immediately see cooldown from SQLite kv
	if _, err := engine2.Run(context.Background(), DelegateArgs{
		TaskType: "grep_summary", Instructions: "x", Context: "y",
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "cooldown") {
		t.Fatalf("expected shared cooldown on engine2, got %v", err)
	}
}

func TestMCPStdioRoundTrip(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseDelta("hello from go mcp", "stop"))
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer backend.Close()

	cfg := Config{HelperURL: backend.URL, ModelAlias: "m", TimeoutSec: 10, MaxConcurrency: 2, CooldownSec: 1}
	var out bytes.Buffer
	srv := &MCPServer{engine: NewEngine(cfg, nil), out: &out}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"delegate_task","arguments":{"task_type":"docs","instructions":"Summarize","context":"hello","output_format":"markdown"}}}`,
		"",
	}, "\n")

	if err := srv.ServeStdio(strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(&out)
	var replies []map[string]any
	for scanner.Scan() {
		var m map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		replies = append(replies, m)
	}
	if len(replies) != 3 {
		t.Fatalf("expected 3 JSON-RPC replies, got %d: %v", len(replies), replies)
	}
	last := replies[2]["result"].(map[string]any)
	content := last["content"].([]any)[0].(map[string]any)["text"].(string)
	if content != "hello from go mcp" {
		t.Fatalf("unexpected tool output: %q", content)
	}
	_ = fmt.Sprintf("verified %d replies", len(replies))
}

func TestTaskProfilesAndAnswerWords(t *testing.T) {
	var mu sync.Mutex
	var lastReq map[string]any
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		lastReq = body
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keep-alive\n\n")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"reasoning_content":"hidden"}}]}`+"\n\n")
		_, _ = io.WriteString(w, sseDelta("<thi", nil)+sseDelta("nk>private</think>\na.py:3", nil)+sseDelta("", "stop"))
		_, _ = io.WriteString(w, `data: {"choices":[]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer backend.Close()

	cfg := Config{HelperURL: backend.URL, ModelAlias: "test-model", TimeoutSec: 10, MaxConcurrency: 2, CooldownSec: 1}
	eng := NewEngine(cfg, nil)

	for task, prof := range taskProfiles {
		out, err := eng.Run(context.Background(), DelegateArgs{
			TaskType:     task,
			Instructions: "Do task",
			Context:      "x",
		})
		if err != nil || out != "a.py:3" {
			t.Fatalf("task %s failed: out=%q err=%v", task, out, err)
		}
		mu.Lock()
		req := lastReq
		mu.Unlock()
		if req["reasoning_effort"] != prof.ReasoningEffort ||
			int(req["reasoning_budget_tokens"].(float64)) != prof.ReasoningBudgetTokens ||
			int(req["max_tokens"].(float64)) != prof.MaxTokens {
			t.Fatalf("profile mismatch for %s: %+v", task, req)
		}
	}

	// answer_words included only when set, and validated
	w300 := 300
	if _, err := eng.Run(context.Background(), DelegateArgs{
		TaskType: "repo_scout", Instructions: "Map", Context: "x", AnswerWords: &w300,
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	msgs := lastReq["messages"].([]any)
	userMsg := msgs[1].(map[string]any)["content"].(string)
	mu.Unlock()
	if !strings.Contains(userMsg, "Answer length: at most 300 words") {
		t.Fatalf("expected answer_words instruction in user message: %q", userMsg)
	}
	w5 := 5
	if _, err := eng.Run(context.Background(), DelegateArgs{
		TaskType: "repo_scout", Instructions: "Map", Context: "x", AnswerWords: &w5,
	}); err == nil {
		t.Fatalf("expected answer_words=5 to fail validation")
	}
}

func TestInvalidInputsAndTruncatedStreams(t *testing.T) {
	var streamMu sync.Mutex
	var streamBody string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		streamMu.Lock()
		body := streamBody
		streamMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	defer backend.Close()

	cfg := Config{HelperURL: backend.URL, ModelAlias: "m", TimeoutSec: 10, MaxConcurrency: 2, CooldownSec: 1}
	eng := NewEngine(cfg, nil)

	// Invalid arguments rejected before hitting backend
	badCases := []DelegateArgs{
		{TaskType: "shell", Instructions: "x", Context: "y"},
		{TaskType: "docs", Instructions: "", Context: "y"},
		{TaskType: "docs", Instructions: "x", Context: strings.Repeat("a", MaxContextChars+1)},
		{TaskType: "docs", Instructions: "x", Context: "y", OutputFormat: strings.Repeat("a", 257)},
	}
	for _, tc := range badCases {
		if _, err := eng.Run(context.Background(), tc); err == nil {
			t.Fatalf("expected validation error for %+v", tc)
		}
	}

	// Truncated / malformed / tool_calls streams rejected without opening circuit
	badStreams := []string{
		sseDelta("partial", nil),
		sseDelta("partial", "length") + "data: [DONE]\n\n",
		sseDelta("partial", "tool_calls") + "data: [DONE]\n\n",
		sseDelta("<think>secret-fragment", nil) + "data: [DONE]\n\n",
		"data: {bad}\n\ndata: [DONE]\n\n",
		sseDelta("partial", nil) + `data: {"error":{"message":"failed"}}` + "\n\ndata: [DONE]\n\n",
		"data: [DONE]\n\n",
	}
	for _, s := range badStreams {
		streamMu.Lock()
		streamBody = s
		streamMu.Unlock()
		_, err := eng.Run(context.Background(), DelegateArgs{TaskType: "docs", Instructions: "x", Context: "y"})
		if err == nil {
			t.Fatalf("expected error for stream %q", s)
		}
		if strings.Contains(err.Error(), "secret-fragment") {
			t.Fatalf("leaked partial reasoning in error: %v", err)
		}
	}
	// Circuit should still be open for a valid call
	streamMu.Lock()
	streamBody = sseDelta("ready", "stop") + "data: [DONE]\n\n"
	streamMu.Unlock()
	if out, err := eng.Run(context.Background(), DelegateArgs{TaskType: "docs", Instructions: "x", Context: "y"}); err != nil || out != "ready" {
		t.Fatalf("expected healthy recovery after bad streams, got out=%q err=%v", out, err)
	}
}

func TestStartupCheckGitAutoDetectAndUsage(t *testing.T) {
	// Closed port fails EnsureHelperRunning
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := probe.URL
	probe.Close()
	if err := EnsureHelperRunning(closedURL, 500*time.Millisecond); err == nil {
		t.Fatalf("expected EnsureHelperRunning to fail on closed port")
	}

	// Auto-detects git root from nested subdirectory when DELEGATE_WORKSPACE is unset
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(repo, "lib", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	t.Setenv("DELEGATE_WORKSPACE", "")
	if err := os.Chdir(nested); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveWorkspace("http://127.0.0.1:8080/v1/chat/completions")
	if err != nil {
		t.Fatalf("ResolveWorkspace failed: %v", err)
	}
	expectedRepo, _ := filepath.EvalSymlinks(repo)
	if resolved != expectedRepo {
		t.Fatalf("expected git root %q, got %q", expectedRepo, resolved)
	}

	// Usage recording and acceptance rate
	store, err := OpenLogStore(filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.StartCall("aaaaaaaaaaaa", "docs", "markdown", nil, "x", nil, nil)
	_ = store.FinishCall("aaaaaaaaaaaa", "ok", 100, nil, nil, nil, nil, nil, nil)
	usageStr, err := store.UsageJSON("aaaaaaaaaaaa", "accepted")
	if err != nil {
		t.Fatal(err)
	}
	var u map[string]any
	if err := json.Unmarshal([]byte(usageStr), &u); err != nil {
		t.Fatal(err)
	}
	if u["accepted"].(float64) != 1 || u["acceptance_rate"].(float64) != 1 {
		t.Fatalf("unexpected usage payload: %+v", u)
	}
}

func TestSkillInvariants(t *testing.T) {
	skillNames := []string{
		"delegate-search-logs",
		"delegate-repo-review",
		"delegate-tests",
		"delegate-docs",
		"delegate-data-schemas",
		"delegate-code-edit",
	}
	fallbackBlocks := map[string]bool{}
	for _, name := range skillNames {
		data, err := os.ReadFile(filepath.Join("skills", name, "SKILL.md"))
		if err != nil {
			t.Fatalf("missing skill %s: %v", name, err)
		}
		content := string(data)
		if !strings.HasPrefix(content, "---\nname: "+name+"\n") {
			t.Fatalf("frontmatter name mismatch in %s", name)
		}
		if !strings.Contains(strings.ToLower(content), "do not use for") {
			t.Fatalf("missing negative boundary in %s", name)
		}
		for _, leak := range []string{"basalt", "ollama", "llama.cpp"} {
			if strings.Contains(strings.ToLower(content), leak) {
				t.Fatalf("backend leak %q in %s", leak, name)
			}
		}
		if strings.Contains(content, ".tmp/") {
			t.Fatalf("hardcoded .tmp/ in %s", name)
		}
		const marker = "\n## Fallback & feedback\n"
		idx := strings.Index(content, marker)
		if idx == -1 {
			t.Fatalf("missing Fallback & feedback section in %s", name)
		}
		fallbackBlocks[content[idx:]] = true
	}
	if len(fallbackBlocks) != 1 {
		t.Fatalf("Fallback & feedback blocks drifted across skills (%d unique)", len(fallbackBlocks))
	}
}

func TestConfigFileAndHotReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	initial := `{"endpoint":"http://127.0.0.1:9001/v1/chat/completions","model":"model-a","max_concurrency":4,"dashboard":{"port":9999}}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := NewConfigLoader(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	c1 := loader.Current()
	if c1.ModelAlias != "model-a" || c1.MaxConcurrency != 4 || c1.DashboardPort != 9999 {
		t.Fatalf("unexpected initial config: %+v", c1)
	}

	// Update config.json with a newer mtime and verify hot-reload.
	updated := `{"endpoint":"http://127.0.0.1:9002/v1/chat/completions","model":"model-b","max_concurrency":2}`
	if err := os.WriteFile(cfgPath, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)

	c2 := loader.Current()
	if c2.ModelAlias != "model-b" || c2.HelperURL != "http://127.0.0.1:9002/v1/chat/completions" || c2.MaxConcurrency != 2 {
		t.Fatalf("expected hot-reloaded config, got %+v", c2)
	}
}

func TestNoBackendLeakInOutputsAndErrors(t *testing.T) {
	secretModel := "secret-local-qwen-32b"
	secretErr := "ollama-gateway-internal-error-xyz"
	var mode string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		switch mode {
		case "ok":
			_, _ = io.WriteString(w, sseDelta("clean answer", "stop"))
			_, _ = io.WriteString(w, `data: {"usage":{"prompt_tokens":10,"completion_tokens":5}}`+"\n\ndata: [DONE]\n\n")
		case "stream_err":
			_, _ = io.WriteString(w, fmt.Sprintf(`data: {"error":{"message":%q}}`+"\n\ndata: [DONE]\n\n", secretErr))
		case "http_err":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, secretErr)
		}
	}))
	defer backend.Close()

	cfg := Config{HelperURL: backend.URL, ModelAlias: secretModel, TimeoutSec: 10, MaxConcurrency: 2, CooldownSec: 1}
	eng := NewEngine(cfg, nil)

	checkNoLeak := func(label, text string) {
		t.Helper()
		for _, secret := range []string{secretModel, secretErr, backend.URL} {
			if strings.Contains(text, secret) {
				t.Fatalf("%s leaked backend detail %q in: %s", label, secret, text)
			}
		}
	}

	mode = "ok"
	out, err := eng.Run(context.Background(), DelegateArgs{
		TaskType: "docs", Instructions: "Summarize", Context: "hi", Report: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	checkNoLeak("report output", out)

	mode = "stream_err"
	_, err = eng.Run(context.Background(), DelegateArgs{TaskType: "docs", Instructions: "Summarize", Context: "hi"})
	if err == nil {
		t.Fatalf("expected stream error")
	}
	checkNoLeak("stream error", err.Error())

	mode = "http_err"
	_, err = eng.Run(context.Background(), DelegateArgs{TaskType: "docs", Instructions: "Summarize", Context: "hi"})
	if err == nil {
		t.Fatalf("expected http error")
	}
	checkNoLeak("http error", err.Error())

	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	if err := EnsureHelperRunning(closedURL, 300*time.Millisecond); err == nil {
		t.Fatalf("expected startup check error")
	} else if strings.Contains(err.Error(), closedURL) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("EnsureHelperRunning leaked endpoint info: %v", err)
	}
}
