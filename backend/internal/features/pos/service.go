package pos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/monero-merchant/monero-merchant/backend/internal/core/config"
	"github.com/monero-merchant/monero-merchant/backend/internal/core/models"
	"github.com/monero-merchant/monero-merchant/backend/internal/thirdparty/moneropay"
	"github.com/monero-merchant/monero-merchant/backend/internal/thirdparty/trocador"
	"gorm.io/gorm"
)

type PosService struct {
	repo      PosRepository
	config    *config.Config
	moneroPay *moneropay.MoneroPayAPIClient
	trocador  TrocadorTradeClient
}

const moneroAtomicUnitsPerXMR int64 = 1_000_000_000_000

var ErrNoConfirmedTransactions = errors.New("no confirmed transactions in DB")

type TrocadorTradeClient interface {
	NewTrade(ctx context.Context, req trocador.NewTradeRequest) (*trocador.TradeResponse, string, error)
	Trade(ctx context.Context, id string) (*trocador.TradeResponse, string, error)
}

func NewPosService(repo PosRepository, cfg *config.Config, moneroPay *moneropay.MoneroPayAPIClient) *PosService {
	return &PosService{
		repo:      repo,
		config:    cfg,
		moneroPay: moneroPay,
		trocador:  trocador.NewAPIClient(cfg.TrocadorBaseURL, cfg.TrocadorAPIKey),
	}
}

func (s *PosService) SetTrocadorClient(client TrocadorTradeClient) {
	s.trocador = client
}

type ConfirmedTransactionSummary struct {
	TransactionID uint      `json:"transaction_id"`
	TxHash        string    `json:"tx_hash"`
	Timestamp     time.Time `json:"timestamp"`
	Height        int64     `json:"height"`
	Accepted      bool      `json:"accepted"`
	Confirmed     bool      `json:"confirmed"`
}

type PendingTransactionSummary struct {
	ID        uint  `json:"id"`
	Amount    int64 `json:"amount"`
	Accepted  bool  `json:"accepted"`
	Confirmed bool  `json:"confirmed"`
}

type ListTransactionsResult struct {
	Confirmed []ConfirmedTransactionSummary `json:"confirmed_transactions"`
	Pending   []PendingTransactionSummary   `json:"pending_transactions"`
}

type CreateLightningPaymentInput struct {
	AmountFrom    string
	RefundAddress string
	Provider      string
	WebhookKey    string
}

type LightningPaymentResult struct {
	TransactionID       uint   `json:"transaction_id"`
	TradeID             string `json:"trade_id"`
	Status              string `json:"status"`
	ProviderName        string `json:"provider_name,omitempty"`
	ProviderID          string `json:"provider_id,omitempty"`
	TickerFrom          string `json:"ticker_from"`
	NetworkFrom         string `json:"network_from"`
	TickerTo            string `json:"ticker_to"`
	NetworkTo           string `json:"network_to"`
	AmountFrom          string `json:"amount_from,omitempty"`
	AmountTo            string `json:"amount_to,omitempty"`
	Invoice             string `json:"invoice"`
	InvoiceMemo         string `json:"invoice_memo,omitempty"`
	PayoutAddress       string `json:"payout_address"`
	RefundAddress       string `json:"refund_address,omitempty"`
	Accepted            bool   `json:"accepted"`
	Confirmed           bool   `json:"confirmed"`
	MoneroSubAddress    string `json:"monero_subaddress"`
	PaymentInstructions string `json:"payment_instructions"`
}

