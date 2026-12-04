// Package gqlsub implements a GraphQL WebSocket subscription client using the
// graphql-transport-ws subprotocol.
package gqlsub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	subprotocol             = "graphql-transport-ws"
	defaultHandshakeTimeout = 10 * time.Second
	eventBufferSize         = 64
)

// Request describes a GraphQL subscription operation.
type Request struct {
	OpName    string         `json:"operationName,omitempty"`
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

// GraphQLError represents a single error returned in a GraphQL payload.
type GraphQLError struct {
	Message string `json:"message"`
}

// Event carries either one subscription payload ("next" message data) or a
// terminal error. When the server sends "complete", the Events channel closes
// without emitting an error event.
type Event struct {
	Data json.RawMessage
	Err  error
}

// Subscription is an active graphql-transport-ws subscription.
type Subscription struct {
	conn      *websocket.Conn
	writeMu   sync.Mutex
	closeOnce sync.Once
	stopWatch chan struct{}
	events    chan Event
	done      chan struct{}
}

type wsMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Subscribe dials endpoint over WebSocket using graphql-transport-ws, performs
// the connection_init/connection_ack handshake (sending Authorization headers
// and init payload when token is non-empty), sends the subscribe frame, and
// starts reading events until ctx cancels, Close is called, or the server ends
// the subscription.
func Subscribe(
	ctx context.Context,
	endpoint string,
	token string,
	req Request,
) (*Subscription, error) {
	if strings.TrimSpace(req.Query) == "" {
		return nil, fmt.Errorf("subscription query is required")
	}
	wsURL, origin, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}

	header := http.Header{}
	header.Set("Origin", origin)
	header.Set("Sec-WebSocket-Protocol", subprotocol)
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: defaultHandshakeTimeout,
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, header)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("dial subscription websocket: %w", err)
	}

	sub := &Subscription{
		conn:      conn,
		stopWatch: make(chan struct{}),
		events:    make(chan Event, eventBufferSize),
		done:      make(chan struct{}),
	}

	// gorilla/websocket ReadJSON/WriteJSON ignore ctx, so close conn promptly
	// when ctx finishes to unblock any stalled handshake or read.
	go func() {
		select {
		case <-ctx.Done():
			sub.closeConn()
		case <-sub.stopWatch:
		}
	}()

	if err := sub.handshake(ctx, token, req); err != nil {
		sub.closeConn()
		return nil, err
	}

	go sub.readLoop(ctx)
	return sub, nil
}

// Events returns the channel of subscription events. It closes when the
// subscription ends or is closed.
func (s *Subscription) Events() <-chan Event {
	return s.events
}

// Close closes the underlying WebSocket connection and waits for the reader
// goroutine to exit.
func (s *Subscription) Close() {
	s.closeConn()
	<-s.done
}

func (s *Subscription) closeConn() {
	s.closeOnce.Do(func() {
		close(s.stopWatch)
		_ = s.conn.Close()
	})
}

func (s *Subscription) isClosed() bool {
	select {
	case <-s.stopWatch:
		return true
	default:
		return false
	}
}

func (s *Subscription) writeJSON(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn.WriteJSON(v)
}

func (s *Subscription) sendPong(payload json.RawMessage) error {
	msg := map[string]any{"type": "pong"}
	if len(payload) > 0 && string(payload) != "null" {
		msg["payload"] = json.RawMessage(payload)
	}
	return s.writeJSON(msg)
}

func (s *Subscription) handshake(
	ctx context.Context,
	token string,
	req Request,
) error {
	initMsg := map[string]any{"type": "connection_init"}
	if token != "" {
		initMsg["payload"] = map[string]any{
			"Authorization": "Bearer " + token,
		}
	}
	if err := s.writeJSON(initMsg); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("send connection_init: %w", err)
	}

	for {
		var msg wsMessage
		if err := s.conn.ReadJSON(&msg); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read connection_ack: %w", err)
		}
		switch msg.Type {
		case "connection_ack":
			goto subscribed
		case "ping":
			if err := s.sendPong(msg.Payload); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("send pong: %w", err)
			}
		case "error":
			return formatProtocolError(msg.Payload)
		case "complete":
			return fmt.Errorf("subscription closed before connection_ack")
		default:
			return fmt.Errorf("unexpected handshake message type %q, expected connection_ack", msg.Type)
		}
	}

