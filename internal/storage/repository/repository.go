// Package repository contains driver-independent persistence contracts.
package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound          = errors.New("record not found")
	ErrConflict          = errors.New("record conflicts with existing state")
	ErrInvalid           = errors.New("invalid record")
	ErrDriverUnavailable = errors.New("storage driver not implemented")
)

// NewID creates a local ID. Native session/turn IDs remain opaque strings.
func NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// Repositories can be backed either by a database or by a transaction.
type Repositories interface {
	Devices
	Links
	Push
}

type Store interface {
	Repositories
	// Use only the passed repositories inside fn. They expire when fn returns.
	WithinTx(context.Context, func(Repositories) error) error
	Ping(context.Context) error
	Close() error
}

type Device struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

type Devices interface {
	CreateDevice(context.Context, Device) error
	Device(context.Context, string) (Device, error)
	ListDevices(context.Context) ([]Device, error)
	RevokeDevice(context.Context, string, time.Time) error
}
