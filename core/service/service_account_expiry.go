package service

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/gaucho-racing/sentinel/core/config"
	"github.com/gaucho-racing/sentinel/core/database"
	"github.com/gaucho-racing/sentinel/core/model"
	"github.com/gaucho-racing/sentinel/core/pkg/logger"
	"github.com/gaucho-racing/sentinel/core/pkg/notify"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm/clause"
)

// Tokens that expired before this window are never announced, so turning
// the alerts on doesn't replay every expiry in history.
const serviceAccountExpiryLookback = 7 * 24 * time.Hour

const serviceAccountExpiryNotifyTimeout = 10 * time.Second

const devopsDiscordChannelID = "1253546219498766357"

type expiredServiceAccount struct {
	ServiceAccountID string
	Name             string
	ApplicationID    string
	TokenID          string
	ExpiresAt        time.Time
}

// StartServiceAccountExpiryAlerts runs on every replica. Each one starts at a
// random offset and adds jitter to every wait so they rarely check at the same
// moment, but correctness doesn't depend on that: a notice is claimed by
// inserting its row, and only the replica whose insert lands sends it.
func StartServiceAccountExpiryAlerts() {
	interval := config.ServiceAccountExpiryInterval
	if interval <= 0 {
		logger.SugarLogger.Infof("service account expiry alerts: disabled")
		return
	}
	logger.SugarLogger.Infof("service account expiry alerts: enabled, interval=%v", interval)
	go func() {
		time.Sleep(rand.N(interval))
		for {
			announceExpiredServiceAccounts()
			time.Sleep(interval + rand.N(interval/5+1))
		}
	}()
}

func announceExpiredServiceAccounts() {
	defer func() {
		if r := recover(); r != nil {
			logger.SugarLogger.Errorf("service account expiry alerts: panic: %v", r)
		}
	}()

	expired, err := findUnannouncedExpiredServiceAccounts(time.Now())
	if err != nil {
		logger.SugarLogger.Errorf("service account expiry alerts: %v", err)
		return
	}
	for _, sa := range expired {
		claimed, err := claimExpiryNotice(sa)
		if err != nil {
			logger.SugarLogger.Errorf("service account expiry alerts: claim %s: %v", sa.ServiceAccountID, err)
			continue
		}
		if !claimed {
			continue
		}
		if err := sendExpiryAlert(sa); err != nil {
			logger.SugarLogger.Errorf("service account expiry alerts: send for %s: %v", sa.ServiceAccountID, err)
			if err := database.DB.Delete(&model.ServiceAccountExpiryNotice{}, "token_id = ?", sa.TokenID).Error; err != nil {
				logger.SugarLogger.Errorf("service account expiry alerts: release claim for %s: %v", sa.ServiceAccountID, err)
			}
			continue
		}
		logger.SugarLogger.Infof("service account expiry alerts: announced %s (%s)", sa.Name, sa.ServiceAccountID)
	}
}

// findUnannouncedExpiredServiceAccounts judges each account by the token it
// was issued at create or rotate time (signed_token), not by its newest token
// row: sentinel-core mints itself short-lived tokens on demand, and those
// expiring means nothing. A token that has since been revoked is skipped.
func findUnannouncedExpiredServiceAccounts(now time.Time) ([]expiredServiceAccount, error) {
	var accounts []model.ServiceAccount
	if err := database.DB.Where("signed_token <> ''").Find(&accounts).Error; err != nil {
		return nil, fmt.Errorf("list service accounts: %w", err)
	}
	cutoff := now.Add(-serviceAccountExpiryLookback)
	var expired []expiredServiceAccount
	for _, sa := range accounts {
		var claims jwt.RegisteredClaims
		if _, _, err := jwt.NewParser().ParseUnverified(sa.SignedToken, &claims); err != nil || claims.ExpiresAt == nil || claims.ID == "" {
			logger.SugarLogger.Warnf("service account expiry alerts: unreadable token for %s", sa.ID)
			continue
		}
		expiresAt := claims.ExpiresAt.Time
		if expiresAt.After(now) || !expiresAt.After(cutoff) {
			continue
		}
		var live int64
		if err := database.DB.Model(&model.Token{}).Where("id = ?", claims.ID).Count(&live).Error; err != nil {
			return nil, fmt.Errorf("check token for %s: %w", sa.ID, err)
		}
		var announced int64
		if err := database.DB.Model(&model.ServiceAccountExpiryNotice{}).Where("token_id = ?", claims.ID).Count(&announced).Error; err != nil {
			return nil, fmt.Errorf("check notice for %s: %w", sa.ID, err)
		}
		if live == 0 || announced > 0 {
			continue
		}
		expired = append(expired, expiredServiceAccount{
			ServiceAccountID: sa.ID,
			Name:             sa.Name,
			ApplicationID:    sa.ApplicationID,
			TokenID:          claims.ID,
			ExpiresAt:        expiresAt,
		})
	}
	return expired, nil
}

func claimExpiryNotice(sa expiredServiceAccount) (bool, error) {
	result := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.ServiceAccountExpiryNotice{
		TokenID:          sa.TokenID,
		ServiceAccountID: sa.ServiceAccountID,
		ExpiredAt:        sa.ExpiresAt,
	})
	return result.RowsAffected == 1, result.Error
}

func sendExpiryAlert(sa expiredServiceAccount) error {
	appName := sa.ApplicationID
	if app, err := GetApplicationByID(sa.ApplicationID); err == nil {
		appName = app.Name
	}
	token, err := CoreServiceToken()
	if err != nil {
		return fmt.Errorf("mint core service token: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), serviceAccountExpiryNotifyTimeout)
	defer cancel()

	expired := sa.ExpiresAt.Unix()
	return notify.Client{BaseURL: config.NotifyURL, Token: token}.SendDiscord(ctx, notify.Discord{
		ChannelIDs: []string{devopsDiscordChannelID},
		BotID:      config.NotifyDiscordSenderID,
		Category:   "service-account-expiry",
		Embeds: []notify.Embed{{
			Title:       "Service account expired",
			Description: fmt.Sprintf("**%s** in **%s** can no longer authenticate. Rotate its token to restore access.", sa.Name, appName),
			URL:         config.Issuer + "/applications/" + sa.ApplicationID,
			Color:       0xED4245,
			Timestamp:   sa.ExpiresAt.UTC().Format(time.RFC3339),
			Fields: []notify.EmbedField{
				{Name: "Service account", Value: "`" + sa.Name + "`", Inline: true},
				{Name: "Application", Value: appName, Inline: true},
				{Name: "Expired", Value: fmt.Sprintf("<t:%d:F> (<t:%d:R>)", expired, expired)},
			},
		}},
	})
}
