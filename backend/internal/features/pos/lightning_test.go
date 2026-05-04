package pos

import (
	"context"
	"testing"
	"time"

	"github.com/monero-merchant/monero-merchant/backend/internal/core/config"
	"github.com/monero-merchant/monero-merchant/backend/internal/core/models"
	"github.com/monero-merchant/monero-merchant/backend/internal/thirdparty/trocador"
	"gorm.io/gorm"
)

func TestCreateLightningPaymentUsesTransactionSubaddressAndAmountTo(t *testing.T) {
	subAddress := "xmr-subaddress"
	repo := newFakePosRepo(&models.Transaction{
		Model:      gorm.Model{ID: 7},
		VendorID:   1,
		PosID:      2,
		Amount:     250_000_000_000,
		SubAddress: &subAddress,
	})
	client := &fakeTrocadorClient{
		newTrade: &trocador.TradeResponse{
			TradeID:         "trade-1",
			Status:          "waiting",
			ProviderName:    "provider",
			AmountFrom:      "0.00000400",
			AmountTo:        "0.25",
			AddressProvider: "lnbc1invoice",
			AddressUser:     subAddress,
		},
		raw: `{"trade_id":"trade-1"}`,
	}
	service := NewPosService(repo, &config.Config{}, nil)
	service.SetTrocadorClient(client)

	result, httpErr := service.CreateLightningPayment(context.Background(), 7, 1, 2, CreateLightningPaymentInput{})
	if httpErr != nil {
		t.Fatalf("CreateLightningPayment returned HTTP error: %v", httpErr)
	}

	if client.lastNewTrade.Address != subAddress {
		t.Fatalf("Trocador address = %q", client.lastNewTrade.Address)
	}
	if client.lastNewTrade.AmountTo != "0.25" {
		t.Fatalf("Trocador amount_to = %q", client.lastNewTrade.AmountTo)
	}
	if result.Invoice != "lnbc1invoice" || result.TradeID != "trade-1" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if repo.lightning.ProviderTradeID != "trade-1" {
		t.Fatalf("payment was not persisted: %+v", repo.lightning)
	}
}

func TestRefreshLightningPaymentMarksTransactionAcceptedForPaidStatus(t *testing.T) {
	subAddress := "xmr-subaddress"
	repo := newFakePosRepo(&models.Transaction{
		Model:      gorm.Model{ID: 7},
		VendorID:   1,
		PosID:      2,
		Amount:     250_000_000_000,
		SubAddress: &subAddress,
	})
	repo.lightning = &models.LightningPayment{
		TransactionID:   7,
		ProviderTradeID: "trade-1",
		Status:          "waiting",
		TickerFrom:      "btc",
		NetworkFrom:     "Lightning",
		TickerTo:        "xmr",
		NetworkTo:       "Mainnet",
		AddressProvider: "lnbc1invoice",
		AddressUser:     subAddress,
		AmountFrom:      "0.00000400",
		AmountTo:        "0.25",
	}
	client := &fakeTrocadorClient{
		trade: &trocador.TradeResponse{
			TradeID:         "trade-1",
			Status:          "finished",
			AddressProvider: "lnbc1invoice",
			AddressUser:     subAddress,
		},
		raw: `{"trade_id":"trade-1","status":"finished"}`,
	}
	service := NewPosService(repo, &config.Config{}, nil)
	service.SetTrocadorClient(client)

	result, httpErr := service.RefreshLightningPayment(context.Background(), 7, 1, 2)
	if httpErr != nil {
		t.Fatalf("RefreshLightningPayment returned HTTP error: %v", httpErr)
	}
	if !result.Accepted {
		t.Fatalf("result was not accepted: %+v", result)
	}
	if !repo.transaction.Accepted {
		t.Fatalf("transaction was not marked accepted")
	}
}

