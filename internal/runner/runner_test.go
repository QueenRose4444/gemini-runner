package runner_test

// The test binary doubles as a fake `agy acp`: run with FAKE_AGENT=1 it speaks
// ACP on stdin/stdout using the frame shapes measured from agy 1.5.22
// (docs/how-it-works.md).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/ask"
	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/runner"
)

func TestMain(m *testing.M) {
	if os.Getenv("FAKE_AGENT") == "1" {
		fakeAgent()
		return
	}
	os.Exit(m.Run())
}

type frame struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// fakeAgent: prompt 1 runs "go test ./..." (expects allow) and "git push"
// (expects deny, then ends the turn as agy does). Prompt 2 must be the
// runner's follow-up naming the refusal; it replies "all done".
func fakeAgent() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<24)
	out := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		b, _ := json.Marshal(v)
		out.Write(append(b, '\n'))
		out.Flush()
	}
	next := func() frame {
		if !in.Scan() {
			os.Exit(0)
		}
		var f frame
		json.Unmarshal(in.Bytes(), &f)
		return f
	}
	update := func(u map[string]any) {
		send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
			"params": map[string]any{"sessionId": "S1", "update": u}})
	}
	permID := 0
	askPerm := func(cmd string) string {
		permID++
		id := fmt.Sprint(permID)
		tc := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "c" + id, "name": "run_command",
			"kind": "execute", "title": cmd, "status": "pending",
			"rawInput": map[string]any{"CommandLine": cmd, "toolSummary": "x"}}
		update(tc)
		send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission",
			"params": map[string]any{"sessionId": "S1", "toolCall": tc, "options": []map[string]string{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"}}}})
		for {
			f := next()
			if string(f.ID) == `"`+id+`"` && f.Method == "" {
				var r struct {
					Outcome struct{ OptionID string } `json:"outcome"`
				}
				json.Unmarshal(f.Result, &r)
				return r.Outcome.OptionID
			}
		}
	}
	reply := func(id json.RawMessage, result any) {
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	usage := map[string]int{"inputTokens": 100, "outputTokens": 10, "totalTokens": 110}
	prompts := 0
	for {
		f := next()
		switch f.Method {
		case "initialize":
			res := map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "fake", "version": "0"}}
			if os.Getenv("FAKE_RESUME") == "1" {
				res["agentCapabilities"] = map[string]any{"sessionCapabilities": map[string]any{"resume": map[string]any{}}}
			}
			if os.Getenv("FAKE_SYSPROMPT") == "1" {
				res["agentCapabilities"] = map[string]any{"_meta": map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": true}}}}
			}
			reply(f.ID, res)
		case "session/resume":
			if d := os.Getenv("FAKE_RECORD"); d != "" {
				os.WriteFile(filepath.Join(d, "session-resume.json"), f.Params, 0o644)
			}
			reply(f.ID, map[string]any{})
		case "session/new":
			if d := os.Getenv("FAKE_RECORD"); d != "" {
				os.WriteFile(filepath.Join(d, "session-new.json"), f.Params, 0o644)
			}
			reply(f.ID, map[string]any{"sessionId": "S1"})
		case "session/set_config_option", "session/set_mode":
			if d := os.Getenv("FAKE_RECORD"); d != "" && f.Method == "session/set_mode" {
				var m struct {
					ModeID string `json:"modeId"`
				}
				json.Unmarshal(f.Params, &m)
				fh, _ := os.OpenFile(filepath.Join(d, "modes.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				fmt.Fprintln(fh, m.ModeID)
				fh.Close()
			}
			reply(f.ID, map[string]any{})
		case "session/prompt":
			prompts++
			var p struct {
				Prompt []struct{ Text string } `json:"prompt"`
			}
			json.Unmarshal(f.Params, &p)
			if d := os.Getenv("FAKE_RECORD"); d != "" && prompts == 1 {
				os.WriteFile(filepath.Join(d, "prompt1.txt"), []byte(p.Prompt[0].Text), 0o644)
			}
			if os.Getenv("FAKE_SIMPLE") == "1" {
				// every prompt is answered; a review turn tries an edit and two commands
				if strings.HasPrefix(p.Prompt[0].Text, "Review turn") {
					askPerm("git diff")
					askPerm("go test ./...")
					permID++
					id := fmt.Sprint(permID)
					tc := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "c" + id, "name": "write_file",
						"kind": "edit", "title": "write", "status": "pending", "rawInput": map[string]any{"Path": "x.go"}}
					send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission",
						"params": map[string]any{"sessionId": "S1", "toolCall": tc, "options": []map[string]string{
							{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
							{"optionId": "deny", "name": "Deny", "kind": "reject_once"}}}})
					for f := next(); string(f.ID) != `"`+id+`"` || f.Method != ""; f = next() {
					}
				}
				first, _, _ := strings.Cut(p.Prompt[0].Text, "\n")
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": fmt.Sprintf("reply %d: %s", prompts, first)}})
				reply(f.ID, map[string]any{"stopReason": "end_turn", "usage": usage})
				continue
			}
			if prompts == 1 {
				if askPerm("go test ./...") == "allow" {
					// a completed update whose content is an array (as agy sends)
					update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "c1", "name": "run_command",
						"title": "go test ./...", "status": "completed", "content": []any{map[string]any{"type": "content"}},
						"rawOutput": map[string]any{"output": "ok", "exit_code": 0}})
				}
				askPerm("git push")
				reply(f.ID, map[string]any{"stopReason": "end_turn", "usage": usage})
				continue
			}
			text := "unexpected prompt"
			if strings.Contains(p.Prompt[0].Text, "git push") && strings.Contains(p.Prompt[0].Text, "refused") {
				text = "all done"
			}
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}})
			reply(f.ID, map[string]any{"stopReason": "end_turn", "usage": usage})
		}
	}
}

