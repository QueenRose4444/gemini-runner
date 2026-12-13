// Package job owns a job's folder:
//
//	job.json        what was asked (task, folder, model, rules)
//	status.json     live state, tokens, time, permission counts
//	events.jsonl    every decision and notable event
//	acp.jsonl       every raw ACP frame, both ways
//	transcript.md   everything the agent said, by prompt
//	final.md        the agent's last reply
//	inbox/          messages for the agent (gemini-runner say); STOP ends the job
//	questions/ answers/   ask-by-file mode
package job

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/ask"
)

// Usage is token use summed over the job's prompts.
type Usage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	CachedRead int `json:"cachedReadTokens"`
	Thought    int `json:"thoughtTokens"`
	Total      int `json:"totalTokens"`
}

// Add sums u2 into u.
func (u *Usage) Add(u2 Usage) {
	u.Input += u2.Input
	u.Output += u2.Output
	u.CachedRead += u2.CachedRead
	u.Thought += u2.Thought
	u.Total += u2.Total
}

// Counts of permission decisions.
type Counts struct {
	Allowed   int    `json:"allowed"`
	Denied    int    `json:"denied"`
	Asked     int    `json:"asked"`
	AskedCost string `json:"askedCost,omitempty"`
}

// Status is status.json.
type Status struct {
	ID          string      `json:"id"`
	State       string      `json:"state"` // starting, running, idle, finished, cancelled, stopped, timeout, needs-help, failed
	KeepOpen    bool        `json:"keepOpen,omitempty"`
	Detail      string      `json:"detail,omitempty"`
	Folder      string      `json:"folder"`
	Model       string      `json:"model"`
	Effort      string      `json:"effort"`
	Mode        string      `json:"mode"`
	Ask         string      `json:"ask"`
	Started     time.Time   `json:"started"`
	Ended       time.Time   `json:"ended,omitzero"`
	Seconds     float64     `json:"seconds"`
	Prompts     int         `json:"prompts"`
	Usage       Usage       `json:"usage"`
	Permissions Counts      `json:"permissions"`
	RunnerPID   int         `json:"runnerPid"`
	AgyPID      int         `json:"agyPid,omitempty"`
	SessionID   string      `json:"sessionId,omitempty"`
	Review      *ReviewInfo `json:"review,omitempty"`
}

// ReviewInfo summarises the Claude review.
type ReviewInfo struct {
	Verdict string  `json:"verdict"`
	Model   string  `json:"model"`
	Cost    string  `json:"cost"`
	Seconds float64 `json:"seconds"`
}

// Job is one run's folder and logs.
type Job struct {
	Dir    string
	Status Status
	out    io.Writer
	mu     sync.Mutex
	saveMu sync.Mutex
	events *os.File
	frames *os.File
	t0     time.Time
	// Redact, when set (before the job starts), takes secrets out of
	// everything the job writes: frames, events, output lines and files.
	Redact func([]byte) []byte
}

func (j *Job) redact(b []byte) []byte {
	if j.Redact == nil {
		return b
	}
	return j.Redact(b)
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slug makes a short folder-safe name from text.
func Slug(s string) string {
	s = slugRe.ReplaceAllString(strings.ToLower(s), "-")
	s = strings.Trim(s, "-")
	if len(s) > 32 {
		s = strings.Trim(s[:32], "-")
	}
	if s == "" {
		s = "job"
	}
	return s
}

// maxCreateTries bounds the -2, -3, ... suffixes tried by Create.
const maxCreateTries = 50

// Create makes a new job folder under jobsDir. out receives one line per
// notable event (the runner's stdout).
func Create(jobsDir, name string, out io.Writer) (*Job, error) {
	t0 := time.Now()
	base := t0.Format("20060102-150405") + "-" + Slug(name)
	if err := os.MkdirAll(jobsDir, 0o755); err != nil {
		return nil, err
	}
	// os.Mkdir fails if the folder exists, so two jobs started in the same
	// second with the same name never share one: the later gets -2, -3, ...
	id, dir := base, ""
	for n := 1; ; n++ {
		if n > 1 {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		dir = filepath.Join(jobsDir, id)
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) || n >= maxCreateTries {
			return nil, err
		}
	}
	for _, sub := range []string{"inbox", "inbox/sent"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	ev, err := os.Create(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	fr, err := os.Create(filepath.Join(dir, "acp.jsonl"))
	if err != nil {
		return nil, err
	}
	j := &Job{Dir: dir, out: out, events: ev, frames: fr, t0: t0}
	j.Status = Status{ID: id, State: "starting", Started: t0, RunnerPID: os.Getpid()}
	return j, nil
}

// Elapsed since the job started.
func (j *Job) Elapsed() time.Duration { return time.Since(j.t0) }

// Frame logs a raw ACP frame.
func (j *Job) Frame(dir string, raw []byte) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fmt.Fprintf(j.frames, `{"t":%.3f,"dir":%q,"msg":%s}`+"\n", j.Elapsed().Seconds(), dir, j.redact(validJSON(raw)))
}

func validJSON(raw []byte) []byte {
	if json.Valid(raw) {
		return raw
	}
	b, _ := json.Marshal(string(raw))
	return b
}

// Event logs a structured event to events.jsonl.
func (j *Job) Event(kind string, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["t"] = round(j.Elapsed().Seconds())
	fields["kind"] = kind
	b, _ := json.Marshal(fields)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events.Write(append(j.redact(b), '\n'))
}

// Say prints one line to the runner's output, prefixed with the time.
func (j *Job) Say(format string, a ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fmt.Fprintf(j.out, "%7.1fs  %s\n", j.Elapsed().Seconds(), j.redact([]byte(fmt.Sprintf(format, a...))))
}

// Save writes status.json.
func (j *Job) Save() {
	// saves are serialized: two at once would share status.json.tmp
	j.saveMu.Lock()
	defer j.saveMu.Unlock()
	_ = ask.WriteJSON(filepath.Join(j.Dir, "status.json"), j.Snapshot())
}

// Snapshot returns a copy of the status, taken under the lock.
func (j *Job) Snapshot() Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Status.Seconds = round(j.Elapsed().Seconds())
	s := j.Status
	if s.Review != nil {
		r := *s.Review
		s.Review = &r
	}
	return s
}

// Update changes the status under the lock, then saves it.
func (j *Job) Update(f func(s *Status)) {
	j.mu.Lock()
	f(&j.Status)
	j.mu.Unlock()
	j.Save()
}

// WriteFile writes a file in the job folder.
func (j *Job) WriteFile(name, text string) error {
	return os.WriteFile(filepath.Join(j.Dir, name), j.redact([]byte(text)), 0o644)
}

// Close flushes the logs.
func (j *Job) Close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events.Close()
	j.frames.Close()
}

