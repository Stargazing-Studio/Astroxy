package source

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type extractionFetcher struct {
	inner   Fetcher
	pattern *regexp.Regexp
}

type sourceBodyLimitKey struct{}

func (f extractionFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	body, err := f.inner.Fetch(context.WithValue(ctx, sourceBodyLimitKey{}, int64(2<<20)), url)
	if err != nil {
		return nil, err
	}
	if len(body) > 2<<20 {
		return nil, fmt.Errorf("custom extraction input exceeds 2 MiB")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var output strings.Builder
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	matches := f.pattern.FindAllSubmatchIndex(body, 10001)
	if len(matches) > 10000 {
		return nil, fmt.Errorf("custom extraction exceeds 10000 matches")
	}
	for _, match := range matches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start, end := match[0], match[1]
		if len(match) > 2 {
			start, end = match[2], match[3]
		}
		if start >= 0 && end > start {
			output.Write(body[start:end])
			output.WriteByte('\n')
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if output.Len() == 0 {
		return nil, fmt.Errorf("extraction pattern matched no nodes")
	}
	return []byte(output.String()), nil
}
