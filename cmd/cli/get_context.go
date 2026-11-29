package main

import (
	"encoding/json"
	"time"

	"github.com/alash3al/stash/internal/brain"
	"github.com/alash3al/stash/internal/models"
)

func marshalGetContextResult(c *models.Context, includeExpired bool, now time.Time) (string, error) {
	view := brain.BuildContextView(c, includeExpired, now)
	b, err := json.Marshal(view)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
