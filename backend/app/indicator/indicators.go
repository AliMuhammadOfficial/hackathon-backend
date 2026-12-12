package indicator

import "math"

// Output names, the same as the API's response fields.
const (
	outSMA        = "sma"
	outEMA        = "ema"
	outRSI        = "rsi"
	outROC        = "roc"
	outMACD       = "macd"
	outMACDSignal = "macd_signal"
	outMACDHist   = "macd_hist"
	outUpperBand  = "upper_band"
	outMiddleBand = "middle_band"
	outLowerBand  = "lower_band"
)

// Scale of the percent-valued indicators.
const percent = 100

// ring is a fixed-size window over the latest closes. Its buffer is allocated
// once, so feeding it never allocates and memory follows the period. Fields are
// exported only so that a snapshot carries them.
type ring struct {
	Buf []float64
	Pos int // next slot to write, which is the oldest value once full
	Len int // values held, up to len(Buf)
}

func newRing(n int) ring { return ring{Buf: make([]float64, n)} }

func (r *ring) push(x float64) {
	r.Buf[r.Pos] = x
	r.Pos = (r.Pos + 1) % len(r.Buf)
	r.Len = min(r.Len+1, len(r.Buf))
}

func (r *ring) full() bool { return r.Len == len(r.Buf) }

// oldest is only meaningful once the ring is full.
func (r *ring) oldest() float64 { return r.Buf[r.Pos] }

func (r *ring) newest() float64 { return r.Buf[(r.Pos+len(r.Buf)-1)%len(r.Buf)] }

// mean is only meaningful once the ring is full. It sums the whole window each
// time, which costs O(period) but cannot drift the way a running sum does.
func (r *ring) mean() float64 {
	var sum float64
	for _, x := range r.Buf {
		sum += x
	}
	return sum / float64(len(r.Buf))
}

// fits reports whether a restored ring has the shape a ring of n slots has.
func (r *ring) fits(n int) bool {
	return len(r.Buf) == n && r.Pos >= 0 && r.Pos < n && r.Len >= 0 && r.Len <= n
}

// sma is the plain mean of the last n closes.
type sma struct {
	R ring
	n int
}

func newSMA(n int) *sma { return &sma{R: newRing(n), n: n} }

func (s *sma) Update(c float64) { s.R.push(c) }

func (s *sma) Value(output string) (float64, bool) {
	if (output != "" && output != outSMA) || !s.R.full() {
		return 0, false
	}
	return s.R.mean(), true
}

func (s *sma) valid() bool { return s.R.fits(s.n) }

// ema is the exponential moving average with k = 2/(n+1), seeded with the mean
// of the first n values. Val holds their running sum until the seed is done.
type ema struct {
	Count int
	Val   float64
	n     int
	k     float64
}

func newEMA(n int) *ema { return &ema{n: n, k: 2 / float64(n+1)} }

func (e *ema) Update(c float64) {
	if e.Count < e.n {
		e.Val += c
		e.Count++
		if e.Count == e.n {
			e.Val /= float64(e.n)
		}
		return
	}
	e.Val += e.k * (c - e.Val)
}

func (e *ema) ready() bool { return e.Count >= e.n }

func (e *ema) Value(output string) (float64, bool) {
	if (output != "" && output != outEMA) || !e.ready() {
		return 0, false
	}
	return e.Val, true
}

// rsi is the relative strength index with Wilder smoothing. The first average
// gain and loss are plain means of the first n changes.
type rsi struct {
	Count      int // closes seen
	Prev       float64
	Gain, Loss float64 // running sums while seeding, then Wilder averages
	n          int
}

func newRSI(n int) *rsi { return &rsi{n: n} }