func round(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

// InboxItem is one message waiting in inbox/.
type InboxItem struct {
	Path string
	Name string
	Text string
	Stop bool
	// Kind comes from the file name: "message" (any other name), "task"
	// (.task), "review" (.review: a Gemini review turn), "claude-review"
	// (.claude-review) or "done" (.done, or a file named DONE).
	Kind string
	// Left: on a STOP item, how many messages were left unsent in inbox/.
	Left int
}

// TakeInbox returns waiting messages oldest first and moves them to
// inbox/sent. A file named STOP asks the runner to end the job: then only
// STOP is taken, and the messages beside it stay in inbox/ (never sent).
func TakeInbox(dir string) []InboxItem {
	inbox := filepath.Join(dir, "inbox")
	ents, err := os.ReadDir(inbox)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, n := range names {
		if n == "STOP" {
			p := filepath.Join(inbox, n)
			_ = os.Rename(p, filepath.Join(inbox, "sent", time.Now().Format("150405.000")+"-"+n))
			return []InboxItem{{Path: p, Name: n, Stop: true, Left: len(names) - 1}}
		}
	}
	var out []InboxItem
	for _, n := range names {
		p := filepath.Join(inbox, n)
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		it := InboxItem{Path: p, Name: n, Text: strings.TrimSpace(string(b)), Kind: inboxKind(n)}
		_ = os.Rename(p, filepath.Join(inbox, "sent", time.Now().Format("150405.000")+"-"+n))
		out = append(out, it)
	}
	return out
}

func inboxKind(name string) string {
	switch {
	case name == "DONE" || strings.HasSuffix(name, ".done"):
		return "done"
	case strings.HasSuffix(name, ".claude-review"):
		return "claude-review"
	case strings.HasSuffix(name, ".review"):
		return "review"
	case strings.HasSuffix(name, ".task"):
		return "task"
	}
	return "message"
}

// PutInbox writes a message for a running job.
func PutInbox(dir, name, text string) (string, error) {
	inbox := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(inbox, name)
	if err := os.WriteFile(p+".tmp", []byte(text), 0o644); err != nil {
		return "", err
	}
	return p, os.Rename(p+".tmp", p)
}

// Resolve finds a job folder from a path, an ID, or "latest".
func Resolve(jobsDir, ref string) (string, error) {
	if ref == "" || ref == "latest" {
		ents, err := os.ReadDir(jobsDir)
		if err != nil {
			return "", err
		}
		var names []string
		for _, e := range ents {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		if len(names) == 0 {
			return "", fmt.Errorf("no jobs in %s", jobsDir)
		}
		sort.Strings(names)
		return filepath.Join(jobsDir, names[len(names)-1]), nil
	}
	if st, err := os.Stat(ref); err == nil && st.IsDir() {
		return ref, nil
	}
	p := filepath.Join(jobsDir, ref)
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p, nil
	}
	return "", fmt.Errorf("no job %q", ref)
}
