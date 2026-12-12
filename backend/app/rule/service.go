package rule

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"
)

// Service creates, lists and deletes rules, and keeps the Index of stream
// rules in step with the database.
type Service struct {
	db          *sql.DB
	index       *Index
	createHooks []func(*Rule)
	deleteHooks []func(*Rule)
}

// NewService returns a service that stores rules in db and keeps index
// current. Call Load once before serving.
func NewService(db *sql.DB, index *Index) *Service {
	return &Service{db: db, index: index}
}

// OnCreate registers a hook for each rule created or loaded. It runs with
// the engine mutex held, so it must only enqueue work and return. Register
// hooks before Load and before serving: the list is not guarded.
func (s *Service) OnCreate(hook func(*Rule)) { s.createHooks = append(s.createHooks, hook) }

// OnDelete registers a hook for each rule deleted. The rule carries at least
// ID, UserID, Kind and Symbols. It runs with the engine mutex held, and the
// same rules as OnCreate apply.
func (s *Service) OnDelete(hook func(*Rule)) { s.deleteHooks = append(s.deleteHooks, hook) }

// Load puts every stored rule in the index and calls the create hooks, so
// that the engine is the same after a restart as before it.
func (s *Service) Load(ctx context.Context) error {
	s.index.Lock()
	defer s.index.Unlock()

	rules, err := selectRules(ctx, s.db, "")
	if err != nil {
		return err
	}
	for _, r := range rules {
		s.index.Add(r)
		for _, hook := range s.createHooks {
			hook(r)
		}
	}
	return nil
}

// Create validates the body and stores the rule for userID. The error is a
// *ValidationError when the owner has to fix the body.
func (s *Service) Create(ctx context.Context, userID string, body []byte) (*Rule, error) {
	r, err := Parse(body)
	if err != nil {
		return nil, err
	}
	r.ID = rand.Text()
	r.UserID = userID
	r.CreatedAt = time.Now().UnixNano()

	s.index.Lock()
	defer s.index.Unlock()
	ctx, cancel := writeContext(ctx)
	defer cancel()
	if err := insertRule(ctx, s.db, r); err != nil {
		return nil, err
	}
	s.index.Add(r)
	for _, hook := range s.createHooks {
		hook(r)
	}
	return r, nil
}

// List returns the user's rules, oldest first. A user with none, or an
// unknown user, gets an empty list.
func (s *Service) List(ctx context.Context, userID string) ([]*Rule, error) {
	return selectRules(ctx, s.db, "WHERE user_id = $1", userID)
}

// Get returns one of the user's rules, or ErrNotFound.
func (s *Service) Get(ctx context.Context, userID, ruleID string) (*Rule, error) {
	rules, err := selectRules(ctx, s.db, "WHERE user_id = $1 AND rule_id = $2", userID, ruleID)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, ErrNotFound
	}
	return rules[0], nil
}

// Delete removes one of the user's rules, with its rule state, and takes it
// out of the index. It returns ErrNotFound for an unknown rule and for
// another user's rule. Its alerts stay.
func (s *Service) Delete(ctx context.Context, userID, ruleID string) error {
	s.index.Lock()
	defer s.index.Unlock()
	ctx, cancel := writeContext(ctx)
	defer cancel()

	r, err := deleteRule(ctx, s.db, userID, ruleID, s.index.WatchedOnlyBy(ruleID))
	if err != nil {
		return err
	}
	s.index.Remove(ruleID)
	for _, hook := range s.deleteHooks {
		hook(r)
	}
	return nil
}

// Count returns how many rules the engine holds, of all users.
func (s *Service) Count(ctx context.Context) (int, error) {
	return countRules(ctx, s.db)
}

// writeTimeout bounds a write made with the engine mutex held.
const writeTimeout = 10 * time.Second

// writeContext is the context of a write that changes both the database and
// the index. A client that hangs up must not stop it half way, with the rule
// stored but not indexed, or deleted but still firing; a database that
// stopped answering must not hold the engine mutex forever.
func writeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
}
