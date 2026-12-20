package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"time"
)

const (
	DefaultPollInterval    = 2 * time.Second
	DefaultMaxJitter       = 300 * time.Second
	DefaultChannelCooldown = 60 * time.Second
	MaxRetryAttempts       = 3
	CircuitBreakerFailures = 2
)

var backoffDurations = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
}

// Scheduler runs the local single-machine publishing loop with positive-only
// anti-ban jitter, per-channel cooldowns, partial failure isolation, thread
// checkpoints, and a 2-strike per-channel circuit breaker.
type Scheduler struct {
	Store           *Store
	Publisher       Publisher
	Interval        time.Duration
	ChannelCooldown time.Duration
	Now             func() time.Time
	Logf            func(format string, args ...any)
}

// NewScheduler constructs a Scheduler with safe production defaults.
func NewScheduler(store *Store, pub Publisher) *Scheduler {
	if pub == nil {
		pub = NewHTTPPublisher(false)
	}
	return &Scheduler{
		Store:           store,
		Publisher:       pub,
		Interval:        DefaultPollInterval,
		ChannelCooldown: DefaultChannelCooldown,
		Now:             time.Now,
	}
}

// ComputeJitter returns 0 when exact is true, or a positive random duration in
// [0, maxJitter] so scheduled posts never fire early.
func ComputeJitter(exact bool, maxJitter time.Duration) time.Duration {
	if exact || maxJitter <= 0 {
		return 0
	}
	maxSec := int64(maxJitter / time.Second)
	if maxSec <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(maxSec+1))
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64()) * time.Second
}

// Run polls the queue on Interval until ctx is canceled.
func (s *Scheduler) Run(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	if err := s.Tick(ctx); err != nil && s.Logf != nil {
		s.Logf("daemon tick error: %v", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.Tick(ctx); err != nil && s.Logf != nil {
				s.Logf("daemon tick error: %v", err)
			}
		}
	}
}

// Tick evaluates all scheduled and retrying posts once and dispatches due targets.
func (s *Scheduler) Tick(ctx context.Context) error {
	now := s.now()
	creds, err := s.Store.LoadCredentials()
	if err != nil {
		return err
	}
	chanMap := make(map[string]LocalChannel, len(creds.Channels))
	for _, ch := range creds.Channels {
		chanMap[ch.ID] = ch
	}

	q, err := s.Store.LoadQueue()
	if err != nil {
		return err
	}

	changed := false
	for pi := range q.Posts {
		post := &q.Posts[pi]
		if post.Status != StatusScheduled && post.Status != StatusPartialFailed && post.Status != StatusPublishing {
			continue
		}
		if !postDue(post, now) {
			continue
		}

		for ti := range post.Targets {
			tgt := &post.Targets[ti]
			if tgt.Status != TargetPending && tgt.Status != TargetFailed {
				continue
			}
			if tgt.NextRetryAt != nil && now.Before(*tgt.NextRetryAt) {
				continue
			}

			health := q.ChannelStates[tgt.ChannelID]
			if health == nil {
				health = &ChannelHealth{UpdatedAt: now}
				q.ChannelStates[tgt.ChannelID] = health
			}

			// Circuit breaker: downgrade pending target to draft instead of risking account ban.
			if health.CircuitOpen {
				tgt.Status = TargetDraft
				tgt.LastError = "channel circuit breaker open after consecutive failures; reset channel or review before retrying"
				changed = true
				continue
			}

			// Per-channel cooldown enforcement.
			if s.ChannelCooldown > 0 && health.LastPublishedAt != nil {
				if now.Sub(*health.LastPublishedAt) < s.ChannelCooldown {
					continue
				}
			}

			ch, ok := chanMap[tgt.ChannelID]
			if !ok {
				tgt.Status = TargetFailedTerminal
				tgt.LastError = fmt.Sprintf("channel %q not found in local credentials", tgt.ChannelID)
				changed = true
				continue
			}

			outcome, pubErr := s.Publisher.PublishTarget(ctx, ch, *post, *tgt)
			tgt.LastPublishedSegmentIdx = outcome.LastPublishedSegmentIdx
			tgt.LastPublishedRemoteID = outcome.LastPublishedRemoteID
			tgt.RemoteIDs = outcome.RemoteIDs
			tgt.RemoteURL = outcome.RemoteURL
			changed = true

			if pubErr == nil {
				ts := now
				tgt.Status = TargetPublished
				tgt.PublishedAt = &ts
				tgt.LastError = ""
				tgt.NextRetryAt = nil
				health.LastPublishedAt = &ts
				health.ConsecutiveFailures = 0
				health.LastError = ""
				health.UpdatedAt = now
				continue
			}

			tgt.Attempts++
			tgt.LastError = pubErr.Error()
			var pe *PublishError
			isPerm := errors.As(pubErr, &pe) && pe.Permanent

			if isPerm {
				tgt.Status = TargetFailedTerminal
				tgt.NextRetryAt = nil
				health.ConsecutiveFailures++
				health.LastError = pubErr.Error()
				health.UpdatedAt = now
				if health.ConsecutiveFailures >= CircuitBreakerFailures {
					health.CircuitOpen = true
				}
			} else if tgt.Attempts >= MaxRetryAttempts {
				tgt.Status = TargetFailedTerminal
				tgt.NextRetryAt = nil
				health.LastError = pubErr.Error()
				health.UpdatedAt = now
			} else {
				delay := retryBackoff(tgt.Attempts)
				if pe != nil && pe.RetryAfter > delay {
					delay = pe.RetryAfter
				}
				next := now.Add(delay)
				tgt.Status = TargetFailed
				tgt.NextRetryAt = &next
			}
		}

		recomputePostStatus(post, now)
	}

	if !changed {
		return nil
	}

	_, err = s.Store.UpdateQueue(func(cur *QueueFile) error {
		*cur = q
		return nil
	})
	return err
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func postDue(post *LocalPost, now time.Time) bool {
	if post.ScheduledAt == nil {
		return true
	}
	fireAt := post.ScheduledAt.Add(time.Duration(post.JitterSeconds) * time.Second)
	return !now.Before(fireAt)
}

func retryBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		return backoffDurations[0]
	}
	idx := attempt - 1
	if idx >= len(backoffDurations) {
		idx = len(backoffDurations) - 1
	}
	return backoffDurations[idx]
}

func recomputePostStatus(post *LocalPost, now time.Time) {
	if len(post.Targets) == 0 {
		return
	}
	var published, pending, failed, terminal, draft int
	for _, t := range post.Targets {
		switch t.Status {
		case TargetPublished:
			published++
		case TargetPending:
			pending++
		case TargetFailed:
			failed++
		case TargetFailedTerminal:
			terminal++
		case TargetDraft:
			draft++
		}
	}
	total := len(post.Targets)
	switch {
	case published == total:
		post.Status = StatusPublished
	case pending > 0 || failed > 0:
		if published > 0 {
			post.Status = StatusPartialFailed
		} else if post.Status == StatusScheduled {
			post.Status = StatusScheduled
		} else {
			post.Status = StatusPublishing
		}
	case terminal > 0 && published > 0:
		post.Status = StatusPartialFailed
	case terminal > 0:
		post.Status = StatusFailed
	case draft == total:
		post.Status = StatusDraft
	}
	post.UpdatedAt = now
}
