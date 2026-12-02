// Package runner drives one Gemini job over ACP: it starts `agy acp`, sends the
// task, answers every permission request (safe list, deny list, or ask), takes
// mid-job messages from the inbox, and ends the job when Gemini ends its turn
// with nothing left to send.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/acp"
	"github.com/QueenRose4444/gemini-runner/internal/ask"
	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

// Options for one run.
type Options struct {
	Cfg     config.Config
	Folder  string
	AddDirs []string
	Task    string
	Job     *job.Job
	Asker   ask.Asker
	// Guard lists repository files (git config, hooks) changed since the
	// start; when it reports any, every request is denied and the job stops.
	Guard func() []string
}

// Preamble goes before the task so Gemini knows how refusals work.
const Preamble = `[gemini-runner] You are working unattended. Every shell command you run is checked first: plain build and test commands (go, cargo, npm test/run, pytest, read-only git) run at once, others are reviewed, which is slower, and a refused command ends your turn; you will then get a message saying why and what to do instead. Do not commit, push, stash, reset or switch branches: Claude reviews and commits your work afterwards. Read, search and list files with your own file tools (view_file, grep_search, list_dir), not shell commands. Stay inside the project folder. When you are finished, end with a short report: what you changed (files), what you ran and its result, and anything left undone.

Task:
`

type promptResult struct {
	seq   int
	stop  string
	usage job.Usage
	err   error
}

type run struct {
	o       Options
	j       *job.Job
	pol     *policy.Policy
	client  *acp.Client
	sid     string
	ctx     context.Context
	results chan promptResult

	mu        sync.Mutex
	seq       int            // latest prompt
	labels    map[int]string // prompt seq -> why it was sent
	texts     map[int]*strings.Builder
	recent    []string
	followups []string
	denies    int
	tooMany   bool
	halt      string // a reason to end the job at the next turn end
	qn        int
	askCost   float64
}

// Run runs the job to the end and returns its final state.
func Run(ctx context.Context, o Options) (job.Status, error) {
	r := &run{o: o, j: o.Job, results: make(chan promptResult, 8),
		labels: map[int]string{}, texts: map[int]*strings.Builder{}}
	roots := append([]string{o.Folder}, o.AddDirs...)
	pol, err := policy.New(o.Cfg.Rules, roots)
	if err != nil {
		return r.j.Snapshot(), err
	}
	r.pol = pol
	err = r.main(ctx)
	if err != nil {
		r.j.Update(func(s *job.Status) {
			if s.State == "running" || s.State == "starting" {
				s.State = "failed"
			}
			if s.Detail == "" {
				s.Detail = err.Error()
			}
		})
	}
	r.writeTexts()
	r.j.Update(func(s *job.Status) {
		s.Ended = time.Now()
		if r.askCost > 0 {
			s.Permissions.AskedCost = fmt.Sprintf("$%.4f", r.askCost)
		}
	})
	st := r.j.Snapshot()
	r.j.Event("end", map[string]any{"state": st.State, "detail": st.Detail})
	r.j.Say("END %s%s · %d prompts · %d tokens (%d in, %d out, %d cached) · %.0fs · allowed %d, denied %d, asked %d",
		st.State, detailSuffix(st.Detail), st.Prompts, st.Usage.Total, st.Usage.Input, st.Usage.Output,
		st.Usage.CachedRead, st.Seconds, st.Permissions.Allowed, st.Permissions.Denied, st.Permissions.Asked)
	return st, err
}

func detailSuffix(d string) string {
	if d == "" {
		return ""
	}
	return " (" + d + ")"
}

