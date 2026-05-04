package trocador

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type APIClient struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

func NewAPIClient(baseURL string, apiKey string) *APIClient {
	if baseURL == "" {
		baseURL = "https://api.trocador.app"
	}
	return &APIClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		HTTPClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

func (c *APIClient) NewTrade(ctx context.Context, req NewTradeRequest) (*TradeResponse, string, error) {
	values := url.Values{}
	values.Set("ticker_from", req.TickerFrom)
	values.Set("ticker_to", req.TickerTo)
	values.Set("network_from", req.NetworkFrom)
	values.Set("network_to", req.NetworkTo)
	values.Set("address", req.Address)
	values.Set("payment", boolParam(req.Payment))
	if req.MinKYCRating != "" {
		values.Set("min_kycrating", req.MinKYCRating)
	}
	if req.RefundAddress != "" {
		values.Set("refund", req.RefundAddress)
		values.Set("refund_memo", "0")
	}
	if req.AmountFrom != "" {
		values.Set("amount_from", req.AmountFrom)
	}
	if req.AmountTo != "" {
		values.Set("amount_to", req.AmountTo)
	}
	if req.Provider != "" {
		values.Set("provider", req.Provider)
	}
	if req.WebhookKey != "" {
		values.Set("webhook_key", req.WebhookKey)
	}

	var trade TradeResponse
	raw, err := c.do(ctx, "/new_trade", values, &trade)
	if err != nil {
		return nil, raw, err
	}
	return &trade, raw, nil
}

func (c *APIClient) Trade(ctx context.Context, id string) (*TradeResponse, string, error) {
	values := url.Values{}
	values.Set("id", id)

	var trades []TradeResponse
	raw, err := c.do(ctx, "/trade", values, &trades)
	if err != nil {
		return nil, raw, err
	}
	if len(trades) == 0 {
		return nil, raw, fmt.Errorf("trocador trade %q not found", id)
	}
	return &trades[0], raw, nil
}

func (c *APIClient) do(ctx context.Context, path string, values url.Values, out interface{}) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := c.BaseURL + path
	if len(values) > 0 {
		endpoint += "?" + values.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	if c.APIKey != "" {
		req.Header.Set("API-Key", c.APIKey)
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { io.Copy(io.Discard, resp.Body); resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	raw := string(body)

	if resp.StatusCode != http.StatusOK {
		return raw, fmt.Errorf("trocador request failed: %s: %s", resp.Status, strings.TrimSpace(raw))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return raw, err
	}
	return raw, nil
}

func boolParam(value bool) string {
	if value {
		return "True"
	}
	return "False"
}
