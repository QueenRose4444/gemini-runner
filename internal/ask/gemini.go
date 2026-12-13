package ask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

// Gemini asks a one-shot `agy -p` call in plan mode (nothing runs) with a
// JSON schema. Besides allow and deny it may answer "escalate" when it is
// unsure or the action looks risky.
type Gemini struct {
	Exe    string // agy
	Model  string
	Effort string
	Dir    string // working folder for the call (the job folder)
}

const geminiSchema = `{"type":"object","properties":{"decision":{"type":"string","enum":["allow","deny","escalate","instead"]},"reason":{"type":"string"},"instead":{"type":"string"}},"required":["decision","reason"]}`

const geminiExtra = `

Escalate: when you are not sure the action is a normal, local, reversible step for this task, or it looks risky in any way, answer escalate (a stronger judge then decides). Only answer allow when you are confident.`

func (g Gemini) Ask(ctx context.Context, q Question) (Answer, error) {
	prompt := judgeRules + geminiExtra + "\n\n---\n\n" + questionText(q)
	args := []string{"-p", prompt, "--model", g.Model, "--mode", "plan", "--output-format", "json",
		"--json-schema", geminiSchema, "--disable-slash-commands"}
	if g.Effort != "" {
		args = append(args, "--effort", g.Effort)
	}
	cmd := exec.CommandContext(ctx, g.Exe, args...)
	cmd.Dir = g.Dir
	proc.Hide(cmd)
	cmd.WaitDelay = 5 * time.Second
	t0 := time.Now()
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return Answer{}, fmt.Errorf("gemini judge: %v: %s", err, clip(string(ee.Stderr), 400))
		}
		return Answer{}, fmt.Errorf("gemini judge: %w", err)
	}
	var res struct {
		Status     string  `json:"status"`
		Structured *Answer `json:"structured_output"`
		Response   string  `json:"response"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return Answer{}, fmt.Errorf("gemini judge output: %w: %s", err, clip(string(out), 300))
	}
	if res.Status != "SUCCESS" || res.Structured == nil || res.Structured.Decision == "" {
		return Answer{}, fmt.Errorf("gemini judge gave no decision (%s): %s", res.Status, clip(res.Response, 300))
	}
	a := *res.Structured
	a.By = fmt.Sprintf("gemini %s (%.0fs)", g.Model, time.Since(t0).Seconds())
	return a, nil
}

// Tiered asks First; its allow (or "instead") stands. Anything else (deny,
// escalate, an error) goes to Second, which decides. With Second nil, an
// escalation counts as deny. So the first judge can approve but is never
// the last word on a refusal.
type Tiered struct {
	First, Second Asker
	// FirstShare is the part (0 to 1) of the time left that First may use,
	// so a slow first judge leaves the second time to answer. 0: no limit.
	FirstShare float64
}

func (t Tiered) Ask(ctx context.Context, q Question) (Answer, error) {
	fctx := ctx
	if dl, ok := ctx.Deadline(); ok && t.FirstShare > 0 && t.Second != nil {
		var cancel context.CancelFunc
		fctx, cancel = context.WithTimeout(ctx, time.Duration(float64(time.Until(dl))*t.FirstShare))
		defer cancel()
	}
	a, err := t.First.Ask(fctx, q)
	if err == nil && (a.Decision == "allow" || a.Decision == "instead") {
		return a, nil
	}
	first := "no answer"
	if err != nil {
		first = "error: " + err.Error()
	} else {
		first = a.Decision + ": " + a.Reason
	}
	if t.Second == nil {
		if err != nil {
			return Answer{}, err
		}
		a.Decision = "deny"
		return a, nil
	}
	q2 := q
	q2.Why += "\nA first, faster judge did not approve it (" + clip(first, 300) + ")."
	b, err2 := t.Second.Ask(ctx, q2)
	if err2 != nil {
		return Answer{}, err2
	}
	if err == nil {
		b.By = a.By + " → " + b.By
		b.Cost += a.Cost
	}
	return b, nil
}