func (r *run) main(ctx context.Context) error {
	c := r.o.Cfg
	jobCtx, cancel := context.WithTimeout(ctx, time.Duration(c.JobTimeoutMinutes)*time.Minute)
	defer cancel()
	r.ctx = jobCtx

	args := []string{"acp"}
	for _, d := range r.o.AddDirs {
		args = append(args, "--add-dir", d)
	}
	cmd := exec.Command(c.AgyExe, args...)
	cmd.Dir = r.o.Folder
	proc.Hide(cmd)
	client, err := acp.Start(cmd, acp.Handlers{
		OnRequest: r.onRequest,
		OnNotify:  r.onNotify,
		OnFrame:   r.j.Frame,
		OnStderr:  func(l string) { r.j.Event("agy-stderr", map[string]any{"line": l}) },
	})
	if err != nil {
		return fmt.Errorf("start agy: %w", err)
	}
	r.client = client
	defer r.shutdown()
	r.j.Update(func(s *job.Status) { s.AgyPID = client.PID() })
	r.j.Say("agy acp started (pid %d) in %s", client.PID(), r.o.Folder)

	setup, scancel := context.WithTimeout(jobCtx, 2*time.Minute)
	defer scancel()
	var init struct {
		AgentInfo struct{ Name, Version string } `json:"agentInfo"`
	}
	if err := client.Call(setup, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "gemini-runner", "version": "0.1.0"},
	}, &init); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	var sess struct {
		SessionID string `json:"sessionId"`
	}
	if err := client.Call(setup, "session/new", map[string]any{"cwd": r.o.Folder, "mcpServers": []any{}}, &sess); err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	r.sid = sess.SessionID
	for _, kv := range [][2]string{{"model", c.Model}, {"thought_level", c.Effort}} {
		if kv[1] == "" {
			continue
		}
		if err := client.Call(setup, "session/set_config_option", map[string]any{"sessionId": r.sid, "configId": kv[0], "value": kv[1]}, nil); err != nil {
			return fmt.Errorf("set %s=%s: %w", kv[0], kv[1], err)
		}
	}
	if c.Mode != "" {
		if err := client.Call(setup, "session/set_mode", map[string]any{"sessionId": r.sid, "modeId": c.Mode}, nil); err != nil {
			return fmt.Errorf("set mode %s: %w", c.Mode, err)
		}
	}
	r.j.Update(func(s *job.Status) { s.State = "running"; s.SessionID = r.sid })
	r.j.Say("session %s · %s %s · mode %s · ask via %s", r.sid, c.Model, c.Effort, c.Mode, c.Ask.Via)
	r.j.Event("session", map[string]any{"sessionId": r.sid, "agent": init.AgentInfo.Name + " " + init.AgentInfo.Version,
		"model": c.Model, "effort": c.Effort, "mode": c.Mode})

	r.sendPrompt("task", Preamble+r.o.Task)

	inbox := time.NewTicker(500 * time.Millisecond)
	defer inbox.Stop()
	for {
		select {
		case res := <-r.results:
			r.j.Update(func(s *job.Status) { s.Usage.Add(res.usage) })
			r.mu.Lock()
			latest := res.seq == r.seq
			r.mu.Unlock()
			if !latest {
				r.j.Event("prompt-superseded", map[string]any{"seq": res.seq, "stop": res.stop})
				continue
			}
			if res.err != nil {
				return fmt.Errorf("prompt %d: %w", res.seq, res.err)
			}
			r.j.Event("turn-end", map[string]any{"seq": res.seq, "stop": res.stop, "usage": res.usage})
			if done, err := r.afterTurn(res.stop); done {
				return err
			}
		case <-inbox.C:
			for _, it := range job.TakeInbox(r.j.Dir) {
				if it.Stop {
					r.j.Say("STOP requested")
					r.stopTurn("stopped", "STOP file in inbox")
					return nil
				}
				if it.Text == "" {
					continue
				}
				r.j.Say("message → Gemini: %s", oneLine(it.Text, 120))
				r.j.Event("message", map[string]any{"file": it.Name, "text": it.Text})
				r.sendPrompt("message", it.Text)
			}
		case <-client.Done():
			return fmt.Errorf("agy exited unexpectedly: %v", client.ExitErr())
		case <-jobCtx.Done():
			if errors.Is(jobCtx.Err(), context.DeadlineExceeded) {
				r.stopTurn("timeout", fmt.Sprintf("job ran past %d minutes", c.JobTimeoutMinutes))
				return nil
			}
			r.stopTurn("stopped", "runner interrupted")
			return nil
		}
	}
}

