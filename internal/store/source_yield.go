package store

import "time"

type SourceYield struct {
	At        time.Time `json:"at"`
	Parsed    int       `json:"parsed"`
	New       int       `json:"new"`
	Existing  int       `json:"existing"`
	Duplicate int       `json:"duplicate"`
	Skipped   int       `json:"skipped"`
}
