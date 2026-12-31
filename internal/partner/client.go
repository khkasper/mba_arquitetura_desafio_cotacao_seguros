package partner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

// ErrCircuitOpen is the sentinel for a short-circuited partner call.
var ErrCircuitOpen = errors.New("circuit open")

type Quote struct {
	Partner         string `json:"partner"`
	QuoteID         string `json:"quote_id"`
	PremiumCents    int64  `json:"premium_cents"`
	Currency        string `json:"currency"`
	CoverageCents   int64  `json:"coverage_cents"`
	ValidForSeconds int64  `json:"valid_for_seconds"`
	// Optional cache-traceability fields (docs/sad.md §4.4, §4.5). omitempty
	// keeps a live quote's JSON identical to the base response.
	Source          string `json:"source,omitempty"`
	OriginalQuoteID string `json:"original_quote_id,omitempty"`
	QueriedAt       string `json:"queried_at,omitempty"`
}

type Client struct {
	http *http.Client
}

// defaultTimeout is the frozen partner call timeout from docs/sad.md §4.2.
const defaultTimeout = 2500 * time.Millisecond

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithTimeout sets http.Client.Timeout. A Client built with no option uses defaultTimeout.
// A value less than or equal to zero is ignored and the current timeout is kept, so the
// timeout cannot be silently disabled.
func WithTimeout(d time.Duration) ClientOption {
	return func(c *Client) {
		if d <= 0 {
			return
		}
		c.http.Timeout = d
	}
}

func NewClient(opts ...ClientOption) *Client {
	c := &Client{http: &http.Client{
		Timeout:   defaultTimeout,
		Transport: platform.InstrumentTransport(http.DefaultTransport),
	}}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

const responseLimit = 1 << 20

func (c *Client) Quote(ctx context.Context, p platform.Partner, request any) (Quote, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: fmt.Sprintf("invalid request: %v", err)}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/quotes", bytes.NewReader(body))
	if err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")

	response, err := c.http.Do(req)
	if err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: err.Error(), Err: err}
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, responseLimit))
		return Quote{}, &Error{
			Partner: p.Name,
			Status:  response.StatusCode,
			Reason:  fmt.Sprintf("partner replied %d", response.StatusCode),
		}
	}

	var quote Quote
	if err := json.NewDecoder(io.LimitReader(response.Body, responseLimit)).Decode(&quote); err != nil {
		return Quote{}, &Error{Partner: p.Name, Reason: fmt.Sprintf("unreadable response: %v", err), Err: err}
	}

	quote.Partner = p.Name
	return quote, nil
}

type Error struct {
	Partner string
	Status  int
	Reason  string
	Err     error
}

func (e *Error) Error() string {
	return fmt.Sprintf("partner %s: %s", e.Partner, e.Reason)
}

func (e *Error) Unwrap() error {
	return e.Err
}