func (s *PosService) CreateTransaction(ctx context.Context, vendorID uint, posID uint, amount int64, description *string, amountInCurrency float64, currency string, requiredConfirmations int64) (id uint, address string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	transaction := &models.Transaction{
		VendorID:              vendorID,
		PosID:                 posID,
		Amount:                amount,
		RequiredConfirmations: requiredConfirmations,
		Currency:              currency,
		AmountInCurrency:      amountInCurrency,
		Description:           description,
	}

	transactionDB, err := s.repo.CreateTransaction(ctx, transaction)
	if err != nil {
		return 0, "", err
	}

	// Create a jwt token for the transaction which contains the transaction ID
	moneroPayTokenJWT := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"transaction_id": transactionDB.ID,
		"exp":            time.Now().Add(time.Hour * 6).Unix(),
	})

	accessToken, err := moneroPayTokenJWT.SignedString([]byte(s.config.JWTMoneroPaySecret))
	if err != nil {
		return 0, "", err
	}

	callbackURLTemplate := s.config.MoneroPayCallbackURL
	var callbackUrl string
	if strings.Contains(callbackURLTemplate, "{jwt}") {
		callbackUrl = strings.Replace(callbackURLTemplate, "{jwt}", accessToken, 1)
	} else {
		callbackUrl = strings.TrimRight(callbackURLTemplate, "/") + "/receive/" + accessToken
	}

	var desc string
	if description != nil {
		desc = *description
	}

	req := &moneropay.ReceiveRequest{
		Amount:      amount,
		Description: desc,
		CallbackUrl: callbackUrl,
	}

	// per-call timeout for external dependency
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := s.moneroPay.PostReceive(callCtx, req)
	if err != nil {
		return 0, "", err
	}

	// Update the transaction with the subaddress received from MoneroPay
	transactionDB.SubAddress = &resp.Address
	if _, err := s.repo.UpdateTransaction(ctx, transactionDB); err != nil {
		return 0, "", err
	}

	return transactionDB.ID, resp.Address, nil
}

// GetTransaction retrieves a transaction by its ID if authorized
func (s *PosService) GetTransaction(ctx context.Context, transactionID uint, vendorID uint, posID uint) (transaction *models.Transaction, httpErr *models.HTTPError) {
	// Find the transaction by ID
	if ctx == nil {
		ctx = context.Background()
	}
	transaction, err := s.repo.FindTransactionByID(ctx, transactionID)
	if err != nil {
		return nil, models.NewHTTPError(404, "Transaction not found")
	}

	// Check if the vendor and POS are authorized for the transaction
	if !s.IsAuthorizedForTransaction(vendorID, posID, transaction) {
		return nil, models.NewHTTPError(403, "Unauthorized for this transaction")
	}

	return transaction, nil
}

func (s *PosService) CreateLightningPayment(ctx context.Context, transactionID uint, vendorID uint, posID uint, input CreateLightningPaymentInput) (*LightningPaymentResult, *models.HTTPError) {
	if ctx == nil {
		ctx = context.Background()
	}

	transaction, httpErr := s.GetTransaction(ctx, transactionID, vendorID, posID)
	if httpErr != nil {
		return nil, httpErr
	}
	if transaction.SubAddress == nil || *transaction.SubAddress == "" {
		return nil, models.NewHTTPError(409, "Transaction does not have a Monero receive address")
	}

	existing, err := s.repo.FindLightningPaymentByTransactionID(ctx, transactionID)
	if err == nil {
		return s.lightningPaymentResult(transaction, existing), nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, models.NewHTTPError(500, "Failed to check existing Lightning payment")
	}

	if s.trocador == nil {
		return nil, models.NewHTTPError(503, "Trocador client is not configured")
	}

	req := trocador.NewTradeRequest{
		TickerFrom:    "btc",
		NetworkFrom:   "Lightning",
		TickerTo:      "xmr",
		NetworkTo:     "Mainnet",
		Address:       *transaction.SubAddress,
		RefundAddress: input.RefundAddress,
		AmountFrom:    strings.TrimSpace(input.AmountFrom),
		Provider:      strings.TrimSpace(input.Provider),
		WebhookKey:    strings.TrimSpace(input.WebhookKey),
		Payment:       true,
		MinKYCRating:  "C",
	}
	if req.AmountFrom == "" {
		req.AmountTo = atomicXMRToDecimal(transaction.Amount)
	} else {
		req.Payment = false
	}

	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	trade, raw, err := s.trocador.NewTrade(callCtx, req)
	if err != nil {
		return nil, models.NewHTTPError(502, fmt.Sprintf("Trocador trade creation failed: %v", err))
	}
	if trade.TradeID == "" || trade.AddressProvider == "" {
		return nil, models.NewHTTPError(502, "Trocador returned an incomplete Lightning trade")
	}

	payment := lightningPaymentFromTrade(transactionID, trade, raw)
	if payment.TickerFrom == "" {
		payment.TickerFrom = req.TickerFrom
	}
	if payment.NetworkFrom == "" {
		payment.NetworkFrom = req.NetworkFrom
	}
	if payment.TickerTo == "" {
		payment.TickerTo = req.TickerTo
	}
	if payment.NetworkTo == "" {
		payment.NetworkTo = req.NetworkTo
	}
	if payment.AddressUser == "" {
		payment.AddressUser = *transaction.SubAddress
	}
	if payment.AmountTo == "" {
		payment.AmountTo = req.AmountTo
	}
	if payment.RefundAddress == "" {
		payment.RefundAddress = req.RefundAddress
	}

	payment, err = s.repo.CreateLightningPayment(ctx, payment)
	if err != nil {
		return nil, models.NewHTTPError(500, "Failed to persist Lightning payment")
	}

	return s.lightningPaymentResult(transaction, payment), nil
}

