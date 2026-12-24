package model

import "time"

// ServiceAccountExpiryNotice records that a service account token's expiry
// was announced. The token ID is the primary key, so replicas claim a notice
// by inserting it and only the one whose insert lands sends the alert.
type ServiceAccountExpiryNotice struct {
	TokenID          string    `json:"token_id" gorm:"primaryKey"`
	ServiceAccountID string    `json:"service_account_id" gorm:"index"`
	ExpiredAt        time.Time `json:"expired_at"`
	NotifiedAt       time.Time `json:"notified_at" gorm:"autoCreateTime"`
}

func (ServiceAccountExpiryNotice) TableName() string {
	return "service_account_expiry_notice"
}
