package trocador

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewTradeBuildsLightningToXMRRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/new_trade" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("API-Key"); got != "secret-key" {
			t.Fatalf("API-Key header = %q", got)
		}
		query := r.URL.Query()
		assertQuery(t, query.Get("ticker_from"), "btc")
		assertQuery(t, query.Get("network_from"), "Lightning")
		assertQuery(t, query.Get("ticker_to"), "xmr")
		assertQuery(t, query.Get("network_to"), "Mainnet")
		assertQuery(t, query.Get("payment"), "True")
		assertQuery(t, query.Get("amount_to"), "0.25")
		assertQuery(t, query.Get("address"), "xmr-subaddress")

		_ = json.NewEncoder(w).Encode(TradeResponse{
			TradeID:         "trade-1",
			AddressProvider: "lnbc1invoice",
			Status:          "waiting",
		})
	}))
	defer server.Close()

	client := NewAPIClient(server.URL, "secret-key")
	trade, _, err := client.NewTrade(context.Background(), NewTradeRequest{
		TickerFrom:  "btc",
		NetworkFrom: "Lightning",
		TickerTo:    "xmr",
		NetworkTo:   "Mainnet",
		Address:     "xmr-subaddress",
		AmountTo:    "0.25",
		Payment:     true,
	})
	if err != nil {
		t.Fatalf("NewTrade returned error: %v", err)
	}
	if trade.TradeID != "trade-1" || trade.AddressProvider != "lnbc1invoice" {
		t.Fatalf("unexpected trade response: %+v", trade)
	}
}

func TestTradeReadsFirstListItem(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/trade" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		assertQuery(t, r.URL.Query().Get("id"), "trade-1")
		_ = json.NewEncoder(w).Encode([]TradeResponse{{
			TradeID:         "trade-1",
			AddressProvider: "lnbc1invoice",
			Status:          "finished",
		}})
	}))
	defer server.Close()

	client := NewAPIClient(server.URL, "")
	trade, _, err := client.Trade(context.Background(), "trade-1")
	if err != nil {
		t.Fatalf("Trade returned error: %v", err)
	}
	if trade.Status != "finished" {
		t.Fatalf("status = %q", trade.Status)
	}
}

func assertQuery(t *testing.T, got string, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("query value = %q, want %q", got, want)
	}
}
