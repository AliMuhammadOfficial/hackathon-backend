package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBaseURL = "https://api.twelvedata.com"

	// requestTimeout bounds one call, so a stalled API cannot hold a backtest
	// for ever.
	requestTimeout = 30 * time.Second

	// maxBodyBytes bounds what one response may hold; 5000 rows of any
	// endpoint are far below it.
	maxBodyBytes = 32 << 20

	// retryMargin is how long after the minute boundary a call refused with 429
	// is retried: the API's clock may run a little behind ours.
	retryMargin = 2 * time.Second

	// historyMinutes is how many minutes of credit usage Credits reports.
	historyMinutes = 30

	headerCreditsLeft = "Api-Credits-Left"
	authScheme        = "apikey "
)

// ErrNoData means the API has no such data for the symbol: it answered 404.
// It is a fact about the symbol, not a failure of the call.
var ErrNoData = errors.New("twelve data has no data for this request")

// Error is every other refusal by the API: an error body, or a non-2xx
// status. Status is the HTTP status, or the body's code when HTTP said 2xx;
// Code is the body's own code.
type Error struct {
	Status  int
	Code    int
	Message string
}

// Error describes the refusal without the request, which holds nothing worth
// logging and everything worth hiding.
func (e *Error) Error() string {
	return fmt.Sprintf("twelve data answered %d: %s", e.Status, e.Message)
}

// MinuteUsage is the number of credits spent in one clock minute.
type MinuteUsage struct {
	Minute time.Time
	Used   int
}

// Option changes how a Client works; tests use them to point it at a fake API
// and to run on a fake clock.
type Option func(*Client)

// WithBaseURL makes the client call another server than Twelve Data's.
func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = strings.TrimSuffix(baseURL, "/") }
}

// WithClock replaces the wall clock and the wait, so that tests never sleep
// for real. sleep must return when ctx is done.
func WithClock(now func() time.Time, sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(c *Client) { c.now, c.sleep = now, sleep }
}

// Client calls the Twelve Data REST API behind a credit gate: it never spends
// more than the plan's credits in one clock minute.
type Client struct {
	key     string
	limit   int
	logger  *slog.Logger
	baseURL string
	http    *http.Client
	now     func() time.Time
	sleep   func(ctx context.Context, d time.Duration) error

	mu      sync.Mutex
	history []MinuteUsage // minutes in which credits were spent, oldest first
}

