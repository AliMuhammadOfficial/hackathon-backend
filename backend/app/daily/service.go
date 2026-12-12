// Package daily backtests rules on closed daily candles: it loads candles,
// indicator series and fundamentals from Twelve Data through a cache, and
// walks them through the evaluator the stream uses.
package daily

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"alertengine/app/rule"
	"alertengine/app/twelvedata"
)

const (
	// extraRows is how many rows beyond the window the API is asked for: the
	// open candle, and a few earlier ones so that the first day of the window
	// has a day before it.
	extraRows = 5

	// dateOnly is how a daily candle's datetime is written.
	dateOnly = time.DateOnly

	datetimeKey = "datetime"
)

// ErrNotDaily means a rule has an indicator on an intraday interval, which
// candles of days cannot answer.
var ErrNotDaily = errors.New("the backtest needs 1day indicators")

// Alert is what a rule would have fired for a symbol on one closed candle.
type Alert struct {
	Symbol      string             `json:"symbol"`
	TriggeredAt string             `json:"triggered_at"` // the candle's date, YYYY-MM-DD
	Values      map[string]float64 `json:"values"`
}

// Service loads daily data and backtests rules on it.
type Service struct {
	client *twelvedata.Client
	cache  *cache
	chart  *chartCache
	logger *slog.Logger
	now    func() time.Time
}

// NewService returns a service that spends API credits through client and
// remembers every answer in db.
func NewService(client *twelvedata.Client, db *sql.DB, logger *slog.Logger) *Service {
	return &Service{client: client, cache: newCache(db), chart: &chartCache{entries: make(map[string]*chartEntry)}, logger: logger, now: time.Now}
}

// symbolData is what the walk needs for one symbol.
type symbolData struct {
	candles    []candle                      // closed, oldest first
	instrument string                        // the API's type of the instrument, "" when unknown
	indicators map[string]map[string]float64 // operand key -> candle date -> value
	fields     map[string]float64            // operand key -> value, the same on every day
}

// candle is one closed daily candle; only its close is ever compared.
type candle struct {
	date  string
	close float64
}

// Backtest walks the closed daily candles of each of the rule's symbols and
// returns what would have fired in the last days candles. A symbol or an
// operand the API refuses (400, 403, 404) is missing: it gives no alerts and
// the other symbols still report. Any other failure is an error.
func (s *Service) Backtest(ctx context.Context, r *rule.Rule, days int) ([]Alert, error) {
	operands := r.Root.Operands()
	for _, o := range operands {
		if o.Kind == rule.OperandIndicator && o.Indicator.Interval != rule.DailyInterval {
			return nil, fmt.Errorf("%w: %s is on the %s interval", ErrNotDaily, o.Key(), o.Indicator.Interval)
		}
	}

	alerts := []Alert{}
	for _, symbol := range r.Symbols {
		if twelvedata.IsEval(symbol) {
			continue // eval symbols have no candles
		}
		data, err := s.load(ctx, symbol, operands, days)
		if missing(err) {
			s.logger.Info("backtest symbol has no candles", "symbol", symbol, "reason", err)
			continue
		}
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, walk(r.Root, symbol, data, days)...)
	}
	return alerts, nil
}

// missing reports whether err is the API refusing this symbol or parameter
// (404, 400, 403), as opposed to the API or the network failing.
func missing(err error) bool {
	var refused *twelvedata.Error
	if errors.As(err, &refused) {
		return refused.Status == http.StatusBadRequest || refused.Status == http.StatusForbidden
	}
	return errors.Is(err, twelvedata.ErrNoData)
}

// load fetches the candles of symbol and everything the operands need. An
// operand the API refuses is left out of the data and so has no value.
func (s *Service) load(ctx context.Context, symbol string, operands []*rule.Operand, days int) (*symbolData, error) {
	candles, instrument, err := s.candles(ctx, symbol, days)
	if err != nil {
		return nil, fmt.Errorf("load %s candles: %w", symbol, err)
	}
	data := &symbolData{
		candles:    candles,
		instrument: instrument,
		indicators: make(map[string]map[string]float64),
		fields:     make(map[string]float64),
	}
	if len(candles) == 0 {
		return data, nil
	}
	newest := candles[len(candles)-1].date

	for _, o := range operands {
		if _, done := data.indicators[o.Key()]; done {
			continue
		}
		if _, done := data.fields[o.Key()]; done {
			continue
		}
		switch o.Kind {
		case rule.OperandIndicator:
			series, err := s.indicator(ctx, symbol, o.Indicator, days, newest)
			if err != nil && !missing(err) {
				return nil, fmt.Errorf("load %s for %s: %w", o.Key(), symbol, err)
			}
			if err != nil {
				s.logger.Info("backtest operand is missing", "symbol", symbol, "operand", o.Key(), "reason", err)
				continue
			}
			data.indicators[o.Key()] = series
		case rule.OperandField:
			v, ok, err := s.field(ctx, symbol, o.Field, instrument)
			if err != nil {
				return nil, fmt.Errorf("load %s for %s: %w", o.Key(), symbol, err)
			}
			if ok {
				data.fields[o.Key()] = v
			}
		}
	}
	return data, nil
}

