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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/acp"
	"github.com/QueenRose4444/gemini-runner/internal/ask"
	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/mcp"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
	"github.com/QueenRose4444/gemini-runner/internal/text"
)

// Options for one run.
type Options struct {
	Cfg     config.Config
	Folder  string
	AddDirs []string
	Task    string
	// Instructions are the user's standing rules, added after the
	// Preamble in Gemini's system prompt.
	Instructions string
	// MCP is the session's MCP servers and tool rules (nil: none).
	MCP *mcp.Session
	// KeepOpen: when a task ends with nothing queued, the job waits
	// ("idle") for another task, a review or DONE in its inbox, up to
	// IdleTimeout. The job timeout then applies to each task.
	KeepOpen    bool
	IdleTimeout time.Duration
	// OnIdle is called as each task or review turn of a KeepOpen job ends
	// (not one cut short by STOP or a timeout):
	// n is the turn number, kind "task" or "review", text what was asked
	// (the task, or the review's focus) and final Gemini's last reply.
	OnIdle func(n int, kind, text, final string)
	// ResumeSession, when set, continues that earlier agy session
	// (session/resume) instead of starting one: Gemini keeps its context,
	// and its system prompt is the one the session was started with.
	ResumeSession string
	// OnTurn is called as turn n (2 and on) starts, before its prompt.
	OnTurn func(n int, kind, text string)
	// Diff returns the diff of the work so far, for a Gemini review turn.
	Diff func() string
	// ClaudeReview runs the Claude review while the job is idle; ctx ends
	// with the job.
	ClaudeReview func(ctx context.Context)
	Job          *job.Job
	Asker        ask.Asker
	// Guard lists repository files (git config, hooks) changed since the
	// start; when it reports any, every request is denied and the job stops.
	// It runs on every request and after every finished tool call.
	Guard func() []string
	// RepoCheck says why running git in a folder could be unsafe (a nested
	// repository made during the job), or "". See policy.Policy.RepoCheck.
	RepoCheck func(dir string) string
	// Surface lists build, test or tool-config files changed since the start,
	// with their diff and a key for the set of changes (review.Surface).
	Surface func(maxDiff int) (files []string, diff, key string)
	// Version is the runner's version, sent to agy.
	Version string
}

// maxSurfaceDiff caps the diff shown to the judge.
const maxSurfaceDiff = 8000

// messagePrefix starts every message passed on from the inbox, whether it
// arrives mid-turn or as a turn ends.
const messagePrefix = "Message from the user or the orchestrating chat:\n"

// Preamble tells Gemini how the runner works. It goes in agy's system
// prompt when agy offers that (_meta.antigravity.systemPrompt.append),
// otherwise before the task.
const Preamble = `[gemini-runner] You are working unattended. Every shell command you run is checked first: plain build and test commands (go, cargo, npm test/run, pytest, read-only git) run at once, others are reviewed, which is slower, and a refused command ends your turn; you will then get a message saying why and what to do instead. Do not commit, push, stash, reset or switch branches: Claude reviews and commits your work afterwards. Read, search and list files with your own file tools (view_file, grep_search, list_dir), not shell commands. Stay inside the project folder. When you are finished, end with a short report: what you changed (files), what you ran and its result, and anything left undone.`

// systemText is the Preamble and the user's instructions.
func (r *run) systemText() string {
	if s := strings.TrimSpace(r.o.Instructions); s != "" {
		return Preamble + "\n\nStanding instructions from the user:\n" + s
	}
	return Preamble
}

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
	redirects int
	tooMany   string          // why the job ends at the next turn end
	approved  map[string]bool // surface key + action -> the judge allowed it
	ended     bool            // the job loop is over: late requests are refused
	inflight  sync.WaitGroup  // permission requests being answered
	halt      string          // a reason to end the job at the next turn end
	qn        int
	askCost   float64

	// multi-task jobs (KeepOpen)
	turn       int       // task or review turn number, from 1
	turnSeq    int       // first prompt of the current turn
	turnStart  time.Time // when the current turn started
	idle       bool
	idleSince  time.Time
	reviewTurn bool   // the current turn is a read-only review
	turnText   string // what the current turn asked
	doneAfter  bool   // DONE arrived: end once the turn and queued work end
	pending    []job.InboxItem
	switched   bool               // agy was put in default mode for a review turn
	cancelJob  context.CancelFunc // ends the job's context (pending judge calls)
}

