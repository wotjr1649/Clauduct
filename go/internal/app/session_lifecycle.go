package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/wotjr1649/Clauduct/go/internal/gateway"
)

const checkpointInterval = 2 * time.Second

// policyRetries is how many checkpoints in a row a managed policy source may be unreadable
// before the session is ended for it (#295).
const policyRetries = 3

const routingMismatchDetail = "a hook of this session found native configured for another endpoint, or native's start-up model list never reached this gateway (a stored Claude apps gateway login: end Clauduct and sign out of it in standalone Claude Code, or use a separate CLAUDE_CONFIG_DIR)"

// routingMonitor re-reads machine policy at every checkpoint. agentViewOff is set for a session that keeps native's
// Agent View off (every model session; a regenerated legacy resident serves jobs that run with it on).
type routingMonitor struct {
	unreadable   int
	agentViewOff bool
}

// check is a detection, not a guarantee: a policy that turns Agent View back on may have been in effect before the
// checkpoint, and only this foreground session ends -- a supervisor, worker or spare already started stays. A
// conflict that was read is acted on at the first checkpoint; only a policy that could not be read waits policyRetries.
func (m *routingMonitor) check(gw *gateway.Gateway, policy func() ([]policyDocument, error)) (string, string) {
	if gw.RoutingMismatch() {
		return "routing_mismatch", routingMismatchDetail
	}
	docs, readErr := policy()
	reason := "managed_routing_policy"
	err := managedRouting(docs, readErr)
	if err == nil && m.agentViewOff {
		if err = managedAgentViewOverride(docs); err != nil && errors.Is(err, ErrAgentViewManagedOverride) {
			var override agentViewOverrideError
			if errors.As(err, &override) {
				// Said at run time: the session was running when the policy changed, so this is no start refusal. Only this
				// foreground session ends; a supervisor, worker or spare that was already started is not ended by it.
				return "managed_agent_view_override", fmt.Sprintf("machine managed settings (%s, key %s) turned Agent View back on after this session started; a background supervisor, worker or spare that is already running is not ended by this", override.Source, override.Key)
			}
			reason = "managed_agent_view_override"
		}
	}
	if errors.Is(err, errPolicyUnreadable) {
		m.unreadable++
		if m.unreadable < policyRetries {
			return "", ""
		}
	} else {
		m.unreadable = 0
	}
	if err != nil {
		return reason, err.Error()
	}
	return "", ""
}

