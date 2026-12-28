package repository

import (
	"context"
	"time"
)

// PushSubscription is private to the daemon. ListPush supplies the full Link.
// A registration uses the authenticated link, never a device ID from a peer.
type PushSubscription struct {
	Link            Link
	Platform, Token string
	Approval, Done  bool
}

// PushRoute maps an independently generated, random 16-byte lowercase hex
// wake handle to a local target. Only Route belongs in the external wake.
type PushRoute struct {
	Route, Agent, SessionID string
	ExpiresAt               time.Time
}

type Push interface {
	PutPush(context.Context, Link, PushSubscription) error
	// A delayed unregister for a replaced token must leave the new one intact.
	RemovePush(ctx context.Context, link Link, platform, token string) error
	ListPush(context.Context) ([]PushSubscription, error)
	PutPushRoute(context.Context, Link, PushRoute) error
	ResolvePushRoute(ctx context.Context, link Link, route string) (PushRoute, error)
}
