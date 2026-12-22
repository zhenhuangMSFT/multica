package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// freehandBlockedArgs are flags and subcommands hardcoded or owned by the
// daemon that must not be overridden by user-configured custom_args.
// `acp` is the protocol subcommand that drives the ACP JSON-RPC transport;
// overriding it or switching into another CLI mode (`login`, `logout`, `web`,
// `sessions`, `mcp`, `-p`/`--prompt`, `--json`, `--resume`, `--help`/`-h`)
// would break the daemon↔Freehand communication contract. `--model` and
// `--effort` are owned by the adapter when opts.Model / opts.ThinkingLevel
// are set.
var freehandBlockedArgs = map[string]blockedArgMode{
	"acp":      blockedStandalone,
	"--help":   blockedStandalone,
	"-h":       blockedStandalone,
	"login":    blockedStandalone,
	"logout":   blockedStandalone,
	"web":      blockedStandalone,
	"sessions": blockedStandalone,
	"mcp":      blockedStandalone,
	"-p":       blockedWithValue,
	"--prompt": blockedWithValue,
	"--json":   blockedStandalone,
	"--resume": blockedWithValue,
	"--model":  blockedWithValue,
	"--effort": blockedWithValue,
}

// freehandBackend implements Backend by spawning `freehand [global-flags] acp`
// and communicating via the standard ACP (Agent Client Protocol) JSON-RPC 2.0
// transport over stdin/stdout.
//
// Freehand's ACP server (verified against FreeHand 0.1.5 / docs/acp.md)
// exposes the same JSON-RPC protocol surface as Multica's shared hermesClient
// ACP transport, with a few Freehand-specific details:
//   - Process-level overrides (`--model`, `--effort`, and allowed operator
//     global flags such as `--provider` or `--api-base`) MUST appear before
//     the `acp` subcommand. Overrides apply to new sessions; ACP model/mode
//     selectors (`session/set_model`, `session/set_config_option`) are not
//     exposed.
//   - `session/new` and `session/load` require an existing absolute `cwd` and
//     accept `mcpServers` (stdio and Streamable HTTP `type: "http"`;
//     standalone SSE is not supported and is filtered by initialize
//     capabilities).
//   - Cross-run continuation uses `session/load` (not `session/resume`).
//     `session/load` replays saved messages and tool calls as `session/update`
//     notifications before answering, so `streamingCurrentTurn` starts false
//     and flips true only right before `session/prompt`.
//   - Freehand headless/ACP sessions do not automatically trust a project
//     directory, so `daemon.go` passes the Multica runtime brief inline via
//     `opts.SystemPrompt` (prepended to the turn prompt).
//   - Freehand 0.1.5 emits no token/cost usage notifications over ACP, so
//     `Result.Usage` remains nil unless a future version reports usage.
type freehandBackend struct {
	cfg Config
}

var (
	freehandReaderDrainGrace      = 2 * time.Second
	freehandNotificationQuietTime = 250 * time.Millisecond
)

// freehandMessageStream serializes sends and the final close so a late stdout
// reader cannot send on a closed channel.
type freehandMessageStream struct {
	ch     chan Message
	mu     sync.Mutex
	closed bool
}

func newFreehandMessageStream(size int) *freehandMessageStream {
	return &freehandMessageStream{ch: make(chan Message, size)}
}

func (s *freehandMessageStream) send(msg Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	trySend(s.ch, msg)
}