// candles returns the closed daily candles of symbol, oldest first, and the
// API's type of the instrument. A candle dated today in UTC is still open
// and is dropped.
func (s *Service) candles(ctx context.Context, symbol string, days int) ([]candle, string, error) {
	params := url.Values{
		"symbol":     {symbol},
		"interval":   {rule.DailyInterval},
		"outputsize": {strconv.Itoa(days + extraRows)},
	}
	body, _, err := s.fetch(ctx, "time_series", params, false)
	if err != nil {
		return nil, "", err
	}
	var resp struct {
		Meta struct {
			Type string `json:"type"`
		} `json:"meta"`
		Values []struct {
			Datetime string `json:"datetime"`
			Close    string `json:"close"`
		} `json:"values"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, "", fmt.Errorf("decode time_series answer: %w", err)
	}

	today := s.now().UTC().Format(dateOnly)
	var candles []candle
	for _, row := range resp.Values {
		if row.Datetime >= today {
			continue
		}
		closePrice, err := strconv.ParseFloat(row.Close, 64)
		if err != nil {
			return nil, "", fmt.Errorf("time_series close %q on %s: %w", row.Close, row.Datetime, err)
		}
		candles = append(candles, candle{date: row.Datetime, close: closePrice})
	}
	slices.SortFunc(candles, func(a, b candle) int { return strings.Compare(a.date, b.date) })
	return candles, resp.Meta.Type, nil
}

// indicator returns the series of one indicator operand by candle date. The
// API's default is 30 rows with the open candle first, so it is asked for the
// same number of rows as the candles. A cached answer that lacks the newest
// closed candle may predate it, so it is fetched once more.
func (s *Service) indicator(ctx context.Context, symbol string, ind *rule.Indicator, days int, newest string) (map[string]float64, error) {
	params := url.Values{}
	for name, value := range ind.Params {
		params.Set(name, value)
	}
	params.Set("symbol", symbol)
	params.Set("interval", rule.DailyInterval)
	params.Set("outputsize", strconv.Itoa(days+extraRows))

	body, cached, err := s.fetch(ctx, ind.Name, params, false)
	if err != nil {
		return nil, err
	}
	series, err := indicatorSeries(body, ind)
	if err != nil {
		return nil, err
	}
	if _, ok := series[newest]; ok || !cached {
		return series, nil
	}
	if body, _, err = s.fetch(ctx, ind.Name, params, true); err != nil {
		return nil, err
	}
	return indicatorSeries(body, ind)
}

// indicatorSeries reads the rows {"datetime", "<output>": "<value>"} of an
// indicator answer into the values of the operand's output by date.
func indicatorSeries(body []byte, ind *rule.Indicator) (map[string]float64, error) {
	var resp struct {
		Values []json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode %s answer: %w", ind.Name, err)
	}
	if len(resp.Values) == 0 {
		return map[string]float64{}, nil
	}
	output := ind.Output
	if output == "" {
		output = firstLine(resp.Values[0])
	}

	series := make(map[string]float64, len(resp.Values))
	for _, raw := range resp.Values {
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, fmt.Errorf("decode %s row: %w", ind.Name, err)
		}
		date, _ := row[datetimeKey].(string)
		if v, ok := number(row[output]); ok && date != "" {
			series[date] = v
		}
	}
	return series, nil
}

// firstLine returns the first key of an indicator row after its datetime, in
// the order the API wrote them: the line the brief gives an operand without
// an output, macd for macd and upper_band for bbands.
func firstLine(row json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(row))
	if _, err := dec.Token(); err != nil { // the opening brace
		return ""
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ""
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return ""
		}
		if name, _ := key.(string); name != datetimeKey {
			return name
		}
	}
	return ""
}

// fetch returns the body of one API call, from the cache when it holds a valid
// answer, else from the API (always when fresh is set), and says which. An
// answer the API refuses with 404, 400 or 403 is cached too, and replayed as
// the same error.
func (s *Service) fetch(ctx context.Context, endpoint string, params url.Values, fresh bool) (body []byte, cached bool, err error) {
	key := endpoint + "?" + params.Encode() // Encode sorts the parameters
	if !fresh {
		e, ok, cacheErr := s.cache.get(ctx, key, s.now())
		if cacheErr != nil {
			s.logger.Warn("daily cache unreadable", "error", cacheErr)
		}
		if ok {
			return e.replay()
		}
	}

	body, err = s.client.Get(ctx, endpoint, params)
	e := entry{fetchedAt: s.now(), status: http.StatusOK, body: body}
	var refused *twelvedata.Error
	switch {
	case err == nil:
	case errors.Is(err, twelvedata.ErrNoData):
		e.status, e.body = http.StatusNotFound, []byte(err.Error())
	case errors.As(err, &refused) && missing(err):
		e.status, e.body = refused.Status, []byte(refused.Message)
	default:
		return nil, false, err
	}
	if cacheErr := s.cache.put(ctx, key, e); cacheErr != nil {
		s.logger.Warn("daily cache not written", "error", cacheErr)
	}
	return body, false, err
}

// replay turns a cached answer back into what the client returned.
func (e entry) replay() ([]byte, bool, error) {
	switch e.status {
	case http.StatusOK:
		return e.body, true, nil
	case http.StatusNotFound:
		return nil, true, fmt.Errorf("%w (cached)", twelvedata.ErrNoData)
	}
	return nil, true, &twelvedata.Error{Status: e.status, Code: e.status, Message: string(e.body)}
}
