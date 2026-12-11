package llm

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/db/dbq"
)

// Store records finished calls in Postgres and in the metrics.
type Store struct {
	q       *dbq.Queries
	metrics *Metrics
	log     *slog.Logger
}

func NewStore(pool *pgxpool.Pool, metrics *Metrics, log *slog.Logger) *Store {
	return &Store{q: dbq.New(pool), metrics: metrics, log: log}
}

// Record stores a finished call in the background, so the caller doesn't wait for it.
func (s *Store) Record(c Call) {
	s.metrics.observe(c)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := s.q.InsertLLMCall(ctx, dbq.InsertLLMCallParams{
			StartedAt: c.Started, ClientKind: c.Caller.Kind, ClientName: c.Caller.Name,
			Priority: c.Caller.Priority.String(), Endpoint: c.Endpoint, Stream: c.Stream,
			Status: int32(c.Status), Error: c.Error, QueueWaitMs: ms(c.QueueWait), TtftMs: msPtr(c.TTFT),
			DurationMs: ms(c.Duration), PromptTokens: i32Ptr(c.PromptTokens), OutputTokens: i32Ptr(c.OutputTokens),
			Slow: c.Slow, LimitAtStart: int32(c.LimitAtStart), RunID: c.RunID,
		})
		if err != nil {
			s.log.Warn("record model call", "err", err)
		}
	}()
}

// Prune deletes call records and limit changes older than the retention period.
func (s *Store) Prune(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.q.DeleteLLMCallsBefore(ctx, before)
	if err != nil {
		return 0, err
	}
	m, err := s.q.DeleteLLMLimitChangesBefore(ctx, before)
	return n + m, err
}

func ms(d time.Duration) int32 { return int32(d.Milliseconds()) }

func msPtr(d *time.Duration) *int32 {
	if d == nil {
		return nil
	}
	v := ms(*d)
	return &v
}

func i32Ptr(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}