// SessionDuration parses only the explicit launcher setting. It is never inferred
// from a model, prompt, or native option. Invalid limits fail before spawning.
func SessionDuration(env map[string]string) (time.Duration, error) {
	raw := env["CLAUDUCT_SESSION_TIMEOUT_MS"]
	if raw == "" {
		return 0, nil
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms < 100 || ms > int64((12*time.Hour)/time.Millisecond) {
		return 0, errors.New("INVALID_SESSION_TIMEOUT")
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// LifecycleFacts records the last observed state, not proof
// that the process is still alive. Final is set only after native was waited on.
// ProcessPID and ProcessCreatedAt identify its Clauduct owner (OS creation time, UnixNano).
type LifecycleFacts struct {
	State               string    `json:"state"`
	Final               bool      `json:"final"`
	ProcessPID          uint32    `json:"processPid,omitempty"`
	ProcessCreatedAt    int64     `json:"processCreatedAt,omitempty"`
	Reason              string    `json:"reason,omitempty"`
	StartedAt           time.Time `json:"startedAt"`
	ObservedAt          time.Time `json:"observedAt"`
	DeadlineAt          time.Time `json:"deadlineAt,omitzero"`
	DeadlineReachedAt   time.Time `json:"deadlineReachedAt,omitzero"`
	GraceExpiresAt      time.Time `json:"graceExpiresAt,omitzero"`
	GraceExpired        bool      `json:"graceExpired,omitempty"`
	NativeStopRequested bool      `json:"nativeStopRequested,omitempty"`
	NativeReaped        bool      `json:"nativeReaped"`
	CheckpointFailures  int       `json:"checkpointFailures,omitempty"`
	// Detail says why a routing stop happened (#295): the policy source and key, or that a
	// hook saw native use another endpoint. Never an endpoint value.
	Detail string `json:"detail,omitempty"`
}

func drainReady(d gateway.Diagnostics) bool {
	if d.Requests.Active != 0 {
		return false
	}
	for _, c := range d.AgentContexts {
		switch c.Phase {
		case "required", "compacting", "recount":
			return false
		}
	}
	if d.Progress.Unreadable > 0 || d.Progress.CapacityExceeded {
		return false
	}
	for _, p := range d.Progress.Agents {
		if p.PendingTools > 0 || p.Phase != "turn_ended" {
			return false
		}
	}
	for _, state := range []string{"running", "awaiting_children", "awaiting_native_stop", "awaiting_workflow_result"} {
		if d.AgentResults.Current[state] > 0 {
			return false
		}
	}
	return true
}

func waitForSession(ctx context.Context, process Process, gw *gateway.Gateway, o Options, initial Result,
	interrupts <-chan os.Signal, print bool, routing *routingMonitor) (bool, LifecycleFacts, error) {
	life := LifecycleFacts{State: "running", ProcessPID: uint32(os.Getpid()), StartedAt: time.Now().UTC()}
	if h, err := syscall.GetCurrentProcess(); err == nil {
		var created, exited, kernel, user syscall.Filetime
		if syscall.GetProcessTimes(h, &created, &exited, &kernel, &user) == nil {
			life.ProcessCreatedAt = created.Nanoseconds()
		}
	}
	// Keep caller cancellation immediate. A harness deadline gets a separate,
	// bounded drain so it cannot destroy the gateway in the middle of compaction.
	waitCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type waited struct {
		err    error
		reaped bool
	}
	done := make(chan waited, 1)
	go func() { err, reaped := waitFor(waitCtx, process); done <- waited{err, reaped} }()
	var deadline, grace <-chan time.Time
	if o.SessionTimeout > 0 {
		life.DeadlineAt = life.StartedAt.Add(o.SessionTimeout)
		timer := time.NewTimer(o.SessionTimeout)
		defer timer.Stop()
		deadline = timer.C
	}
	tick := time.NewTicker(checkpointInterval)
	defer tick.Stop()
	var foregroundTick <-chan time.Time
	if o.foregroundCheckpoint != nil {
		timer := time.NewTicker(100 * time.Millisecond)
		defer timer.Stop()
		foregroundTick = timer.C
	}
	caller := ctx.Done()
	var lastReceived, lastActive int64 = -1, -1
	var lastDrainReceived int64 = -1
	var idleSince time.Time
	checkpoint := func() gateway.Diagnostics {
		gw.ReconcileNativeCancellations()
		if err := gw.CheckpointSessionProfiles(false); err != nil {
			life.CheckpointFailures++
		}
		d := gw.Snapshot()
		life.ObservedAt = time.Now().UTC()
		if o.Checkpoint != nil {
			current := initial
			copy := life
			current.Lifecycle, current.Diagnostics = &copy, d
			current.NativeExitCode, current.Category = ExitCodeUnknown, "RUNNING"
			current.Attempts, current.Inferences, _ = o.Ledger.Spent()
			if err := o.Checkpoint(Account(current)); err != nil {
				life.CheckpointFailures++
			}
		}
		lastReceived, lastActive = d.Requests.Received, d.Requests.Active
		return d
	}
	stop := func() {
		life.State, life.NativeStopRequested = "stopping", true
		checkpoint()
		cancel()
	}
	checkpoint()
	for {
		select {
		case w := <-done:
			life.State, life.Final, life.NativeReaped = "finished", w.reaped, w.reaped
			if !w.reaped {
				life.State = "exit_unverified"
			}
			life.ObservedAt = time.Now().UTC()
			if life.Reason == "" {
				life.Reason = "native_exit"
				// The child can finish before the console delivers our copy of Ctrl+C.
				if print && w.reaped && process.ExitCode() == 0xc000013a { // STATUS_CONTROL_C_EXIT
					life.Reason = "user_interrupt"
				}
			}
			if life.Reason == "caller_cancelled" && w.err == context.Canceled {
				return w.reaped, life, ctx.Err()
			}
			return w.reaped, life, w.err
		case <-foregroundTick:
			if err := o.foregroundCheckpoint(); err != nil {
				life.CheckpointFailures++
			}
		case <-caller:
			caller = nil
			deadline, grace = nil, nil
			life.Reason = "caller_cancelled"
			stop()
		case <-interrupts:
			if bp, ok := process.(*backgroundProcess); ok && bp.interruptStop() {
				continue
			}
			// Interactive native owns Ctrl+C (in its raw mode it is a keystroke), and a
			// second press under -p changes nothing already under way.
			if !print || life.Reason == "user_interrupt" || life.State == "stopping" {
				continue
			}
			// Under -p native got the same event and ends itself; this records why and
			// stops it only if it has not gone within the grace.
			life.Reason = "user_interrupt"
			deadline = nil
			timer := time.NewTimer(stopGrace)
			defer timer.Stop()
			grace = timer.C
			checkpoint()
		case now := <-deadline:
			deadline = nil
			life.State, life.Reason = "draining", "session_deadline"
			life.DeadlineReachedAt, life.GraceExpiresAt = now.UTC(), now.Add(o.DeadlineGrace).UTC()
			timer := time.NewTimer(o.DeadlineGrace)
			defer timer.Stop()
			grace = timer.C
			checkpoint()
		case <-grace:
			grace = nil
			life.GraceExpired = true
			stop()
		case now := <-tick.C:
			received, _, active := gw.Stats()
			if life.State == "stopping" {
				continue
			}
			if reason, detail := routing.check(gw, o.ManagedPolicy); reason != "" {
				life.Reason, life.Detail = reason, detail
				deadline, grace = nil, nil
				stop()
				continue
			}
			if life.State == "draining" {
				d := checkpoint()
				if !drainReady(d) {
					idleSince = time.Time{}
					continue
				}
				if idleSince.IsZero() || received != lastDrainReceived {
					idleSince = now
				} else if now.Sub(idleSince) >= checkpointInterval {
					grace = nil
					stop()
				}
				lastDrainReceived = received
			} else if received != lastReceived || active != lastActive || active > 0 || initial.HookInstalled {
				checkpoint()
			}
		}
	}
}
