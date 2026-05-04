package trocador

type NewTradeRequest struct {
	TickerFrom    string
	TickerTo      string
	NetworkFrom   string
	NetworkTo     string
	Address       string
	RefundAddress string
	AmountFrom    string
	AmountTo      string
	Provider      string
	WebhookKey    string
	Payment       bool
	MinKYCRating  string
}

type TradeResponse struct {
	TradeID             string `json:"trade_id"`
	AddressProvider     string `json:"address_provider"`
	AddressProviderMemo string `json:"address_provider_memo"`
	AddressUser         string `json:"address_user"`
	RefundAddress       string `json:"refund_address"`
	Status              string `json:"status"`
	ProviderID          string `json:"id_provider"`
	ProviderName        string `json:"provider"`
	AmountFrom          string `json:"amount_from"`
	AmountTo            string `json:"amount_to"`
	TickerFrom          string `json:"ticker_from"`
	TickerTo            string `json:"ticker_to"`
	NetworkFrom         string `json:"network_from"`
	NetworkTo           string `json:"network_to"`
	Password            string `json:"password"`
	Date                string `json:"date"`
}
