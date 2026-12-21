package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFreehandACPScript impersonates `freehand [global-flags] acp` for unit
// tests, reproducing Freehand 0.1.5's ACP wire contract:
//   - initialize advertises loadSession=true, mcpCapabilities={http:true, sse:false}
//   - session/new returns {sessionId}
//   - session/load replays prior agent_message_chunk notifications before answering {}
//   - session/prompt emits thought/tool/text updates and returns {stopReason} (no usage)
//   - records argv to $FREEHAND_ARGS_FILE and JSON-RPC requests to $FREEHAND_REQUESTS_FILE
func fakeFreehandACPScript() string {
	return `#!/bin/sh
if [ -n "$FREEHAND_ARGS_FILE" ]; then
  printf '%s\n' "$@" > "$FREEHAND_ARGS_FILE"
fi
while IFS= read -r line; do
  if [ -n "$FREEHAND_REQUESTS_FILE" ]; then
    printf '%s\n' "$line" >> "$FREEHAND_REQUESTS_FILE"
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"freehand","version":"0.1.5"},"authMethods":[],"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true,"sse":false}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_freehand_new"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$FREEHAND_SESSION_NOT_FOUND" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Session not found: ses_gone"}}\n' "$id"
        exit 0
      fi
      if [ -n "$FREEHAND_LOAD_AUTH_ERROR" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32001,"message":"Authentication failed: invalid API key"}}\n' "$id"
        exit 0
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_existing","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"REPLAYED HISTORY MUST NOT LEAK"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      if [ -n "$FREEHAND_STOP_REASON" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"%s"}}\n' "$id" "$FREEHAND_STOP_REASON"
        continue
      fi
      if [ -n "$FREEHAND_PROVIDER_ERROR" ]; then
        printf 'AuthenticationError: HTTP 401 unauthorized api key\n' >&2
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
        continue
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_freehand_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"CURRENT FREEHAND ANSWER"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}\n' "$id"
      ;;
  esac
done
`
}

func writeFakeFreehandScript(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "freehand")
	writeTestExecutable(t, bin, []byte(script))
	return bin
}

func TestFreehandSessionNewAndPreACPFlags(t *testing.T) {
	t.Parallel()
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	argsFile := filepath.Join(t.TempDir(), "argv.txt")
	reqFile := filepath.Join(t.TempDir(), "reqs.jsonl")

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	b, err := New("freehand", Config{
		ExecutablePath: bin,
		Logger:         logger,
		Env: map[string]string{
			"FREEHAND_ARGS_FILE":     argsFile,
			"FREEHAND_REQUESTS_FILE": reqFile,
		},
	})
	if err != nil {
		t.Fatalf("New(freehand) error: %v", err)
	}

	mcpJSON := json.RawMessage(`{
		"mcpServers": {
			"local": {"command": "npx", "args": ["-y", "server"]},
			"remoteHttp": {"type": "http", "url": "https://mcp.example.com/v1"},
			"remoteSse": {"type": "sse", "url": "https://sse.example.com/events"}
		}
	}`)

	session, err := b.Execute(context.Background(), "hello freehand", ExecOptions{
		Cwd:           t.TempDir(),
		Model:         "gpt-6.1-sol",
		ThinkingLevel: "high",
		SystemPrompt:  "RUNTIME BRIEF",
		CustomArgs:    []string{"--provider", "openai-chat", "--help", "login", "--model", "ignored", "acp"},
		McpConfig:     mcpJSON,
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}
	if result.SessionID != "ses_freehand_new" {
		t.Fatalf("expected sessionID ses_freehand_new, got %q", result.SessionID)
	}
	if result.Output != "CURRENT FREEHAND ANSWER" {
		t.Fatalf("expected output CURRENT FREEHAND ANSWER, got %q", result.Output)
	}
	if result.Usage != nil {
		t.Fatalf("expected nil usage when Freehand reports no usage, got %+v", result.Usage)
	}

	// Verify pre-acp global flags order and blocked-arg filtering.
	argvBytes, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read argv file: %v", err)
	}
	argv := strings.Split(strings.TrimSpace(string(argvBytes)), "\n")
	wantArgv := []string{"--model", "gpt-6.1-sol", "--effort", "high", "--provider", "openai-chat", "acp"}
	if strings.Join(argv, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("argv mismatch:\ngot:  %v\nwant: %v", argv, wantArgv)
	}

	// Verify session/new received stdio + http MCP servers (sse filtered out)
	// and session/prompt received inline SystemPrompt.
	reqsBytes, err := os.ReadFile(reqFile)
	if err != nil {
		t.Fatalf("read requests file: %v", err)
	}
	reqs := string(reqsBytes)
	if !strings.Contains(reqs, `"remoteHttp"`) || !strings.Contains(reqs, `"local"`) {
		t.Fatalf("expected stdio and http MCP servers in session/new, got:\n%s", reqs)
	}
	if strings.Contains(reqs, `"remoteSse"`) {
		t.Fatalf("expected unsupported sse MCP server to be filtered out, got:\n%s", reqs)
	}
	if !strings.Contains(reqs, "RUNTIME BRIEF") {
		t.Fatalf("expected inline SystemPrompt in session/prompt, got:\n%s", reqs)
	}
}

