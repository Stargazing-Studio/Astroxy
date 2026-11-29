package config

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type SubscriptionConfig struct {
	Title               string `json:"title" yaml:"title"`
	UpdateIntervalHours int    `json:"updateIntervalHours" yaml:"update_interval_hours"`
}

func (c SubscriptionConfig) Validate() error {
	if utf8.RuneCountInString(c.Title) > 120 || strings.IndexFunc(c.Title, unicode.IsControl) >= 0 {
		return fmt.Errorf("subscription title must be at most 120 characters without control characters")
	}
	if c.UpdateIntervalHours < 0 || c.UpdateIntervalHours > 168 {
		return fmt.Errorf("subscription update interval must be 1–168 hours")
	}
	return nil
}
func (c SubscriptionConfig) IntervalHours() int {
	if c.UpdateIntervalHours == 0 {
		return 1
	}
	return c.UpdateIntervalHours
}
