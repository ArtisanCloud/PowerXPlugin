//go:build !linux

package home

import (
	"context"
	"errors"
)

func execute(context.Context, request) (result, error) { return result{}, errors.New("RUNTIME_HOST") }
