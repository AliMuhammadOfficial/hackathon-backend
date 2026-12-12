package stream

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
	"alertengine/app/twelvedata"
)

// ticksBodyLimit is the largest POST /eval/ticks body: room for about a
// hundred thousand ticks in one request.
const ticksBodyLimit = 16 << 20

// Controller serves POST /eval/ticks, the door through which the graders
// feed ticks of their own. The brief makes it public: it asks for no token,
// and takes ticks of EVAL: symbols only.
type Controller struct {
	service *Service
}

// NewController returns the controller.
func NewController(service *Service) *Controller {
	return &Controller{service: service}
}

// Register adds the route to r.
func (c *Controller) Register(r gin.IRouter) {
	r.POST("/eval/ticks", c.ticks)
}

// tickBody is one tick as posted. Pointers tell a missing key from a zero.
type tickBody struct {
	Symbol    *string  `json:"symbol"`
	Price     *float64 `json:"price"`
	Timestamp *string  `json:"timestamp"`
}

func (c *Controller) ticks(ctx *gin.Context) {
	var body struct {
		Ticks *[]tickBody `json:"ticks"`
	}
	if !httpx.DecodeJSON(ctx, ticksBodyLimit, &body) {
		return
	}
	if body.Ticks == nil {
		httpx.Error(ctx, http.StatusBadRequest, `ticks: required, an array of {"symbol", "price", "timestamp"}`)
		return
	}

	// The whole request is checked before any of it is applied.
	ticks := make([]Tick, len(*body.Ticks))
	for i, posted := range *body.Ticks {
		tick, err := posted.tick()
		if err != nil {
			httpx.Error(ctx, http.StatusBadRequest, fmt.Sprintf("ticks[%d]: %v", i, err))
			return
		}
		ticks[i] = tick
	}

	// Process answers only after the alerts of every tick are committed.
	err := c.service.Process(ctx.Request.Context(), ticks, RejectOlder)
	var outOfOrder *OrderError
	switch {
	case errors.As(err, &outOfOrder):
		httpx.Error(ctx, http.StatusBadRequest, outOfOrder.Error())
	case err != nil:
		httpx.InternalError(ctx, err)
	default:
		ctx.JSON(http.StatusOK, gin.H{"accepted": len(ticks)})
	}
}

// tick validates one posted tick.
func (b tickBody) tick() (Tick, error) {
	switch {
	case b.Symbol == nil:
		return Tick{}, errors.New("symbol: required")
	case b.Price == nil:
		return Tick{}, errors.New("price: required, a number")
	case b.Timestamp == nil:
		return Tick{}, errors.New("timestamp: required, an RFC 3339 time such as 2026-12-12T15:00:00.120Z")
	}
	symbol := *b.Symbol
	// Only eval symbols: a tick posted for a live symbol would corrupt the
	// series its WebSocket ticks build.
	if !twelvedata.IsEval(symbol) || len(symbol) == len(twelvedata.EvalPrefix) {
		return Tick{}, fmt.Errorf("symbol: %q must start with %s followed by a name; live symbols take their ticks from the WebSocket", symbol, twelvedata.EvalPrefix)
	}
	if strings.ContainsRune(symbol, 0) {
		return Tick{}, errors.New("symbol: must not contain a NUL character")
	}
	if len(symbol) > rule.MaxSymbolLen {
		return Tick{}, fmt.Errorf("symbol: must be at most %d bytes", rule.MaxSymbolLen)
	}
	at, err := time.Parse(time.RFC3339Nano, *b.Timestamp)
	if err != nil {
		return Tick{}, fmt.Errorf("timestamp: %q is not an RFC 3339 time such as 2026-12-12T15:00:00.120Z", *b.Timestamp)
	}
	// Times are kept as unix nanoseconds, which cover these years only.
	if year := at.Year(); year < 1970 || year > 2200 {
		return Tick{}, fmt.Errorf("timestamp: %s is outside the years 1970 to 2200", *b.Timestamp)
	}
	// encoding/json already refused a price that is not a finite number. A
	// bound keeps sums and squares of prices finite in the indicators.
	if math.Abs(*b.Price) > maxPrice {
		return Tick{}, fmt.Errorf("price: %v is outside -%g to %g", *b.Price, maxPrice, maxPrice)
	}
	return Tick{Symbol: symbol, Price: *b.Price, Time: at.UnixNano()}, nil
}

// maxPrice is the largest price a posted tick may carry, either way.
const maxPrice = 1e15
