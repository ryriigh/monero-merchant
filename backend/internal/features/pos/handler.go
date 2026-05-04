package pos

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/monero-merchant/monero-merchant/backend/internal/core/models"
	"github.com/monero-merchant/monero-merchant/backend/internal/core/utils"
)

type PosHandler struct {
	service *PosService
}

func NewPosHandler(service *PosService) *PosHandler {
	return &PosHandler{service: service}
}

type createTransactionRequest struct {
	Amount                int64   `json:"amount"`
	Description           *string `json:"description"`
	AmountInCurrency      float64 `json:"amount_in_currency"`
	Currency              string  `json:"currency"`
	RequiredConfirmations int64   `json:"required_confirmations"`
}

type createTransactionResponse struct {
	Id      uint   `json:"id"`
	Address string `json:"address"`
}

type listTransactionsResponse struct {
	ConfirmedTransactions []ConfirmedTransactionSummary `json:"confirmed_transactions"`
	PendingTransactions   []PendingTransactionSummary   `json:"pending_transactions"`
}

type exportTransactionsResponse struct {
	CSVData string `json:"csv_data"`
}

type createLightningPaymentRequest struct {
	AmountFrom    string `json:"amount_from"`
	RefundAddress string `json:"refund_address"`
	Provider      string `json:"provider"`
	WebhookKey    string `json:"webhook_key"`
}

func (h *PosHandler) CreateTransaction(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1MB cap

	var req createTransactionRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.RequiredConfirmations > 10 || req.RequiredConfirmations < 0 {
		http.Error(w, "Required confirmations must be between 0 and 10", http.StatusBadRequest)
		return
	}

	role, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsRoleKey)
	if !ok || role != "pos" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	vendorIDPtr, _ := r.Context().Value(models.ClaimsVendorIDKey).(*uint)
	posIDPtr, _ := r.Context().Value(models.ClaimsPosIDKey).(*uint)

	id, address, err := h.service.CreateTransaction(ctx, *vendorIDPtr, *posIDPtr, req.Amount, req.Description, req.AmountInCurrency, req.Currency, req.RequiredConfirmations)
	if err != nil {
		http.Error(w, "Failed to create transaction", http.StatusInternalServerError)
		return
	}

	resp := createTransactionResponse{
		Id:      id,
		Address: address,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
	io.Copy(io.Discard, r.Body)
}

func (h *PosHandler) GetTransaction(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	r = r.WithContext(ctx)

	vars := chi.URLParam(r, "id")
	transactionID, err := strconv.ParseUint(vars, 10, 64)
	if err != nil {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return
	}
	transactionIDUint := uint(transactionID)

	role, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsRoleKey)
	if !ok || role != "pos" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	vendorIDPtr, _ := r.Context().Value(models.ClaimsVendorIDKey).(*uint)
	posIDPtr, _ := r.Context().Value(models.ClaimsPosIDKey).(*uint)
	if vendorIDPtr == nil || posIDPtr == nil {
		http.Error(w, "Vendor ID and POS ID are required", http.StatusBadRequest)
		return
	}

	transaction, httpErr := h.service.GetTransaction(ctx, transactionIDUint, *vendorIDPtr, *posIDPtr)
	if httpErr != nil {
		http.Error(w, httpErr.Message, httpErr.Code)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(transaction)
}