// maxReviewDiff caps the diff put in a Gemini review prompt.
const maxReviewDiff = 60000

// readOnlyGit: the only commands a review turn may run.
var readOnlyGit = regexp.MustCompile(`(?i)^\s*git(\.exe)?\s+(status|diff|log|show|blame|ls-files)\b`)

func (r *run) inReview() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reviewTurn
}

// Run runs the job to the end and returns its final state.
func Run(ctx context.Context, o Options) (job.Status, error) {
	r := &run{o: o, j: o.Job, results: make(chan promptResult, 8),
		labels: map[int]string{}, texts: map[int]*strings.Builder{}, approved: map[string]bool{}}
	roots := append([]string{o.Folder}, o.AddDirs...)
	pol, err := policy.New(o.Cfg.Rules, roots)
	if err != nil {
		return r.j.Snapshot(), err
	}
	pol.RepoCheck = o.RepoCheck
	r.pol = pol
	err = r.main(ctx)
	r.mu.Lock()
	r.ended = true
	r.mu.Unlock()
	// a request still waiting on the judge ends with the job's context
	// (the claude call is killed); wait for it so it does not write after END
	done := make(chan struct{})
	go func() { r.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		r.j.Event("inflight-timeout", nil)
	}
	if err != nil {
		r.j.Update(func(s *job.Status) {
			if job.Active(s.State) {
				s.State = "failed"
			}
			if s.Detail == "" {
				s.Detail = err.Error()
			}
		})
	}
	r.writeTexts()
	r.mu.Lock()
	cost := r.askCost
	r.mu.Unlock()
	r.j.Update(func(s *job.Status) {
		s.Ended = time.Now()
		if cost > 0 {
			s.Permissions.AskedCost = fmt.Sprintf("$%.4f", cost)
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
	if r.o.KeepOpen {
		// the job timeout applies to each task, checked on the inbox tick
		cancel()
		jobCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	r.cancelJob = cancel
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
	r.mu.Lock()
	r.client = client
	r.mu.Unlock()
	defer r.shutdown()
	r.j.Update(func(s *job.Status) { s.AgyPID = client.PID() })
	r.j.Say("agy acp started (pid %d) in %s", client.PID(), r.o.Folder)

	setup, scancel := context.WithTimeout(jobCtx, 2*time.Minute)
	defer scancel()
	var init struct {
		AgentInfo         struct{ Name, Version string } `json:"agentInfo"`
		AgentCapabilities struct {
			SessionCapabilities struct {
				Resume *struct{} `json:"resume"`
			} `json:"sessionCapabilities"`
			Meta struct {
				Antigravity struct {
					SystemPrompt struct {
						Append bool `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	if err := client.Call(setup, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "gemini-runner", "version": orDev(r.o.Version)},
	}, &init); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	var sess struct {
		SessionID     string         `json:"sessionId"`
		ConfigOptions []configOption `json:"configOptions"`
	}
	servers := []any{}
	if r.o.MCP != nil {
		servers = r.o.MCP.Params
	}
	newParams := map[string]any{"cwd": r.o.Folder, "mcpServers": servers}
	inSystem := init.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	if inSystem {
		newParams["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": r.systemText()}}}
	}
	if r.o.ResumeSession != "" {
		if init.AgentCapabilities.SessionCapabilities.Resume == nil {
			return fmt.Errorf("this agy does not offer session/resume")
		}
		// the system prompt stays the one the session started with
		delete(newParams, "_meta")
		newParams["sessionId"] = r.o.ResumeSession
		if err := client.Call(setup, "session/resume", newParams, nil); err != nil {
			return fmt.Errorf("session/resume %s: %w", r.o.ResumeSession, err)
		}
		sess.SessionID = r.o.ResumeSession
	} else if err := client.Call(setup, "session/new", newParams, &sess); err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	r.mu.Lock()
	r.sid = sess.SessionID
	r.mu.Unlock()
	for _, kv := range [][2]string{{"model", c.Model}, {"thought_level", c.Effort}} {
		if kv[1] == "" {
			continue
		}
		if err := checkOffered(sess.ConfigOptions, kv[0], kv[1]); err != nil {
			return err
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
	verb := "session"
	if r.o.ResumeSession != "" {
		verb = "resumed session"
	}
	r.j.Say("%s %s · %s %s · mode %s · ask via %s", verb, r.sid, c.Model, c.Effort, c.Mode, c.Ask.Via)
	r.j.Event("session", map[string]any{"sessionId": r.sid, "agent": init.AgentInfo.Name + " " + init.AgentInfo.Version,
		"model": c.Model, "effort": c.Effort, "mode": c.Mode, "rulesInSystemPrompt": inSystem,
		"instructions": len(r.o.Instructions), "resumed": r.o.ResumeSession != ""})

	r.mu.Lock()
	r.turn, r.turnSeq, r.turnStart, r.turnText = 1, 1, time.Now(), r.o.Task
	r.mu.Unlock()
	switch {
	case r.o.ResumeSession != "":
		r.sendPrompt("task", "Next task (this session continues; the same rules apply):\n"+r.o.Task)
	case inSystem:
		r.sendPrompt("task", r.o.Task)
	default:
		r.sendPrompt("task", r.systemText()+"\n\nTask:\n"+r.o.Task)
	}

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
					r.j.Say("STOP requested%s", leftNote(it.Left))
					r.stopTurn("stopped", "STOP file in inbox")
					return nil
				}
				if r.take(it) {
					return nil
				}
			}
			if r.o.KeepOpen && (r.nextPending() || r.overTime()) {
				return nil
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
	r.mu.Lock()
	halt := r.halt
	r.mu.Unlock()
	if halt != "" {
		r.j.Update(func(s *job.Status) { s.State = "needs-help"; s.Detail = halt })
		return true, nil
	}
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
	fu := r.followups
	r.followups = nil
	r.mu.Unlock()
	if tooMany != "" {
		r.j.Update(func(s *job.Status) { s.State = "needs-help"; s.Detail = tooMany })
		return true, nil
	}
	// messages that arrived as the turn ended go with the follow-ups;
	// tasks and reviews wait for the job to go idle
	for _, it := range job.TakeInbox(r.j.Dir) {
		if it.Stop {
			r.j.Say("STOP requested%s", leftNote(it.Left))
			r.j.Update(func(s *job.Status) { s.State = "stopped"; s.Detail = "STOP file in inbox" })
			return true, nil
		}
		switch {
		case it.Kind == "done":
			r.markDone()
		case it.Kind == "message" || (it.Kind == "task" && !r.o.KeepOpen):
			if it.Text != "" {
				r.j.Say("message → Gemini: %s", oneLine(it.Text, 120))
				r.j.Event("message", map[string]any{"file": it.Name, "text": it.Text})
				fu = append(fu, messagePrefix+it.Text)
			}
		default:
			r.queue(it)
		}
	}
	if len(fu) > 0 {
		r.sendPrompt("follow-up", strings.Join(fu, "\n\n"))
		return false, nil
	}
	r.mu.Lock()
	ending := r.doneAfter && len(r.pending) == 0
	r.mu.Unlock()
	if !r.o.KeepOpen || ending {
		if r.o.KeepOpen {
			r.turnFiles()
		}
		r.j.Update(func(s *job.Status) { s.State = "finished"; s.Detail = "" })
		return true, nil
	}
	return r.goIdle(), nil
}

// turnFiles hands the turn that just ended to OnIdle and returns its kind
// and number.
func (r *run) turnFiles() (kind string, n int) {
	r.writeTexts()
	r.mu.Lock()
	n, kind, from, asked := r.turn, "task", r.turnSeq, r.turnText
	if r.reviewTurn {
		kind = "review"
	}
	switched := r.switched
	r.switched = false
	r.mu.Unlock()
	if switched {
		_ = r.setMode(r.o.Cfg.Mode)
	}
	if r.o.OnIdle != nil {
		r.o.OnIdle(n, kind, asked, r.lastText(from))
	}
	return kind, n
}

// take handles one inbox item during the job loop. end means the job is
// over.
func (r *run) take(it job.InboxItem) (end bool) {
	r.mu.Lock()
	idle := r.idle
	r.mu.Unlock()
	switch it.Kind {
	case "done":
		if idle {
			r.j.Say("DONE: ending the job")
			r.j.Update(func(s *job.Status) { s.State = "finished"; s.Detail = "" })
			return true
		}
		r.markDone()
	case "message", "task":
		if it.Text == "" {
			return false
		}
		if idle {
			r.startTurn(it.Text, false)
			return false
		}
		if it.Kind == "task" && r.o.KeepOpen {
			r.queue(it)
			return false
		}
		r.j.Say("message → Gemini: %s", oneLine(it.Text, 120))
		r.j.Event("message", map[string]any{"file": it.Name, "text": it.Text})
		r.sendPrompt("message", messagePrefix+it.Text)
	case "review", "claude-review":
		if !r.o.KeepOpen {
			r.j.Say("%s request ignored: reviews during a job need --keep-open", it.Kind)
			return false
		}
		if !idle {
			r.queue(it)
			return false
		}
		if it.Kind == "review" {
			r.startTurn(it.Text, true)
			return false
		}
		r.claudeReview()
	}
	return false
}

func (r *run) markDone() {
	r.mu.Lock()
	r.doneAfter = true
	r.mu.Unlock()
	r.j.Say("DONE requested: the job ends when this turn and any queued work end")
}

func (r *run) queue(it job.InboxItem) {
	r.mu.Lock()
	r.pending = append(r.pending, it)
	n := len(r.pending)
	r.mu.Unlock()
	r.j.Say("%s queued (%d waiting): it starts when this turn ends", it.Kind, n)
}

// goIdle ends a turn of a KeepOpen job: the turn's files are written and
// the job waits. Queued requests start on the next inbox tick, after a
// STOP has been looked for.
func (r *run) goIdle() (end bool) {
	r.mu.Lock()
	n, kind := r.turn, "task"
	if r.reviewTurn {
		kind = "review"
	}
	r.idle, r.idleSince = true, time.Now()
	r.mu.Unlock()
	r.j.Update(func(s *job.Status) { s.State = "idle"; s.Detail = fmt.Sprintf("%s %d done", kind, n) })
	r.turnFiles()
	r.mu.Lock()
	r.reviewTurn = false
	r.mu.Unlock()
	r.j.Say("IDLE %s %d done: waiting for task, review or done (up to %s)", kind, n, r.o.IdleTimeout)
	return false
}

// nextPending starts one queued request while the job is idle, or ends the
// job when DONE came and nothing is queued. It reports whether the job is
// over.
func (r *run) nextPending() bool {
	r.mu.Lock()
	if !r.idle {
		r.mu.Unlock()
		return false
	}
	if len(r.pending) == 0 {
		ending := r.doneAfter
		r.mu.Unlock()
		if ending {
			r.j.Say("DONE: ending the job")
			r.j.Update(func(s *job.Status) { s.State = "finished"; s.Detail = "" })
		}
		return ending
	}
	it := r.pending[0]
	r.pending = r.pending[1:]
	r.mu.Unlock()
	return r.take(it)
}

// setMode sets agy's mode for the session.
func (r *run) setMode(mode string) error {
	if mode == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	err := r.client.Call(ctx, "session/set_mode", map[string]any{"sessionId": r.sid, "modeId": mode}, nil)
	if err != nil {
		r.j.Say("could not set agy mode %s: %v", mode, err)
	}
	return err
}

// startTurn sends a new task, or a read-only review of the work so far.
func (r *run) startTurn(msg string, review bool) {
	label, prompt := "task", "Next task:\n"+msg
	if review {
		diff := ""
		if r.o.Diff != nil {
			diff = r.o.Diff()
		}
		if strings.TrimSpace(diff) == "" {
			r.j.Say("review skipped: nothing has changed yet")
			return
		}
		if len(diff) > maxReviewDiff {
			diff, _ = text.Cut(diff, maxReviewDiff)
			diff += "\n[... diff cut ...]"
		}
		label = "review"
		prompt = "Review turn: do not change any files (edits, and commands other than read-only git, are refused). " +
			"Review the work done in this job so far, shown in the diff below, for bugs, missing tests, and anything that does not do what the tasks asked. " +
			"Read files with your own tools when you need more context. List findings most severe first, each with file:line and why it matters; say plainly if you find nothing."
		if strings.TrimSpace(msg) != "" {
			prompt += "\n\nFocus: " + msg
		}
		prompt += "\n\n```diff\n" + diff + "\n```"
		// in accept-edits mode agy writes files without asking: a review
		// turn runs in default mode, so every edit reaches the runner
		if r.o.Cfg.Mode == "accept-edits" {
			if err := r.setMode("default"); err != nil {
				r.j.Say("review skipped: agy could not be switched to default mode for it")
				return
			}
			r.mu.Lock()
			r.switched = true
			r.mu.Unlock()
		}
	}
	r.mu.Lock()
	r.turn++
	n := r.turn
	r.turnSeq, r.turnStart = r.seq+1, time.Now()
	r.idle, r.reviewTurn, r.turnText = false, review, msg
	r.denies, r.redirects, r.tooMany = 0, 0, ""
	r.mu.Unlock()
	if r.o.OnTurn != nil {
		r.o.OnTurn(n, label, msg)
	}
	r.j.Update(func(s *job.Status) { s.State = "running"; s.Detail = fmt.Sprintf("%s %d", label, n) })
	r.j.Event(label, map[string]any{"turn": n, "text": msg})
	r.j.Say("%s %d → Gemini: %s", strings.ToUpper(label), n, oneLine(orDash(msg), 120))
	r.sendPrompt(label, prompt)
}

func (r *run) claudeReview() {
	if r.o.ClaudeReview == nil {
		return
	}
	r.o.ClaudeReview(r.ctx)
	r.mu.Lock()
	r.idleSince = time.Now()
	r.mu.Unlock()
}

// overTime ends a KeepOpen job that was idle too long, or a turn that ran
// past the job timeout. It reports whether the job is over.
func (r *run) overTime() bool {
	r.mu.Lock()
	idle, since, start := r.idle, r.idleSince, r.turnStart
	r.mu.Unlock()
	if idle && r.o.IdleTimeout > 0 && time.Since(since) > r.o.IdleTimeout {
		r.j.Say("idle for %s: ending the job", r.o.IdleTimeout)
		r.j.Update(func(s *job.Status) { s.State = "finished"; s.Detail = "idle timeout" })
		return true
	}
	if limit := time.Duration(r.o.Cfg.JobTimeoutMinutes) * time.Minute; !idle && limit > 0 && time.Since(start) > limit {
		r.cancelJob() // a judge call still waiting ends first, as when a job's own timeout expires
		r.stopTurn("timeout", fmt.Sprintf("turn ran past %d minutes", r.o.Cfg.JobTimeoutMinutes))
		return true
	}
	return false
}

// lastText is the last non-empty reply from prompt seq from on.
func (r *run) lastText(from int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	last := ""
	for i := from; i <= r.seq; i++ {
		if b := r.texts[i]; b != nil && strings.TrimSpace(b.String()) != "" {
			last = b.String()
		}
	}
	return last
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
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
	if label != "task" && label != "review" {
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
	r.j.Update(func(s *job.Status) { s.State = state; s.Detail = detail })
	r.mu.Lock()
	idle := r.idle
	r.mu.Unlock()
	if idle {
		return // no prompt is running
	}
	_ = r.client.Notify("session/cancel", map[string]any{"sessionId": r.sid})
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
			// a workspace write needs no permission, so the git files are
			// checked again after every tool call, not only on requests
			r.checkGuard()
			r.j.Event("tool-"+u.Status, map[string]any{"id": u.ID, "name": u.Name, "title": u.Title,
				"output": oneLine(string(u.Raw), 600)})
			if u.Name != "" && !quietTools[u.Name] {
				r.j.Say("  %s %s: %s", u.Status, u.Name, oneLine(u.Title, 100))
			}
		}
	}
}

func (r *run) onRequest(method string, params json.RawMessage) (any, *acp.RPCError) {
	r.inflight.Add(1)
	defer r.inflight.Done()
	r.mu.Lock()
	ended := r.ended
	r.mu.Unlock()
	if ended {
		return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil
	}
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
	case tc.Name == "call_mcp_tool" || strings.HasPrefix(tc.Name, "mcp_"):
		// agy 1.5.30: call_mcp_tool {ServerName, ToolName, Arguments};
		// agy 1.5.22: mcp_<server>_<tool>
		name, _ := r.o.MCP.Split(tc.Name)
		if tc.Name == "call_mcp_tool" {
			name = r.o.MCP.Name(str("ServerName"), str("ToolName"))
		}
		args, _ := json.Marshal(tc.Raw["Arguments"])
		if tc.Raw["Arguments"] == nil {
			args, _ = json.Marshal(tc.Raw)
		}
		action = "MCP " + name + " " + oneLine(string(args), 400)
		switch r.o.MCP.Verdict(name) {
		case "deny":
			d = policy.Decision{Verdict: policy.Deny, Reason: "MCP deny rule: " + name}
		case "allow":
			d = policy.Decision{Verdict: policy.Allow, Reason: "MCP allow rule: " + name}
		default:
			d = policy.Decision{Verdict: policy.Ask, Reason: "MCP tool " + name + " is not on the allow list"}
		}
	case tc.Name == "run_command" || (tc.Name == "" && tc.Kind == "execute"):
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
	// a review turn only reads: Gemini's file reading tools are not asked;
	// everything else is refused except plain read-only git
	if r.inReview() {
		isCmd := tc.Name == "run_command" || (tc.Name == "" && tc.Kind == "execute")
		switch {
		case isCmd && d.Verdict == policy.Allow && readOnlyGit.MatchString(action) &&
			!strings.ContainsAny(action, ";&|") && !strings.Contains(action, "--output"):
		case isCmd:
			d = policy.Decision{Verdict: policy.Deny, Reason: "review turn: only read-only git commands (status, diff, log, show) run"}
		default:
			d = policy.Decision{Verdict: policy.Deny, Reason: "review turn: files are not changed and tools are not used; read files with your own tools"}
		}
	}
	start := time.Now()
	if why := r.checkGuard(); why != "" {
		d = policy.Decision{Verdict: policy.Deny, Reason: why}
	}
	// a command that runs project code runs build and test config the agent
	// may have changed: once it has, the judge sees the change first (and a
	// command asked anyway carries the change with it)
	diff, approvalKey := "", ""
	isExec := tc.Name == "run_command" || (tc.Name == "" && tc.Kind == "execute")
	if isExec && d.Verdict != policy.Deny && action != "" && r.o.Surface != nil && r.pol.RunsCode(action) {
		if files, dd, key := r.o.Surface(maxSurfaceDiff); len(files) > 0 {
			changed := "build, test or tool-config files changed during the job: " + strings.Join(files, ", ")
			switch d.Verdict {
			case policy.Allow:
				approvalKey = key + "\x00" + action
				r.mu.Lock()
				ok := r.approved[approvalKey]
				r.mu.Unlock()
				if ok {
					d.Reason = "safe list (same command approved for these config changes)"
				} else {
					diff = dd
					d = policy.Decision{Verdict: policy.Ask, Reason: "safe-listed, but " + changed}
				}
			case policy.Ask:
				diff = dd
				d.Reason += "; also " + changed
			}
		}
	}
	decision, reason, by, instead := string(d.Verdict), d.Reason, "policy", ""
	if d.Verdict == policy.Ask {
		decision, reason, by, instead = r.ask(tc.Kind, action, str("toolSummary"), d.Reason, diff)
		if decision == "allow" && approvalKey != "" {
			r.mu.Lock()
			r.approved[approvalKey] = true
			r.mu.Unlock()
		}
	}
	allow := decision == "allow"
	ms := time.Since(start).Milliseconds()
	r.j.Event("permission", map[string]any{"tool": tc.Name, "kind": tc.Kind, "action": action,
		"decision": decision, "reason": reason, "by": by, "instead": instead, "ms": ms})
	r.j.Say("%-7s %s: %s  [%s: %s]", strings.ToUpper(decision), tc.Name, oneLine(action, 110), by, oneLine(reason, 90))

	r.mu.Lock()
	if !allow {
		// a "do this instead" is guidance, not a refusal: it has its own cap
		if decision == "instead" {
			r.redirects++
		} else {
			r.denies++
		}
		switch {
		case r.denies > r.o.Cfg.MaxDenies:
			r.tooMany = fmt.Sprintf("more than %d refused actions", r.o.Cfg.MaxDenies)
		case r.o.Cfg.MaxRedirects > 0 && r.redirects > r.o.Cfg.MaxRedirects:
			r.tooMany = fmt.Sprintf("more than %d actions redirected by the judge", r.o.Cfg.MaxRedirects)
		default:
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

// checkGuard runs the git-files guard. When files changed it records the
// halt, cancels the running turn once, and returns the reason.
func (r *run) checkGuard() string {
	if r.o.Guard == nil {
		return ""
	}
	changed := r.o.Guard()
	if len(changed) == 0 {
		return ""
	}
	why := "git or agy config files changed during the job: " + strings.Join(changed, ", ")
	r.mu.Lock()
	first := r.halt == ""
	if first {
		r.halt = why
	}
	client, sid := r.client, r.sid
	r.mu.Unlock()
	if first {
		r.j.Say("HALT %s", why)
		r.j.Event("halt", map[string]any{"reason": why})
		if client != nil && sid != "" {
			_ = client.Notify("session/cancel", map[string]any{"sessionId": sid})
		}
	}
	return why
}

// ask gets a decision from the asker, denying on error or timeout.
func (r *run) ask(kind, action, summary, why, diff string) (decision, reason, by, instead string) {
	r.mu.Lock()
	r.qn++
	id := fmt.Sprintf("q%03d", r.qn)
	recent := append([]string(nil), r.recent...)
	r.mu.Unlock()
	timeout := time.Duration(r.o.Cfg.Ask.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(r.ctx, timeout)
	defer cancel()
	r.mu.Lock()
	task := r.o.Task
	if r.turn > 1 {
		task = fmt.Sprintf("%s\n\n(turn %d of a job that keeps one session; the job's first task was: %s)", r.turnText, r.turn, text.Clip(r.o.Task, 600))
	}
	r.mu.Unlock()
	q := ask.Question{ID: id, Task: task, Folder: r.o.Folder, Kind: kind, Action: action,
		Summary: summary, Why: why, Recent: recent, Diff: diff, Deadline: time.Now().Add(timeout).Format(time.RFC3339)}
	r.j.Say("ASK %s %s: %s (%s)", id, kind, oneLine(action, 110), why)
	a, err := r.o.Asker.Ask(ctx, q)
	if err != nil {
		return "deny", "no answer: " + oneLine(err.Error(), 200), "timeout/error", ""
	}
	if a.Cost > 0 {
		r.mu.Lock()
		r.askCost += a.Cost
		r.mu.Unlock()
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

func oneLine(s string, n int) string { return text.OneLine(s, n) }

func orDev(v string) string {
	if v == "" {
		return "dev"
	}
	return v
}

func leftNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d message(s) left unsent in inbox/)", n)
}
