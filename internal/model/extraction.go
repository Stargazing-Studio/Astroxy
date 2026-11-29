package model

import (
	"fmt"
	"regexp"
)

func ValidateExtraction(pattern string) error {
	if pattern == "" {
		return nil
	}
	if len(pattern) > 2048 {
		return fmt.Errorf("extraction pattern exceeds 2048 bytes")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("invalid extraction pattern: %w", err)
	}
	if re.MatchString("") {
		return fmt.Errorf("extraction pattern must not match empty input")
	}
	if re.NumSubexp() > 1 {
		return fmt.Errorf("extraction pattern accepts at most one capture group")
	}
	return nil
}
