package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// WSURL is the Twelve Data price socket.
const WSURL = "wss://ws.twelvedata.com/v1/quotes/price"

const (
	// wsKeyHeader carries the API key so that it never appears in a URL, a
	// log line or an error text.
	wsKeyHeader = "X-TD-APIKEY"
	// wsReadLimit lifts the library default of 32 KiB: the status reply to a
	// subscription of 500 symbols lists every one of them.
	wsReadLimit = 1 << 20
	// wsDialTimeout bounds the handshake: without it a server that accepts
	// the TCP connection and then says nothing stalls the stream for good.
	wsDialTimeout = 15 * time.Second

	wsActionSubscribe   = "subscribe"
	wsActionUnsubscribe = "unsubscribe"
	wsActionHeartbeat   = "heartbeat"
)

// WSSymbol is one entry of the success and fails lists of a status reply.
// Unknown fields of the real frames are ignored.
type WSSymbol struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
	Type     string `json:"type"`
}

// WSEvent is one decoded frame. Which fields are set depends on Event:
// "price" fills Symbol, Price and Timestamp; "subscribe-status" and
// "unsubscribe-status" fill Status, Success and Fails (either may be null on
// the wire); "heartbeat" fills Status.
type WSEvent struct {
	Event     string     `json:"event"`
	Symbol    string     `json:"symbol"`
	Status    string     `json:"status"`
	Price     float64    `json:"price"`
	Timestamp int64      `json:"timestamp"` // unix seconds
	Success   []WSSymbol `json:"success"`
	Fails     []WSSymbol `json:"fails"`
}

// WSConn is one open price socket. Read must be called from one goroutine at
// a time; the write methods may be called from another.
type WSConn struct {
	conn *websocket.Conn
}

type wsAction struct {
	Action string    `json:"action"`
	Params *wsParams `json:"params,omitempty"`
}

type wsParams struct {
	Symbols string `json:"symbols"`
}

// DialWS opens the price socket; the key travels in the X-TD-APIKEY header,
// never in the URL.
func DialWS(ctx context.Context, url, key string) (*WSConn, error) {
	ctx, cancel := context.WithTimeout(ctx, wsDialTimeout) // the handshake only
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{wsKeyHeader: {key}},
	})
	if err != nil {
		return nil, fmt.Errorf("dial price socket: %w", err)
	}
	conn.SetReadLimit(wsReadLimit)
	return &WSConn{conn: conn}, nil
}

// Subscribe asks for the prices of symbols in one message, comma-separated.
func (c *WSConn) Subscribe(ctx context.Context, symbols []string) error {
	return c.send(ctx, wsAction{Action: wsActionSubscribe, Params: &wsParams{Symbols: strings.Join(symbols, ",")}})
}

// Unsubscribe stops the prices of symbols, in one message.
func (c *WSConn) Unsubscribe(ctx context.Context, symbols []string) error {
	return c.send(ctx, wsAction{Action: wsActionUnsubscribe, Params: &wsParams{Symbols: strings.Join(symbols, ",")}})
}

// Heartbeat tells the server the client is alive; it wants one about every
// 10 seconds.
func (c *WSConn) Heartbeat(ctx context.Context) error {
	return c.send(ctx, wsAction{Action: wsActionHeartbeat})
}

// ErrBadFrame marks a frame that could not be decoded. The connection is
// still good: skip the frame and read the next one.
var ErrBadFrame = errors.New("undecodable price frame")

// Read returns the next frame, decoded. The library closes the connection
// when ctx ends, so give it the context of the whole connection, or a timeout
// that means the connection is dead.
func (c *WSConn) Read(ctx context.Context) (WSEvent, error) {
	_, data, err := c.conn.Read(ctx)
	if err != nil {
		return WSEvent{}, fmt.Errorf("read price socket: %w", err)
	}
	var ev WSEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return WSEvent{}, fmt.Errorf("%w: %v", ErrBadFrame, err)
	}
	return ev, nil
}

// Close drops the connection without waiting for the server's close frame, so
// that a reconnect or a shutdown never stalls on a dead peer.
func (c *WSConn) Close() error {
	return c.conn.CloseNow()
}

func (c *WSConn) send(ctx context.Context, a wsAction) error {
	data, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode %s: %w", a.Action, err)
	}
	if err := c.conn.Write(ctx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("send %s: %w", a.Action, err)
	}
	return nil
}