// When the guard reports changed git files, every request is denied and the
// job ends as needs-help instead of sending follow-ups.
func TestGuardStopsJob(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Finish()
	var out bytes.Buffer
	j, err := job.Create(c.JobsDir, "guard", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	st, err := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "t", Job: j,
		Asker: ask.Deny{}, Guard: func() []string { return []string{"config"} }})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if st.State != "needs-help" || st.Permissions.Allowed != 0 || st.Permissions.Denied != 2 || st.Prompts != 1 {
		t.Fatalf("status %+v\n%s", st, out.String())
	}
}

func TestRunWithFakeAgent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	work := t.TempDir()
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Finish()
	var out bytes.Buffer
	j, err := job.Create(c.JobsDir, "fake", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	st, err := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: work, Task: "test task", Job: j, Asker: ask.Deny{}})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if st.State != "finished" || st.Permissions.Allowed != 1 || st.Permissions.Denied != 1 || st.Prompts != 2 {
		t.Fatalf("status %+v\n%s", st, out.String())
	}
	if st.Usage.Total != 220 {
		t.Errorf("usage total %d, want 220", st.Usage.Total)
	}
	final, _ := os.ReadFile(filepath.Join(j.Dir, "final.md"))
	if strings.TrimSpace(string(final)) != "all done" {
		t.Errorf("final.md = %q", final)
	}
	ev, _ := os.ReadFile(filepath.Join(j.Dir, "events.jsonl"))
	if !bytes.Contains(ev, []byte(`"kind":"tool-completed"`)) {
		t.Errorf("no tool-completed event:\n%s", ev)
	}
	if !strings.Contains(out.String(), "DENY") || !strings.Contains(out.String(), "END finished") {
		t.Errorf("output:\n%s", out.String())
	}
}

type recordAsker struct{ qs []ask.Question }

func (a *recordAsker) Ask(_ context.Context, q ask.Question) (ask.Answer, error) {
	a.qs = append(a.qs, q)
	return ask.Answer{Decision: "allow", Reason: "fine", By: "test", Cost: 0.01}, nil
}

// Once build or test config changed, a safe-listed command goes to the judge
// with the diff instead of running at once.
func TestSurfaceChangeAsksJudge(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Finish()
	var out bytes.Buffer
	j, err := job.Create(c.JobsDir, "surface", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &recordAsker{}
	surface := func(int) ([]string, string, string) {
		return []string{"package.json"}, `+ "test": "git push"`, "k1"
	}
	st, err := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "t", Job: j,
		Asker: a, Surface: surface})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if len(a.qs) != 1 || a.qs[0].Action != "go test ./..." || !strings.Contains(a.qs[0].Diff, "git push") ||
		!strings.Contains(a.qs[0].Why, "package.json") {
		t.Fatalf("questions %+v\n%s", a.qs, out.String())
	}
	// git push is still denied by the deny list, without asking
	if st.State != "finished" || st.Permissions.Allowed != 1 || st.Permissions.Denied != 1 || st.Permissions.Asked != 1 ||
		st.Permissions.AskedCost != "$0.0100" {
		t.Fatalf("status %+v\n%s", st, out.String())
	}
}

