package repository

import "context"

// Link contains routing information and a pinned public key digest, never a private key.
type Link struct {
	DeviceID string
	PeerPin  string
	Channel  string
	Relay    string // Exact relay target from the pairing invitation.
}

type Links interface {
	ClaimCommand(ctx context.Context, link Link, requestID string) error
	CreateLink(context.Context, Link) error
	ActiveLinks(context.Context) ([]Link, error)
	CheckLink(context.Context, Link) error
}
