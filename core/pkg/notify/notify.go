package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var ErrNotConfigured = errors.New("notify is not configured")

var httpClient = &http.Client{Timeout: 10 * time.Second}

type Client struct {
	BaseURL string
	Token   string
}

type Email struct {
	EntityID string
	SenderID string
	Category string
	Subject  string
	Body     string
	HTML     string
}

type SMS struct {
	EntityID string
	SenderID string
	Category string
	Body     string
}

type Discord struct {
	ChannelIDs []string
	BotID      string
	Category   string
	Content    string
	Embeds     []Embed
}

type Embed struct {
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	URL         string       `json:"url,omitempty"`
	Color       int          `json:"color,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
	Fields      []EmbedField `json:"fields,omitempty"`
}

type EmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

type sendRequest struct {
	Channel    string          `json:"channel"`
	Category   string          `json:"category,omitempty"`
	Recipients recipients      `json:"recipients"`
	Email      *emailContent   `json:"email,omitempty"`
	SMS        *smsContent     `json:"sms,omitempty"`
	Discord    *discordContent `json:"discord,omitempty"`
}

type discordContent struct {
	BotID   string  `json:"bot_id,omitempty"`
	Content string  `json:"content,omitempty"`
	Embeds  []Embed `json:"embeds,omitempty"`
}

type smsContent struct {
	SenderID string `json:"sender_id,omitempty"`
	Body     string `json:"body"`
}

type recipients struct {
	EntityIDs         []string `json:"entity_ids"`
	GroupIDs          []string `json:"group_ids"`
	DiscordChannelIDs []string `json:"discord_channel_ids,omitempty"`
}

type emailContent struct {
	SenderID string `json:"sender_id,omitempty"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	HTML     string `json:"html,omitempty"`
}

func (c Client) SendEmail(ctx context.Context, email Email) error {
	if c.BaseURL == "" || c.Token == "" {
		return ErrNotConfigured
	}
	return c.send(ctx, sendRequest{
		Channel:    "EMAIL",
		Category:   email.Category,
		Recipients: recipients{EntityIDs: []string{email.EntityID}, GroupIDs: []string{}},
		Email: &emailContent{
			SenderID: email.SenderID,
			Subject:  email.Subject,
			Body:     email.Body,
			HTML:     email.HTML,
		},
	})
}

// SendSMS queues a text to one entity at the phone number Sentinel has on
// file for it.
func (c Client) SendSMS(ctx context.Context, sms SMS) error {
	if c.BaseURL == "" || c.Token == "" {
		return ErrNotConfigured
	}
	return c.send(ctx, sendRequest{
		Channel:    "SMS",
		Category:   sms.Category,
		Recipients: recipients{EntityIDs: []string{sms.EntityID}, GroupIDs: []string{}},
		SMS:        &smsContent{SenderID: sms.SenderID, Body: sms.Body},
	})
}

// SendDiscord posts to guild channels through Notify's Discord bot. An empty
// BotID uses Notify's default bot.
func (c Client) SendDiscord(ctx context.Context, msg Discord) error {
	if c.BaseURL == "" || c.Token == "" {
		return ErrNotConfigured
	}
	return c.send(ctx, sendRequest{
		Channel:    "DISCORD",
		Category:   msg.Category,
		Recipients: recipients{EntityIDs: []string{}, GroupIDs: []string{}, DiscordChannelIDs: msg.ChannelIDs},
		Discord:    &discordContent{BotID: msg.BotID, Content: msg.Content, Embeds: msg.Embeds},
	})
}

func (c Client) send(ctx context.Context, request sendRequest) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/messages", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send to notify: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var notifyErr struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &notifyErr) == nil && notifyErr.Error != "" {
		return fmt.Errorf("notify rejected the message: [%d] %s", resp.StatusCode, notifyErr.Error)
	}
	return fmt.Errorf("notify rejected the message: [%d] %s", resp.StatusCode, strings.TrimSpace(string(body)))
}