// afterTurn handles the end of the latest prompt. done means the job is over.
func (r *run) afterTurn(stop string) (done bool, err error) {
	switch stop {
	case "end_turn":
	case "cancelled":
		r.j.Update(func(s *job.Status) { s.State = "cancelled" })
		return true, nil
	default:
		r.j.Update(func(s *job.Status) { s.State = "failed"; s.Detail = "stop reason " + stop })
		return true, nil
	}
	r.mu.Lock()
	tooMany := r.tooMany
	halt := r.halt
	fu := r.followups
	r.followups = nil
	r.mu.Unlock()
	if halt != "" {
		r.j.Update(func(s *job.Status) { s.State = "needs-help"; s.Detail = halt })
		return true, nil
	}
	if tooMany {
		r.j.Update(func(s *job.Status) {
			s.State = "needs-help"
			s.Detail = fmt.Sprintf("more than %d refused actions", r.o.Cfg.MaxDenies)
		})
		return true, nil
	}
	// messages that arrived as the turn ended go with the follow-ups
	for _, it := range job.TakeInbox(r.j.Dir) {
		if it.Stop {
			r.j.Update(func(s *job.Status) { s.State = "stopped"; s.Detail = "STOP file in inbox" })
			return true, nil
		}
		if it.Text != "" {
			r.j.Event("message", map[string]any{"file": it.Name, "text": it.Text})
			fu = append(fu, "Message from Claude: "+it.Text)
		}
	}
	if len(fu) > 0 {
		r.sendPrompt("follow-up", strings.Join(fu, "\n\n"))
		return false, nil
	}
	r.j.Update(func(s *job.Status) { s.State = "finished" })
	return true, nil
}

func (r *run) sendPrompt(label, text string) {
	r.mu.Lock()
	r.seq++
	seq := r.seq
	r.labels[seq] = label
	r.texts[seq] = &strings.Builder{}
	r.mu.Unlock()
	r.j.Update(func(s *job.Status) { s.Prompts++ })
	r.j.Event("prompt", map[string]any{"seq": seq, "label": label, "text": text})
	if label != "task" {
		r.j.Say("prompt %d (%s) sent", seq, label)
	}
	go func() {
		var res struct {
			StopReason string `json:"stopReason"`
			Usage      struct {
				Input      int `json:"inputTokens"`
				Output     int `json:"outputTokens"`
				CachedRead int `json:"cachedReadTokens"`
				Thought    int `json:"thoughtTokens"`
				Total      int `json:"totalTokens"`
			} `json:"usage"`
		}
		err := r.client.Call(r.ctx, "session/prompt", map[string]any{
			"sessionId": r.sid, "prompt": []map[string]string{{"type": "text", "text": text}},
		}, &res)
		u := res.Usage
		r.results <- promptResult{seq: seq, stop: res.StopReason, err: err,
			usage: job.Usage{Input: u.Input, Output: u.Output, CachedRead: u.CachedRead, Thought: u.Thought, Total: u.Total}}
	}()
}

// stopTurn cancels the running turn and records the final state.
func (r *run) stopTurn(state, detail string) {
	_ = r.client.Notify("session/cancel", map[string]any{"sessionId": r.sid})
	r.j.Update(func(s *job.Status) { s.State = state; s.Detail = detail })
	// wait briefly for the cancelled prompt to come back, for its usage
	t := time.NewTimer(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case res := <-r.results:
			r.j.Update(func(s *job.Status) { s.Usage.Add(res.usage) })
			r.mu.Lock()
			latest := res.seq == r.seq
			r.mu.Unlock()
			if latest {
				return
			}
		case <-t.C:
			return
		case <-r.client.Done():
			return
		}
	}
}