func (r *rsi) Update(c float64) {
	if r.Count > 0 { // Count is also the number of changes before this one
		d := c - r.Prev
		gain, loss := max(d, 0), max(-d, 0)
		if r.Count <= r.n {
			r.Gain += gain
			r.Loss += loss
			if r.Count == r.n {
				r.Gain /= float64(r.n)
				r.Loss /= float64(r.n)
			}
		} else {
			r.Gain = (r.Gain*float64(r.n-1) + gain) / float64(r.n)
			r.Loss = (r.Loss*float64(r.n-1) + loss) / float64(r.n)
		}
	}
	r.Prev = c
	r.Count++
}

func (r *rsi) Value(output string) (float64, bool) {
	if (output != "" && output != outRSI) || r.Count < r.n+1 {
		return 0, false
	}
	if r.Loss == 0 { // all gains is 100; a flat series has no loss either
		return percent, true
	}
	return percent * r.Gain / (r.Gain + r.Loss), true
}

// macd is EMA(fast) - EMA(slow), each EMA seeded by the mean of its own first
// values, with its signal line and the histogram between them. Output starts
// at the API's first row, slow+signal-3 candles in (0-based), where the signal
// EMA starts from zero, so its first value is k*macd and its first histogram
// is 0. A line EMA that has no seed yet counts as 0 there, which only matters
// for a signal period of 1.
type macd struct {
	Fast, Slow *ema
	Seen       int     // closes seen
	Rows       int     // outputs produced so far
	Signal     float64 // signal EMA
	start      int     // 0-based index of the first output
	k          float64 // signal smoothing
}

func newMACD(fast, slow, signal int) *macd {
	return &macd{Fast: newEMA(fast), Slow: newEMA(slow), start: slow + signal - 3, k: 2 / float64(signal+1)}
}

// seeded is the EMA, or 0 while it has no seed.
func (e *ema) seeded() float64 {
	if !e.ready() {
		return 0
	}
	return e.Val
}

func (m *macd) line() float64 { return m.Fast.seeded() - m.Slow.seeded() }

func (m *macd) Update(c float64) {
	m.Fast.Update(c)
	m.Slow.Update(c)
	m.Seen++
	if m.Seen-1 >= m.start {
		m.Signal += m.k * (m.line() - m.Signal)
		m.Rows++
	}
}

func (m *macd) Value(output string) (float64, bool) {
	if m.Rows == 0 {
		return 0, false
	}
	switch output {
	case "", outMACD:
		return m.line(), true
	case outMACDSignal:
		return m.Signal, true
	case outMACDHist:
		if m.Rows == 1 {
			return 0, true
		}
		return m.line() - m.Signal, true
	}
	return 0, false
}

// bbands is the Bollinger bands: the n-close mean plus and minus sd population
// standard deviations of the same window.
type bbands struct {
	R  ring
	n  int
	sd float64
}

func newBBands(n int, sd float64) *bbands { return &bbands{R: newRing(n), n: n, sd: sd} }

func (b *bbands) Update(c float64) { b.R.push(c) }

func (b *bbands) Value(output string) (float64, bool) {
	if !b.R.full() {
		return 0, false
	}
	mean := b.R.mean()
	var sq float64
	for _, x := range b.R.Buf {
		sq += (x - mean) * (x - mean)
	}
	width := b.sd * math.Sqrt(sq/float64(b.n))
	switch output {
	case "", outUpperBand:
		return mean + width, true
	case outMiddleBand:
		return mean, true
	case outLowerBand:
		return mean - width, true
	}
	return 0, false
}

func (b *bbands) valid() bool { return b.R.fits(b.n) }

// roc is the percent change from the close n candles ago.
type roc struct {
	R ring // n+1 closes: the newest and the one n candles before it
	n int
}

func newROC(n int) *roc { return &roc{R: newRing(n + 1), n: n} }

func (r *roc) Update(c float64) { r.R.push(c) }

func (r *roc) Value(output string) (float64, bool) {
	if (output != "" && output != outROC) || !r.R.full() || r.R.oldest() == 0 {
		return 0, false
	}
	return (r.R.newest()/r.R.oldest() - 1) * percent, true
}

func (r *roc) valid() bool { return r.R.fits(r.n + 1) }