subscribed:
	payload := map[string]any{"query": req.Query}
	if req.OpName != "" {
		payload["operationName"] = req.OpName
	}
	if len(req.Variables) > 0 {
		payload["variables"] = req.Variables
	}
	subMsg := map[string]any{
		"id":      "1",
		"type":    "subscribe",
		"payload": payload,
	}
	if err := s.writeJSON(subMsg); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("send subscribe: %w", err)
	}
	return nil
}

func (s *Subscription) readLoop(ctx context.Context) {
	defer close(s.done)
	defer close(s.events)
	defer s.closeConn()

	for {
		var msg wsMessage
		if err := s.conn.ReadJSON(&msg); err != nil {
			if ctx.Err() != nil {
				s.emit(Event{Err: ctx.Err()})
				return
			}
			if s.isClosed() {
				return
			}
			s.emit(Event{Err: fmt.Errorf("read subscription message: %w", err)})
			return
		}

		switch msg.Type {
		case "ping":
			if err := s.sendPong(msg.Payload); err != nil {
				if ctx.Err() != nil {
					s.emit(Event{Err: ctx.Err()})
					return
				}
				if !s.isClosed() {
					s.emit(Event{Err: fmt.Errorf("send pong: %w", err)})
				}
				return
			}
		case "pong":
			continue
		case "next":
			if msg.ID != "" && msg.ID != "1" {
				continue
			}
			var res struct {
				Data   json.RawMessage `json:"data"`
				Errors []GraphQLError  `json:"errors"`
			}
			if err := json.Unmarshal(msg.Payload, &res); err != nil {
				s.emit(Event{Err: fmt.Errorf("decode next payload: %w", err)})
				return
			}
			if len(res.Errors) > 0 {
				s.emit(Event{Err: formatGraphQLErrors(res.Errors)})
				return
			}
			if !s.emit(Event{Data: res.Data}) {
				return
			}
		case "error":
			if msg.ID != "" && msg.ID != "1" {
				continue
			}
			s.emit(Event{Err: formatProtocolError(msg.Payload)})
			return
		case "complete":
			if msg.ID != "" && msg.ID != "1" {
				continue
			}
			return
		}
	}
}

func (s *Subscription) emit(ev Event) bool {
	select {
	case s.events <- ev:
		return true
	case <-s.stopWatch:
		return false
	}
}

func parseEndpoint(endpoint string) (wsURL, origin string, err error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return "", "", fmt.Errorf("invalid websocket endpoint: %w", err)
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("invalid websocket endpoint %q: missing host", endpoint)
	}
	originScheme := "http"
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
		originScheme = "https"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return "", "", fmt.Errorf("invalid websocket endpoint scheme %q", u.Scheme)
	}
	return u.String(), fmt.Sprintf("%s://%s", originScheme, u.Host), nil
}

func formatGraphQLErrors(errs []GraphQLError) error {
	msgs := make([]string, 0, len(errs))
	for _, e := range errs {
		if e.Message != "" {
			msgs = append(msgs, e.Message)
		}
	}
	if len(msgs) == 0 {
		return fmt.Errorf("subscription returned GraphQL errors")
	}
	return fmt.Errorf("subscription error: %s", strings.Join(msgs, "; "))
}

func formatProtocolError(payload json.RawMessage) error {
	var errs []GraphQLError
	if err := json.Unmarshal(payload, &errs); err == nil && len(errs) > 0 {
		return formatGraphQLErrors(errs)
	}
	raw := strings.TrimSpace(string(payload))
	if raw == "" || raw == "null" {
		return fmt.Errorf("subscription error")
	}
	return fmt.Errorf("subscription error: %s", raw)
}