func (r *run) shutdown() {
	_ = r.client.CloseStdin()
	select {
	case <-r.client.Done():
	case <-time.After(15 * time.Second):
		r.j.Event("kill", map[string]any{"pid": r.client.PID(), "why": "agy did not exit 15s after stdin closed"})
		_ = proc.KillTree(r.client.PID())
		select {
		case <-r.client.Done():
		case <-time.After(15 * time.Second):
			r.j.Event("kill-failed", map[string]any{"pid": r.client.PID()})
			r.j.Say("agy (pid %d) did not end after taskkill; giving up waiting", r.client.PID())
		}
	}
}

// ---- agent -> runner ----

// quietTools are read-only tools left out of the progress lines (still logged).
var quietTools = map[string]bool{"read_file": true, "view_file": true, "list_dir": true,
	"grep_search": true, "find_by_name": true}

func (r *run) onNotify(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var p struct {
		Update struct {
			Kind string `json:"sessionUpdate"`
			// an object for message chunks, an array for tool calls
			Content json.RawMessage `json:"content"`
			ID      string          `json:"toolCallId"`
			Name    string          `json:"name"`
			Title   string          `json:"title"`
			Status  string          `json:"status"`
			Raw     json.RawMessage `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	u := p.Update
	switch u.Kind {
	case "agent_message_chunk":
		var c struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &c) == nil && c.Type == "text" {
			r.mu.Lock()
			if b := r.texts[r.seq]; b != nil {
				b.WriteString(c.Text)
			}
			r.mu.Unlock()
		}
	case "tool_call":
		r.mu.Lock()
		r.recent = append(r.recent, u.Name+": "+oneLine(u.Title, 160))
		if len(r.recent) > 8 {
			r.recent = r.recent[len(r.recent)-8:]
		}
		r.mu.Unlock()
	case "tool_call_update":
		if u.Status == "completed" || u.Status == "failed" {
			r.j.Event("tool-"+u.Status, map[string]any{"id": u.ID, "name": u.Name, "title": u.Title,
				"output": oneLine(string(u.Raw), 600)})
			if u.Name != "" && !quietTools[u.Name] {
				r.j.Say("  %s %s: %s", u.Status, u.Name, oneLine(u.Title, 100))
			}
		}
	}
}

func (r *run) onRequest(method string, params json.RawMessage) (any, *acp.RPCError) {
	if method != "session/request_permission" {
		r.j.Event("unsupported-request", map[string]any{"method": method, "params": json.RawMessage(params)})
		r.j.Say("agy asked for %s, which the runner does not support", method)
		return nil, &acp.RPCError{Code: -32601, Message: "not supported by gemini-runner"}
	}
	var p struct {
		ToolCall struct {
			ID        string                     `json:"toolCallId"`
			Name      string                     `json:"name"`
			Kind      string                     `json:"kind"`
			Title     string                     `json:"title"`
			Raw       map[string]json.RawMessage `json:"rawInput"`
			Locations []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &acp.RPCError{Code: -32602, Message: "bad params"}
	}
	tc := p.ToolCall
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(tc.Raw[k], &s)
		return s
	}
	var action string
	var d policy.Decision
	switch {
	case tc.Kind == "execute" || tc.Name == "run_command":
		action = str("CommandLine")
		if action == "" {
			action = tc.Title
		}
		d = r.pol.Command(action)
	case tc.Kind == "edit":
		action = str("Path")
		if action == "" && len(tc.Locations) > 0 {
			action = tc.Locations[0].Path
		}
		d = r.pol.Edit(action)
	default:
		raw, _ := json.Marshal(tc.Raw)
		action = tc.Title + " " + oneLine(string(raw), 400)
		d = policy.Decision{Verdict: policy.Ask, Reason: "tool " + tc.Name + " (" + tc.Kind + ") needs a decision"}
	}
	start := time.Now()
	if r.o.Guard != nil {
		if changed := r.o.Guard(); len(changed) > 0 {
			d = policy.Decision{Verdict: policy.Deny, Reason: "git files changed during the job: " + strings.Join(changed, ", ")}
			r.mu.Lock()
			r.halt = d.Reason
			r.mu.Unlock()
		}
	}
	decision, reason, by, instead := string(d.Verdict), d.Reason, "policy", ""
	if d.Verdict == policy.Ask {
		decision, reason, by, instead = r.ask(tc.Kind, action, str("toolSummary"), d.Reason)
	}
	allow := decision == "allow"
	ms := time.Since(start).Milliseconds()
	r.j.Event("permission", map[string]any{"tool": tc.Name, "kind": tc.Kind, "action": action,
		"decision": decision, "reason": reason, "by": by, "instead": instead, "ms": ms})
	r.j.Say("%-7s %s: %s  [%s: %s]", strings.ToUpper(decision), tc.Name, oneLine(action, 110), by, oneLine(reason, 90))

	r.mu.Lock()
	if !allow {
		r.denies++
		if r.denies > r.o.Cfg.MaxDenies {
			r.tooMany = true
		} else {
			msg := fmt.Sprintf("The action `%s` was refused (%s).", oneLine(action, 300), reason)
			if instead != "" {
				msg += " Do this instead: " + instead + " Then carry on with the task."
			} else {
				msg += " Do not run it or a workaround for it. Carry on with the rest of the task; if the task cannot be finished without it, stop and say exactly what you need."
			}
			r.followups = append(r.followups, msg)
		}
	}
	r.mu.Unlock()
	r.j.Update(func(s *job.Status) {
		if allow {
			s.Permissions.Allowed++
		} else {
			s.Permissions.Denied++
		}
		if by != "policy" {
			s.Permissions.Asked++
		}
	})

	want := "reject_once"
	if allow {
		want = "allow_once"
	}
	opt := ""
	for _, o := range p.Options {
		if o.Kind == want {
			opt = o.ID
		}
	}
	if opt == "" {
		for _, o := range p.Options {
			if strings.HasPrefix(o.Kind, strings.Split(want, "_")[0]) {
				opt = o.ID
			}
		}
	}
	if opt == "" {
		return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil
	}
	return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": opt}}, nil
}

// ask gets a decision from the asker, denying on error or timeout.
func (r *run) ask(kind, action, summary, why string) (decision, reason, by, instead string) {
	r.mu.Lock()
	r.qn++
	id := fmt.Sprintf("q%03d", r.qn)
	recent := append([]string(nil), r.recent...)
	r.mu.Unlock()
	timeout := time.Duration(r.o.Cfg.Ask.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(r.ctx, timeout)
	defer cancel()
	q := ask.Question{ID: id, Task: r.o.Task, Folder: r.o.Folder, Kind: kind, Action: action,
		Summary: summary, Why: why, Recent: recent, Deadline: time.Now().Add(timeout).Format(time.RFC3339)}
	r.j.Say("ASK %s %s: %s (%s)", id, kind, oneLine(action, 110), why)
	a, err := r.o.Asker.Ask(ctx, q)
	if err != nil {
		return "deny", "no answer: " + oneLine(err.Error(), 200), "timeout/error", ""
	}
	if strings.HasPrefix(a.By, "claude") {
		var cost float64
		if _, e := fmt.Sscanf(a.By[strings.Index(a.By, "$")+1:], "%f", &cost); e == nil {
			r.mu.Lock()
			r.askCost += cost
			r.mu.Unlock()
		}
	}
	switch a.Decision {
	case "allow", "deny", "instead":
	default:
		return "deny", "unknown answer " + a.Decision, a.By, ""
	}
	return a.Decision, a.Reason, a.By, a.Instead
}

func (r *run) writeTexts() {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all strings.Builder
	last := ""
	for i := 1; i <= r.seq; i++ {
		t := ""
		if b := r.texts[i]; b != nil {
			t = b.String()
		}
		fmt.Fprintf(&all, "## Prompt %d (%s)\n\n%s\n\n", i, r.labels[i], t)
		if strings.TrimSpace(t) != "" {
			last = t
		}
	}
	_ = r.j.WriteFile("transcript.md", all.String())
	_ = r.j.WriteFile("final.md", last)
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
