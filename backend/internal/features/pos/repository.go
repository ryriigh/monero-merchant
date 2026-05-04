package pos

import (
	"context"
	"time"

	"github.com/monero-merchant/monero-merchant/backend/internal/core/models"
	"gorm.io/gorm"
)

type PosRepository interface {
	FindTransactionByID(ctx context.Context, id uint) (*models.Transaction, error)
	CreateTransaction(ctx context.Context, transaction *models.Transaction) (*models.Transaction, error)
	UpdateTransaction(ctx context.Context, transaction *models.Transaction) (*models.Transaction, error)
	FindLightningPaymentByTransactionID(ctx context.Context, transactionID uint) (*models.LightningPayment, error)
	FindOpenLightningPayments(ctx context.Context) ([]*models.LightningPayment, error)
	CreateLightningPayment(ctx context.Context, payment *models.LightningPayment) (*models.LightningPayment, error)
	UpdateLightningPayment(ctx context.Context, payment *models.LightningPayment) (*models.LightningPayment, error)
	GetBalance(ctx context.Context, vendorID uint, posID uint) (int64, error)
	FindTransactionsByPosID(ctx context.Context, vendorID uint, posID uint) ([]*models.Transaction, error)
	DeletePendingTransactionsBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

type posRepository struct {
	db *gorm.DB
}

func NewPosRepository(db *gorm.DB) PosRepository {
	return &posRepository{db: db}
}

func (r *posRepository) FindTransactionByID(ctx context.Context, id uint) (*models.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var transaction models.Transaction
	if err := r.db.WithContext(ctx).Preload("SubTransactions").First(&transaction, id).Error; err != nil {
		return nil, err
	}
	return &transaction, nil
}

func (r *posRepository) CreateTransaction(ctx context.Context, transaction *models.Transaction) (*models.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.db.WithContext(ctx).Create(transaction).Error; err != nil {
		return nil, err
	}
	return transaction, nil
}

func (r *posRepository) FindLightningPaymentByTransactionID(ctx context.Context, transactionID uint) (*models.LightningPayment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var payment models.LightningPayment
	if err := r.db.WithContext(ctx).Where("transaction_id = ?", transactionID).First(&payment).Error; err != nil {
		return nil, err
	}
	return &payment, nil
}

func (r *posRepository) FindOpenLightningPayments(ctx context.Context) ([]*models.LightningPayment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var payments []*models.LightningPayment
	if err := r.db.WithContext(ctx).
		Preload("Transaction").
		Joins("JOIN transactions ON transactions.id = lightning_payments.transaction_id").
		Where("transactions.accepted = ?", false).
		Find(&payments).Error; err != nil {
		return nil, err
	}
	return payments, nil
}

func (r *posRepository) CreateLightningPayment(ctx context.Context, payment *models.LightningPayment) (*models.LightningPayment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.db.WithContext(ctx).Create(payment).Error; err != nil {
		return nil, err
	}
	return payment, nil
}

func (r *posRepository) UpdateLightningPayment(ctx context.Context, payment *models.LightningPayment) (*models.LightningPayment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.db.WithContext(ctx).Save(payment).Error; err != nil {
		return nil, err
	}
	return payment, nil
}

func (r *posRepository) UpdateTransaction(ctx context.Context, transaction *models.Transaction) (*models.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.db.WithContext(ctx).Save(transaction).Error; err != nil {
		return nil, err
	}
	return transaction, nil
}

func (r *posRepository) FindTransactionsByPosID(ctx context.Context, vendorID uint, posID uint) ([]*models.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var transactions []*models.Transaction
	if err := r.db.WithContext(ctx).
		Preload("SubTransactions").
		Where("vendor_id = ? AND pos_id = ?", vendorID, posID).
		Order("created_at DESC").
		Find(&transactions).Error; err != nil {
		return nil, err
	}

	return transactions, nil
}

func (r *posRepository) GetBalance(ctx context.Context, vendorID uint, posID uint) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var balance int64
	err := r.db.WithContext(ctx).Model(&models.Transaction{}).
		Where("vendor_id = ? AND pos_id = ? AND confirmed = ? AND transferred = ?", vendorID, posID, true, false).
		Select("COALESCE(SUM(amount), 0)").
		Scan(&balance).Error
	if err != nil {
		return 0, err
	}
	return balance, nil
}

func (r *posRepository) DeletePendingTransactionsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	tx := r.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return 0, tx.Error
	}

	var ids []uint
	if err := tx.
		Model(&models.Transaction{}).
		Where("confirmed = ? AND created_at < ?", false, cutoff).
		Pluck("id", &ids).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	if len(ids) == 0 {
		if err := tx.Commit().Error; err != nil {
			return 0, err
		}
		return 0, nil
	}

	if err := tx.Where("transaction_id IN ?", ids).Delete(&models.SubTransaction{}).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	res := tx.Where("id IN ?", ids).Delete(&models.Transaction{})
	if res.Error != nil {
		tx.Rollback()
		return 0, res.Error
	}

	if err := tx.Commit().Error; err != nil {
		return 0, err
	}

	return res.RowsAffected, nil
}