func (s *PosService) GetLightningPayment(ctx context.Context, transactionID uint, vendorID uint, posID uint) (*LightningPaymentResult, *models.HTTPError) {
	if ctx == nil {
		ctx = context.Background()
	}

	transaction, httpErr := s.GetTransaction(ctx, transactionID, vendorID, posID)
	if httpErr != nil {
		return nil, httpErr
	}

	payment, err := s.repo.FindLightningPaymentByTransactionID(ctx, transactionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, models.NewHTTPError(404, "Lightning payment not found")
		}
		return nil, models.NewHTTPError(500, "Failed to load Lightning payment")
	}

	return s.lightningPaymentResult(transaction, payment), nil
}

func (s *PosService) RefreshLightningPayment(ctx context.Context, transactionID uint, vendorID uint, posID uint) (*LightningPaymentResult, *models.HTTPError) {
	if ctx == nil {
		ctx = context.Background()
	}

	transaction, httpErr := s.GetTransaction(ctx, transactionID, vendorID, posID)
	if httpErr != nil {
		return nil, httpErr
	}

	payment, err := s.repo.FindLightningPaymentByTransactionID(ctx, transactionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, models.NewHTTPError(404, "Lightning payment not found")
		}
		return nil, models.NewHTTPError(500, "Failed to load Lightning payment")
	}
	if s.trocador == nil {
		return nil, models.NewHTTPError(503, "Trocador client is not configured")
	}

	if err := s.refreshLightningPaymentRecord(ctx, transaction, payment); err != nil {
		if strings.Contains(err.Error(), "Trocador status refresh failed") {
			return nil, models.NewHTTPError(502, err.Error())
		}
		if strings.Contains(err.Error(), "update Lightning payment") || strings.Contains(err.Error(), "mark transaction accepted") {
			return nil, models.NewHTTPError(500, err.Error())
		}
		return nil, models.NewHTTPError(500, "Failed to refresh Lightning payment")
	}

	return s.lightningPaymentResult(transaction, payment), nil
}

func (s *PosService) refreshLightningPaymentRecord(ctx context.Context, transaction *models.Transaction, payment *models.LightningPayment) error {
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	trade, raw, err := s.trocador.Trade(callCtx, payment.ProviderTradeID)
	if err != nil {
		return fmt.Errorf("Trocador status refresh failed: %w", err)
	}

	mergeLightningTrade(payment, trade, raw)
	if _, err := s.repo.UpdateLightningPayment(ctx, payment); err != nil {
		return fmt.Errorf("failed to update Lightning payment: %w", err)
	}

	if isTrocadorAcceptedStatus(payment.Status) && !transaction.Accepted {
		transaction.Accepted = true
		if _, err := s.repo.UpdateTransaction(ctx, transaction); err != nil {
			return fmt.Errorf("failed to mark transaction accepted: %w", err)
		}
		NotifyTransactionUpdate(transaction.ID, transaction)
	}
	return nil
}

// GetPosBalance retrieves the current balance for a given POS (subset of vendor balance)
func (s *PosService) GetPosBalance(ctx context.Context, vendorID uint, posID uint) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	return s.repo.GetBalance(ctx, vendorID, posID)
}

// Check if the vendor and POS are authorized for the transaction
func (s *PosService) IsAuthorizedForTransaction(vendorID uint, posID uint, transaction *models.Transaction) bool {
	if transaction.VendorID != vendorID || transaction.PosID != posID {
		return false
	}
	return true
}

