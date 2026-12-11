package llm

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/db/dbq"
)

// Retention is how long call records and limit changes are kept (D25).
const Retention = 90 * 24 * time.Hour

// Settings are the proxy's configuration, as the capacity page shows it.
type Settings struct {
	Upstream              string  `json:"upstream" doc:"Host of the model endpoint, \"fake\", or empty without a model"`
	Model                 string  `json:"model"`
	EmbeddingModel        string  `json:"embeddingModel"`
	StartLimit            int     `json:"startLimit"`
	HardCapDay            int     `json:"hardCapDay"`
	HardCapNight          int     `json:"hardCapNight"`
	Night                 string  `json:"night" doc:"e.g. 22:00-06:00"`
	TimeZone              string  `json:"timeZone" doc:"IANA name, e.g. Europe/Berlin; empty when unknown"`
	TargetTTFTSeconds     float64 `json:"targetTtftSeconds"`
	TargetTokensPerSecond float64 `json:"targetTokensPerSecond"`
}

// UpstreamHost shows where the model is without exposing credentials or paths.
func UpstreamHost(upstream string) string {
	if upstream == "" || upstream == "fake" {
		return upstream
	}
	if u, err := url.Parse(upstream); err == nil {
		return u.Host
	}
	return ""
}

type GateStatus struct {
	Limit         int       `json:"limit" doc:"Chat calls allowed at once now"`
	AdaptiveLimit int       `json:"adaptiveLimit"`
	HardCap       int       `json:"hardCap"`
	Night         bool      `json:"night"`
	InFlight      int       `json:"inFlight"`
	Queued        int       `json:"queued"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// No update for a minute: no server replica runs the proxy.
	Stale bool `json:"stale"`
}

type CallerUsage struct {
	Kind               string  `json:"kind"`
	Name               string  `json:"name"`
	Endpoint           string  `json:"endpoint" enum:"chat,embeddings"`
	Calls              int     `json:"calls"`
	Errors             int     `json:"errors"`
	Slow               int     `json:"slow"`
	WaitP50Ms          float64 `json:"waitP50Ms"`
	WaitP95Ms          float64 `json:"waitP95Ms"`
	DurationP50Ms      float64 `json:"durationP50Ms"`
	DurationP95Ms      float64 `json:"durationP95Ms"`
	TTFTP50Ms          float64 `json:"ttftP50Ms" doc:"0 when no call was streamed"`
	TokensPerSecondP50 float64 `json:"tokensPerSecondP50" doc:"0 without calls of at least 20 output tokens"`
	PromptTokens       int64   `json:"promptTokens"`
	OutputTokens       int64   `json:"outputTokens"`
}

type LimitChange struct {
	ID      int64     `json:"id" doc:"Unique; two changes in one transaction share a timestamp"`
	At      time.Time `json:"at"`
	Limit   int       `json:"limit"`
	HardCap int       `json:"hardCap"`
	Reason  string    `json:"reason"`
}

type RecentCall struct {
	ID           int64     `json:"id"`
	StartedAt    time.Time `json:"startedAt"`
	Kind         string    `json:"kind"`
	Name         string    `json:"name"`
	Priority     string    `json:"priority"`
	Endpoint     string    `json:"endpoint" enum:"chat,embeddings"`
	Stream       bool      `json:"stream"`
	Status       int       `json:"status"`
	Error        string    `json:"error"`
	QueueWaitMs  int       `json:"queueWaitMs"`
	TTFTMs       *int      `json:"ttftMs"`
	DurationMs   int       `json:"durationMs"`
	PromptTokens *int      `json:"promptTokens"`
	OutputTokens *int      `json:"outputTokens"`
	Slow         bool      `json:"slow"`
}

type Capacity struct {
	Settings Settings      `json:"settings"`
	Gate     *GateStatus   `json:"gate" doc:"null until the proxy handled its first call or tick"`
	Since    time.Time     `json:"since"`
	Callers  []CallerUsage `json:"callers"`
	Limits   []LimitChange `json:"limits" doc:"Limit changes since 'since', starting with the value in force then"`
	Recent   []RecentCall  `json:"recent"`
}

// Reports reads what the proxy recorded.
type Reports struct {
	q        *dbq.Queries
	settings Settings
}

func NewReports(pool *pgxpool.Pool, settings Settings) *Reports {
	return &Reports{q: dbq.New(pool), settings: settings}
}

// Capacity reports the last 24 hours.
func (r *Reports) Capacity(ctx context.Context, now time.Time) (Capacity, error) {
	since := now.Add(-24 * time.Hour)
	out := Capacity{Settings: r.settings, Since: since, Callers: []CallerUsage{}, Limits: []LimitChange{}, Recent: []RecentCall{}}

	g, err := r.q.GetLLMGate(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		counts, err := r.q.CountLLMSlots(ctx)
		if err != nil {
			return out, err
		}
		out.Gate = &GateStatus{
			Limit: max(1, min(int(g.AdaptiveLimit), int(g.HardCap))), AdaptiveLimit: int(g.AdaptiveLimit),
			HardCap: int(g.HardCap), Night: g.Night, InFlight: int(counts.Running), Queued: int(counts.Waiting),
			UpdatedAt: g.UpdatedAt, Stale: g.Stale,
		}
	}

	usage, err := r.q.LLMUsageByClient(ctx, since)
	if err != nil {
		return out, err
	}
	for _, u := range usage {
		out.Callers = append(out.Callers, CallerUsage{
			Kind: u.ClientKind, Name: u.ClientName, Endpoint: u.Endpoint,
			Calls: int(u.Calls), Errors: int(u.Errors), Slow: int(u.Slow),
			WaitP50Ms: u.WaitP50Ms, WaitP95Ms: u.WaitP95Ms, DurationP50Ms: u.DurationP50Ms, DurationP95Ms: u.DurationP95Ms,
			TTFTP50Ms: u.TtftP50Ms, TokensPerSecondP50: u.TokensPerSecondP50,
			PromptTokens: u.PromptTokens, OutputTokens: u.OutputTokens,
		})
	}

	limits, err := r.q.LLMLimitChangesSince(ctx, since)
	if err != nil {
		return out, err
	}
	for _, l := range limits {
		out.Limits = append(out.Limits, LimitChange{ID: l.ID, At: l.At, Limit: int(l.LimitValue), HardCap: int(l.HardCap), Reason: l.Reason})
	}

	recent, err := r.q.RecentLLMCalls(ctx, 50)
	if err != nil {
		return out, err
	}
	for _, c := range recent {
		out.Recent = append(out.Recent, RecentCall{
			ID: c.ID, StartedAt: c.StartedAt, Kind: c.ClientKind, Name: c.ClientName, Priority: c.Priority,
			Endpoint: c.Endpoint, Stream: c.Stream, Status: int(c.Status), Error: c.Error,
			QueueWaitMs: int(c.QueueWaitMs), TTFTMs: intPtr(c.TtftMs), DurationMs: int(c.DurationMs),
			PromptTokens: intPtr(c.PromptTokens), OutputTokens: intPtr(c.OutputTokens), Slow: c.Slow,
		})
	}
	return out, nil
}

func intPtr(v *int32) *int {
	if v == nil {
		return nil
	}
	x := int(*v)
	return &x
}

// Idle reports whether the model has room right now: no call waits for a slot, and fewer run than
// the limit allows, day or night. Automatic fixes start only then (D95). Without a gate yet, or
// with one no proxy kept up to date in the last minute, it hasn't.
func (r *Reports) Idle(ctx context.Context) (bool, error) {
	g, err := r.q.GetLLMGate(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || g.Stale {
		return false, err
	}
	n, err := r.q.CountLLMSlots(ctx)
	if err != nil {
		return false, err
	}
	return n.Waiting == 0 && int(n.Running) < max(1, min(int(g.AdaptiveLimit), int(g.HardCap))), nil
}