func TestFreehandSessionLoadSuppressesReplay(t *testing.T) {
	t.Parallel()
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	b, err := New("freehand", Config{
		ExecutablePath: bin,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("New(freehand) error: %v", err)
	}

	session, err := b.Execute(context.Background(), "follow up", ExecOptions{
		Cwd:             t.TempDir(),
		ResumeSessionID: "ses_existing",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	var streamed []string
	for m := range session.Messages {
		if m.Type == MessageText {
			streamed = append(streamed, m.Content)
		}
	}
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}
	if result.SessionID != "ses_existing" {
		t.Fatalf("expected sessionID ses_existing, got %q", result.SessionID)
	}
	if strings.Contains(result.Output, "REPLAYED HISTORY") || strings.Contains(strings.Join(streamed, ""), "REPLAYED HISTORY") {
		t.Fatalf("session/load replay leaked into output=%q streamed=%v", result.Output, streamed)
	}
	if result.Output != "CURRENT FREEHAND ANSWER" {
		t.Fatalf("expected CURRENT FREEHAND ANSWER, got %q", result.Output)
	}
}

func TestFreehandSessionLoadFailureClassification(t *testing.T) {
	t.Parallel()
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	t.Run("stale session sets ResumeRejected", func(t *testing.T) {
		b, err := New("freehand", Config{
			ExecutablePath: bin,
			Logger:         logger,
			Env:            map[string]string{"FREEHAND_SESSION_NOT_FOUND": "1"},
		})
		if err != nil {
			t.Fatalf("New error: %v", err)
		}
		session, err := b.Execute(context.Background(), "hi", ExecOptions{
			Cwd:             t.TempDir(),
			ResumeSessionID: "ses_gone",
		})
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		for range session.Messages {
		}
		res := <-session.Result
		if res.Status != "failed" || !res.ResumeRejected {
			t.Fatalf("expected failed with ResumeRejected=true, got status=%q resumeRejected=%v err=%q", res.Status, res.ResumeRejected, res.Error)
		}
	})

	t.Run("auth error keeps ResumeRejected false", func(t *testing.T) {
		b, err := New("freehand", Config{
			ExecutablePath: bin,
			Logger:         logger,
			Env:            map[string]string{"FREEHAND_LOAD_AUTH_ERROR": "1"},
		})
		if err != nil {
			t.Fatalf("New error: %v", err)
		}
		session, err := b.Execute(context.Background(), "hi", ExecOptions{
			Cwd:             t.TempDir(),
			ResumeSessionID: "ses_existing",
		})
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		for range session.Messages {
		}
		res := <-session.Result
		if res.Status != "failed" || res.ResumeRejected {
			t.Fatalf("expected failed with ResumeRejected=false, got status=%q resumeRejected=%v err=%q", res.Status, res.ResumeRejected, res.Error)
		}
	})
}

func TestFreehandStopReasonAndProviderError(t *testing.T) {
	t.Parallel()
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	t.Run("cancelled stopReason maps to aborted", func(t *testing.T) {
		b, _ := New("freehand", Config{
			ExecutablePath: bin,
			Logger:         logger,
			Env:            map[string]string{"FREEHAND_STOP_REASON": "cancelled"},
		})
		session, err := b.Execute(context.Background(), "hi", ExecOptions{Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		for range session.Messages {
		}
		res := <-session.Result
		if res.Status != "aborted" {
			t.Fatalf("expected aborted, got status=%q err=%q", res.Status, res.Error)
		}
	})

	t.Run("max_tokens stopReason maps to failed", func(t *testing.T) {
		b, _ := New("freehand", Config{
			ExecutablePath: bin,
			Logger:         logger,
			Env:            map[string]string{"FREEHAND_STOP_REASON": "max_tokens"},
		})
		session, err := b.Execute(context.Background(), "hi", ExecOptions{Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		for range session.Messages {
		}
		res := <-session.Result
		if res.Status != "failed" || !strings.Contains(res.Error, "max_tokens") {
			t.Fatalf("expected failed mentioning max_tokens, got status=%q err=%q", res.Status, res.Error)
		}
	})

	t.Run("provider error on stderr promotes completed to failed", func(t *testing.T) {
		b, _ := New("freehand", Config{
			ExecutablePath: bin,
			Logger:         logger,
			Env:            map[string]string{"FREEHAND_PROVIDER_ERROR": "1"},
		})
		session, err := b.Execute(context.Background(), "hi", ExecOptions{Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		for range session.Messages {
		}
		res := <-session.Result
		if res.Status != "failed" {
			t.Fatalf("expected promoted failed status, got status=%q err=%q", res.Status, res.Error)
		}
	})

	t.Run("malformed mcp_config fails closed", func(t *testing.T) {
		b, _ := New("freehand", Config{ExecutablePath: bin, Logger: logger})
		_, err := b.Execute(context.Background(), "hi", ExecOptions{
			Cwd:       t.TempDir(),
			McpConfig: json.RawMessage(`{not valid json`),
		})
		if err == nil {
			t.Fatal("expected error for malformed mcp_config")
		}
	})
}