func (s *freehandMessageStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

func (b *freehandBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "freehand"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("freehand executable not found at %q: %w", execPath, err)
	}

	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("freehand mcp_config: %w", err)
	}

	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)

	var freehandArgs []string
	if opts.Model != "" {
		freehandArgs = append(freehandArgs, "--model", opts.Model)
	}
	if opts.ThinkingLevel != "" {
		freehandArgs = append(freehandArgs, "--effort", opts.ThinkingLevel)
	}
	freehandArgs = append(freehandArgs, filterCustomArgs(opts.CustomArgs, freehandBlockedArgs, b.cfg.Logger)...)
	acpPos := len(freehandArgs)
	freehandArgs = append(freehandArgs, "acp")

	cmd := b.cfg.commandAt(execPath).exec(runCtx, freehandArgs...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(freehandArgs, trustAgentCommandPositional(acpPos, "acp")))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stdin pipe: %w", err)
	}
	providerErr := newACPProviderErrorSniffer("freehand")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stderr pipe: %w", err)
	}

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start freehand: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[freehand:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	b.cfg.Logger.Info("freehand acp started", "pid", cmd.Process.Pid, "cwd", opts.Cwd)

	msgStream := newFreehandMessageStream(256)
	resCh := make(chan Result, 1)

	var deliverable acpDeliverableTracker
	// streamingCurrentTurn starts false so session/load transcript replay
	// notifications are dropped before session/prompt begins.
	var streamingCurrentTurn atomic.Bool

	promptDone := make(chan hermesPromptResult, 1)
	activity := make(chan struct{}, 1)

	c := &hermesClient{
		cfg:          b.cfg,
		stdin:        stdin,
		pending:      make(map[int]*pendingRPC),
		pendingTools: make(map[string]*pendingToolCall),
		acceptNotification: func(string) bool {
			return streamingCurrentTurn.Load()
		},
		onActivity: func() {
			select {
			case activity <- struct{}{}:
			default:
			}
		},
		onMessage: func(msg Message) {
			if !streamingCurrentTurn.Load() {
				return
			}
			if msg.Type == MessageToolUse {
				msg.Tool = kimiToolNameFromTitle(msg.Tool)
			}
			deliverable.observe(msg)
			msgStream.send(msg)
		},
		onPromptDone: func(result hermesPromptResult) {
			if !streamingCurrentTurn.Load() {
				return
			}
			select {
			case promptDone <- result:
			default:
			}
		},
	}

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			c.handleLine(line)
		}
		c.closeAllPending(fmt.Errorf("freehand process exited"))
	}()

	go func() {
		defer cancel()
		defer msgStream.close()
		defer close(resCh)
		defer func() {
			stdin.Close()
			_ = cmd.Wait()
			releaseProcessGroup(cmd)
		}()

		startTime := time.Now()
		finalStatus := "completed"
		var finalError string
		var sessionID string
		var resumeRejected bool
		var effectiveModel string

		initResult, err := c.request(runCtx, "initialize", map[string]any{
			"protocolVersion": 1,
			"clientInfo": map[string]any{
				"name":    "multica-agent-sdk",
				"version": "0.2.0",
			},
			"clientCapabilities": map[string]any{},
		})
		if err != nil {
			if runCtx.Err() == context.DeadlineExceeded {
				finalStatus = "timeout"
				finalError = fmt.Sprintf("freehand timed out during initialize: %v", timeout)
			} else if runCtx.Err() == context.Canceled {
				finalStatus = "aborted"
				finalError = fmt.Sprintf("freehand aborted: %v", err)
			} else {
				finalStatus = "failed"
				finalError = fmt.Sprintf("freehand initialize failed: %v", err)
			}
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}

		filteredMcp := filterACPMcpServersByCapability(mcpServers, extractACPMcpCapabilities(initResult), "freehand", b.cfg)
		if filteredMcp == nil {
			filteredMcp = []any{}
		}

		// Freehand requires an existing absolute cwd for both session/new and
		// session/load.
		cwd := opts.Cwd
		if cwd == "" {
			if wd, wdErr := os.Getwd(); wdErr == nil {
				cwd = wd
			} else {
				cwd = "."
			}
		} else if absCwd, absErr := filepath.Abs(cwd); absErr == nil {
			cwd = absCwd
		}

		if opts.ResumeSessionID != "" {
			result, err := c.request(runCtx, "session/load", map[string]any{
				"sessionId":  opts.ResumeSessionID,
				"cwd":        cwd,
				"mcpServers": filteredMcp,
			})
			if err != nil {
				finalStatus, finalError, resumeRejected = classifyACPResumeFailure(
					runCtx, "freehand", "session/load", err, timeout, b.cfg.Logger,
				)
				resCh <- Result{
					Status:         finalStatus,
					Error:          finalError,
					DurationMs:     time.Since(startTime).Milliseconds(),
					ResumeRejected: resumeRejected,
				}
				return
			}
			var changed bool
			sessionID, changed = resolveResumedSessionID(opts.ResumeSessionID, result)
			if changed {
				b.cfg.Logger.Warn("freehand returned a different session id on load — original was likely lost; continuing with the new id",
					"backend", "freehand",
					"requested", opts.ResumeSessionID,
					"actual", sessionID,
				)
			}
		} else {
			result, err := c.request(runCtx, "session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": filteredMcp,
			})
			if err != nil {
				if runCtx.Err() == context.DeadlineExceeded {
					finalStatus = "timeout"
					finalError = fmt.Sprintf("freehand timed out during session/new: %v", timeout)
				} else if runCtx.Err() == context.Canceled {
					finalStatus = "aborted"
					finalError = fmt.Sprintf("freehand aborted: %v", err)
				} else {
					finalStatus = "failed"
					finalError = fmt.Sprintf("freehand session/new failed: %v", err)
				}
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(result)
			if sessionID == "" {
				finalStatus = "failed"
				finalError = "freehand session/new returned no session ID"
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
		}

		c.sessionID = sessionID
		// Early session pin so a cancelled run still preserves the resume pointer.
		msgStream.send(Message{Type: MessageStatus, Status: "running", SessionID: sessionID})
		b.cfg.Logger.Info("freehand session ready", "session_id", sessionID)

		userText := prompt
		if opts.SystemPrompt != "" {
			userText = opts.SystemPrompt + "\n\n---\n\n" + prompt
		}

		// Best-effort session/cancel notification when the run context is
		// cancelled while session/prompt is in-flight.
		promptFinished := make(chan struct{})
		go func() {
			select {
			case <-runCtx.Done():
				cancelFrame, marshalErr := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/cancel",
					"params": map[string]any{
						"sessionId": sessionID,
					},
				})
				if marshalErr == nil {
					_ = c.writeLine(cancelFrame)
				}
			case <-promptFinished:
			}
		}()

		streamingCurrentTurn.Store(true)
		_, err = c.request(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": userText},
			},
		})
		close(promptFinished)

		if err != nil {
			if runCtx.Err() == context.DeadlineExceeded {
				finalStatus = "timeout"
				finalError = fmt.Sprintf("freehand timed out after %s", timeout)
			} else if runCtx.Err() == context.Canceled {
				finalStatus = "aborted"
				finalError = "execution cancelled"
			} else {
				finalStatus = "failed"
				finalError = fmt.Sprintf("freehand session/prompt failed: %v", err)
				if opts.ResumeSessionID != "" && isACPResumeRejected(err) {
					b.cfg.Logger.Warn("resumed session rejected at prompt time; clearing session id so the daemon retries fresh",
						"backend", "freehand",
						"session_id", sessionID,
					)
					sessionID = ""
					resumeRejected = true
				}
			}
		} else {
			select {
			case pr := <-promptDone:
				switch pr.stopReason {
				case "", "end_turn":
					// Normal completion.
				case "cancelled":
					finalStatus = "aborted"
					finalError = "freehand cancelled the prompt"
				default:
					finalStatus = "failed"
					finalError = fmt.Sprintf("freehand stopped with reason: %s", pr.stopReason)
				}
				effectiveModel = pr.modelID
				c.mergeUsage(pr.usage)
			default:
			}
			waitForACPNotificationQuiescence(runCtx, activity, readerDone, freehandNotificationQuietTime, freehandReaderDrainGrace)
		}

		duration := time.Since(startTime)
		b.cfg.Logger.Info("freehand finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())

		stdin.Close()
		cancel()

		drainCtx, drainCancel := context.WithTimeout(context.Background(), freehandReaderDrainGrace)
		select {
		case <-readerDone:
		case <-drainCtx.Done():
		}
		select {
		case <-stderrDone:
		case <-drainCtx.Done():
		}
		drainCancel()
		streamingCurrentTurn.Store(false)

		finalOutput, providerErrorOutput := deliverable.result()
		finalStatus, finalError = promoteACPResultOnProviderError(finalStatus, finalError, providerErrorOutput, providerErr)

		u := c.accumulatedUsage()
		var usageMap map[string]TokenUsage
		if acpUsagePresent(u) {
			model := effectiveModel
			if model == "" {
				model = opts.Model
			}
			if model == "" {
				model = "unknown"
			}
			usageMap = map[string]TokenUsage{model: u}
		}

		resCh <- Result{
			Status:         finalStatus,
			Output:         finalOutput,
			Error:          finalError,
			DurationMs:     duration.Milliseconds(),
			SessionID:      sessionID,
			ResumeRejected: resumeRejected,
			Usage:          usageMap,
		}
	}()

	return &Session{Messages: msgStream.ch, Result: resCh}, nil
}
