package proxydial

import (
	"errors"
	"fmt"
)

type TargetRejection struct {
	Protocol string
	Code     int
}

func (e *TargetRejection) Error() string {
	return fmt.Sprintf("%s target connection rejected: %d", e.Protocol, e.Code)
}
func IsTargetRejection(err error) bool {
	var rejection *TargetRejection
	return errors.As(err, &rejection)
}
