package model

import (
	"errors"
	"regexp"
	"time"
	"unicode/utf8"
)

type AssetMetadata struct {
	Vendor       string `json:"vendor,omitempty"`
	CostMinor    int64  `json:"costMinor,omitempty"`
	Currency     string `json:"currency,omitempty"`
	BillingCycle string `json:"billingCycle,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	Notes        string `json:"notes,omitempty"`
}

var assetCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

func (a AssetMetadata) Validate() error {
	if utf8.RuneCountInString(a.Vendor) > 120 || utf8.RuneCountInString(a.Notes) > 2000 {
		return errors.New("vendor or notes are too long")
	}
	if a.CostMinor < 0 || a.CostMinor > 9_000_000_000_000 {
		return errors.New("costMinor must be between 0 and 9000000000000")
	}
	if a.Currency != "" && !assetCurrency.MatchString(a.Currency) {
		return errors.New("currency must be a three-letter uppercase code")
	}
	if a.CostMinor > 0 && a.Currency == "" {
		return errors.New("currency is required when a cost is recorded")
	}
	switch a.BillingCycle {
	case "", "once", "monthly", "yearly":
	default:
		return errors.New("billingCycle must be once, monthly or yearly")
	}
	if a.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, a.ExpiresAt); err != nil {
			return errors.New("asset expiry must be an RFC3339 timestamp")
		}
	}
	return nil
}
