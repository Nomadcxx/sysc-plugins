package remind

import (
	"context"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-plugins/plugins/bitsub/server/service"
	"github.com/Nomadcxx/sysc-plugins/plugins/bitsub/server/store"
	"github.com/Nomadcxx/sysc-plugins/plugins/bitsub/subs"
)

const (
	mailRetryStart = time.Minute
	mailRetryCap   = 30 * time.Minute
	// mailMaxAge: an email still unsent after this is dropped; by then the
	// next step brings its own.
	mailMaxAge = 24 * time.Hour
	mailFooter = "\n\nReply in the bitsub panel, or tell an MCP client which you chose.\n"
)

type Mailer interface {
	Send(ctx context.Context, subject, body string) error
}

type Engine struct {
	svc   *service.Service
	st    *store.Store
	rates service.RatesSource
	mail  Mailer
	now   func() time.Time
	loc   *time.Location
	hour  int

	mu           sync.Mutex
	mailErr      string
	mailFailures int
	mailNext     time.Time // no send attempt before this, after a failure
}

func NewEngine(svc *service.Service, st *store.Store, rates service.RatesSource, mail Mailer, now func() time.Time, loc *time.Location, hour int) *Engine {
	return &Engine{svc: svc, st: st, rates: rates, mail: mail, now: now, loc: loc, hour: hour}
}

// Tick does nothing before hour:00 local. Otherwise it rolls charges over,
// queues each due step once, queues critical steps for email, and sends the
// email queue.
func (e *Engine) Tick(ctx context.Context) error {
	now := e.now()
	if now.In(e.loc).Hour() < e.hour {
		return nil
	}
	if _, err := e.svc.Rollover(ctx); err != nil {
		return err
	}
	items, err := e.svc.List(ctx, service.Filter{})
	if err != nil {
		return err
	}
	charged := map[string]bool{}
	for _, it := range items {
		charged[it.ID] = it.ProbablyCharged
	}
	var rates subs.Rates
	if e.rates != nil {
		rates, _ = e.rates.Current()
	}
	today := subs.Today(now, e.loc)
	err = e.st.Tx(ctx, func(tx *store.Tx) error {
		list, err := tx.ListSubscriptions(false)
		if err != nil {
			return err
		}
		for _, s := range list {
			for _, step := range DueSteps(s, today, rates, charged[s.ID]) {
				seq, inserted, err := tx.InsertNotification(step.Key+":"+s.ID, subs.Notification{
					SubscriptionID: s.ID, Summary: step.Summary, Body: step.Body, Urgency: step.Urgency,
					Actions: step.Actions, IssuedAt: now.UTC(),
				})
				if err != nil {
					return err
				}
				if inserted && step.Email {
					if err := tx.MarkEmailPending(seq); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return e.sendQueued(ctx, now)
}

// sendQueued mails the queued critical steps, oldest first, and takes each
// off the queue once sent. A failure ends the pass and backs off from one
// minute to thirty, so an expired login costs one gog call per step of the
// backoff rather than one a minute. Mail errors are recorded, not returned.
func (e *Engine) sendQueued(ctx context.Context, now time.Time) error {
	if e.mail == nil {
		return nil
	}
	e.mu.Lock()
	wait := now.Before(e.mailNext)
	e.mu.Unlock()
	if wait {
		return nil
	}
	var queued []store.PendingEmail
	if err := e.st.Tx(ctx, func(tx *store.Tx) error {
		var err error
		queued, err = tx.PendingEmails()
		return err
	}); err != nil {
		return err
	}
	for _, q := range queued {
		if now.Sub(q.IssuedAt) <= mailMaxAge {
			err := e.mail.Send(ctx, q.Summary, q.Body+mailFooter)
			e.mu.Lock()
			if err != nil {
				e.mailErr = err.Error()
				e.mailFailures++
				e.mailNext = now.Add(min(mailRetryStart<<min(e.mailFailures-1, 10), mailRetryCap))
				e.mu.Unlock()
				return nil
			}
			e.mailErr, e.mailFailures, e.mailNext = "", 0, time.Time{}
			e.mu.Unlock()
		}
		if err := e.st.Tx(ctx, func(tx *store.Tx) error { return tx.ClearEmailPending(q.Seq) }); err != nil {
			return err
		}
	}
	return nil
}

// LastEmailError is the most recent mail failure, cleared on success.
func (e *Engine) LastEmailError() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mailErr
}