func TestCheckOpenLightningPaymentsRefreshesWithoutManualRequest(t *testing.T) {
	subAddress := "xmr-subaddress"
	repo := newFakePosRepo(&models.Transaction{
		Model:      gorm.Model{ID: 7},
		VendorID:   1,
		PosID:      2,
		Amount:     250_000_000_000,
		SubAddress: &subAddress,
	})
	repo.lightning = &models.LightningPayment{
		TransactionID:   7,
		Transaction:     *repo.transaction,
		ProviderTradeID: "trade-1",
		Status:          "waiting",
		TickerFrom:      "btc",
		NetworkFrom:     "Lightning",
		TickerTo:        "xmr",
		NetworkTo:       "Mainnet",
		AddressProvider: "lnbc1invoice",
		AddressUser:     subAddress,
		AmountFrom:      "0.00000400",
		AmountTo:        "0.25",
	}
	client := &fakeTrocadorClient{
		trade: &trocador.TradeResponse{
			TradeID:         "trade-1",
			Status:          "paid",
			AddressProvider: "lnbc1invoice",
			AddressUser:     subAddress,
		},
		raw: `{"trade_id":"trade-1","status":"paid"}`,
	}
	service := NewPosService(repo, &config.Config{}, nil)
	service.SetTrocadorClient(client)

	if err := service.CheckOpenLightningPayments(context.Background()); err != nil {
		t.Fatalf("CheckOpenLightningPayments returned error: %v", err)
	}
	if !repo.transaction.Accepted {
		t.Fatalf("transaction was not marked accepted")
	}
}

type fakeTrocadorClient struct {
	newTrade     *trocador.TradeResponse
	trade        *trocador.TradeResponse
	raw          string
	lastNewTrade trocador.NewTradeRequest
}

func (c *fakeTrocadorClient) NewTrade(ctx context.Context, req trocador.NewTradeRequest) (*trocador.TradeResponse, string, error) {
	c.lastNewTrade = req
	return c.newTrade, c.raw, nil
}

func (c *fakeTrocadorClient) Trade(ctx context.Context, id string) (*trocador.TradeResponse, string, error) {
	return c.trade, c.raw, nil
}

type fakePosRepo struct {
	transaction *models.Transaction
	lightning   *models.LightningPayment
}

func newFakePosRepo(transaction *models.Transaction) *fakePosRepo {
	return &fakePosRepo{transaction: transaction}
}

func (r *fakePosRepo) FindTransactionByID(ctx context.Context, id uint) (*models.Transaction, error) {
	if r.transaction == nil || r.transaction.ID != id {
		return nil, gorm.ErrRecordNotFound
	}
	return r.transaction, nil
}

func (r *fakePosRepo) CreateTransaction(ctx context.Context, transaction *models.Transaction) (*models.Transaction, error) {
	r.transaction = transaction
	return transaction, nil
}

func (r *fakePosRepo) UpdateTransaction(ctx context.Context, transaction *models.Transaction) (*models.Transaction, error) {
	r.transaction = transaction
	return transaction, nil
}

func (r *fakePosRepo) FindLightningPaymentByTransactionID(ctx context.Context, transactionID uint) (*models.LightningPayment, error) {
	if r.lightning == nil || r.lightning.TransactionID != transactionID {
		return nil, gorm.ErrRecordNotFound
	}
	return r.lightning, nil
}

func (r *fakePosRepo) FindOpenLightningPayments(ctx context.Context) ([]*models.LightningPayment, error) {
	if r.lightning == nil || (r.transaction != nil && r.transaction.Accepted) {
		return nil, nil
	}
	return []*models.LightningPayment{r.lightning}, nil
}

func (r *fakePosRepo) CreateLightningPayment(ctx context.Context, payment *models.LightningPayment) (*models.LightningPayment, error) {
	r.lightning = payment
	return payment, nil
}

func (r *fakePosRepo) UpdateLightningPayment(ctx context.Context, payment *models.LightningPayment) (*models.LightningPayment, error) {
	r.lightning = payment
	return payment, nil
}

func (r *fakePosRepo) GetBalance(ctx context.Context, vendorID uint, posID uint) (int64, error) {
	return 0, nil
}

func (r *fakePosRepo) FindTransactionsByPosID(ctx context.Context, vendorID uint, posID uint) ([]*models.Transaction, error) {
	return []*models.Transaction{r.transaction}, nil
}

func (r *fakePosRepo) DeletePendingTransactionsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return 0, nil
}
