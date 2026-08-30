// Package escalation implements the core voice-escalation engine: given a
// roster, it calls each member in turn, plays the alert, and waits for a DTMF
// acknowledgment. If a member does not answer or does not acknowledge within
// the configured timeouts, it escalates to the next member. An optional
// broadcast endpoint (a paging server / PA) is blasted in parallel.
package escalation

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/CyCoreSystems/ari/v6"
	"github.com/CyCoreSystems/ari/v6/ext/play"

	"github.com/CloudBedrock/alertroster-ari/internal/config"
)

// Engine drives escalations over a single ARI connection. It is safe for
// concurrent use; multiple alerts may run at once.
type Engine struct {
	cl  ari.Client
	cfg *config.Config
	log *slog.Logger

	mu      sync.Mutex
	waiters map[string]chan *ari.StasisStart // channel ID -> answered notifier
}

// New builds an Engine over an established ARI client.
func New(cl ari.Client, cfg *config.Config, log *slog.Logger) *Engine {
	return &Engine{
		cl:      cl,
		cfg:     cfg,
		log:     log,
		waiters: make(map[string]chan *ari.StasisStart),
	}
}

// Result is the outcome of one escalation run.
type Result struct {
	Acknowledged bool          `json:"acknowledged"`
	AckedBy      string        `json:"acked_by,omitempty"`
	Attempts     []Attempt     `json:"attempts"`
	Duration     time.Duration `json:"duration_ms"`
}

// Attempt records what happened for a single roster member.
type Attempt struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Answered bool   `json:"answered"`
	Acked    bool   `json:"acked"`
	Note     string `json:"note,omitempty"`
}

// Run starts the ARI event loop that feeds answered-channel notifications to
// in-flight escalations. It blocks until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	sub := e.cl.Bus().Subscribe(nil, ari.Events.StasisStart)
	defer sub.Cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.Events():
			start, ok := ev.(*ari.StasisStart)
			if !ok {
				continue
			}
			e.deliver(start)
		}
	}
}

// deliver routes an answered-channel event to whichever escalation is waiting.
func (e *Engine) deliver(start *ari.StasisStart) {
	id := start.Channel.ID
	e.mu.Lock()
	ch, ok := e.waiters[id]
	e.mu.Unlock()
	if ok {
		select {
		case ch <- start:
		default:
		}
	}
}

func (e *Engine) register(id string) chan *ari.StasisStart {
	ch := make(chan *ari.StasisStart, 1)
	e.mu.Lock()
	e.waiters[id] = ch
	e.mu.Unlock()
	return ch
}

func (e *Engine) unregister(id string) {
	e.mu.Lock()
	delete(e.waiters, id)
	e.mu.Unlock()
}

// Escalate runs the roster in order, returning as soon as someone acknowledges
// (or after every member has been tried). A nil/empty roster falls back to the
// configured default roster.
func (e *Engine) Escalate(ctx context.Context, roster []config.Member, sound string) Result {
	start := time.Now()
	if len(roster) == 0 {
		roster = e.cfg.Roster
	}
	if sound == "" {
		sound = e.cfg.Alert.Sound
	}

	// Fire the broadcast/paging leg once, in parallel — it just announces.
	if e.cfg.Alert.Broadcast != "" {
		go e.broadcast(ctx, e.cfg.Alert.Broadcast, sound)
	}

	res := Result{}
	for _, m := range roster {
		att := e.callMember(ctx, m, sound)
		res.Attempts = append(res.Attempts, att)
		if att.Acked {
			res.Acknowledged = true
			res.AckedBy = m.Name
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	res.Duration = time.Since(start)
	return res
}

// callMember originates one call, plays the alert, and waits for the ack digit.
func (e *Engine) callMember(ctx context.Context, m config.Member, sound string) Attempt {
	att := Attempt{Name: m.Name, Endpoint: m.Endpoint}
	log := e.log.With("member", m.Name, "endpoint", m.Endpoint)

	h, err := e.cl.Channel().Originate(nil, ari.OriginateRequest{
		Endpoint: m.Endpoint,
		App:      e.cfg.ARI.Application,
		CallerID: "AlertRoster <911>",
		Timeout:  int(e.cfg.Alert.RingTimeout / time.Second),
	})
	if err != nil {
		att.Note = "originate failed: " + err.Error()
		log.Error("originate failed", "err", err)
		return att
	}
	id := h.ID()
	answered := e.register(id)
	defer e.unregister(id)
	defer h.Hangup()

	// Wait for the member to answer (channel enters Stasis) or for the ring to
	// time out. Give the ring timeout a small margin over Asterisk's own.
	select {
	case <-ctx.Done():
		att.Note = "cancelled"
		return att
	case <-answered:
		att.Answered = true
	case <-time.After(e.cfg.Alert.RingTimeout + 5*time.Second):
		att.Note = "no answer"
		log.Info("no answer")
		return att
	}

	log.Info("answered; playing alert")
	_ = h.Answer()

	// Play the alert and collect a single acknowledgment digit, replaying up to
	// the configured number of times while we wait.
	actx, cancel := context.WithTimeout(ctx, e.cfg.Alert.AckTimeout)
	defer cancel()
	pres, err := play.Prompt(actx, h,
		play.URI("sound:"+sound),
		play.MatchLen(1),
		play.Replays(e.cfg.Alert.Repeats),
	).Result()
	if err != nil {
		att.Note = "playback error: " + err.Error()
		log.Warn("playback error", "err", err)
		return att
	}

	if pres.DTMF == e.cfg.Alert.AckDigit {
		att.Acked = true
		log.Info("acknowledged", "digit", pres.DTMF)
	} else {
		att.Note = "no acknowledgment"
		log.Info("no acknowledgment", "got", pres.DTMF)
	}
	return att
}

// broadcast originates a one-shot call to a paging/PA endpoint and plays the
// alert. Paging devices auto-answer, so there is nothing to acknowledge.
func (e *Engine) broadcast(ctx context.Context, endpoint, sound string) {
	log := e.log.With("broadcast", endpoint)
	h, err := e.cl.Channel().Originate(nil, ari.OriginateRequest{
		Endpoint: endpoint,
		App:      e.cfg.ARI.Application,
		CallerID: "AlertRoster <911>",
		Timeout:  int(e.cfg.Alert.RingTimeout / time.Second),
	})
	if err != nil {
		log.Error("broadcast originate failed", "err", err)
		return
	}
	id := h.ID()
	answered := e.register(id)
	defer e.unregister(id)
	defer h.Hangup()

	select {
	case <-ctx.Done():
		return
	case <-answered:
	case <-time.After(e.cfg.Alert.RingTimeout + 5*time.Second):
		log.Info("broadcast endpoint did not answer")
		return
	}
	_ = h.Answer()
	if _, err := play.Play(ctx, h, play.URI("sound:"+sound)).Result(); err != nil {
		log.Warn("broadcast playback error", "err", err)
	}
}