// NewClient returns a client that spends at most creditsPerMinute credits in a
// clock minute. The key goes only in a request header, never in a URL, a log
// line or an error.
func NewClient(key string, creditsPerMinute int, logger *slog.Logger, opts ...Option) *Client {
	c := &Client{
		key:     key,
		limit:   creditsPerMinute,
		logger:  logger,
		baseURL: defaultBaseURL,
		http:    &http.Client{Timeout: requestTimeout},
		now:     time.Now,
		sleep:   sleepContext,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Get calls GET /{endpoint}?{params} and returns the response body. It waits
// when the minute's credits are spent, and after a 429 it waits for the next
// minute and tries once more. Eval symbols are refused without a call.
func (c *Client) Get(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	for symbol := range strings.SplitSeq(params.Get("symbol"), ",") {
		if IsEval(strings.TrimSpace(symbol)) {
			return nil, fmt.Errorf("symbol %q is an eval symbol and is never sent to Twelve Data", symbol)
		}
	}
	body, err := c.call(ctx, endpoint, params)
	var refused *Error
	if !errors.As(err, &refused) || refused.Status != http.StatusTooManyRequests {
		return body, err
	}
	now := c.now()
	wait := now.UTC().Truncate(time.Minute).Add(time.Minute).Add(retryMargin).Sub(now)
	c.logger.Warn("twelve data refused with 429, retrying in the next minute", "endpoint", endpoint, "wait", wait)
	if err := c.sleep(ctx, wait); err != nil {
		return nil, fmt.Errorf("wait to retry %s: %w", endpoint, err)
	}
	return c.call(ctx, endpoint, params)
}

// call makes one request through the gate.
func (c *Client) call(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	minute, err := c.reserve(ctx)
	if err != nil {
		return nil, fmt.Errorf("wait for credits: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/"+endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request for %s: %w", endpoint, err)
	}
	req.Header.Set("Authorization", authScheme+c.key)

	resp, err := c.http.Do(req)
	if err != nil {
		// The *url.Error around it repeats the full URL, which the callers must not see.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("call %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read %s response: %w", endpoint, err)
	}

	// The count is the API's own whenever it says so: that also covers a
	// second engine on the same key.
	if left, err := strconv.Atoi(resp.Header.Get(headerCreditsLeft)); err == nil {
		c.raiseUsed(minute, c.limit-left)
	}
	refusal := c.refusal(resp.StatusCode, body)
	c.logger.Debug("twelve data call", "endpoint", endpoint, "status", resp.StatusCode)
	if refusal == nil {
		return body, nil
	}
	if refusal.Status == http.StatusTooManyRequests {
		c.raiseUsed(minute, c.limit) // nothing is left this minute, for any caller
	}
	if refusal.Status == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", ErrNoData, refusal.Message)
	}
	return nil, refusal
}

// refusal returns the API's error for a response, or nil when it is an answer.
// An error body counts even when HTTP says 200.
func (c *Client) refusal(httpStatus int, body []byte) *Error {
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	}
	_ = json.Unmarshal(body, &parsed) // a body that is not JSON is judged by its HTTP status
	ok := httpStatus >= http.StatusOK && httpStatus < http.StatusMultipleChoices
	if ok && parsed.Status != "error" {
		return nil
	}
	status := httpStatus
	if ok {
		status = parsed.Code
	}
	if status == 0 {
		status = http.StatusBadGateway
	}
	if parsed.Code == 0 {
		parsed.Code = status
	}
	if parsed.Message == "" {
		parsed.Message = http.StatusText(status)
	}
	return &Error{Status: status, Code: parsed.Code, Message: strings.ReplaceAll(parsed.Message, c.key, "REDACTED")}
}

// reserve spends one credit of the current clock minute and returns that
// minute. When the minute's credits are used it waits for the next one.
func (c *Client) reserve(ctx context.Context) (time.Time, error) {
	for {
		c.mu.Lock()
		now := c.now()
		minute := now.UTC().Truncate(time.Minute)
		if c.usedIn(minute) < c.limit {
			c.addUsed(minute)
			c.mu.Unlock()
			return minute, nil
		}
		c.mu.Unlock()
		if err := c.sleep(ctx, minute.Add(time.Minute).Sub(now)); err != nil {
			return time.Time{}, err
		}
	}
}

// usedIn is the credits spent in minute. The caller holds the mutex.
func (c *Client) usedIn(minute time.Time) int {
	if n := len(c.history); n > 0 && c.history[n-1].Minute.Equal(minute) {
		return c.history[n-1].Used
	}
	return 0
}

// addUsed counts one credit in minute and forgets minutes older than the
// history. The caller holds the mutex.
func (c *Client) addUsed(minute time.Time) {
	if n := len(c.history); n == 0 || !c.history[n-1].Minute.Equal(minute) {
		c.history = append(c.history, MinuteUsage{Minute: minute})
	}
	c.history[len(c.history)-1].Used++
	oldest := minute.Add(-historyMinutes * time.Minute)
	c.history = slices.DeleteFunc(c.history, func(u MinuteUsage) bool { return u.Minute.Before(oldest) })
}

// raiseUsed lifts the count of minute to used when the API says more was
// spent than we counted. A call that started in an earlier minute says
// nothing about this one.
func (c *Client) raiseUsed(minute time.Time, used int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := len(c.history); n > 0 && c.history[n-1].Minute.Equal(minute) {
		c.history[n-1].Used = max(c.history[n-1].Used, used)
	}
}

// Credits reports the limit, the credits used in the current clock minute, and
// the usage of the last 30 minutes, oldest first, for GET /stats.
func (c *Client) Credits() (limit, used int, history []MinuteUsage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	minute := c.now().UTC().Truncate(time.Minute)
	oldest := minute.Add(-historyMinutes * time.Minute)
	for _, u := range c.history {
		if u.Minute.After(oldest) {
			history = append(history, u)
		}
	}
	return c.limit, c.usedIn(minute), history
}