func (s *PosService) ListTransactionsByPos(ctx context.Context, vendorID uint, posID uint) (*ListTransactionsResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	transactions, err := s.repo.FindTransactionsByPosID(ctx, vendorID, posID)
	if err != nil {
		return nil, err
	}

	result := &ListTransactionsResult{
		Confirmed: make([]ConfirmedTransactionSummary, 0),
		Pending:   make([]PendingTransactionSummary, 0),
	}

	for _, transaction := range transactions {
		if transaction.Confirmed {
			for _, sub := range transaction.SubTransactions {
				result.Confirmed = append(result.Confirmed, ConfirmedTransactionSummary{
					TransactionID: sub.TransactionID,
					TxHash:        sub.TxHash,
					Timestamp:     sub.Timestamp,
					Height:        sub.Height,
					Accepted:      transaction.Accepted,
					Confirmed:     transaction.Confirmed,
				})
			}
			continue
		}

		result.Pending = append(result.Pending, PendingTransactionSummary{
			ID:        transaction.ID,
			Amount:    transaction.Amount,
			Accepted:  transaction.Accepted,
			Confirmed: transaction.Confirmed,
		})
	}

	return result, nil
}

func (s *PosService) ExportConfirmedTransactionsCSV(ctx context.Context, vendorID uint, posID uint) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	transactions, err := s.repo.FindTransactionsByPosID(ctx, vendorID, posID)
	if err != nil {
		return "", err
	}

	var builder strings.Builder
	builder.WriteString("Koinly Date,Amount,Currency,Label,TxHash")

	rows := 0
	for _, transaction := range transactions {
		if !transaction.Confirmed {
			continue
		}

		for _, sub := range transaction.SubTransactions {
			builder.WriteByte('\n')
			builder.WriteString(formatExportRow(sub))
			rows++
		}
	}

	if rows == 0 {
		return "", ErrNoConfirmedTransactions
	}

	return builder.String(), nil
}

func formatExportRow(sub *models.SubTransaction) string {
	date := sub.Timestamp.UTC()
	dateStr := fmt.Sprintf("%04d-%02d-%02d 00:00 UTC", date.Year(), date.Month(), date.Day())
	amount := formatAtomicAmountTwoDecimals(sub.Amount)

	return fmt.Sprintf("%s,%s,XMR,income,%s", dateStr, amount, sub.TxHash)
}

func formatAtomicAmountTwoDecimals(amount int64) string {
	integer := amount / moneroAtomicUnitsPerXMR
	remainder := amount % moneroAtomicUnitsPerXMR

	if remainder < 0 {
		remainder += moneroAtomicUnitsPerXMR
		integer--
	}

	centsDivisor := moneroAtomicUnitsPerXMR / 100
	roundingOffset := centsDivisor / 2

	decimals := (remainder + roundingOffset) / centsDivisor
	if decimals == 100 {
		integer++
		decimals = 0
	}

	return fmt.Sprintf("%d.%02d", integer, decimals)
}

func atomicXMRToDecimal(amount int64) string {
	sign := ""
	if amount < 0 {
		sign = "-"
		amount = -amount
	}
	whole := amount / moneroAtomicUnitsPerXMR
	fractional := amount % moneroAtomicUnitsPerXMR
	fractionalStr := fmt.Sprintf("%012d", fractional)
	fractionalStr = strings.TrimRight(fractionalStr, "0")
	if fractionalStr == "" {
		return fmt.Sprintf("%s%d", sign, whole)
	}
	return fmt.Sprintf("%s%d.%s", sign, whole, fractionalStr)
}

func lightningPaymentFromTrade(transactionID uint, trade *trocador.TradeResponse, raw string) *models.LightningPayment {
	payment := &models.LightningPayment{TransactionID: transactionID}
	mergeLightningTrade(payment, trade, raw)
	return payment
}