// The runner's rules and the user's instructions go in agy's system prompt
// when agy offers it, and before the task when it does not.
func TestInstructionsPlacement(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	for _, sys := range []bool{true, false} {
		rec := t.TempDir()
		t.Setenv("FAKE_RECORD", rec)
		t.Setenv("FAKE_SYSPROMPT", map[bool]string{true: "1", false: "0"}[sys])
		c := config.Default()
		c.AgyExe = exe
		c.JobsDir = t.TempDir()
		c.Finish()
		var out bytes.Buffer
		j, err := job.Create(c.JobsDir, "instr", &out)
		if err != nil {
			t.Fatal(err)
		}
		_, err = runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "the task",
			Instructions: "never edit gen/", Job: j, Asker: ask.Deny{}})
		j.Close()
		if err != nil {
			t.Fatalf("run: %v\n%s", err, out.String())
		}
		newParams, _ := os.ReadFile(filepath.Join(rec, "session-new.json"))
		prompt, _ := os.ReadFile(filepath.Join(rec, "prompt1.txt"))
		var np struct {
			Meta struct {
				Antigravity struct {
					SystemPrompt struct{ Append string } `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		}
		json.Unmarshal(newParams, &np)
		appended := np.Meta.Antigravity.SystemPrompt.Append
		if sys {
			if !strings.HasPrefix(appended, "[gemini-runner]") || !strings.Contains(appended, "never edit gen/") {
				t.Errorf("system prompt append = %q", appended)
			}
			if string(prompt) != "the task" {
				t.Errorf("task prompt = %q, want the task alone", prompt)
			}
		} else {
			if appended != "" {
				t.Errorf("append sent to an agent that does not offer it: %q", appended)
			}
			if !strings.HasPrefix(string(prompt), "[gemini-runner]") || !strings.Contains(string(prompt), "never edit gen/") ||
				!strings.HasSuffix(string(prompt), "Task:\nthe task") {
				t.Errorf("task prompt = %q", prompt)
			}
		}
	}
}

// A --keep-open job: the first task ends and the job waits; a second task
// and a read-only review turn follow in the same session; DONE ends it.
func TestKeepOpen(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	t.Setenv("FAKE_SIMPLE", "1")
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Finish()
	var out bytes.Buffer
	j, err := job.Create(c.JobsDir, "keep", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var mu sync.Mutex
	var turns []string
	done := make(chan job.Status, 1)
	go func() {
		st, err := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "first", Job: j,
			Asker: ask.Deny{}, KeepOpen: true, IdleTimeout: time.Minute,
			OnIdle: func(n int, kind, asked, final string) {
				mu.Lock()
				turns = append(turns, fmt.Sprintf("%d %s %s | %s", n, kind, asked, final))
				mu.Unlock()
			},
			Diff: func() string { return "diff --git a/x b/x" }})
		if err != nil {
			t.Errorf("run: %v", err)
		}
		done <- st
	}()
	waitIdle := func(n int) {
		t.Helper()
		for i := 0; i < 200; i++ {
			mu.Lock()
			got := len(turns)
			mu.Unlock()
			if got >= n && j.Snapshot().State == "idle" {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("job not idle after turn %d: %+v\n%s", n, j.Snapshot(), out.String())
	}
	waitIdle(1)
	job.PutInbox(j.Dir, "1.task", "second")
	waitIdle(2)
	job.PutInbox(j.Dir, "2.review", "error handling")
	waitIdle(3)
	job.PutInbox(j.Dir, "DONE", "done")
	var st job.Status
	select {
	case st = <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("DONE did not end the job\n%s", out.String())
	}
	// the review's refusals get a follow-up prompt (4), as in any turn
	want := []string{"1 task first | reply 1: [gemini-runner]", "2 task second | reply 2: Next task:", "3 review error handling | reply 4: The action `go test ./...` was refused (review turn"}
	mu.Lock()
	defer mu.Unlock()
	if len(turns) != 3 {
		t.Fatalf("turns %q\n%s", turns, out.String())
	}
	for i, w := range want {
		if !strings.HasPrefix(turns[i], w) {
			t.Errorf("turn %d = %q, want prefix %q", i+1, turns[i], w)
		}
	}
	// the review turn: git diff allowed; go test and the edit refused
	if st.State != "finished" || st.Permissions.Allowed != 1 || st.Permissions.Denied != 2 {
		t.Fatalf("status %+v\n%s", st, out.String())
	}
}

// A task queued before DONE still runs: DONE waits for queued work.
func TestKeepOpenDoneAfterQueuedTask(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	t.Setenv("FAKE_SIMPLE", "1")
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Finish()
	var out bytes.Buffer
	j, err := job.Create(c.JobsDir, "keep2", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	job.PutInbox(j.Dir, "1.task", "second")
	job.PutInbox(j.Dir, "DONE", "done")
	var n int
	st, err := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "first", Job: j,
		Asker: ask.Deny{}, KeepOpen: true, IdleTimeout: time.Minute,
		OnIdle: func(int, string, string, string) { n++ }})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "finished" || n != 2 {
		t.Fatalf("state %s after %d turns, want finished after 2\n%s", st.State, n, out.String())
	}
}

// keepOpenJob starts a --keep-open job on the fake agent and returns it with
// a channel for its end state and a wait-for-idle helper.
func keepOpenJob(t *testing.T, mode string) (*job.Job, chan job.Status, func(n int), *bytes.Buffer) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGENT", "1")
	t.Setenv("FAKE_SIMPLE", "1")
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Mode = mode
	c.Finish()
	out := &bytes.Buffer{}
	j, err := job.Create(c.JobsDir, "k", out)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.Close)
	var mu sync.Mutex
	turns := 0
	done := make(chan job.Status, 1)
	go func() {
		st, _ := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "first", Job: j,
			Asker: ask.Deny{}, KeepOpen: true, IdleTimeout: time.Minute,
			OnIdle: func(int, string, string, string) { mu.Lock(); turns++; mu.Unlock() },
			Diff:   func() string { return "diff --git a/x b/x" }})
		done <- st
	}()
	wait := func(n int) {
		t.Helper()
		for i := 0; i < 200; i++ {
			mu.Lock()
			got := turns
			mu.Unlock()
			if got >= n && j.Snapshot().State == "idle" {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("not idle after turn %d\n%s", n, out.String())
	}
	return j, done, wait, out
}

// STOP while idle ends the job at once (no prompt to wait for).
func TestKeepOpenStopWhileIdle(t *testing.T) {
	j, done, wait, out := keepOpenJob(t, "")
	wait(1)
	t0 := time.Now()
	job.PutInbox(j.Dir, "STOP", "stop")
	select {
	case st := <-done:
		if st.State != "stopped" || time.Since(t0) > 5*time.Second {
			t.Fatalf("state %s after %s\n%s", st.State, time.Since(t0), out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("STOP did not end the idle job\n%s", out.String())
	}
}

// In accept-edits mode a review turn runs in default mode, then the mode
// goes back.
func TestKeepOpenReviewModeSwitch(t *testing.T) {
	rec := t.TempDir()
	t.Setenv("FAKE_RECORD", rec)
	j, done, wait, out := keepOpenJob(t, "accept-edits")
	wait(1)
	job.PutInbox(j.Dir, "1.review", "")
	wait(2)
	job.PutInbox(j.Dir, "2.done", "done")
	<-done
	b, _ := os.ReadFile(filepath.Join(rec, "modes.txt"))
	if got := strings.Fields(string(b)); strings.Join(got, ",") != "accept-edits,default,accept-edits" {
		t.Fatalf("modes %v\n%s", got, out.String())
	}
}

// resume continues the old session: session/resume with its ID, no new
// system prompt, and a prompt that says the session continues.
func TestResumeSession(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rec := t.TempDir()
	t.Setenv("FAKE_AGENT", "1")
	t.Setenv("FAKE_SIMPLE", "1")
	t.Setenv("FAKE_RESUME", "1")
	t.Setenv("FAKE_RECORD", rec)
	c := config.Default()
	c.AgyExe = exe
	c.JobsDir = t.TempDir()
	c.Finish()
	var out bytes.Buffer
	j, err := job.Create(c.JobsDir, "res", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	st, err := runner.Run(context.Background(), runner.Options{Cfg: c, Folder: t.TempDir(), Task: "more", Job: j,
		Asker: ask.Deny{}, ResumeSession: "OLD1"})
	if err != nil || st.State != "finished" || st.SessionID != "OLD1" {
		t.Fatalf("state %s session %s err %v\n%s", st.State, st.SessionID, err, out.String())
	}
	params, _ := os.ReadFile(filepath.Join(rec, "session-resume.json"))
	if !strings.Contains(string(params), `"sessionId":"OLD1"`) || strings.Contains(string(params), "_meta") {
		t.Errorf("session/resume params %s", params)
	}
	if _, err := os.Stat(filepath.Join(rec, "session-new.json")); err == nil {
		t.Error("session/new was called")
	}
	prompt, _ := os.ReadFile(filepath.Join(rec, "prompt1.txt"))
	if !strings.HasPrefix(string(prompt), "Next task (this session continues") || !strings.HasSuffix(string(prompt), "more") {
		t.Errorf("prompt %q", prompt)
	}
}