func (h *PosHandler) CreateLightningPayment(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	transactionID, ok := transactionIDFromRoute(w, r)
	if !ok {
		return
	}

	var req createLightningPaymentRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	vendorID, posID, ok := posClaims(w, r)
	if !ok {
		return
	}

	result, httpErr := h.service.CreateLightningPayment(ctx, transactionID, vendorID, posID, CreateLightningPaymentInput{
		AmountFrom:    req.AmountFrom,
		RefundAddress: req.RefundAddress,
		Provider:      req.Provider,
		WebhookKey:    req.WebhookKey,
	})
	if httpErr != nil {
		http.Error(w, httpErr.Message, httpErr.Code)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
	io.Copy(io.Discard, r.Body)
}

func (h *PosHandler) GetLightningPayment(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	r = r.WithContext(ctx)

	transactionID, ok := transactionIDFromRoute(w, r)
	if !ok {
		return
	}
	vendorID, posID, ok := posClaims(w, r)
	if !ok {
		return
	}

	result, httpErr := h.service.GetLightningPayment(ctx, transactionID, vendorID, posID)
	if httpErr != nil {
		http.Error(w, httpErr.Message, httpErr.Code)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (h *PosHandler) RefreshLightningPayment(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	r = r.WithContext(ctx)

	transactionID, ok := transactionIDFromRoute(w, r)
	if !ok {
		return
	}
	vendorID, posID, ok := posClaims(w, r)
	if !ok {
		return
	}

	result, httpErr := h.service.RefreshLightningPayment(ctx, transactionID, vendorID, posID)
	if httpErr != nil {
		http.Error(w, httpErr.Message, httpErr.Code)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (h *PosHandler) ListTransactions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	r = r.WithContext(ctx)

	role, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsRoleKey)
	if !ok || role != "pos" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	vendorIDPtr, _ := r.Context().Value(models.ClaimsVendorIDKey).(*uint)
	posIDPtr, _ := r.Context().Value(models.ClaimsPosIDKey).(*uint)
	if vendorIDPtr == nil || posIDPtr == nil {
		http.Error(w, "Vendor ID and POS ID are required", http.StatusBadRequest)
		return
	}

	result, err := h.service.ListTransactionsByPos(ctx, *vendorIDPtr, *posIDPtr)
	if err != nil {
		http.Error(w, "Failed to list transactions", http.StatusInternalServerError)
		return
	}

	resp := listTransactionsResponse{
		ConfirmedTransactions: result.Confirmed,
		PendingTransactions:   result.Pending,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (h *PosHandler) ExportTransactions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	r = r.WithContext(ctx)

	role, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsRoleKey)
	if !ok || role != "pos" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	vendorIDPtr, _ := r.Context().Value(models.ClaimsVendorIDKey).(*uint)
	posIDPtr, _ := r.Context().Value(models.ClaimsPosIDKey).(*uint)
	if vendorIDPtr == nil || posIDPtr == nil {
		http.Error(w, "Vendor ID and POS ID are required", http.StatusBadRequest)
		return
	}

	csvData, err := h.service.ExportConfirmedTransactionsCSV(ctx, *vendorIDPtr, *posIDPtr)
	if err != nil {
		if errors.Is(err, ErrNoConfirmedTransactions) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		http.Error(w, "Failed to export transactions", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	resp := exportTransactionsResponse{CSVData: csvData}
	_ = json.NewEncoder(w).Encode(resp)
}

type posBalanceResponse struct {
	Balance int64 `json:"balance"`
}

func (h *PosHandler) GetPosBalance(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	r = r.WithContext(ctx)

	role, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsRoleKey)
	if !ok || !(role == "pos") {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	vendorID, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsVendorIDKey)
	if !ok {
		http.Error(w, "Unauthorized: vendorID not found", http.StatusUnauthorized)
		return
	}

	posID, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsPosIDKey)
	if !ok {
		http.Error(w, "Unauthorized: posID not found", http.StatusUnauthorized)
		return
	}

	balance, err := h.service.GetPosBalance(ctx, *(vendorID.(*uint)), *(posID.(*uint)))
	if err != nil {
		http.Error(w, "Failed to retrieve balance", http.StatusInternalServerError)
		return
	}

	resp := posBalanceResponse{Balance: balance}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func transactionIDFromRoute(w http.ResponseWriter, r *http.Request) (uint, bool) {
	vars := chi.URLParam(r, "id")
	transactionID, err := strconv.ParseUint(vars, 10, 64)
	if err != nil {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return 0, false
	}
	return uint(transactionID), true
}

func posClaims(w http.ResponseWriter, r *http.Request) (uint, uint, bool) {
	role, ok := utils.GetClaimFromContext(r.Context(), models.ClaimsRoleKey)
	if !ok || role != "pos" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return 0, 0, false
	}

	vendorIDPtr, _ := r.Context().Value(models.ClaimsVendorIDKey).(*uint)
	posIDPtr, _ := r.Context().Value(models.ClaimsPosIDKey).(*uint)
	if vendorIDPtr == nil || posIDPtr == nil {
		http.Error(w, "Vendor ID and POS ID are required", http.StatusBadRequest)
		return 0, 0, false
	}

	return *vendorIDPtr, *posIDPtr, true
}