func mergeLightningTrade(payment *models.LightningPayment, trade *trocador.TradeResponse, raw string) {
	if trade.TradeID != "" {
		payment.ProviderTradeID = trade.TradeID
	}
	if trade.Status != "" {
		payment.Status = trade.Status
	}
	if trade.ProviderName != "" {
		payment.ProviderName = trade.ProviderName
	}
	if trade.ProviderID != "" {
		payment.ProviderID = trade.ProviderID
	}
	if trade.TickerFrom != "" {
		payment.TickerFrom = trade.TickerFrom
	}
	if trade.NetworkFrom != "" {
		payment.NetworkFrom = trade.NetworkFrom
	}
	if trade.TickerTo != "" {
		payment.TickerTo = trade.TickerTo
	}
	if trade.NetworkTo != "" {
		payment.NetworkTo = trade.NetworkTo
	}
	if trade.AmountFrom != "" {
		payment.AmountFrom = trade.AmountFrom
	}
	if trade.AmountTo != "" {
		payment.AmountTo = trade.AmountTo
	}
	if trade.AddressProvider != "" {
		payment.AddressProvider = trade.AddressProvider
	}
	if trade.AddressProviderMemo != "" {
		payment.AddressProviderMemo = trade.AddressProviderMemo
	}
	if trade.AddressUser != "" {
		payment.AddressUser = trade.AddressUser
	}
	if trade.RefundAddress != "" {
		payment.RefundAddress = trade.RefundAddress
	}
	if trade.Password != "" {
		payment.Password = trade.Password
	}
	if json.Valid([]byte(raw)) {
		payment.RawResponse = &raw
	}
}

func (s *PosService) lightningPaymentResult(transaction *models.Transaction, payment *models.LightningPayment) *LightningPaymentResult {
	subAddress := ""
	if transaction.SubAddress != nil {
		subAddress = *transaction.SubAddress
	}
	return &LightningPaymentResult{
		TransactionID:       transaction.ID,
		TradeID:             payment.ProviderTradeID,
		Status:              payment.Status,
		ProviderName:        payment.ProviderName,
		ProviderID:          payment.ProviderID,
		TickerFrom:          payment.TickerFrom,
		NetworkFrom:         payment.NetworkFrom,
		TickerTo:            payment.TickerTo,
		NetworkTo:           payment.NetworkTo,
		AmountFrom:          payment.AmountFrom,
		AmountTo:            payment.AmountTo,
		Invoice:             payment.AddressProvider,
		InvoiceMemo:         payment.AddressProviderMemo,
		PayoutAddress:       payment.AddressUser,
		RefundAddress:       payment.RefundAddress,
		Accepted:            transaction.Accepted || isTrocadorAcceptedStatus(payment.Status),
		Confirmed:           transaction.Confirmed,
		MoneroSubAddress:    subAddress,
		PaymentInstructions: "Pay the Lightning invoice in invoice. Monero Merchant will keep monitoring Trocador and the Monero receive address.",
	}
}

func isTrocadorAcceptedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "paid", "payment received", "confirming", "confirmed", "completed", "complete", "finished", "success", "settled", "done":
		return true
	default:
		return false
	}
}

func (s *PosService) CheckOpenLightningPayments(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.trocador == nil {
		return errors.New("Trocador client is not configured")
	}

	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	payments, err := s.repo.FindOpenLightningPayments(checkCtx)
	if err != nil {
		return err
	}
	for _, payment := range payments {
		if payment == nil || payment.ProviderTradeID == "" {
			continue
		}
		transaction := &payment.Transaction
		if transaction.ID == 0 {
			found, err := s.repo.FindTransactionByID(checkCtx, payment.TransactionID)
			if err != nil {
				return err
			}
			transaction = found
		}
		if err := s.refreshLightningPaymentRecord(checkCtx, transaction, payment); err != nil {
			return err
		}
	}
	return nil
}

func (s *PosService) StartLightningPaymentChecker(ctx context.Context, interval time.Duration) {
	if ctx == nil {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.CheckOpenLightningPayments(ctx); err != nil {
					log.Printf("Lightning payment refresh failed: %v", err)
				}
			}
		}
	}()
}

func (s *PosService) CleanupOldPendingTransactions(ctx context.Context, olderThan time.Duration) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	cutoff := time.Now().Add(-olderThan)

	cleanupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	return s.repo.DeletePendingTransactionsBefore(cleanupCtx, cutoff)
}

func (s *PosService) StartPendingCleanup(ctx context.Context, interval time.Duration, olderThan time.Duration) {
	if ctx == nil {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := s.CleanupOldPendingTransactions(ctx, olderThan); err != nil {
					log.Printf("pending transaction cleanup failed: %v", err)
				}
			}
		}
	}()
}
